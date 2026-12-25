package webhooks

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestEmptySecretIsRejected(t *testing.T) {
	body := []byte("{}")
	r := httptest.NewRequest(http.MethodPost, "/hook", strings.NewReader("{}"))
	sig, ts := SignNative(body, "", time.Now())
	r.Header.Set(HeaderSignature, sig)
	r.Header.Set(HeaderTimestamp, ts)
	if err := VerifyNative(r, body, "", 0); !errors.Is(err, ErrMissingSecret) {
		t.Errorf("VerifyNative = %v", err)
	}
	w := httptest.NewRecorder()
	VerifyMiddleware("native", "", 0)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("the handler ran without a secret")
	})).ServeHTTP(w, r)
	if w.Code != http.StatusInternalServerError {
		t.Errorf("status = %d", w.Code)
	}
}

func TestSendDoesNotReachPrivateAddresses(t *testing.T) {
	hit := false
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hit = true }))
	defer target.Close()
	for _, u := range []string{target.URL, "http://100.64.0.1/", "http://[64:ff9b::7f00:1]/", "http://metadata.google.internal/", "http://224.0.0.1/"} {
		if _, err := Send(context.Background(), u, nil, SendOptions{Secret: "s", MaxAttempts: 1}); !errors.Is(err, ErrUnsafeURL) {
			t.Errorf("%s: %v", u, err)
		}
	}
	// The address is checked again when connecting (DNS rebinding).
	if _, err := safeClient(time.Second, false).Get(target.URL); !errors.Is(err, ErrUnsafeURL) {
		t.Errorf("dial: %v", err)
	}
	// Redirects are not followed.
	redir := httptest.NewServer(http.RedirectHandler(target.URL, http.StatusTemporaryRedirect))
	defer redir.Close()
	if res, err := Send(context.Background(), redir.URL, nil, SendOptions{Secret: "s", MaxAttempts: 1, AllowPrivate: true}); err == nil || res.StatusCode != http.StatusTemporaryRedirect {
		t.Errorf("redirect: %+v %v", res, err)
	}
	if hit {
		t.Error("a private address was reached")
	}
}
