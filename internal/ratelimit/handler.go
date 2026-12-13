package ratelimit

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/arinj/redislua-showcase/internal/telemetry"
)

//go:embed script.lua
var scriptSrc string

//go:embed token_bucket.lua
var tokenBucketSrc string

var script = redis.NewScript(scriptSrc)
var tokenBucketScript = redis.NewScript(tokenBucketSrc)

const (
	WindowMs          = 60 * 1000
	Limit             = 10
	TBRateDefault     = 2.0 // 2 tokens per second
	TBCapacityDefault = 10  // max 10 burst capacity
)

type Response struct {
	Allowed        bool   `json:"allowed"`
	Remaining      int64  `json:"remaining"`
	ResetAt        int64  `json:"reset_at"`
	ResetInSeconds int64  `json:"reset_in_seconds"`
	Message        string `json:"message"`
	Key            string `json:"key,omitempty"`
	KeyType        string `json:"key_type,omitempty"`
	Limit          int    `json:"limit,omitempty"`
	TTLMs          int64  `json:"ttl_ms,omitempty"`
	Algorithm      string `json:"algorithm,omitempty"`
}

type TokenBucketResponse struct {
	Allowed        bool    `json:"allowed"`
	Remaining      float64 `json:"remaining"`
	Capacity       int     `json:"capacity"`
	Rate           float64 `json:"rate"`
	ResetInSeconds int64   `json:"reset_in_seconds"`
	Key            string  `json:"key"`
	KeyType        string  `json:"key_type"`
	TTLMs          int64   `json:"ttl_ms"`
	LastUs         int64   `json:"last_us"`
	ElapsedMs      float64 `json:"elapsed_ms"`
	Algorithm      string  `json:"algorithm"`
	Message        string  `json:"message"`
}

func uid() string {
	b := make([]byte, 8)
	rand.Read(b)
	return fmt.Sprintf("%x", b)
}

func clientIP(r *http.Request) string {
	// The proxy (Render) appends the real client address as the LAST entry.
	// Earlier entries come from the client and can be forged to dodge the limit.
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		parts := strings.Split(xff, ",")
		return strings.TrimSpace(parts[len(parts)-1])
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil {
		return host
	}
	return r.RemoteAddr
}

func PingHandler(rdb *redis.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key := "ratelimit:" + clientIP(r)
		now := time.Now().UnixMilli()

		slice, err := script.Run(r.Context(), rdb, []string{key},
			now, WindowMs, Limit, uid()).Slice()
		if err != nil {
			log.Printf("ratelimit script error: %v", err)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			w.Write([]byte(fmt.Sprintf(`{"error":"%v"}`, err)))
			return
		}

		var allowed bool
		var remaining, resetAt int64

		if len(slice) >= 3 {
			if v, ok := slice[0].(int64); ok {
				allowed = v == 1
			}
			if v, ok := slice[1].(int64); ok {
				remaining = v
			}
			switch v := slice[2].(type) {
			case int64:
				resetAt = v
			case float64:
				resetAt = int64(v)
			case string:
				fmt.Sscanf(v, "%d", &resetAt)
			}
		}

		resetIn := (resetAt - now) / 1000
		if resetIn < 0 {
			resetIn = 0
		}

		telemetry.RateLimitDecision(r.Context(), "sliding_window", allowed)

		ttl, _ := rdb.PTTL(r.Context(), key).Result()
		ttlMs := ttl.Milliseconds()
		if ttlMs < 0 {
			ttlMs = 0
		}

		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-RateLimit-Limit", fmt.Sprintf("%d", Limit))
		w.Header().Set("X-RateLimit-Remaining", fmt.Sprintf("%d", remaining))
		w.Header().Set("X-RateLimit-Reset", fmt.Sprintf("%d", resetAt))
		w.Header().Set("X-RateLimit-Algorithm", "sliding_window")

		msg := "Request allowed"
		if !allowed {
			msg = fmt.Sprintf("Rate limited. Retry in %ds", resetIn)
			w.WriteHeader(http.StatusTooManyRequests)
		}

		json.NewEncoder(w).Encode(Response{
			Allowed:        allowed,
			Remaining:      remaining,
			ResetAt:        resetAt,
			ResetInSeconds: resetIn,
			Message:        msg,
			Key:            key,
			KeyType:        "ZSET",
			Limit:          Limit,
			TTLMs:          ttlMs,
			Algorithm:      "sliding_window",
		})
	}
}

type ZItem struct {
	Member string  `json:"member"`
	Score  float64 `json:"score"`
	AgeSec float64 `json:"age_sec"`
}

func StatusHandler(rdb *redis.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key := "ratelimit:" + clientIP(r)
		now := time.Now().UnixMilli()
		windowStart := now - WindowMs

		count, _ := rdb.ZCount(r.Context(), key,
			fmt.Sprintf("%d", windowStart), "+inf").Result()
		remaining := int64(Limit) - count
		if remaining < 0 {
			remaining = 0
		}

		ttl, _ := rdb.PTTL(r.Context(), key).Result()
		ttlMs := ttl.Milliseconds()
		if ttlMs < 0 {
			ttlMs = 0
		}

		itemsRes, _ := rdb.ZRevRangeWithScores(r.Context(), key, 0, 19).Result()
		items := make([]ZItem, 0, len(itemsRes))
		for _, it := range itemsRes {
			ageSec := float64(now-int64(it.Score)) / 1000.0
			if ageSec < 0 {
				ageSec = 0
			}
			items = append(items, ZItem{
				Member: fmt.Sprint(it.Member),
				Score:  it.Score,
				AgeSec: math.Round(ageSec*10) / 10,
			})
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]interface{}{
			"key":              key,
			"key_type":         "ZSET",
			"limit":            Limit,
			"used":             count,
			"remaining":        remaining,
			"reset_at":         now + WindowMs,
			"reset_in_seconds": WindowMs / 1000,
			"window_ms":        WindowMs,
			"ttl_ms":           ttlMs,
			"items":            items,
			"algorithm":        "sliding_window",
		})
	}
}

func ResetHandler(rdb *redis.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key := "ratelimit:" + clientIP(r)
		rdb.Del(r.Context(), key)

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]interface{}{
			"key":              key,
			"limit":            Limit,
			"used":             0,
			"remaining":        Limit,
			"reset_at":         time.Now().UnixMilli() + WindowMs,
			"reset_in_seconds": WindowMs / 1000,
			"window_ms":        WindowMs,
			"message":          "Rate limit reset successfully",
		})
	}
}

func TokenBucketPingHandler(rdb *redis.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key := "ratelimit:tb:" + clientIP(r)
		nowUs := time.Now().UnixMicro()

		rate := TBRateDefault
		capacity := TBCapacityDefault

		res, err := tokenBucketScript.Run(r.Context(), rdb, []string{key},
			rate, capacity, nowUs, 1).Slice()
		if err != nil {
			log.Printf("token_bucket script error: %v", err)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			w.Write([]byte(fmt.Sprintf(`{"error":"%v"}`, err)))
			return
		}

		var allowed bool
		var remaining float64
		if len(res) >= 2 {
			if code, ok := res[0].(int64); ok {
				allowed = code == 1
			}
			if rem, ok := res[1].(int64); ok {
				remaining = float64(rem)
			} else if remF, ok := res[1].(float64); ok {
				remaining = remF
			} else if remS, ok := res[1].(string); ok {
				fmt.Sscanf(remS, "%f", &remaining)
			}
		}

		telemetry.RateLimitDecision(r.Context(), "token_bucket", allowed)

		ttl, _ := rdb.PTTL(r.Context(), key).Result()
		ttlMs := ttl.Milliseconds()
		if ttlMs < 0 {
			ttlMs = 0
		}

		var resetInSec int64
		if !allowed && rate > 0 {
			needed := 1.0 - remaining
			if needed > 0 {
				resetInSec = int64(math.Ceil(needed / rate))
			}
			if resetInSec <= 0 {
				resetInSec = 1
			}
		}

		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-RateLimit-Limit", fmt.Sprintf("%d", capacity))
		w.Header().Set("X-RateLimit-Remaining", fmt.Sprintf("%.0f", remaining))
		w.Header().Set("X-RateLimit-Algorithm", "token_bucket")

		msg := "Request allowed"
		if !allowed {
			msg = fmt.Sprintf("Token bucket empty. Retry in %ds", resetInSec)
			w.WriteHeader(http.StatusTooManyRequests)
		}

		json.NewEncoder(w).Encode(TokenBucketResponse{
			Allowed:        allowed,
			Remaining:      remaining,
			Capacity:       capacity,
			Rate:           rate,
			ResetInSeconds: resetInSec,
			Key:            key,
			KeyType:        "HASH",
			TTLMs:          ttlMs,
			LastUs:         nowUs,
			Algorithm:      "token_bucket",
			Message:        msg,
		})
	}
}

func TokenBucketStatusHandler(rdb *redis.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key := "ratelimit:tb:" + clientIP(r)
		nowUs := time.Now().UnixMicro()

		rate := TBRateDefault
		capacity := TBCapacityDefault

		vals, err := rdb.HMGet(r.Context(), key, "tokens", "last_us").Result()
		ttl, _ := rdb.PTTL(r.Context(), key).Result()
		ttlMs := ttl.Milliseconds()
		if ttlMs < 0 {
			ttlMs = 0
		}

		var tokens float64 = float64(capacity)
		var lastUs int64 = nowUs
		var elapsedMs float64 = 0

		if err == nil && len(vals) == 2 && vals[0] != nil && vals[1] != nil {
			var parsedTokens float64
			var parsedLastUs int64
			fmt.Sscanf(fmt.Sprint(vals[0]), "%f", &parsedTokens)
			fmt.Sscanf(fmt.Sprint(vals[1]), "%d", &parsedLastUs)
			lastUs = parsedLastUs

			if nowUs > lastUs {
				elapsedSec := float64(nowUs-lastUs) / 1000000.0
				elapsedMs = elapsedSec * 1000.0
				tokens = math.Min(float64(capacity), parsedTokens+elapsedSec*rate)
			} else {
				tokens = parsedTokens
			}
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]interface{}{
			"key":             key,
			"key_type":        "HASH",
			"capacity":        capacity,
			"tokens":          math.Round(tokens*100) / 100,
			"rate_per_second": rate,
			"ttl_ms":          ttlMs,
			"last_us":         lastUs,
			"elapsed_ms":      math.Round(elapsedMs),
			"algorithm":       "token_bucket",
		})
	}
}

func TokenBucketResetHandler(rdb *redis.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key := "ratelimit:tb:" + clientIP(r)
		rdb.Del(r.Context(), key)

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]interface{}{
			"key":             key,
			"capacity":        TBCapacityDefault,
			"tokens":          float64(TBCapacityDefault),
			"rate_per_second": TBRateDefault,
			"message":         "Token bucket reset successfully",
		})
	}
}

type BenchmarkRequest struct {
	TotalRequests int    `json:"total_requests"`
	Workers       int    `json:"workers"`
	RateLimit     int    `json:"rate_limit"`
	Algorithm     string `json:"algorithm"`
}

type BenchmarkResponse struct {
	TotalRequests int   `json:"total_requests"`
	Allowed       int64 `json:"allowed"`
	Denied        int64 `json:"denied"`
	Errors        int64 `json:"errors"`
	DurationMs    int64 `json:"duration_ms"`
	RPS           int64 `json:"rps"`
	// Per-call latency, including time spent waiting for a pooled connection
	P50Ms    float64 `json:"p50_ms"`
	P95Ms    float64 `json:"p95_ms"`
	P99Ms    float64 `json:"p99_ms"`
	Workers  int     `json:"workers"`
	PoolSize int     `json:"pool_size"`
	// Burst + refill rate × time: how many calls a correct bucket lets through
	ExpectedAllowed int64  `json:"expected_allowed"`
	Algorithm       string `json:"algorithm"`
	Message         string `json:"message"`
}

func BenchmarkHandler(rdb *redis.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req BenchmarkRequest
		json.NewDecoder(r.Body).Decode(&req)

		if req.TotalRequests <= 0 {
			req.TotalRequests = 100000
		}
		if req.Workers <= 0 {
			req.Workers = 150
		}
		// Hard caps: this endpoint is public on the demo deployment.
		if req.TotalRequests > 100000 {
			req.TotalRequests = 100000
		}
		if req.Workers > 200 {
			req.Workers = 200
		}
		if req.RateLimit <= 0 {
			req.RateLimit = 50000
		}
		if req.Algorithm == "" {
			req.Algorithm = "token_bucket"
		}

		ctx := context.Background()
		benchKey := fmt.Sprintf("benchmark:ratelimit:%d", time.Now().UnixNano())
		rdb.Del(ctx, benchKey)
		defer rdb.Del(ctx, benchKey)

		jobs := make(chan int, req.TotalRequests)
		for i := 0; i < req.TotalRequests; i++ {
			jobs <- i
		}
		close(jobs)

		var allowedCount int64
		var deniedCount int64
		var errorCount int64

		start := time.Now()
		var wg sync.WaitGroup

		// Burst capacity is 20% of the refill rate, at least 1000
		capacity := req.RateLimit / 5
		if capacity < 1000 {
			capacity = 1000
		}
		latencies := make([][]float64, req.Workers)

		for wIdx := 0; wIdx < req.Workers; wIdx++ {
			wg.Add(1)
			go func(wIdx int) {
				defer wg.Done()
				for range jobs {
					callStart := time.Now()
					nowUs := callStart.UnixMicro()
					res, err := tokenBucketScript.Run(ctx, rdb, []string{benchKey},
						req.RateLimit, capacity, nowUs, 1).Slice()
					ms := float64(time.Since(callStart).Microseconds()) / 1000
					latencies[wIdx] = append(latencies[wIdx], ms)
					telemetry.BenchmarkCall(ctx, ms)
					if err != nil {
						atomic.AddInt64(&errorCount, 1)
						continue
					}
					if len(res) > 0 {
						if code, ok := res[0].(int64); ok && code == 1 {
							atomic.AddInt64(&allowedCount, 1)
						} else {
							atomic.AddInt64(&deniedCount, 1)
						}
					}
				}
			}(wIdx)
		}

		wg.Wait()
		duration := time.Since(start)
		durationMs := duration.Milliseconds()
		if durationMs == 0 {
			durationMs = 1
		}
		rps := int64(float64(req.TotalRequests) / duration.Seconds())
		telemetry.BenchmarkRun(ctx, req.Workers, float64(req.TotalRequests)/duration.Seconds())

		all := make([]float64, 0, req.TotalRequests)
		for _, l := range latencies {
			all = append(all, l...)
		}
		sort.Float64s(all)

		expected := int64(capacity) + int64(float64(req.RateLimit)*duration.Seconds())
		if expected > int64(req.TotalRequests) {
			expected = int64(req.TotalRequests)
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(BenchmarkResponse{
			TotalRequests:   req.TotalRequests,
			Allowed:         allowedCount,
			Denied:          deniedCount,
			Errors:          errorCount,
			DurationMs:      durationMs,
			RPS:             rps,
			P50Ms:           percentile(all, 0.50),
			P95Ms:           percentile(all, 0.95),
			P99Ms:           percentile(all, 0.99),
			Workers:         req.Workers,
			PoolSize:        rdb.Options().PoolSize,
			ExpectedAllowed: expected,
			Algorithm:       "O(1) Token Bucket (Lua in Redis)",
			Message:         fmt.Sprintf("Processed %d operations in %v (Achieved: %d ops/sec)", req.TotalRequests, duration.Round(time.Millisecond), rps),
		})
	}
}

// percentile returns the nearest-rank percentile of sorted values, rounded to 0.01 ms.
func percentile(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	i := int(math.Ceil(p*float64(len(sorted)))) - 1
	if i < 0 {
		i = 0
	}
	return math.Round(sorted[i]*100) / 100
}
