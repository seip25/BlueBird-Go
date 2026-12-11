package webhooks

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestVerifyNativeGitHubStripe(t *testing.T) {
	body := []byte(`{"event":"order.paid","id":1}`)
	secret := "whsec_test_123456"

	// Native
	sig, ts := SignNative(body, secret, time.Now())
	req := httptest.NewRequest(http.MethodPost, "/hook", strings.NewReader(string(body)))
	req.Header.Set(HeaderSignature, sig)
	req.Header.Set(HeaderTimestamp, ts)
	if err := VerifyNative(req, body, secret, 5*time.Minute); err != nil {
		t.Fatalf("native verify failed: %v", err)
	}

	// GitHub
	m := hmac.New(sha256.New, []byte(secret))
	m.Write(body)
	ghReq := httptest.NewRequest(http.MethodPost, "/hook/gh", nil)
	ghReq.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(m.Sum(nil)))
	if err := VerifyGitHub(ghReq, body, secret); err != nil {
		t.Fatalf("github verify failed: %v", err)
	}

	// Stripe
	now := fmt.Sprint(time.Now().Unix())
	sm := hmac.New(sha256.New, []byte(secret))
	sm.Write([]byte(now + "."))
	sm.Write(body)
	stReq := httptest.NewRequest(http.MethodPost, "/hook/stripe", nil)
	stReq.Header.Set("Stripe-Signature", fmt.Sprintf("t=%s,v1=%s", now, hex.EncodeToString(sm.Sum(nil))))
	if err := VerifyStripe(stReq, body, secret, 5*time.Minute); err != nil {
		t.Fatalf("stripe verify failed: %v", err)
	}
}

func TestSendWithRetries(t *testing.T) {
	const secret = "outbound-secret"
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if n < 3 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	res, err := Send(context.Background(), srv.URL, []byte(`{"ok":true}`), SendOptions{
		Event:        "invoice.created",
		Secret:       secret,
		MaxAttempts:  4,
		InitialDelay: 10 * time.Millisecond,
		AllowPrivate: true,
	})
	if err != nil {
		t.Fatalf("expected success on 3rd attempt, got %v", err)
	}
	if res.Attempts != 3 || res.StatusCode != 200 {
		t.Fatalf("unexpected delivery result: %+v", res)
	}

	// SSRF protection blocks loopback when AllowPrivate is false.
	if _, err := Send(context.Background(), "http://127.0.0.1:9999/hook", []byte(`{}`), SendOptions{Secret: secret}); err != ErrUnsafeURL {
		t.Fatalf("expected ErrUnsafeURL for loopback, got %v", err)
	}
}
