// Package ratelimit limits requests per key (IP, user, route) with a sliding
// window counter kept in memory.
//
//	app.Post("/login", login, ratelimit.PerIP(5, time.Minute))
//	r := ratelimit.New(100, time.Minute).Allow("user:42")
//
// A limit per IP does not protect an account: an attacker with many addresses
// gets a fresh allowance for each one. Where a secret can be guessed (password,
// 2FA code, OTP) also limit by account, and Reset it when the guess is right:
//
//	var attempts = ratelimit.New(10, 15*time.Minute)
//
//	if err := c.Throttle(attempts, email); err != nil {
//		return err // 429
//	}
//	// …check the password…
//	attempts.Reset(email)
package ratelimit

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/seip25/bluebird-go/netutil"
)

// Result of a check.
type Result struct {
	Allowed    bool
	Limit      int
	Remaining  int
	Reset      time.Time
	RetryAfter time.Duration
}

type window struct {
	start int64 // unix nano of the current window
	count int
	prev  int
}

// Limiter is a sliding-window limiter. It is in-memory per process; Shared
// keeps the counters in the database.
type Limiter struct {
	max    int
	window time.Duration
	shared *sharedStore
	mu     sync.Mutex
	keys   map[string]*window
	last   time.Time
}

// New creates a limiter of max requests per window.
func New(max int, per time.Duration) *Limiter {
	if max <= 0 {
		max = 1
	}
	if per <= 0 {
		per = time.Minute
	}
	return &Limiter{max: max, window: per, keys: map[string]*window{}, last: time.Now()}
}

// Allow registers one hit for key and reports whether it is allowed.
func (l *Limiter) Allow(key string) Result {
	key = shortKey(key)
	now := time.Now()
	if l.shared != nil {
		if res, err := l.shared.allow(l, key, now); err == nil {
			return res
		} else {
			// Without the database the limit still works, per process.
			l.shared.warn(err)
		}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.cleanup(now)

	w, ok := l.keys[key]
	cur := now.UnixNano() - now.UnixNano()%int64(l.window)
	if !ok {
		w = &window{start: cur}
		l.keys[key] = w
	}
	if w.start != cur {
		if cur-w.start == int64(l.window) {
			w.prev = w.count
		} else {
			w.prev = 0
		}
		w.start, w.count = cur, 0
	}
	elapsed := float64(now.UnixNano()-cur) / float64(l.window)
	estimated := float64(w.prev)*(1-elapsed) + float64(w.count)
	reset := time.Unix(0, cur).Add(l.window)
	res := Result{Limit: l.max, Reset: reset}
	if estimated+1 > float64(l.max) {
		res.Allowed = false
		res.Remaining = 0
		res.RetryAfter = time.Until(reset)
		if res.RetryAfter < time.Second {
			res.RetryAfter = time.Second
		}
		return res
	}
	w.count++
	res.Allowed = true
	res.Remaining = int(math.Max(0, math.Floor(float64(l.max)-estimated-1)))
	return res
}

// Reset clears the counter of a key (e.g. after a successful login).
func (l *Limiter) Reset(key string) {
	key = shortKey(key)
	l.mu.Lock()
	delete(l.keys, key)
	l.mu.Unlock()
	if l.shared != nil {
		if err := l.shared.reset(key); err != nil {
			l.shared.warn(err)
		}
	}
}

// shortKey bounds the memory used by keys that come from the request.
func shortKey(key string) string {
	if len(key) <= 128 {
		return key
	}
	return hashKey(key)
}

func hashKey(key string) string {
	sum := sha256.Sum256([]byte(key))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func (l *Limiter) cleanup(now time.Time) {
	if now.Sub(l.last) < 2*l.window {
		return
	}
	l.last = now
	limit := now.Add(-2 * l.window).UnixNano()
	for k, w := range l.keys {
		if w.start < limit {
			delete(l.keys, k)
		}
	}
}

// Option configures the middleware.
type Option func(*mwConfig)

type mwConfig struct {
	key     func(*http.Request) string
	message string
}

// KeyFunc sets how the key is computed (default: client IP, /64 network for IPv6).
func KeyFunc(fn func(*http.Request) string) Option { return func(c *mwConfig) { c.key = fn } }

// Message sets the 429 message.
func Message(msg string) Option { return func(c *mwConfig) { c.message = msg } }

// Middleware returns an http middleware using this limiter.
func (l *Limiter) Middleware(opts ...Option) func(http.Handler) http.Handler {
	cfg := mwConfig{key: netutil.RateKey, message: "Too many requests, please try again later."}
	for _, o := range opts {
		o(&cfg)
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			res := l.Allow(cfg.key(r))
			h := w.Header()
			h.Set("X-RateLimit-Limit", strconv.Itoa(res.Limit))
			h.Set("X-RateLimit-Remaining", strconv.Itoa(res.Remaining))
			h.Set("X-RateLimit-Reset", strconv.FormatInt(res.Reset.Unix(), 10))
			if !res.Allowed {
				secs := int(math.Ceil(res.RetryAfter.Seconds()))
				h.Set("Retry-After", strconv.Itoa(secs))
				if netutil.WantsJSON(r) {
					h.Set("Content-Type", "application/json; charset=utf-8")
					w.WriteHeader(http.StatusTooManyRequests)
					_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "message": cfg.message, "retry_after": secs})
					return
				}
				http.Error(w, cfg.message, http.StatusTooManyRequests)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// PerIP is a shortcut: max requests per window per client IP. Add
// a limit per account (Ctx.Throttle) to routes that check a password or code.
func PerIP(max int, per time.Duration, opts ...Option) func(http.Handler) http.Handler {
	return New(max, per).Middleware(opts...)
}
