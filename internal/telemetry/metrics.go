package telemetry

import (
	"context"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	otelmetric "go.opentelemetry.io/otel/metric"
)

// Instruments are created from the global meter at package load. The global
// provider delegates to the real one once Init calls otel.SetMeterProvider,
// so these are safe to use from any package without passing a meter around.
var meter = otel.Meter("github.com/arinj/redislua-showcase")

func counter(name, desc string) otelmetric.Int64Counter {
	c, _ := meter.Int64Counter(name, otelmetric.WithDescription(desc))
	return c
}

func updown(name, desc string) otelmetric.Int64UpDownCounter {
	c, _ := meter.Int64UpDownCounter(name, otelmetric.WithDescription(desc))
	return c
}

var (
	activeRequests = updown("http.server.active_requests", "HTTP requests currently being served")

	rateLimitDecisions = counter("ratelimit.decisions", "Rate-limit decisions from the interactive endpoints, by algorithm and result")
	flashSalePurchases = counter("flashsale.purchases", "Flash-sale purchase attempts, by result")
	raceRuns           = counter("race.runs", "Race demo runs, by demo, mode and whether the invariant held")
	sseClients         = updown("leaderboard.sse.clients", "Open leaderboard SSE connections")
	sseDropped         = counter("leaderboard.sse.dropped", "Leaderboard updates dropped because a client's buffer was full")

	benchmarkRuns, _       = meter.Int64Counter("benchmark.runs", otelmetric.WithDescription("Rate-limiter benchmark runs"))
	benchmarkThroughput, _ = meter.Float64Histogram("benchmark.throughput",
		otelmetric.WithDescription("Calls per second achieved by each benchmark run"),
		otelmetric.WithUnit("{call}/s"))
	benchmarkCallLatency, _ = meter.Float64Histogram("benchmark.call.duration",
		otelmetric.WithDescription("Latency of each token-bucket call made by the benchmark, including time waiting for a pooled connection"),
		otelmetric.WithUnit("ms"))
)

// RateLimitDecision records one allow/deny decision.
func RateLimitDecision(ctx context.Context, algorithm string, allowed bool) {
	rateLimitDecisions.Add(ctx, 1, otelmetric.WithAttributes(
		attribute.String("algorithm", algorithm),
		attribute.String("result", result(allowed, "allowed", "denied")),
	))
}

// FlashSalePurchase records one purchase attempt: sold, sold_out, not_initialized or error.
func FlashSalePurchase(ctx context.Context, outcome string) {
	flashSalePurchases.Add(ctx, 1, otelmetric.WithAttributes(attribute.String("result", outcome)))
}

// RaceRun records one race demo run and whether its invariant held.
func RaceRun(ctx context.Context, demo, mode string, held bool) {
	raceRuns.Add(ctx, 1, otelmetric.WithAttributes(
		attribute.String("demo", demo),
		attribute.String("mode", mode),
		attribute.Bool("invariant_held", held),
	))
}

// SSEClientConnected and SSEClientDisconnected track open leaderboard streams.
func SSEClientConnected(ctx context.Context)    { sseClients.Add(ctx, 1) }
func SSEClientDisconnected(ctx context.Context) { sseClients.Add(ctx, -1) }

// SSEDropped records an update that a slow client missed.
func SSEDropped(ctx context.Context) { sseDropped.Add(ctx, 1) }

// BenchmarkRun records a finished benchmark run.
func BenchmarkRun(ctx context.Context, workers int, callsPerSecond float64) {
	attrs := otelmetric.WithAttributes(attribute.Int("workers", workers))
	benchmarkRuns.Add(ctx, 1, attrs)
	benchmarkThroughput.Record(ctx, callsPerSecond, attrs)
}

// BenchmarkCall records the latency of one benchmark call in milliseconds.
func BenchmarkCall(ctx context.Context, ms float64) { benchmarkCallLatency.Record(ctx, ms) }

func result(ok bool, yes, no string) string {
	if ok {
		return yes
	}
	return no
}
