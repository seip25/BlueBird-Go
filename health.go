package bluebird

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"math"
	"net/http"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"github.com/seip25/bluebird-go/auth"
	"github.com/seip25/bluebird-go/config"
	"github.com/seip25/bluebird-go/db"
	"github.com/seip25/bluebird-go/middleware"
)

type appMetrics struct {
	total    atomic.Int64
	inFlight atomic.Int64
	s2xx     atomic.Int64
	s3xx     atomic.Int64
	s4xx     atomic.Int64
	s5xx     atomic.Int64
}

func (a *App) metricsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if strings.HasPrefix(p, "/_bb/") || p == "/healthz" {
			next.ServeHTTP(w, r)
			return
		}
		a.metrics.inFlight.Add(1)
		defer a.metrics.inFlight.Add(-1)

		rec := &middleware.Recorder{ResponseWriter: w}
		next.ServeHTTP(rec, r)
		status := rec.Status
		if status == 0 {
			status = http.StatusOK
		}
		a.metrics.total.Add(1)
		switch {
		case status >= 500:
			a.metrics.s5xx.Add(1)
		case status >= 400:
			a.metrics.s4xx.Add(1)
		case status >= 300:
			a.metrics.s3xx.Add(1)
		case status >= 200:
			a.metrics.s2xx.Add(1)
		}
	})
}

func (a *App) healthDetailsHandler(w http.ResponseWriter, r *http.Request) {
	if !a.Debug && !validHealthToken(r) {
		id := auth.Current(r)
		if id == nil {
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		if !id.HasRole("admin") {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
	}

	status := "ok"
	code := http.StatusOK

	dbInfo := M{"configured": false, "ok": true}
	targetDB := a.DB
	if targetDB == nil && db.IsOpen() {
		targetDB = db.Default()
	}
	if targetDB != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		start := time.Now()
		err := targetDB.Ping(ctx)
		latMs := math.Round(float64(time.Since(start).Microseconds())/10.0) / 100.0
		cancel()

		stats := targetDB.Writer().Stats()
		dbOK := err == nil
		if !dbOK {
			status = "degraded"
			code = http.StatusServiceUnavailable
		}
		dbInfo = M{
			"configured": true,
			"ok":         dbOK,
			"dialect":    targetDB.Dialect(),
			"latencyMs":  latMs,
			"openConns":  stats.OpenConnections,
			"inUse":      stats.InUse,
			"idle":       stats.Idle,
		}
	}

	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	roundMB := func(b uint64) float64 {
		return math.Round(float64(b)/(1024*1024)*100) / 100
	}

	uptime := int64(time.Since(a.startedAt).Seconds())
	if uptime < 0 {
		uptime = 0
	}

	payload := M{
		"status":        status,
		"version":       Version,
		"goVersion":     runtime.Version(),
		"uptimeSeconds": uptime,
		"goroutines":    runtime.NumGoroutine(),
		"memory": M{
			"allocMB": roundMB(ms.Alloc),
			"sysMB":   roundMB(ms.Sys),
			"numGC":   ms.NumGC,
		},
		"db": dbInfo,
		"requests": M{
			"total":    a.metrics.total.Load(),
			"inFlight": a.metrics.inFlight.Load(),
			"2xx":      a.metrics.s2xx.Load(),
			"3xx":      a.metrics.s3xx.Load(),
			"4xx":      a.metrics.s4xx.Load(),
			"5xx":      a.metrics.s5xx.Load(),
		},
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(payload)
}

func validHealthToken(r *http.Request) bool {
	want := config.Get("HEALTH_TOKEN")
	if want == "" {
		return false
	}
	got := r.Header.Get("X-Health-Token")
	if got == "" {
		if h := r.Header.Get("Authorization"); len(h) > 7 && strings.EqualFold(h[:7], "bearer ") {
			got = strings.TrimSpace(h[7:])
		}
	}
	return len(got) == len(want) && subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}
