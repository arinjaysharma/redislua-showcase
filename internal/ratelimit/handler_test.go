package ratelimit

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

func getTestRedis(t *testing.T) *redis.Client {
	redisURL := os.Getenv("REDIS_URL")
	var opt *redis.Options
	if redisURL != "" {
		parsed, err := redis.ParseURL(redisURL)
		if err == nil {
			opt = parsed
		}
	}
	if opt == nil {
		opt = &redis.Options{Addr: "localhost:6379"}
	}
	rdb := redis.NewClient(opt)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := rdb.Ping(ctx).Err(); err != nil {
		t.Skipf("Skipping test: Redis connection failed: %v", err)
	}
	return rdb
}

func TestSlidingWindowRateLimiter(t *testing.T) {
	rdb := getTestRedis(t)
	defer rdb.Close()

	ctx := context.Background()
	testIP := "192.168.1.100"
	testKey := "ratelimit:" + testIP

	// Clean up key before test
	rdb.Del(ctx, testKey)
	defer rdb.Del(ctx, testKey)

	ping := PingHandler(rdb)
	status := StatusHandler(rdb)
	reset := ResetHandler(rdb)

	// 1. Send Limit (10) requests, all should be allowed
	for i := 0; i < Limit; i++ {
		req := httptest.NewRequest("GET", "/api/ping", nil)
		req.Header.Set("X-Forwarded-For", testIP)
		rec := httptest.NewRecorder()

		ping.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("Expected status 200 on request %d, got %d", i+1, rec.Code)
		}

		var resp Response
		if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
			t.Fatalf("Failed to decode response: %v", err)
		}

		if !resp.Allowed {
			t.Errorf("Request %d should be allowed", i+1)
		}
		expectedRemaining := int64(Limit - i - 1)
		if resp.Remaining != expectedRemaining {
			t.Errorf("Request %d: expected remaining %d, got %d", i+1, expectedRemaining, resp.Remaining)
		}
	}

	// 2. 11th request should be blocked with 429 StatusTooManyRequests
	reqBlock := httptest.NewRequest("GET", "/api/ping", nil)
	reqBlock.Header.Set("X-Forwarded-For", testIP)
	recBlock := httptest.NewRecorder()

	ping.ServeHTTP(recBlock, reqBlock)

	if recBlock.Code != http.StatusTooManyRequests {
		t.Errorf("Expected status 429 on 11th request, got %d", recBlock.Code)
	}

	var respBlock Response
	json.NewDecoder(recBlock.Body).Decode(&respBlock)
	if respBlock.Allowed {
		t.Errorf("11th request should NOT be allowed")
	}
	if respBlock.Remaining != 0 {
		t.Errorf("Expected 0 remaining, got %d", respBlock.Remaining)
	}

	// 3. Test StatusHandler
	reqStatus := httptest.NewRequest("GET", "/api/ratelimit/status", nil)
	reqStatus.Header.Set("X-Forwarded-For", testIP)
	recStatus := httptest.NewRecorder()

	status.ServeHTTP(recStatus, reqStatus)

	if recStatus.Code != http.StatusOK {
		t.Errorf("Status handler failed with code %d", recStatus.Code)
	}

	var statusData map[string]interface{}
	json.NewDecoder(recStatus.Body).Decode(&statusData)

	if used, ok := statusData["used"].(float64); !ok || int64(used) != Limit {
		t.Errorf("Expected used = %d, got %v", Limit, statusData["used"])
	}

	// 4. Test ResetHandler
	reqReset := httptest.NewRequest("DELETE", "/api/ratelimit/reset", nil)
	reqReset.Header.Set("X-Forwarded-For", testIP)
	recReset := httptest.NewRecorder()

	reset.ServeHTTP(recReset, reqReset)

	if recReset.Code != http.StatusOK {
		t.Errorf("Reset handler failed with code %d", recReset.Code)
	}

	// 5. Next request after reset should be allowed again
	reqPostReset := httptest.NewRequest("GET", "/api/ping", nil)
	reqPostReset.Header.Set("X-Forwarded-For", testIP)
	recPostReset := httptest.NewRecorder()

	ping.ServeHTTP(recPostReset, reqPostReset)

	if recPostReset.Code != http.StatusOK {
		t.Errorf("Expected status 200 post reset, got %d", recPostReset.Code)
	}
}

func TestTokenBucketRateLimiterBenchmark(t *testing.T) {
	rdb := getTestRedis(t)
	defer rdb.Close()

	bench := BenchmarkHandler(rdb)

	benchReq := BenchmarkRequest{
		TotalRequests: 1000,
		Workers:       10,
		RateLimit:     100,
		Algorithm:     "token_bucket",
	}
	bodyBytes, _ := json.Marshal(benchReq)

	req := httptest.NewRequest("POST", "/api/ratelimit/benchmark", bytes.NewReader(bodyBytes))
	rec := httptest.NewRecorder()

	bench.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("Benchmark failed with status %d: %s", rec.Code, rec.Body.String())
	}

	var benchResp BenchmarkResponse
	if err := json.NewDecoder(rec.Body).Decode(&benchResp); err != nil {
		t.Fatalf("Failed to decode benchmark response: %v", err)
	}

	if benchResp.Allowed+benchResp.Denied != int64(benchReq.TotalRequests) {
		t.Errorf("Sum of allowed (%d) and denied (%d) should equal total requests (%d)",
			benchResp.Allowed, benchResp.Denied, benchReq.TotalRequests)
	}
	if benchResp.Errors > 0 {
		t.Errorf("Expected 0 errors, got %d", benchResp.Errors)
	}
}

func TestTokenBucketRefillLogic(t *testing.T) {
	rdb := getTestRedis(t)
	defer rdb.Close()

	ctx := context.Background()
	testKey := "test:tokenbucket:refill"
	rdb.Del(ctx, testKey)
	defer rdb.Del(ctx, testKey)

	rate := 10       // 10 tokens / sec
	capacity := 5    // max burst 5
	nowUs := int64(1000000000) // base timestamp in us

	// 1. First 5 requests should exhaust capacity
	for i := 0; i < 5; i++ {
		res, err := tokenBucketScript.Run(ctx, rdb, []string{testKey}, rate, capacity, nowUs, 1).Slice()
		if err != nil {
			t.Fatalf("Failed to run script: %v", err)
		}
		if res[0].(int64) != 1 {
			t.Errorf("Request %d should be allowed", i+1)
		}
	}

	// 2. 6th request at same timestamp should be denied
	res6, err := tokenBucketScript.Run(ctx, rdb, []string{testKey}, rate, capacity, nowUs, 1).Slice()
	if err != nil {
		t.Fatalf("Failed to run script: %v", err)
	}
	if res6[0].(int64) != 0 {
		t.Errorf("6th request at same timestamp should be denied")
	}

	// 3. Advance time by 300ms (300,000 us). At 10 tokens/sec, 0.3s refills 3 tokens.
	nowUs += 300000

	// Consume 3 tokens
	for i := 0; i < 3; i++ {
		res, err := tokenBucketScript.Run(ctx, rdb, []string{testKey}, rate, capacity, nowUs, 1).Slice()
		if err != nil {
			t.Fatalf("Failed to run script: %v", err)
		}
		if res[0].(int64) != 1 {
			t.Errorf("Refilled request %d should be allowed", i+1)
		}
	}

	// 4th request after refill should be denied again
	resDeniedAgain, err := tokenBucketScript.Run(ctx, rdb, []string{testKey}, rate, capacity, nowUs, 1).Slice()
	if err != nil {
		t.Fatalf("Failed to run script: %v", err)
	}
	if resDeniedAgain[0].(int64) != 0 {
		t.Errorf("Request after consuming refilled tokens should be denied")
	}
}

func TestTokenBucketHTTPHandlers(t *testing.T) {
	rdb := getTestRedis(t)
	defer rdb.Close()

	ctx := context.Background()
	testIP := "10.0.0.42"
	testKey := "ratelimit:tb:" + testIP

	rdb.Del(ctx, testKey)
	defer rdb.Del(ctx, testKey)

	ping := TokenBucketPingHandler(rdb)
	status := TokenBucketStatusHandler(rdb)
	reset := TokenBucketResetHandler(rdb)

	// Send TBCapacityDefault requests
	for i := 0; i < TBCapacityDefault; i++ {
		req := httptest.NewRequest("GET", "/api/ratelimit/token-bucket/ping", nil)
		req.Header.Set("X-Forwarded-For", testIP)
		rec := httptest.NewRecorder()

		ping.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("Expected 200 on request %d, got %d", i+1, rec.Code)
		}
	}

	// Next immediate request should be denied
	reqBlock := httptest.NewRequest("GET", "/api/ratelimit/token-bucket/ping", nil)
	reqBlock.Header.Set("X-Forwarded-For", testIP)
	recBlock := httptest.NewRecorder()

	ping.ServeHTTP(recBlock, reqBlock)
	if recBlock.Code != http.StatusTooManyRequests {
		t.Errorf("Expected 429 when bucket empty, got %d", recBlock.Code)
	}

	// Status handler
	reqStatus := httptest.NewRequest("GET", "/api/ratelimit/token-bucket/status", nil)
	reqStatus.Header.Set("X-Forwarded-For", testIP)
	recStatus := httptest.NewRecorder()
	status.ServeHTTP(recStatus, reqStatus)
	if recStatus.Code != http.StatusOK {
		t.Errorf("Expected 200 from status, got %d", recStatus.Code)
	}

	// Reset handler
	reqReset := httptest.NewRequest("DELETE", "/api/ratelimit/token-bucket/reset", nil)
	reqReset.Header.Set("X-Forwarded-For", testIP)
	recReset := httptest.NewRecorder()
	reset.ServeHTTP(recReset, reqReset)
	if recReset.Code != http.StatusOK {
		t.Errorf("Expected 200 from reset, got %d", recReset.Code)
	}

	// Next request after reset should be allowed
	reqPostReset := httptest.NewRequest("GET", "/api/ratelimit/token-bucket/ping", nil)
	reqPostReset.Header.Set("X-Forwarded-For", testIP)
	recPostReset := httptest.NewRecorder()
	ping.ServeHTTP(recPostReset, reqPostReset)
	if recPostReset.Code != http.StatusOK {
		t.Errorf("Expected 200 post reset, got %d", recPostReset.Code)
	}
}


