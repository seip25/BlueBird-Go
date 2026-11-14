package csrf

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/seip25/bluebird-go/config"
)

func okHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
}

func TestSkipPrefixesAndDynamicSkip(t *testing.T) {
	prev := config.Snapshot()
	defer config.Restore(prev)
	config.Reset()

	h := Middleware(Options{
		Exempt: append(SkipPrefixes("/api/webhooks", "/api/nube/", "").Exempt, "/hooks/"),
		Skip: func(r *http.Request) bool {
			return r.Header.Get("X-Dynamic-Skip") == "yes"
		},
	})(okHandler())

	for _, path := range []string{"/api/webhooks", "/api/webhooks/mp", "/api/nube/sync", "/hooks/paypal"} {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{}`))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Errorf("POST %s: got %d, want 200", path, rec.Code)
		}
	}

	// Non-exempt POST without token must be blocked.
	req := httptest.NewRequest(http.MethodPost, "/api/orders", strings.NewReader(`{}`))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("POST /api/orders without token: got %d, want 403", rec.Code)
	}

	// Dynamic skip works.
	req = httptest.NewRequest(http.MethodPost, "/api/orders", strings.NewReader(`{}`))
	req.Header.Set("X-Dynamic-Skip", "yes")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/orders dynamic skip: got %d, want 200", rec.Code)
	}
}

func TestSkipPrefixesHelper(t *testing.T) {
	prev := config.Snapshot()
	defer config.Restore(prev)
	config.Reset()

	h := Middleware(SkipPrefixes("/api/webhooks", "/api/nube/"))(okHandler())

	req := httptest.NewRequest(http.MethodPost, "/api/nube/push", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("got %d, want 200", rec.Code)
	}

	req = httptest.NewRequest(http.MethodPost, "/login", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("got %d, want 403", rec.Code)
	}
}

func TestBearerSkipBehavior(t *testing.T) {
	prev := config.Snapshot()
	defer config.Restore(prev)
	config.Reset()

	h := Middleware()(okHandler())

	// Bearer token without session cookie skips CSRF.
	req := httptest.NewRequest(http.MethodPost, "/api/nube/sync", nil)
	req.Header.Set("Authorization", "Bearer CUY-secret-token")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("bearer without session cookie: got %d, want 200", rec.Code)
	}

	// Blank bearer token does NOT skip CSRF.
	req = httptest.NewRequest(http.MethodPost, "/api/nube/sync", nil)
	req.Header.Set("Authorization", "Bearer    ")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("empty bearer token: got %d, want 403", rec.Code)
	}

	// Bearer with non-empty session cookie still requires CSRF token.
	req = httptest.NewRequest(http.MethodPost, "/api/nube/sync", nil)
	req.Header.Set("Authorization", "Bearer CUY-secret-token")
	req.AddCookie(&http.Cookie{Name: "bb_session", Value: "session-jwt"})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("bearer with active session cookie: got %d, want 403", rec.Code)
	}

	// Bearer with empty session cookie skips CSRF.
	req = httptest.NewRequest(http.MethodPost, "/api/nube/sync", nil)
	req.Header.Set("Authorization", "Bearer CUY-secret-token")
	req.AddCookie(&http.Cookie{Name: "bb_session", Value: ""})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("bearer with empty session cookie: got %d, want 200", rec.Code)
	}
}

func TestValidCSRFTokenAccepted(t *testing.T) {
	prev := config.Snapshot()
	defer config.Restore(prev)
	config.Reset()

	h := Middleware()(okHandler())

	getReq := httptest.NewRequest(http.MethodGet, "/form", nil)
	getRec := httptest.NewRecorder()
	h.ServeHTTP(getRec, getReq)
	var csrfCookie *http.Cookie
	for _, c := range getRec.Result().Cookies() {
		if c.Name == CookieName {
			csrfCookie = c
		}
	}
	if csrfCookie == nil || len(csrfCookie.Value) < 32 {
		t.Fatalf("expected CSRF cookie, got %+v", csrfCookie)
	}

	postReq := httptest.NewRequest(http.MethodPost, "/form", nil)
	postReq.AddCookie(csrfCookie)
	postReq.Header.Set("X-CSRF-Token", csrfCookie.Value)
	postRec := httptest.NewRecorder()
	h.ServeHTTP(postRec, postReq)
	if postRec.Code != http.StatusOK {
		t.Fatalf("valid token POST: got %d, want 200", postRec.Code)
	}
}
