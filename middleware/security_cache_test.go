package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/seip25/bluebird-go/middleware"
)

func TestCSPWithNonce(t *testing.T) {
	var nonce1, nonce2 string
	h := middleware.CSPWithNonce()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := middleware.CSPNonce(r.Context())
		if nonce1 == "" {
			nonce1 = n
		} else {
			nonce2 = n
		}
		_, _ = w.Write([]byte("ok"))
	}))

	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, httptest.NewRequest(http.MethodGet, "/", nil))
	csp := rec1.Header().Get("Content-Security-Policy")
	if nonce1 == "" {
		t.Fatal("expected non-empty CSP nonce")
	}
	if !strings.Contains(csp, "'nonce-"+nonce1+"'") || !strings.Contains(csp, "'strict-dynamic'") || !strings.Contains(csp, "object-src 'none'") || !strings.Contains(csp, "frame-ancestors 'none'") {
		t.Fatalf("unexpected CSP header: %s", csp)
	}

	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/", nil))
	if nonce1 == nonce2 {
		t.Fatal("expected unique nonce per request")
	}
}

func TestCSPReportOnly(t *testing.T) {
	h := middleware.CSPWithNonce(middleware.CSPOptions{ReportOnly: true, ReportURI: "/csp-report"})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	hdr := rec.Header().Get("Content-Security-Policy-Report-Only")
	if !strings.Contains(hdr, "report-uri /csp-report") {
		t.Fatalf("expected Report-Only header with report-uri, got %q", hdr)
	}
}

func TestETagAnd304(t *testing.T) {
	h := middleware.CacheControl("public, max-age=60")(middleware.ETag()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"hello":"world"}`))
	})))

	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, httptest.NewRequest(http.MethodGet, "/data", nil))
	if rec1.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec1.Code)
	}
	etag := rec1.Header().Get("ETag")
	if etag == "" || !strings.HasPrefix(etag, `W/"`) {
		t.Fatalf("expected weak ETag, got %q", etag)
	}
	if rec1.Header().Get("Cache-Control") != "public, max-age=60" {
		t.Fatalf("expected Cache-Control header, got %q", rec1.Header().Get("Cache-Control"))
	}

	req2 := httptest.NewRequest(http.MethodGet, "/data", nil)
	req2.Header.Set("If-None-Match", etag)
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusNotModified {
		t.Fatalf("expected 304, got %d", rec2.Code)
	}
	if rec2.Body.Len() != 0 {
		t.Fatalf("expected empty 304 body, got %q", rec2.Body.String())
	}
}

func TestETagSkippedWhenCSPNonceActive(t *testing.T) {
	h := middleware.CSPWithNonce()(middleware.ETag()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("<script nonce='" + middleware.CSPNonce(r.Context()) + "'></script>"))
	})))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Header().Get("ETag") != "" {
		t.Fatalf("ETag must be skipped when CSP nonce is active, got %q", rec.Header().Get("ETag"))
	}
}
