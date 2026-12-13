// Package race runs each demo twice — once with plain Redis commands issued
// from Go ("naive") and once through the Lua script ("lua") — and records a
// per-client timeline of every Redis call so the frontend can draw it.
package race

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/arinj/redislua-showcase/internal/telemetry"

	"github.com/arinj/redislua-showcase/internal/flashsale"
	"github.com/arinj/redislua-showcase/internal/lock"
	"github.com/arinj/redislua-showcase/internal/ratelimit"
	"github.com/arinj/redislua-showcase/internal/wallet"
)

// Op is one Redis round trip (or a stretch of application work) on a lane.
type Op struct {
	Cmd    string `json:"cmd"`
	Kind   string `json:"kind"` // read | write | script | work
	T0     int64  `json:"t0"`   // microseconds since the race started
	T1     int64  `json:"t1"`
	Result string `json:"result"`
}

// Lane is one concurrent client.
type Lane struct {
	ID      string `json:"id"`
	Ops     []Op   `json:"ops"`
	Outcome string `json:"outcome"`
	Won     bool   `json:"won"`
}

type Verdict struct {
	Held     bool   `json:"held"`
	Headline string `json:"headline"`
	Detail   string `json:"detail"`
}

type Result struct {
	Demo       string  `json:"demo"`
	Mode       string  `json:"mode"`
	Lanes      []Lane  `json:"lanes"`
	Verdict    Verdict `json:"verdict"`
	DurationUs int64   `json:"duration_us"`
	AppWorkMs  int     `json:"app_work_ms"`
}

type Service struct {
	rdb *redis.Client
	sem chan struct{}
}

// At most 4 races run at once so a public deployment can't be used to flood Redis.
func NewService(rdb *redis.Client) *Service {
	return &Service{rdb: rdb, sem: make(chan struct{}, 4)}
}

type request struct {
	Mode      string `json:"mode"`
	Clients   int    `json:"clients"`
	Stock     int64  `json:"stock"`
	Balance   int64  `json:"balance"`
	Amount    int64  `json:"amount"`
	Limit     int64  `json:"limit"`
	AppWorkMs *int   `json:"app_work_ms"`
}

func clamp(v, lo, hi, def int) int {
	if v == 0 {
		return def
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func nonce() string {
	b := make([]byte, 6)
	rand.Read(b)
	return fmt.Sprintf("%x", b)
}

type clock struct{ start time.Time }

func (c clock) now() int64 { return time.Since(c.start).Microseconds() }

// Handler serves POST /api/race/{demo}.
func (s *Service) Handler(demo string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req request
		if r.ContentLength != 0 {
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
				writeErr(w, http.StatusBadRequest, "Request body must be JSON, e.g. {\"mode\":\"naive\"}.")
				return
			}
		}
		if req.Mode != "naive" && req.Mode != "lua" {
			writeErr(w, http.StatusBadRequest, "mode must be \"naive\" or \"lua\".")
			return
		}
		work := 3
		if req.AppWorkMs != nil {
			work = *req.AppWorkMs
			if work < 0 {
				work = 0
			}
			if work > 20 {
				work = 20
			}
		}

		select {
		case s.sem <- struct{}{}:
			defer func() { <-s.sem }()
		default:
			writeErr(w, http.StatusTooManyRequests, "Too many races running right now. Try again in a second.")
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()

		var res *Result
		var err error
		switch demo {
		case "flashsale":
			res, err = s.flashSale(ctx, req, work)
		case "wallet":
			res, err = s.wallet(ctx, req, work)
		case "ratelimit":
			res, err = s.rateLimit(ctx, req, work)
		case "lock":
			res, err = s.lock(ctx, req)
		default:
			writeErr(w, http.StatusNotFound, "Unknown demo.")
			return
		}
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "Redis error: "+err.Error())
			return
		}
		res.Demo, res.Mode = demo, req.Mode
		telemetry.RaceRun(r.Context(), demo, req.Mode, res.Verdict.Held)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(res)
	}
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

// runLanes starts n goroutines behind a barrier so they hit Redis together.
// c.start is written before the gate closes and read after it opens, so the
// channel close orders the write before every read.
func runLanes(n int, fn func(i int, c *clock) Lane) ([]Lane, int64) {
	lanes := make([]Lane, n)
	var wg sync.WaitGroup
	gate := make(chan struct{})
	c := &clock{}
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-gate
			lanes[i] = fn(i, c)
		}(i)
	}
	c.start = time.Now()
	close(gate)
	wg.Wait()
	return lanes, c.now()
}

// signed formats negatives with a real minus sign (U+2212), not a hyphen.
func signed(n int64) string {
	if n < 0 {
		return "−" + strconv.FormatInt(-n, 10)
	}
	return strconv.FormatInt(n, 10)
}

func work(c *clock, ms int) Op {
	t0 := c.now()
	time.Sleep(time.Duration(ms) * time.Millisecond)
	return Op{Cmd: fmt.Sprintf("app logic (%d ms)", ms), Kind: "work", T0: t0, T1: c.now()}
}

// ── Flash sale ────────────────────────────────────────────────────────────────

func (s *Service) flashSale(ctx context.Context, req request, appWork int) (*Result, error) {
	buyers := clamp(req.Clients, 2, 40, 20)
	stock := int64(clamp(int(req.Stock), 1, 20, 5))
	key := "race:flashsale:" + nonce()
	if err := s.rdb.Set(ctx, key, stock, time.Minute).Err(); err != nil {
		return nil, err
	}
	defer s.rdb.Del(context.Background(), key)

	lanes, dur := runLanes(buyers, func(i int, c *clock) Lane {
		l := Lane{ID: fmt.Sprintf("buyer %02d", i+1)}
		if req.Mode == "lua" {
			t0 := c.now()
			raw, err := flashsale.BuyScript.Run(ctx, s.rdb, []string{key}, 1).Int64Slice()
			op := Op{Cmd: "EVALSHA buy.lua", Kind: "script", T0: t0, T1: c.now()}
			if err != nil {
				op.Result = "error"
				l.Ops, l.Outcome = []Op{op}, "error"
				return l
			}
			if raw[0] >= 0 {
				op.Result = fmt.Sprintf("ok, %d left", raw[1])
				l.Won, l.Outcome = true, "bought"
			} else {
				op.Result = "sold out"
				l.Outcome = "sold out"
			}
			l.Ops = []Op{op}
			return l
		}

		t0 := c.now()
		v, err := s.rdb.Get(ctx, key).Int64()
		get := Op{Cmd: "GET stock", Kind: "read", T0: t0, T1: c.now(), Result: strconv.FormatInt(v, 10)}
		l.Ops = append(l.Ops, get)
		if err != nil || v < 1 {
			l.Outcome = "sold out"
			return l
		}
		l.Ops = append(l.Ops, work(c, appWork))
		t0 = c.now()
		left, _ := s.rdb.DecrBy(ctx, key, 1).Result()
		l.Ops = append(l.Ops, Op{Cmd: "DECRBY stock 1", Kind: "write", T0: t0, T1: c.now(), Result: strconv.FormatInt(left, 10)})
		l.Won, l.Outcome = true, "bought"
		return l
	})

	sold := int64(0)
	for _, l := range lanes {
		if l.Won {
			sold++
		}
	}
	final, _ := s.rdb.Get(ctx, key).Int64()
	v := Verdict{Held: sold <= stock && final >= 0}
	if v.Held {
		v.Headline = fmt.Sprintf("Sold exactly %d of %d units", sold, stock)
		v.Detail = fmt.Sprintf("%d buyers were turned away and stock ended at %d. The check and the decrement ran as one step.", int64(buyers)-sold, final)
	} else {
		v.Headline = fmt.Sprintf("Oversold: %d orders for %d units", sold, stock)
		v.Detail = fmt.Sprintf("Stock ended at %s. Buyers read the same count before anyone decremented it.", signed(final))
	}
	return &Result{Lanes: lanes, Verdict: v, DurationUs: dur, AppWorkMs: appWork}, nil
}

// ── Wallet ────────────────────────────────────────────────────────────────────

func (s *Service) wallet(ctx context.Context, req request, appWork int) (*Result, error) {
	n := clamp(req.Clients, 2, 20, 6)
	balance := int64(clamp(int(req.Balance), 1, 100000, 100))
	amount := int64(clamp(int(req.Amount), 1, 100000, 80))
	id := nonce()
	from, to, logk := "race:wallet:"+id+":A", "race:wallet:"+id+":B", "race:wallet:"+id+":log"
	s.rdb.Set(ctx, from, balance, time.Minute)
	s.rdb.Set(ctx, to, 0, time.Minute)
	defer s.rdb.Del(context.Background(), from, to, logk)

	lanes, dur := runLanes(n, func(i int, c *clock) Lane {
		l := Lane{ID: fmt.Sprintf("transfer %d", i+1)}
		if req.Mode == "lua" {
			t0 := c.now()
			raw, err := wallet.TransferScript.Run(ctx, s.rdb, []string{from, to, logk}, amount, fmt.Sprintf("t%d", i)).Int64Slice()
			op := Op{Cmd: "EVALSHA transfer.lua", Kind: "script", T0: t0, T1: c.now()}
			if err != nil || raw[0] != 1 {
				op.Result = "insufficient funds"
				l.Outcome = "rejected"
			} else {
				op.Result = fmt.Sprintf("A=%d B=%d", raw[1], raw[2])
				l.Won, l.Outcome = true, "sent"
			}
			l.Ops = []Op{op}
			return l
		}
		t0 := c.now()
		bal, _ := s.rdb.Get(ctx, from).Int64()
		l.Ops = append(l.Ops, Op{Cmd: "GET A", Kind: "read", T0: t0, T1: c.now(), Result: strconv.FormatInt(bal, 10)})
		if bal < amount {
			l.Outcome = "rejected"
			return l
		}
		l.Ops = append(l.Ops, work(c, appWork))
		t0 = c.now()
		na, _ := s.rdb.DecrBy(ctx, from, amount).Result()
		l.Ops = append(l.Ops, Op{Cmd: fmt.Sprintf("DECRBY A %d", amount), Kind: "write", T0: t0, T1: c.now(), Result: strconv.FormatInt(na, 10)})
		t0 = c.now()
		nb, _ := s.rdb.IncrBy(ctx, to, amount).Result()
		l.Ops = append(l.Ops, Op{Cmd: fmt.Sprintf("INCRBY B %d", amount), Kind: "write", T0: t0, T1: c.now(), Result: strconv.FormatInt(nb, 10)})
		l.Won, l.Outcome = true, "sent"
		return l
	})

	sent := 0
	for _, l := range lanes {
		if l.Won {
			sent++
		}
	}
	a, _ := s.rdb.Get(ctx, from).Int64()
	b, _ := s.rdb.Get(ctx, to).Int64()
	v := Verdict{Held: a >= 0}
	if v.Held {
		v.Headline = fmt.Sprintf("%d of %d transfers went through, and A never went negative", sent, n)
		v.Detail = fmt.Sprintf("A has ₹%d and B has ₹%d. The total is still ₹%d.", a, b, a+b)
	} else {
		v.Headline = fmt.Sprintf("Overdraft: A is at −₹%d", -a)
		v.Detail = fmt.Sprintf("%d transfers of ₹%d each went through on a ₹%d balance, because each one checked the balance before the others had debited it.", sent, amount, balance)
	}
	return &Result{Lanes: lanes, Verdict: v, DurationUs: dur, AppWorkMs: appWork}, nil
}

// ── Rate limiter ──────────────────────────────────────────────────────────────

func (s *Service) rateLimit(ctx context.Context, req request, appWork int) (*Result, error) {
	n := clamp(req.Clients, 2, 40, 20)
	limit := int64(clamp(int(req.Limit), 1, 20, 10))
	key := "race:ratelimit:" + nonce()
	defer s.rdb.Del(context.Background(), key)

	lanes, dur := runLanes(n, func(i int, c *clock) Lane {
		l := Lane{ID: fmt.Sprintf("request %02d", i+1)}
		if req.Mode == "lua" {
			t0 := c.now()
			now := time.Now().UnixMilli()
			raw, err := ratelimit.SlidingWindowScript.Run(ctx, s.rdb, []string{key}, now, 60000, limit, fmt.Sprintf("%d-%s", i, nonce())).Int64Slice()
			op := Op{Cmd: "EVALSHA sliding_window.lua", Kind: "script", T0: t0, T1: c.now()}
			if err == nil && raw[0] == 1 {
				op.Result = fmt.Sprintf("200, %d left", raw[1])
				l.Won, l.Outcome = true, "200"
			} else {
				op.Result = "429"
				l.Outcome = "429"
			}
			l.Ops = []Op{op}
			return l
		}
		t0 := c.now()
		count, _ := s.rdb.Get(ctx, key).Int64()
		l.Ops = append(l.Ops, Op{Cmd: "GET count", Kind: "read", T0: t0, T1: c.now(), Result: strconv.FormatInt(count, 10)})
		if count >= limit {
			l.Outcome = "429"
			return l
		}
		l.Ops = append(l.Ops, work(c, appWork))
		t0 = c.now()
		nc, _ := s.rdb.Incr(ctx, key).Result()
		l.Ops = append(l.Ops, Op{Cmd: "INCR count", Kind: "write", T0: t0, T1: c.now(), Result: strconv.FormatInt(nc, 10)})
		l.Won, l.Outcome = true, "200"
		return l
	})

	allowed := int64(0)
	for _, l := range lanes {
		if l.Won {
			allowed++
		}
	}
	v := Verdict{Held: allowed <= limit}
	if v.Held {
		v.Headline = fmt.Sprintf("Allowed exactly %d of %d requests", allowed, n)
		v.Detail = fmt.Sprintf("The limit is %d. Everything after that got a 429.", limit)
	} else {
		v.Headline = fmt.Sprintf("Limit broken: %d requests got through a limit of %d", allowed, limit)
		v.Detail = "Each request read the counter before the others had incremented it."
	}
	return &Result{Lanes: lanes, Verdict: v, DurationUs: dur, AppWorkMs: appWork}, nil
}

// ── Distributed lock: the stale-owner release ────────────────────────────────

func (s *Service) lock(ctx context.Context, req request) (*Result, error) {
	key := "race:lock:" + nonce()
	defer s.rdb.Del(context.Background(), key)
	c := clock{start: time.Now()}
	tokA, tokB, tokC := nonce(), nonce(), nonce()
	A, B, C := Lane{ID: "worker A"}, Lane{ID: "worker B"}, Lane{ID: "worker C"}

	setNX := func(l *Lane, tok string, ttl time.Duration) bool {
		t0 := c.now()
		ok, _ := s.rdb.SetNX(ctx, key, tok, ttl).Result()
		res := "nil (held by someone)"
		if ok {
			res = "OK, lock acquired"
		}
		l.Ops = append(l.Ops, Op{Cmd: fmt.Sprintf("SET lock NX PX %d", ttl.Milliseconds()), Kind: "write", T0: t0, T1: c.now(), Result: res})
		return ok
	}

	setNX(&A, tokA, 150*time.Millisecond)
	t0 := c.now()
	time.Sleep(220 * time.Millisecond)
	A.Ops = append(A.Ops, Op{Cmd: "GC pause (220 ms)", Kind: "work", T0: t0, T1: c.now(), Result: "lock TTL ran out meanwhile"})

	bGot := setNX(&B, tokB, 2*time.Second)
	B.Ops = append(B.Ops, Op{Cmd: "critical section", Kind: "work", T0: c.now(), T1: c.now() + 200000})

	time.Sleep(20 * time.Millisecond)
	t0 = c.now()
	var released bool
	if req.Mode == "lua" {
		n, _ := lock.UnlockScript.Run(ctx, s.rdb, []string{key}, tokA).Int64()
		released = n == 1
		res := "0, token mismatch: refused"
		if released {
			res = "1, deleted"
		}
		A.Ops = append(A.Ops, Op{Cmd: "EVALSHA unlock.lua", Kind: "script", T0: t0, T1: c.now(), Result: res})
	} else {
		n, _ := s.rdb.Del(ctx, key).Result()
		released = n == 1
		A.Ops = append(A.Ops, Op{Cmd: "DEL lock", Kind: "write", T0: t0, T1: c.now(), Result: fmt.Sprintf("%d, deleted B's lock", n)})
	}

	time.Sleep(20 * time.Millisecond)
	cGot := setNX(&C, tokC, 2*time.Second)
	if cGot {
		C.Ops = append(C.Ops, Op{Cmd: "critical section", Kind: "work", T0: c.now(), T1: c.now() + 150000})
	}

	A.Outcome = "released"
	if !released {
		A.Outcome = "release refused"
	}
	B.Won, B.Outcome = bGot, "holds lock"
	C.Won = cGot
	C.Outcome = "blocked"
	if cGot {
		C.Outcome = "holds lock"
	}

	v := Verdict{Held: !(bGot && cGot)}
	if v.Held {
		v.Headline = "Only one worker holds the lock at a time"
		v.Detail = "A woke up late and tried to release, but its token no longer matched, so B's lock stayed in place and C waited."
	} else {
		v.Headline = "Two workers hold the same lock"
		v.Detail = "A woke up after its lock expired and ran DEL, which removed B's lock. C then acquired it while B was still working."
	}
	return &Result{Lanes: []Lane{A, B, C}, Verdict: v, DurationUs: c.now() + 200000}, nil
}
