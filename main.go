package main

import (
	"bufio"
	"context"
	"embed"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/arinj/redislua-showcase/internal/flashsale"
	"github.com/arinj/redislua-showcase/internal/leaderboard"
	"github.com/arinj/redislua-showcase/internal/lock"
	"github.com/arinj/redislua-showcase/internal/race"
	"github.com/arinj/redislua-showcase/internal/ratelimit"
	rdb "github.com/arinj/redislua-showcase/internal/redis"
	"github.com/arinj/redislua-showcase/internal/telemetry"
	"github.com/arinj/redislua-showcase/internal/wallet"
)

//go:embed web/*
var webFS embed.FS

func loadEnv() {
	f, err := os.Open(".env")
	if err != nil {
		return
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.SplitN(line, "=", 2)
		if len(parts) == 2 {
			k := strings.TrimSpace(parts[0])
			v := strings.TrimSpace(parts[1])
			if os.Getenv(k) == "" {
				os.Setenv(k, v)
			}
		}
	}
}

func main() {
	loadEnv()

	// ── OpenTelemetry ───────────────────────────────────────────────────────────
	ctx := context.Background()
	shutdown, err := telemetry.Init(ctx, "redislua-showcase")
	if err != nil {
		log.Printf("[telemetry] Warning: init failed: %v (continuing without telemetry)", err)
		shutdown = func(context.Context) error { return nil }
	}

	client := rdb.New()

	// Every Lua script the app loads, by name. Served at /api/scripts/{name}
	// and used to label EVALSHA calls in the Redis latency metrics.
	scripts := map[string]string{
		"sliding-window": ratelimit.SlidingWindowSource,
		"token-bucket":   ratelimit.TokenBucketSource,
		"lock-release":   lock.Source,
		"leaderboard":    leaderboard.Source,
		"flash-sale":     flashsale.Source,
		"wallet":         wallet.Source,
	}
	if err := telemetry.InstrumentRedis(client, scripts); err != nil {
		log.Printf("[telemetry] Warning: Redis metrics disabled: %v", err)
	}

	r := chi.NewRouter()
	r.Use(middleware.Logger)
	r.Use(middleware.Recoverer)
	r.Use(corsMiddleware)
	// OTel HTTP metrics and traces, labelled with the chi route pattern
	r.Use(telemetry.HTTPMiddleware)

	// Rate Limiter
	r.Get("/api/ping", ratelimit.PingHandler(client))
	r.Get("/api/ratelimit/status", ratelimit.StatusHandler(client))
	r.Delete("/api/ratelimit/reset", ratelimit.ResetHandler(client))
	r.Get("/api/ratelimit/token-bucket/ping", ratelimit.TokenBucketPingHandler(client))
	r.Get("/api/ratelimit/token-bucket/status", ratelimit.TokenBucketStatusHandler(client))
	r.Delete("/api/ratelimit/token-bucket/reset", ratelimit.TokenBucketResetHandler(client))
	r.Post("/api/ratelimit/benchmark", ratelimit.BenchmarkHandler(client))

	// Distributed Lock
	lockSvc := lock.NewService(client)
	r.Post("/api/lock/acquire", lockSvc.AcquireHandler())
	r.Post("/api/lock/release", lockSvc.ReleaseHandler())

	// Leaderboard
	hub := leaderboard.NewHub()
	lbSvc := leaderboard.NewService(client, hub)
	r.Post("/api/leaderboard/score", lbSvc.UpdateScoreHandler())
	r.Get("/api/leaderboard/top", lbSvc.TopHandler())
	r.Get("/api/leaderboard/rank/{player}", lbSvc.RankHandler())
	r.Post("/api/leaderboard/seed", lbSvc.SeedHandler())
	r.Delete("/api/leaderboard/reset", lbSvc.ResetHandler())
	r.Get("/api/leaderboard/stream", hub.StreamHandler())

	// Flash Sale
	fsSvc := flashsale.NewService(client)
	r.Post("/api/flash-sale/init", fsSvc.InitHandler())
	r.Post("/api/flash-sale/buy", fsSvc.BuyHandler())
	r.Get("/api/flash-sale/stock", fsSvc.StockHandler())
	r.Post("/api/flash-sale/stress", fsSvc.StressHandler())

	// Wallet
	walletSvc := wallet.NewService(client)
	r.Post("/api/wallet/topup", walletSvc.TopUpHandler())
	r.Post("/api/wallet/transfer", walletSvc.TransferHandler())
	r.Get("/api/wallet/balance/{id}", walletSvc.BalanceHandler())
	r.Get("/api/wallet/history/{id}", walletSvc.HistoryHandler())

	// Race demos: the same scenario with plain commands vs the Lua script
	raceSvc := race.NewService(client)
	for _, demo := range []string{"flashsale", "wallet", "ratelimit", "lock"} {
		r.Post("/api/race/"+demo, raceSvc.Handler(demo))
	}

	// The exact Lua source each demo runs, so the UI never shows a stale copy
	r.Get("/api/scripts/{name}", func(w http.ResponseWriter, req *http.Request) {
		src, ok := scripts[chi.URLParam(req, "name")]
		if !ok {
			http.NotFound(w, req)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=300")
		w.Write([]byte(src))
	})

	// ---- Metrics (registered with a real handler) ----
	r.Method(http.MethodGet, "/metrics", telemetry.Handler())

	// Frontend (embedded)
	webContent, err := fs.Sub(webFS, "web")
	if err != nil {
		log.Fatal(err)
	}
	r.Handle("/*", http.FileServer(http.FS(webContent)))

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	srv := &http.Server{Addr: ":" + port, Handler: r}

	// Graceful shutdown — flushes OTel buffers before exit
	go func() {
		quit := make(chan os.Signal, 1)
		signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
		<-quit
		log.Println("Shutting down...")

		shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = shutdown(shutCtx)
		_ = srv.Shutdown(shutCtx)
	}()

	fmt.Printf("RedisLua Showcase running -> http://localhost:%s\n", port)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
}

func corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusOK)
			return
		}
		next.ServeHTTP(w, r)
	})
}
