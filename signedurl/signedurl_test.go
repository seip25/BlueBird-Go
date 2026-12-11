package signedurl

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSignVerifyAndMiddleware(t *testing.T) {
	const secret = "super-secret-signing-key-32-chars!"
	signed, err := Sign("https://example.com/downloads/invoice.pdf?id=99", 5*time.Minute, secret)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyURL(signed, secret); err != nil {
		t.Fatalf("expected valid URL, got %v", err)
	}
	// Tampering query fails verification.
	tampered := strings.Replace(signed, "id=99", "id=100", 1)
	if err := VerifyURL(tampered, secret); err != ErrInvalidSignature {
		t.Fatalf("expected ErrInvalidSignature on tamper, got %v", err)
	}
	// Expired link fails.
	expired, err := SignAt("/verify?email=a@b.com", time.Now().Add(-time.Minute), secret)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyURL(expired, secret); err != ErrExpired {
		t.Fatalf("expected ErrExpired, got %v", err)
	}

	// Middleware test.
	mw := Middleware(Options{Secret: secret})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest(http.MethodGet, signed, nil)
	rec := httptest.NewRecorder()
	mw.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	reqBad := httptest.NewRequest(http.MethodGet, tampered, nil)
	recBad := httptest.NewRecorder()
	mw.ServeHTTP(recBad, reqBad)
	if recBad.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d", recBad.Code)
	}
}
