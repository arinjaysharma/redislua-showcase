# RedisLua Showcase 🚀

# Demo Link 

https://redislua-showcase.onrender.com

An end-to-end interactive showcase demonstrating **why**, **when**, and **how** to use **Redis Lua Scripting** with **Go (Golang)**. 

Designed specifically as a demonstration project to showcase clean architecture, distributed systems concepts, race condition prevention, and full-stack execution to recruiters and interviewers.

## Grafana

https://anorakobservabilitystack.grafana.net/public-dashboards/41cc2d20dad04754aa97277c92eaea04

---

## 🌟 Highlights

- **Single Binary Deployment:** Go backend serves REST APIs, Server-Sent Events (SSE), and embeds the interactive frontend via `embed.FS`.
- **Atomic Operations in Action:** Solves real-world distributed state challenges where standard Redis commands or multi-step operations fail under concurrency.
- **Visual & Interactive:** Includes a modern, responsive UI with live counters, real-time rank updates, race animations, and embedded Lua source code inspection.

---

## 🏁 Race mode: with and without Lua

Every demo (except the leaderboard) has a **Run the race** panel. It runs the same scenario on the server twice, once as plain commands from Go and once as the Lua script, against a fresh Redis key. It returns a per-client timeline of every Redis call:

| Endpoint | Without Lua | With Lua |
|---|---|---|
| `POST /api/race/flashsale` | `GET` → `DECRBY`: 20 buyers, 5 units → oversold | exactly 5 sold |
| `POST /api/race/wallet` | `GET` → `DECRBY` → `INCRBY`: 6 × ₹80 on ₹100 → overdraft | 1 transfer succeeds |
| `POST /api/race/ratelimit` | `GET` → `INCR`: 20 requests, limit 10 → all pass | exactly 10 pass |
| `POST /api/race/lock` | stale worker runs `DEL` → two holders | token check refuses the release |

Body: `{"mode": "naive" | "lua", "clients": 20}`. The scripts the UI shows come from `GET /api/scripts/{name}`, so they always match what runs.

---

## 📈 Observability

The app exports OpenTelemetry metrics at `/metrics` (Prometheus format) and, when the Grafana Cloud env vars are set, pushes them over OTLP.

| Area | Metrics |
|---|---|
| HTTP | `http_server_duration_milliseconds` (with `http_route`, method, status), `http_server_active_requests` |
| Redis | `redis_client_duration_milliseconds` by command and Lua script, `redis_pool_connections{state}`, `redis_pool_max`, `redis_pool_timeouts_total`, `redis_pool_misses_total` |
| Runtime | `process_runtime_go_*` (goroutines, heap, GC), `process_cpu_time_seconds_total`, `process_cpu_limit`, `container_cpu_throttled_*`, `process_memory_rss_bytes`, `runtime_go_gomaxprocs` |
| Demos | `ratelimit_decisions_total`, `race_runs_total{invariant_held}`, `flashsale_purchases_total`, `leaderboard_sse_clients`, `benchmark_*` |

Run Prometheus and Grafana locally with the provisioned dashboard:

```bash
docker compose --profile observability up -d
# Grafana: http://localhost:3001   Prometheus: http://localhost:9090
```

To use the same dashboard in Grafana Cloud, import `observability/grafana/dashboards/redislua.json` and pick your Prometheus data source.

## 🛠️ Tech Stack

- **Backend:** Go 1.22 (`go-chi/chi/v5`, `redis/go-redis/v9`)
- **Database:** Redis 7 (Alpine)
- **Frontend:** HTML, vanilla JavaScript, hand-written CSS (no build step, no CDN), Lucide icons, IBM Plex, Server-Sent Events (SSE)
- **Containerization:** Docker & Docker Compose (Multi-stage build)

---

## 🎯 5 Real-World Demo Modules

### 1. 🚦 Sliding-Window Rate Limiter
- **Problem:** Fixed-window rate limiters suffer from burst boundaries. Naive checks (`GET` → check → `INCR` → `EXPIRE`) involve network latency and race conditions.
- **Lua Solution:** Uses a Redis Sorted Set (`ZSET`). In a single atomic execution, evicts timestamps older than the sliding window (`ZREMRANGEBYSCORE`), evaluates the count (`ZCARD`), adds the new request (`ZADD`), and updates the TTL (`PEXPIRE`).

### 2. 🔒 Distributed Lock (Token-Safe Release)
- **Problem:** Releasing a lock via simple `DEL key` can release a lock owned by another process if the original lock TTL expired mid-computation.
- **Lua Solution:** Verifies the ownership token matches the lock's value before issuing `DEL`. Eliminates the risk of deleting an alien lock without requiring complex client-side coordination.

### 3. 🏆 Real-Time Leaderboard with Consistent Rank Snapshots
- **Problem:** Updating scores and fetching current ranks + nearby competitors across multiple commands results in inconsistent rank views if other scores change simultaneously.
- **Lua Solution:** Updates the score (`ZADD`), retrieves the precise rank (`ZREVRANK`), grabs top competitors (`ZREVRANGE`), and fetches immediate neighbors in one atomic snapshot. Broadcasts changes in real-time over SSE.

### 4. ⚡ Flash Sale Oversell Prevention
- **Problem:** High concurrency causes classic inventory overselling ("check-then-act" race condition).
- **Lua Solution:** Collapses stock verification and decrement into an uninterruptible atomic script. 50+ concurrent requests hitting 10 items will allow exactly 10 successes and reject the rest without Go-side mutex contention.

### 5. 💡 Atomic Multi-Key Wallet Transfer
- **Problem:** Transferring funds between two keys (`DECRBY` user A, `INCRBY` user B) must be completely transactional. Failures or network disruptions midway leave funds in limbo.
- **Lua Solution:** Ensures strict atomicity across sender balance verification, debiting, crediting, and transaction history logging (`LPUSH`). Guarantees no negative balances or partial updates.

---

## 🚀 Quick Start (Docker Compose)

Ensure you have Docker and Docker Compose installed:

```bash
docker compose up --build
```

Once running, navigate to:
👉 **[http://localhost:8080](http://localhost:8080)**

---

## 📁 Project Structure

```
redislua-showcase/
├── cmd/server/
├── internal/
│   ├── flashsale/       # Flash sale handler & atomic stock script
│   ├── leaderboard/     # Leaderboard, SSE hub & atomic rank script
│   ├── lock/            # Distributed lock handler & token-safe unlock script
│   ├── ratelimit/       # Sliding-window rate limiter & ZSET script
│   ├── redis/           # Redis client singleton & health checks
│   └── wallet/          # Atomic wallet transfer & transaction log script
├── web/                 # Frontend UI embedded into Go binary via embed.FS
│   ├── index.html
│   ├── app.js
│   └── style.css
├── Dockerfile           # Multi-stage minimal runtime container
├── docker-compose.yml   # Redis + App orchestration
├── go.mod
└── main.go              # Entrypoint and API routing
```
