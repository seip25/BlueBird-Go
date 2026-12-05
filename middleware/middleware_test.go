package middleware

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestRequestID(t *testing.T) {
	var gotCtxID string
	h := RequestID(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotCtxID = GetRequestID(r.Context())
	}))

	// Generates a 16-hex ID when missing.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	id := rec.Header().Get("X-Request-ID")
	if len(id) != 16 || gotCtxID != id {
		t.Fatalf("generated id=%q ctx=%q", id, gotCtxID)
	}

	// Preserves valid incoming ID.
	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodGet, "/", nil)
	req2.Header.Set("X-Request-ID", "trace-abc-123")
	h.ServeHTTP(rec2, req2)
	if rec2.Header().Get("X-Request-ID") != "trace-abc-123" || gotCtxID != "trace-abc-123" {
		t.Fatalf("expected preserved ID, got %q", rec2.Header().Get("X-Request-ID"))
	}

	// Replaces invalid ID (contains spaces or >64 chars).
	for _, bad := range []string{"bad id", "bad\nid", strings.Repeat("a", 65)} {
		rec3 := httptest.NewRecorder()
		req3 := httptest.NewRequest(http.MethodGet, "/", nil)
		req3.Header.Set("X-Request-ID", bad)
		h.ServeHTTP(rec3, req3)
		if got := rec3.Header().Get("X-Request-ID"); got == bad || len(got) != 16 {
			t.Fatalf("expected replacement for %q, got %q", bad, got)
		}
	}
}

func TestLogger(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	mw := RequestID(Logger(log)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/warn":
			w.WriteHeader(http.StatusNotFound)
		case "/err":
			w.WriteHeader(http.StatusInternalServerError)
		default:
			_, _ = w.Write([]byte("hello"))
		}
	})))

	for _, tc := range []struct {
		path  string
		level string
	}{
		{"/ok", "INFO"},
		{"/warn", "WARN"},
		{"/err", "ERROR"},
	} {
		buf.Reset()
		mw.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, tc.path, nil))
		var entry map[string]any
		if err := json.Unmarshal(buf.Bytes(), &entry); err != nil {
			t.Fatalf("%s invalid log JSON %q: %v", tc.path, buf.String(), err)
		}
		if entry["level"] != tc.level || entry["path"] != tc.path || entry["method"] != "GET" || entry["id"] == "" {
			t.Fatalf("%s unexpected log entry: %v", tc.path, entry)
		}
	}

	// Skip prefixes are not logged.
	buf.Reset()
	mw.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/_bb/bluebird.js", nil))
	mw.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if buf.Len() != 0 {
		t.Fatalf("expected skipped paths not to log, got: %s", buf.String())
	}
}

func TestSecure(t *testing.T) {
	okHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	rec := httptest.NewRecorder()
	Secure()(okHandler).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))

	for k, want := range map[string]string{
		"X-Content-Type-Options":    "nosniff",
		"X-Frame-Options":           "SAMEORIGIN",
		"Referrer-Policy":           "strict-origin-when-cross-origin",
		"Cross-Origin-Opener-Policy": "same-origin",
	} {
		if got := rec.Header().Get(k); got != want {
			t.Errorf("header %s = %q, want %q", k, got, want)
		}
	}
	if rec.Header().Get("Permissions-Policy") == "" {
		t.Error("expected non-empty Permissions-Policy")
	}

	rec2 := httptest.NewRecorder()
	Secure(SecureOptions{
		FrameOptions:          "-",
		ContentSecurityPolicy: "default-src 'self'",
		HSTS:                  true,
		HSTSMaxAge:            3600,
	})(okHandler).ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec2.Header().Get("X-Frame-Options") != "" {
		t.Errorf("expected X-Frame-Options disabled, got %q", rec2.Header().Get("X-Frame-Options"))
	}
	if rec2.Header().Get("Content-Security-Policy") != "default-src 'self'" {
		t.Errorf("unexpected CSP: %q", rec2.Header().Get("Content-Security-Policy"))
	}
	if rec2.Header().Get("Strict-Transport-Security") != "max-age=3600; includeSubDomains" {
		t.Errorf("unexpected HSTS: %q", rec2.Header().Get("Strict-Transport-Security"))
	}
}

func TestCORS(t *testing.T) {
	okHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })

	// Allowed origin with credentials.
	mw := CORS(CORSOptions{Origins: []string{"https://app.example.com"}, Credentials: true})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Origin", "https://app.example.com")
	mw(okHandler).ServeHTTP(rec, req)
	if rec.Header().Get("Access-Control-Allow-Origin") != "https://app.example.com" ||
		rec.Header().Get("Access-Control-Allow-Credentials") != "true" {
		t.Fatalf("unexpected CORS headers: %v", rec.Header())
	}

	// Disallowed origin gets no allow header.
	recDisallowed := httptest.NewRecorder()
	reqBad := httptest.NewRequest(http.MethodGet, "/", nil)
	reqBad.Header.Set("Origin", "https://evil.com")
	mw(okHandler).ServeHTTP(recDisallowed, reqBad)
	if recDisallowed.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("disallowed origin should not get Allow-Origin")
	}

	// Wildcard without credentials + preflight OPTIONS.
	wild := CORS(CORSOptions{Origins: []string{"*"}})
	recPre := httptest.NewRecorder()
	reqPre := httptest.NewRequest(http.MethodOptions, "/api/items", nil)
	reqPre.Header.Set("Origin", "https://any.example")
	reqPre.Header.Set("Access-Control-Request-Method", "POST")
	wild(okHandler).ServeHTTP(recPre, reqPre)
	if recPre.Code != http.StatusNoContent ||
		recPre.Header().Get("Access-Control-Allow-Origin") != "*" ||
		recPre.Header().Get("Access-Control-Allow-Methods") == "" {
		t.Fatalf("unexpected preflight response: code=%d hdr=%v", recPre.Code, recPre.Header())
	}
}

func TestBodyLimitTimeoutNoCacheBasicAuth(t *testing.T) {
	// BodyLimit by Content-Length.
	lim := BodyLimit(10)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "too large", http.StatusRequestEntityTooLarge)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	rec := httptest.NewRecorder()
	lim.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/", strings.NewReader("01234567890")))
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for Content-Length > 10, got %d", rec.Code)
	}

	// BodyLimit streaming (unknown ContentLength = -1).
	reqStream := httptest.NewRequest(http.MethodPost, "/", io.NopCloser(strings.NewReader("01234567890")))
	reqStream.ContentLength = -1
	recStream := httptest.NewRecorder()
	lim.ServeHTTP(recStream, reqStream)
	if recStream.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for streaming > 10, got %d", recStream.Code)
	}

	// Timeout cancels context.
	var ctxErr error
	Timeout(15*time.Millisecond)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
		ctxErr = r.Context().Err()
	})).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	if ctxErr == nil {
		t.Fatal("expected Timeout to cancel context")
	}

	// NoCache.
	recNC := httptest.NewRecorder()
	NoCache(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})).ServeHTTP(recNC, httptest.NewRequest(http.MethodGet, "/", nil))
	if !strings.Contains(recNC.Header().Get("Cache-Control"), "no-store") {
		t.Fatalf("unexpected Cache-Control: %q", recNC.Header().Get("Cache-Control"))
	}

	// BasicAuth.
	ba := BasicAuth("admin", "secret", "Area")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	recFail := httptest.NewRecorder()
	reqFail := httptest.NewRequest(http.MethodGet, "/", nil)
	reqFail.SetBasicAuth("admin", "wrong")
	ba.ServeHTTP(recFail, reqFail)
	if recFail.Code != http.StatusUnauthorized || recFail.Header().Get("WWW-Authenticate") == "" {
		t.Fatalf("expected 401 with WWW-Authenticate, got %d", recFail.Code)
	}
	recOK := httptest.NewRecorder()
	reqOK := httptest.NewRequest(http.MethodGet, "/", nil)
	reqOK.SetBasicAuth("admin", "secret")
	ba.ServeHTTP(recOK, reqOK)
	if recOK.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", recOK.Code)
	}
}

func TestGzip(t *testing.T) {
	big := strings.Repeat("hello world ", 150) // > 1KB
	h := Gzip(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ct := r.URL.Query().Get("ct")
		if ct == "" {
			ct = "text/html; charset=utf-8"
		}
		w.Header().Set("Content-Type", ct)
		if r.URL.Query().Get("small") == "1" {
			w.Header().Set("Content-Length", "5")
			_, _ = w.Write([]byte("small"))
			return
		}
		_, _ = w.Write([]byte(big))
	}))

	// Compresses >1KB text/html.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	h.ServeHTTP(rec, req)
	if rec.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("expected gzip Content-Encoding, got %q", rec.Header().Get("Content-Encoding"))
	}
	gr, err := gzip.NewReader(rec.Body)
	if err != nil {
		t.Fatal(err)
	}
	plain, _ := io.ReadAll(gr)
	_ = gr.Close()
	if string(plain) != big {
		t.Fatal("decompressed body mismatch")
	}

	// Skips <1KB, binary, SSE, WebSocket, HEAD.
	skipCases := []struct {
		url    string
		method string
		hdr    map[string]string
	}{
		{"/?small=1", http.MethodGet, nil},
		{"/?ct=image/png", http.MethodGet, nil},
		{"/", http.MethodGet, map[string]string{"Accept": "text/event-stream"}},
		{"/", http.MethodGet, map[string]string{"Upgrade": "websocket"}},
		{"/", http.MethodHead, nil},
	}
	for _, tc := range skipCases {
		r := httptest.NewRequest(tc.method, tc.url, nil)
		r.Header.Set("Accept-Encoding", "gzip")
		for k, v := range tc.hdr {
			r.Header.Set(k, v)
		}
		recSkip := httptest.NewRecorder()
		h.ServeHTTP(recSkip, r)
		if recSkip.Header().Get("Content-Encoding") == "gzip" {
			t.Errorf("expected no gzip for %s %s hdr=%v", tc.method, tc.url, tc.hdr)
		}
	}
}

func TestRecover(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&buf, nil))

	rec := httptest.NewRecorder()
	Recover(log)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panic("boom")
	})).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/boom", nil))
	if rec.Code != http.StatusInternalServerError || !strings.Contains(buf.String(), "boom") {
		t.Fatalf("expected 500 and logged panic, got code=%d log=%s", rec.Code, buf.String())
	}

	// Re-panics http.ErrAbortHandler.
	defer func() {
		if p := recover(); p != http.ErrAbortHandler {
			t.Fatalf("expected http.ErrAbortHandler re-panic, got %v", p)
		}
	}()
	Recover(log)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panic(http.ErrAbortHandler)
	})).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
}
