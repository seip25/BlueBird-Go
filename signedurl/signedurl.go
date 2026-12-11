// Package signedurl creates and verifies HMAC-SHA256 expiring signed URLs
// for private downloads, email verification, and magic links.
package signedurl

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/seip25/bluebird-go/config"
)

var (
	ErrMissingSignature = errors.New("signedurl: missing signature or expires")
	ErrExpired          = errors.New("signedurl: link expired")
	ErrInvalidSignature = errors.New("signedurl: invalid signature")
	ErrNoSecret         = errors.New("signedurl: signing secret is empty (configure APP_KEY)")
)

// Options customize Middleware.
type Options struct {
	Secret string
	OnFail func(w http.ResponseWriter, r *http.Request, err error)
}

func resolveSecret(secret ...string) ([]byte, error) {
	if len(secret) > 0 && secret[0] != "" {
		return []byte(secret[0]), nil
	}
	if k := config.Get("APP_KEY"); k != "" {
		return []byte(k), nil
	}
	return nil, ErrNoSecret
}

// Sign appends `expires` and `signature` query parameters signed with HMAC-SHA256.
func Sign(rawURL string, ttl time.Duration, secret ...string) (string, error) {
	return SignAt(rawURL, time.Now().Add(ttl), secret...)
}

// SignAt signs rawURL to expire at the exact timestamp exp.
func SignAt(rawURL string, exp time.Time, secret ...string) (string, error) {
	key, err := resolveSecret(secret...)
	if err != nil {
		return "", err
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", err
	}
	q := u.Query()
	q.Del("signature")
	q.Set("expires", strconv.FormatInt(exp.Unix(), 10))
	payload := canonicalPayload(u.Path, q)
	sig := computeHMAC(payload, key)
	q.Set("signature", sig)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// Verify checks the expires timestamp and constant-time HMAC signature of r.
func Verify(r *http.Request, secret ...string) error {
	if r == nil || r.URL == nil {
		return ErrMissingSignature
	}
	return VerifyURL(r.URL.RequestURI(), secret...)
}

// VerifyURL checks a raw URL or path+query string.
func VerifyURL(rawURL string, secret ...string) error {
	key, err := resolveSecret(secret...)
	if err != nil {
		return err
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return ErrInvalidSignature
	}
	q := u.Query()
	sig := q.Get("signature")
	expStr := q.Get("expires")
	if sig == "" || expStr == "" {
		return ErrMissingSignature
	}
	expUnix, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil {
		return ErrInvalidSignature
	}
	if time.Now().Unix() > expUnix {
		return ErrExpired
	}
	q.Del("signature")
	expected := computeHMAC(canonicalPayload(u.Path, q), key)
	if !hmac.Equal([]byte(strings.ToLower(sig)), []byte(expected)) {
		return ErrInvalidSignature
	}
	return nil
}

// Middleware rejects requests without a valid, non-expired signature with 403.
func Middleware(opts ...Options) func(http.Handler) http.Handler {
	var o Options
	if len(opts) > 0 {
		o = opts[0]
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var err error
			if o.Secret != "" {
				err = Verify(r, o.Secret)
			} else {
				err = Verify(r)
			}
			if err != nil {
				if o.OnFail != nil {
					o.OnFail(w, r, err)
					return
				}
				http.Error(w, err.Error(), http.StatusForbidden)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func canonicalPayload(path string, q url.Values) string {
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString(path)
	b.WriteByte('?')
	for i, k := range keys {
		vals := append([]string(nil), q[k]...)
		sort.Strings(vals)
		for j, v := range vals {
			if i > 0 || j > 0 {
				b.WriteByte('&')
			}
			b.WriteString(url.QueryEscape(k))
			b.WriteByte('=')
			b.WriteString(url.QueryEscape(v))
		}
	}
	return b.String()
}

func computeHMAC(payload string, key []byte) string {
	m := hmac.New(sha256.New, key)
	m.Write([]byte("bluebird-signedurl:"))
	m.Write([]byte(payload))
	return hex.EncodeToString(m.Sum(nil))
}
