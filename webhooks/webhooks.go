// Package webhooks provides constant-time HMAC verification for incoming
// webhooks (BlueBird native, Stripe, and GitHub formats) and signed outbound
// webhook delivery with exponential backoff retries.
package webhooks

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"
)

var (
	ErrMissingHeader    = errors.New("webhooks: missing signature header")
	ErrInvalidSignature = errors.New("webhooks: invalid signature")
	ErrTimestampExpired = errors.New("webhooks: timestamp outside tolerance")
	ErrMissingSecret    = errors.New("webhooks: the secret is empty")
	ErrUnsafeURL        = errors.New("webhooks: destination URL is not allowed")
)

const (
	HeaderSignature = "X-BlueBird-Signature"
	HeaderTimestamp = "X-BlueBird-Timestamp"
	HeaderEvent     = "X-BlueBird-Event"
)

// SignNative computes the native BlueBird signature: "sha256=<hex>" over "<ts>.<body>".
func SignNative(body []byte, secret string, ts time.Time) (sig string, timestamp string) {
	timestamp = strconv.FormatInt(ts.Unix(), 10)
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(timestamp))
	m.Write([]byte("."))
	m.Write(body)
	return "sha256=" + hex.EncodeToString(m.Sum(nil)), timestamp
}

// VerifyNative verifies X-BlueBird-Signature and X-BlueBird-Timestamp within tolerance (default 5m).
func VerifyNative(r *http.Request, body []byte, secret string, tolerance time.Duration) error {
	if secret == "" {
		return ErrMissingSecret
	}
	sig := strings.TrimSpace(r.Header.Get(HeaderSignature))
	tsStr := strings.TrimSpace(r.Header.Get(HeaderTimestamp))
	if sig == "" || tsStr == "" {
		return ErrMissingHeader
	}
	tsUnix, err := strconv.ParseInt(tsStr, 10, 64)
	if err != nil {
		return ErrInvalidSignature
	}
	if tolerance <= 0 {
		tolerance = 5 * time.Minute
	}
	diff := time.Since(time.Unix(tsUnix, 0))
	if diff < 0 {
		diff = -diff
	}
	if diff > tolerance {
		return ErrTimestampExpired
	}
	expected, _ := SignNative(body, secret, time.Unix(tsUnix, 0))
	if !hmac.Equal([]byte(strings.ToLower(sig)), []byte(expected)) {
		return ErrInvalidSignature
	}
	return nil
}

// VerifyGitHub verifies X-Hub-Signature-256 ("sha256=<hex>") in constant time.
func VerifyGitHub(r *http.Request, body []byte, secret string) error {
	if secret == "" {
		return ErrMissingSecret
	}
	sig := strings.TrimSpace(r.Header.Get("X-Hub-Signature-256"))
	if sig == "" {
		return ErrMissingHeader
	}
	m := hmac.New(sha256.New, []byte(secret))
	m.Write(body)
	expected := "sha256=" + hex.EncodeToString(m.Sum(nil))
	if !hmac.Equal([]byte(strings.ToLower(sig)), []byte(expected)) {
		return ErrInvalidSignature
	}
	return nil
}

// VerifyStripe verifies the Stripe-Signature header ("t=<unix>,v1=<hex>") in constant time.
func VerifyStripe(r *http.Request, body []byte, secret string, tolerance time.Duration) error {
	if secret == "" {
		return ErrMissingSecret
	}
	header := strings.TrimSpace(r.Header.Get("Stripe-Signature"))
	if header == "" {
		return ErrMissingHeader
	}
	var tsStr string
	var sigs []string
	for _, part := range strings.Split(header, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		switch k {
		case "t":
			tsStr = v
		case "v1":
			sigs = append(sigs, v)
		}
	}
	if tsStr == "" || len(sigs) == 0 {
		return ErrMissingHeader
	}
	tsUnix, err := strconv.ParseInt(tsStr, 10, 64)
	if err != nil {
		return ErrInvalidSignature
	}
	if tolerance <= 0 {
		tolerance = 5 * time.Minute
	}
	diff := time.Since(time.Unix(tsUnix, 0))
	if diff < 0 {
		diff = -diff
	}
	if diff > tolerance {
		return ErrTimestampExpired
	}
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(tsStr))
	m.Write([]byte("."))
	m.Write(body)
	expected := hex.EncodeToString(m.Sum(nil))
	for _, s := range sigs {
		if hmac.Equal([]byte(strings.ToLower(s)), []byte(expected)) {
			return nil
		}
	}
	return ErrInvalidSignature
}

// maxBody is the largest body VerifyMiddleware reads (GitHub sends up to 25 MB).
const maxBody = 25 << 20

// VerifyMiddleware wraps a handler to verify incoming webhook signatures and restore r.Body.
func VerifyMiddleware(provider, secret string, tolerance time.Duration) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if secret == "" { // anyone could sign with an empty secret
				slog.Error("webhooks: rejected, the secret is not configured", "provider", provider, "path", r.URL.Path)
				http.Error(w, "webhook not configured", http.StatusInternalServerError)
				return
			}
			body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
			if err != nil {
				var mbe *http.MaxBytesError
				if errors.As(err, &mbe) {
					http.Error(w, "body too large", http.StatusRequestEntityTooLarge)
					return
				}
				http.Error(w, "invalid body", http.StatusBadRequest)
				return
			}
			_ = r.Body.Close()
			r.Body = io.NopCloser(bytes.NewReader(body))
			switch strings.ToLower(provider) {
			case "github":
				err = VerifyGitHub(r, body, secret)
			case "stripe":
				err = VerifyStripe(r, body, secret, tolerance)
			default:
				err = VerifyNative(r, body, secret, tolerance)
			}
			if err != nil {
				http.Error(w, err.Error(), http.StatusUnauthorized)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// SendOptions configure outbound signed webhook delivery.
type SendOptions struct {
	Event        string
	Secret       string
	MaxAttempts  int           // default 4
	InitialDelay time.Duration // default 500ms (exponential backoff)
	Timeout      time.Duration // default 10s per attempt
	Headers      map[string]string
	// Client replaces the default one. Unless AllowPrivate is set the destination
	// is still checked before sending, but only the default client also checks the
	// address it really connects to.
	Client       *http.Client
	AllowPrivate bool // set true only in tests/local dev to allow loopback/private IPs
}

// DeliveryResult summarizes an outbound webhook delivery.
type DeliveryResult struct {
	StatusCode int
	Attempts   int
	Body       []byte
}

// safeClient refuses to connect to private addresses. The check is done on the
// resolved address of each connection, so a DNS answer that changes after the
// first check (DNS rebinding) does not get through. Redirects are not followed:
// they could lead anywhere, and the signed payload would be sent there.
func safeClient(timeout time.Duration, allowPrivate bool) *http.Client {
	c := &http.Client{Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if allowPrivate {
		return c
	}
	d := &net.Dialer{Timeout: timeout, Control: func(_, address string, _ syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return err
		}
		if ip := net.ParseIP(host); ip == nil || isPrivateIP(ip) {
			return ErrUnsafeURL
		}
		return nil
	}}
	c.Transport = &http.Transport{DialContext: d.DialContext, TLSHandshakeTimeout: timeout, DisableKeepAlives: true}
	return c
}

// Send delivers a signed JSON payload with exponential backoff retries.
func Send(ctx context.Context, targetURL string, payload []byte, opts SendOptions) (*DeliveryResult, error) {
	if !opts.AllowPrivate {
		if err := validateTargetURL(targetURL); err != nil {
			return nil, err
		}
	}
	if opts.MaxAttempts <= 0 {
		opts.MaxAttempts = 4
	}
	if opts.InitialDelay <= 0 {
		opts.InitialDelay = 500 * time.Millisecond
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 10 * time.Second
	}
	client := opts.Client
	if client == nil {
		client = safeClient(opts.Timeout, opts.AllowPrivate)
	}

	var lastErr error
	var lastRes DeliveryResult
	delay := opts.InitialDelay

	for attempt := 1; attempt <= opts.MaxAttempts; attempt++ {
		lastRes.Attempts = attempt
		sig, ts := SignNative(payload, opts.Secret, time.Now())
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(payload))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(HeaderSignature, sig)
		req.Header.Set(HeaderTimestamp, ts)
		if opts.Event != "" {
			req.Header.Set(HeaderEvent, opts.Event)
		}
		for k, v := range opts.Headers {
			req.Header.Set(k, v)
		}

		resp, err := client.Do(req)
		if err == nil {
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
			_ = resp.Body.Close()
			lastRes.StatusCode = resp.StatusCode
			lastRes.Body = b
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				return &lastRes, nil
			}
			lastErr = fmt.Errorf("webhooks: server returned %d", resp.StatusCode)
			if resp.StatusCode >= 300 && resp.StatusCode < 500 && resp.StatusCode != http.StatusTooManyRequests {
				return &lastRes, lastErr
			}
		} else {
			if errors.Is(err, ErrUnsafeURL) {
				return &lastRes, ErrUnsafeURL
			}
			lastErr = err
		}

		if attempt < opts.MaxAttempts {
			select {
			case <-ctx.Done():
				return &lastRes, ctx.Err()
			case <-time.After(delay):
				delay *= 2
			}
		}
	}
	return &lastRes, lastErr
}

func validateTargetURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return ErrUnsafeURL
	}
	host := strings.ToLower(u.Hostname())
	if host == "localhost" || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".internal") {
		return ErrUnsafeURL
	}
	if ip := net.ParseIP(host); ip != nil && isPrivateIP(ip) {
		return ErrUnsafeURL
	}
	if ips, err := net.LookupIP(host); err == nil {
		for _, ip := range ips {
			if isPrivateIP(ip) {
				return ErrUnsafeURL
			}
		}
	}
	return nil
}

// reservedNets are not private for the net package but are not public either.
var reservedNets = func() (out []*net.IPNet) {
	for _, s := range []string{
		"0.0.0.0/8", "100.64.0.0/10" /* CGNAT */, "192.0.0.0/24", "198.18.0.0/15", "240.0.0.0/4",
		"64:ff9b::/96", "64:ff9b:1::/48" /* NAT64 */, "2002::/16", /* 6to4 */
	} {
		_, n, _ := net.ParseCIDR(s)
		out = append(out, n)
	}
	return out
}()

func isPrivateIP(ip net.IP) bool {
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsMulticast() || ip.IsUnspecified() {
		return true
	}
	for _, n := range reservedNets {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}
