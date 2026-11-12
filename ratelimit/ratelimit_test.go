package ratelimit

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestLimiter(t *testing.T) {
	l := New(3, time.Minute)
	for i := 0; i < 3; i++ {
		if !l.Allow("ip").Allowed {
			t.Fatalf("hit %d rejected", i)
		}
	}
	if r := l.Allow("ip"); r.Allowed || r.RetryAfter <= 0 {
		t.Fatal("4th hit allowed")
	}
	if !l.Allow("other").Allowed {
		t.Fatal("keys must be independent")
	}
	h := PerIP(1, time.Minute)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Code != 429 || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("middleware: %d", rec.Code)
	}
}
