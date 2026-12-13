package telemetry

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"net"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
	"go.opentelemetry.io/otel/attribute"
	otelmetric "go.opentelemetry.io/otel/metric"
)

// redisHook times every command the client sends. EVALSHA and EVAL are
// labelled with the script's name, so the dashboard can show the latency of
// the token-bucket script apart from the leaderboard script.
//
// The time includes waiting for a free connection from the pool, which is
// what a caller actually experiences. Compare it with the pool metrics below
// to tell a slow Redis from a starved pool.
type redisHook struct {
	scripts  map[string]string // sha1 → script name
	duration otelmetric.Float64Histogram
	dials    otelmetric.Int64Counter
}

// InstrumentRedis adds command timing and connection-pool metrics to rdb.
// scripts maps a short name to each Lua source the app loads.
func InstrumentRedis(rdb *redis.Client, scripts map[string]string) error {
	h := &redisHook{scripts: make(map[string]string, len(scripts))}
	for name, src := range scripts {
		sum := sha1.Sum([]byte(src))
		h.scripts[hex.EncodeToString(sum[:])] = name
	}

	var err error
	if h.duration, err = meter.Float64Histogram("redis.client.duration",
		otelmetric.WithDescription("Redis command latency seen by the app, including time waiting for a pooled connection"),
		otelmetric.WithUnit("ms")); err != nil {
		return err
	}
	if h.dials, err = meter.Int64Counter("redis.client.dials",
		otelmetric.WithDescription("New connections opened to Redis, by result")); err != nil {
		return err
	}
	rdb.AddHook(h)

	maxConns := int64(rdb.Options().PoolSize)
	conns, _ := meter.Int64ObservableGauge("redis.pool.connections",
		otelmetric.WithDescription("Pooled connections by state: used (checked out) or idle"))
	limit, _ := meter.Int64ObservableGauge("redis.pool.max",
		otelmetric.WithDescription("Configured pool size; callers queue once used reaches it"))
	hits, _ := meter.Int64ObservableCounter("redis.pool.hits",
		otelmetric.WithDescription("Times a free connection was found in the pool"))
	misses, _ := meter.Int64ObservableCounter("redis.pool.misses",
		otelmetric.WithDescription("Times no idle connection was available and a new one was needed"))
	timeouts, _ := meter.Int64ObservableCounter("redis.pool.timeouts",
		otelmetric.WithDescription("Times a caller gave up waiting for a connection"))

	used := otelmetric.WithAttributes(attribute.String("state", "used"))
	idle := otelmetric.WithAttributes(attribute.String("state", "idle"))
	_, err = meter.RegisterCallback(func(_ context.Context, o otelmetric.Observer) error {
		s := rdb.PoolStats()
		o.ObserveInt64(conns, int64(s.TotalConns)-int64(s.IdleConns), used)
		o.ObserveInt64(conns, int64(s.IdleConns), idle)
		o.ObserveInt64(limit, maxConns)
		o.ObserveInt64(hits, int64(s.Hits))
		o.ObserveInt64(misses, int64(s.Misses))
		o.ObserveInt64(timeouts, int64(s.Timeouts))
		return nil
	}, conns, limit, hits, misses, timeouts)
	return err
}

func (h *redisHook) DialHook(next redis.DialHook) redis.DialHook {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := next(ctx, network, addr)
		h.dials.Add(ctx, 1, otelmetric.WithAttributes(attribute.String("result", result(err == nil, "ok", "error"))))
		return conn, err
	}
}

func (h *redisHook) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		start := time.Now()
		err := next(ctx, cmd)
		h.record(ctx, start, cmd.Name(), h.scriptName(cmd), err)
		return err
	}
}

func (h *redisHook) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []redis.Cmder) error {
		start := time.Now()
		err := next(ctx, cmds)
		h.record(ctx, start, "pipeline", "", err)
		return err
	}
}

func (h *redisHook) record(ctx context.Context, start time.Time, op, script string, err error) {
	status := "ok"
	switch {
	case err == nil, errors.Is(err, redis.Nil):
	case strings.HasPrefix(err.Error(), "NOSCRIPT"):
		// Expected once per script after a Redis restart: go-redis falls back to EVAL.
		status = "noscript"
	default:
		status = "error"
	}
	if script == "" {
		script = "none"
	}
	h.duration.Record(ctx, float64(time.Since(start).Microseconds())/1000,
		otelmetric.WithAttributes(
			attribute.String("db.operation", op),
			attribute.String("script", script),
			attribute.String("status", status),
		))
}

// scriptName returns the registered name for EVAL/EVALSHA, "other" for an
// unregistered script, and "" for any other command.
func (h *redisHook) scriptName(cmd redis.Cmder) string {
	args := cmd.Args()
	if len(args) < 2 {
		return ""
	}
	body, _ := args[1].(string)
	switch cmd.Name() {
	case "evalsha", "evalsha_ro":
	case "eval", "eval_ro":
		sum := sha1.Sum([]byte(body))
		body = hex.EncodeToString(sum[:])
	default:
		return ""
	}
	if name, ok := h.scripts[strings.ToLower(body)]; ok {
		return name
	}
	return "other"
}
