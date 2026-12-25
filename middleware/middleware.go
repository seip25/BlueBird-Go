// Package middleware contains standard net/http middlewares. All of them have
// the signature func(http.Handler) http.Handler, so they also work with any
// other Go router.
package middleware

import (
	"bufio"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/seip25/bluebird-go/config"
	"github.com/seip25/bluebird-go/netutil"
)

// ─── Response recorder ───────────────────────────────────────────────────────

// Recorder wraps a ResponseWriter and records status and size. It keeps
// Flush/Hijack working (SSE, WebSocket).
type Recorder struct {
	http.ResponseWriter
	Status int
	Bytes  int64
}

// WriteHeader records the status.
func (r *Recorder) WriteHeader(code int) {
	if r.Status == 0 {
		r.Status = code
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *Recorder) Write(b []byte) (int, error) {
	if r.Status == 0 {
		r.Status = http.StatusOK
	}
	n, err := r.ResponseWriter.Write(b)
	r.Bytes += int64(n)
	return n, err
}

// Flush implements http.Flusher.
func (r *Recorder) Flush() {
	if r.Status == 0 {
		r.Status = http.StatusOK
	}
	_ = http.NewResponseController(r.ResponseWriter).Flush()
}

// Hijack implements http.Hijacker.
func (r *Recorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if r.Status == 0 {
		r.Status = http.StatusSwitchingProtocols
	}
	return http.NewResponseController(r.ResponseWriter).Hijack()
}

// Unwrap is used by http.ResponseController.
func (r *Recorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

// ─── Request ID ──────────────────────────────────────────────────────────────

type reqIDKey struct{}

// RequestID sets X-Request-ID (keeps a valid incoming one) and stores it in
// the context (GetRequestID).
func RequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get("X-Request-ID")
		if id == "" || len(id) > 64 || strings.ContainsAny(id, " \r\n\t") {
			b := make([]byte, 8)
			_, _ = rand.Read(b)
			id = hex.EncodeToString(b)
		}
		w.Header().Set("X-Request-ID", id)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), reqIDKey{}, id)))
	})
}

// GetRequestID returns the id set by RequestID.
func GetRequestID(ctx context.Context) string {
	id, _ := ctx.Value(reqIDKey{}).(string)
	return id
}

// ─── Logger ──────────────────────────────────────────────────────────────────

// Logger logs method, path, status, duration, size, ip and request id.
// Paths in skip (prefixes) are not logged (default /_bb/, /healthz).
func Logger(log *slog.Logger, skip ...string) func(http.Handler) http.Handler {
	if log == nil {
		log = slog.Default()
	}
	if len(skip) == 0 {
		skip = []string{"/_bb/", "/healthz", "/favicon.ico"}
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			for _, p := range skip {
				if strings.HasPrefix(r.URL.Path, p) {
					next.ServeHTTP(w, r)
					return
				}
			}
			start := time.Now()
			rec := &Recorder{ResponseWriter: w}
			next.ServeHTTP(rec, r)
			status := rec.Status
			if status == 0 {
				status = http.StatusOK
			}
			level := slog.LevelInfo
			switch {
			case status >= 500:
				level = slog.LevelError
			case status >= 400:
				level = slog.LevelWarn
			}
			log.LogAttrs(r.Context(), level, "http",
				slog.String("method", r.Method),
				slog.String("path", r.URL.Path),
				slog.Int("status", status),
				slog.String("duration", time.Since(start).Round(time.Microsecond).String()),
				slog.Int64("bytes", rec.Bytes),
				slog.String("ip", netutil.ClientIP(r)),
				slog.String("id", GetRequestID(r.Context())),
			)
		})
	}
}

// ─── Security headers ────────────────────────────────────────────────────────

// SecureOptions configure Secure.
type SecureOptions struct {
	FrameOptions          string // default SAMEORIGIN ("" keeps default, "-" disables)
	ReferrerPolicy        string // default strict-origin-when-cross-origin
	ContentSecurityPolicy string // default none (CSP env var)
	PermissionsPolicy     string // default camera=(), microphone=(), geolocation=()
	HSTS                  bool   // default true when APP_URL is https and not debug
	HSTSMaxAge            int    // default 1 year
}

// Secure sets security headers.
func Secure(opts ...SecureOptions) func(http.Handler) http.Handler {
	var o SecureOptions
	if len(opts) > 0 {
		o = opts[0]
	} else {
		o.HSTS = config.IsHTTPS() && !config.IsDebug() && !config.IsDesktop()
	}
	if o.FrameOptions == "" {
		o.FrameOptions = "SAMEORIGIN"
	}
	if o.ReferrerPolicy == "" {
		o.ReferrerPolicy = "strict-origin-when-cross-origin"
	}
	if o.ContentSecurityPolicy == "" {
		o.ContentSecurityPolicy = config.Get("CSP")
	}
	if o.PermissionsPolicy == "" {
		o.PermissionsPolicy = "camera=(), microphone=(), geolocation=(), interest-cohort=()"
	}
	if o.HSTSMaxAge == 0 {
		o.HSTSMaxAge = 31536000
	}
	hsts := "max-age=" + strconv.Itoa(o.HSTSMaxAge) + "; includeSubDomains"
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h := w.Header()
			h.Set("X-Content-Type-Options", "nosniff")
			if o.FrameOptions != "-" {
				h.Set("X-Frame-Options", o.FrameOptions)
			}
			h.Set("Referrer-Policy", o.ReferrerPolicy)
			h.Set("Permissions-Policy", o.PermissionsPolicy)
			h.Set("Cross-Origin-Opener-Policy", "same-origin")
			if o.ContentSecurityPolicy != "" {
				h.Set("Content-Security-Policy", o.ContentSecurityPolicy)
			}
			if o.HSTS {
				h.Set("Strict-Transport-Security", hsts)
			}
			next.ServeHTTP(w, r)
		})
	}
}

// ─── CORS ────────────────────────────────────────────────────────────────────

// CORSOptions configure CORS.
type CORSOptions struct {
	Origins     []string // allowed origins, "*" for any (default CORS_ORIGINS)
	Methods     []string
	Headers     []string
	Credentials bool
	MaxAge      int
}

// CORS answers preflight requests and sets Access-Control-* headers.
func CORS(o CORSOptions) func(http.Handler) http.Handler {
	if len(o.Origins) == 0 {
		o.Origins = config.List("CORS_ORIGINS")
	}
	if len(o.Methods) == 0 {
		o.Methods = []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"}
	}
	if len(o.Headers) == 0 {
		o.Headers = []string{"Content-Type", "Authorization", "X-CSRF-Token", "X-Requested-With"}
	}
	if o.MaxAge == 0 {
		o.MaxAge = 600
	}
	allowed := func(origin string) bool {
		for _, a := range o.Origins {
			if a == "*" || strings.EqualFold(a, origin) {
				return true
			}
		}
		return false
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			origin := r.Header.Get("Origin")
			if origin != "" && allowed(origin) {
				h := w.Header()
				h.Add("Vary", "Origin")
				if o.Credentials || !contains(o.Origins, "*") {
					h.Set("Access-Control-Allow-Origin", origin)
				} else {
					h.Set("Access-Control-Allow-Origin", "*")
				}
				if o.Credentials {
					h.Set("Access-Control-Allow-Credentials", "true")
				}
				if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != "" {
					h.Set("Access-Control-Allow-Methods", strings.Join(o.Methods, ", "))
					h.Set("Access-Control-Allow-Headers", strings.Join(o.Headers, ", "))
					h.Set("Access-Control-Max-Age", strconv.Itoa(o.MaxAge))
					w.WriteHeader(http.StatusNoContent)
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// ─── Body limit / timeout / no-cache ─────────────────────────────────────────

// BodyLimit rejects bodies larger than n bytes (413 when reading past it).
func BodyLimit(n int64) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.ContentLength > n {
				http.Error(w, "Request Entity Too Large", http.StatusRequestEntityTooLarge)
				return
			}
			if r.Body != nil {
				r.Body = http.MaxBytesReader(w, r.Body, n)
			}
			next.ServeHTTP(w, r)
		})
	}
}

// Timeout cancels the request context after d (handlers should honor ctx).
func Timeout(d time.Duration) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx, cancel := context.WithTimeout(r.Context(), d)
			defer cancel()
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// NoCache disables caching.
func NoCache(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
		next.ServeHTTP(w, r)
	})
}

// BasicAuth protects a route with HTTP basic auth (e.g. /metrics, staging).
func BasicAuth(user, pass, realm string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			u, p, ok := r.BasicAuth()
			if !ok || !equal(u, user) || !equal(p, pass) {
				w.Header().Set("WWW-Authenticate", `Basic realm="`+realm+`"`)
				http.Error(w, "Unauthorized", http.StatusUnauthorized)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func equal(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	var v byte
	for i := 0; i < len(a); i++ {
		v |= a[i] ^ b[i]
	}
	return v == 0
}

// ─── Gzip ────────────────────────────────────────────────────────────────────

var gzPool = sync.Pool{New: func() any { w, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed); return w }}

type gzipWriter struct {
	http.ResponseWriter
	gz      *gzip.Writer
	decided bool
	enabled bool
	status  int
}

func compressible(ct string) bool {
	ct = strings.ToLower(ct)
	for _, p := range []string{"text/html", "text/css", "text/plain", "text/javascript", "application/javascript", "application/json", "image/svg+xml", "application/xml", "text/xml", "application/manifest+json"} {
		if strings.HasPrefix(ct, p) {
			return true
		}
	}
	return false
}

func (g *gzipWriter) decide() {
	if g.decided {
		return
	}
	g.decided = true
	h := g.Header()
	// Content-Range counts bytes of the original file: compressing a part breaks it.
	if g.status == http.StatusPartialContent || h.Get("Content-Range") != "" {
		return
	}
	if h.Get("Content-Encoding") != "" || !compressible(h.Get("Content-Type")) {
		return
	}
	if cl := h.Get("Content-Length"); cl != "" {
		if n, _ := strconv.Atoi(cl); n < 1024 {
			return
		}
	}
	g.enabled = true
	h.Set("Content-Encoding", "gzip")
	h.Add("Vary", "Accept-Encoding")
	h.Del("Content-Length")
	g.gz = gzPool.Get().(*gzip.Writer)
	g.gz.Reset(g.ResponseWriter)
}

func (g *gzipWriter) WriteHeader(code int) {
	if g.status != 0 {
		return
	}
	g.status = code
	if code != http.StatusNoContent && code != http.StatusNotModified && code >= 200 {
		g.decide()
	} else {
		g.decided = true
	}
	g.ResponseWriter.WriteHeader(code)
}

func (g *gzipWriter) Write(b []byte) (int, error) {
	if g.status == 0 {
		if g.Header().Get("Content-Type") == "" {
			g.Header().Set("Content-Type", http.DetectContentType(b))
		}
		g.WriteHeader(http.StatusOK)
	}
	if g.enabled {
		return g.gz.Write(b)
	}
	return g.ResponseWriter.Write(b)
}

func (g *gzipWriter) Flush() {
	if g.enabled {
		_ = g.gz.Flush()
	}
	_ = http.NewResponseController(g.ResponseWriter).Flush()
}

func (g *gzipWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return http.NewResponseController(g.ResponseWriter).Hijack()
}

func (g *gzipWriter) Unwrap() http.ResponseWriter { return g.ResponseWriter }

func (g *gzipWriter) close() {
	if g.enabled && g.gz != nil {
		_ = g.gz.Close()
		g.gz.Reset(io.Discard)
		gzPool.Put(g.gz)
	}
}

// Gzip compresses text responses (HTML, CSS, JS, JSON, SVG) larger than 1 KB.
// WebSocket upgrades and Server-Sent Events are left untouched.
func Gzip(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") ||
			r.Header.Get("Upgrade") != "" ||
			strings.Contains(r.Header.Get("Accept"), "text/event-stream") ||
			r.Method == http.MethodHead {
			next.ServeHTTP(w, r)
			return
		}
		gw := &gzipWriter{ResponseWriter: w}
		defer gw.close()
		next.ServeHTTP(gw, r)
	})
}

// ─── Recover ─────────────────────────────────────────────────────────────────

// Recover turns panics into 500 responses (the App already recovers handler
// panics; use this one for plain net/http servers).
func Recover(log *slog.Logger) func(http.Handler) http.Handler {
	if log == nil {
		log = slog.Default()
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if p := recover(); p != nil {
					if err, ok := p.(error); ok && errors.Is(err, http.ErrAbortHandler) {
						panic(p)
					}
					log.Error("panic", "error", p, "path", r.URL.Path)
					http.Error(w, "Internal Server Error", http.StatusInternalServerError)
				}
			}()
			next.ServeHTTP(w, r)
		})
	}
}
