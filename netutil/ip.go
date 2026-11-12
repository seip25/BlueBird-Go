// Package netutil contains small HTTP/network helpers.
package netutil

import (
	"net"
	"net/http"
	"strings"

	"github.com/seip25/bluebird-go/config"
)

// ClientIP returns the real client IP.
//
// With TRUSTED_PROXIES=0 (default) it uses the TCP peer address: headers are
// ignored because any client can forge them. Behind nginx set
// TRUSTED_PROXIES=1; behind Cloudflare + nginx use 2. The IP is then taken
// from X-Forwarded-For counting from the right, so entries injected by the
// client are never used.
func ClientIP(r *http.Request) string {
	return ClientIPTrusted(r, config.Int("TRUSTED_PROXIES", 0))
}

// ClientIPTrusted is ClientIP with an explicit number of trusted proxies.
func ClientIPTrusted(r *http.Request, trusted int) string {
	remote := r.RemoteAddr
	if host, _, err := net.SplitHostPort(remote); err == nil {
		remote = host
	}
	if trusted <= 0 {
		return remote
	}
	var parts []string
	for _, h := range r.Header.Values("X-Forwarded-For") {
		for _, p := range strings.Split(h, ",") {
			if p = strings.TrimSpace(p); p != "" {
				parts = append(parts, p)
			}
		}
	}
	if len(parts) > 0 {
		idx := len(parts) - trusted
		if idx < 0 {
			idx = 0
		}
		if ip := net.ParseIP(parts[idx]); ip != nil {
			return ip.String()
		}
	}
	if xr := strings.TrimSpace(r.Header.Get("X-Real-IP")); xr != "" {
		if ip := net.ParseIP(xr); ip != nil {
			return ip.String()
		}
	}
	return remote
}

// IsSecure reports whether the request came over HTTPS (directly or through
// a trusted proxy).
func IsSecure(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	if config.Int("TRUSTED_PROXIES", 0) > 0 {
		return strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
	}
	return false
}

// WantsJSON reports whether the client expects a JSON answer.
func WantsJSON(r *http.Request) bool {
	if r.Header.Get("X-BB-Action") != "" || r.Header.Get("X-Requested-With") == "XMLHttpRequest" {
		return true
	}
	if strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/api" {
		return true
	}
	accept := r.Header.Get("Accept")
	if strings.Contains(accept, "text/html") {
		return false
	}
	return strings.Contains(accept, "application/json") || strings.Contains(r.Header.Get("Content-Type"), "application/json")
}
