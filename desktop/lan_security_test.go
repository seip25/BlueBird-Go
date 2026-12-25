package desktop

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func lanCall(b *LANBridge, ip string, mod func(*http.Request)) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, "/api/x", nil)
	r.RemoteAddr = ip + ":5000"
	mod(r)
	w := httptest.NewRecorder()
	b.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })).ServeHTTP(w, r)
	return w
}

func wrongCode(b *LANBridge) string {
	if b.Code() == "111111" {
		return "222222"
	}
	return "111111"
}

func header(code string) func(*http.Request) {
	return func(r *http.Request) { r.Header.Set("X-BB-LAN-OTP", code) }
}

func TestLANCodeCannotBeGuessed(t *testing.T) {
	b := NewLANBridge()
	cookie := b.signSessionToken()
	for i := 0; i < lanMaxPerDevice; i++ {
		if w := lanCall(b, "10.0.0.5", header(wrongCode(b))); w.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d = %d", i, w.Code)
		}
	}
	if w := lanCall(b, "10.0.0.5", header(b.Code())); w.Code != http.StatusTooManyRequests {
		t.Fatalf("right code after the limit = %d", w.Code)
	}
	if w := lanCall(b, "10.0.0.6", header(b.Code())); w.Code != http.StatusOK {
		t.Fatalf("another device = %d", w.Code)
	}
	// Changing address does not give more attempts.
	for i := 0; i < lanMaxTotal; i++ {
		lanCall(b, fmt.Sprintf("10.0.1.%d", i), header(wrongCode(b)))
	}
	if w := lanCall(b, "10.0.2.1", header(b.Code())); w.Code != http.StatusTooManyRequests {
		t.Fatalf("total limit = %d", w.Code)
	}
	// The form has the same limit.
	form := url.Values{"code": {b.Code()}}
	r := httptest.NewRequest(http.MethodPost, lanAuthPath, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.RemoteAddr = "10.0.2.2:1"
	w := httptest.NewRecorder()
	b.Middleware(http.NotFoundHandler()).ServeHTTP(w, r)
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("form = %d", w.Code)
	}
	// Devices already connected are not affected; a new code unblocks the rest.
	if w := lanCall(b, "10.0.0.5", func(r *http.Request) { r.AddCookie(&http.Cookie{Name: lanCookieName, Value: cookie}) }); w.Code != http.StatusOK {
		t.Fatalf("cookie = %d", w.Code)
	}
	b.Rotate()
	if w := lanCall(b, "10.0.2.1", header(b.Code())); w.Code != http.StatusOK {
		t.Fatalf("after Rotate = %d", w.Code)
	}
}

func TestLANCookieExpires(t *testing.T) {
	b := NewLANBridge()
	b.ttl = -1e9
	old := b.signSessionToken()
	if w := lanCall(b, "10.0.0.5", func(r *http.Request) { r.AddCookie(&http.Cookie{Name: lanCookieName, Value: old}) }); w.Code != http.StatusUnauthorized {
		t.Fatalf("expired cookie = %d", w.Code)
	}
}

func TestManagementRejectsDNSRebinding(t *testing.T) {
	mux := http.NewServeMux()
	RegisterManagementRoutes(func(p string, h http.Handler) { mux.Handle(p, h) }, ManagementOptions{LAN: NewLANBridge()})
	for host, want := range map[string]int{"127.0.0.1:9000": 200, "localhost:9000": 200, "[::1]:9000": 200, "evil.example:9000": 403} {
		r := httptest.NewRequest(http.MethodGet, "/_bb/desktop/lan", nil).WithContext(context.Background())
		r.RemoteAddr, r.Host = "127.0.0.1:1", host
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != want {
			t.Errorf("Host %s = %d, want %d", host, w.Code, want)
		}
	}
}
