// Package netutil contains small HTTP/network helpers.
package netutil

import (
	"net"
	"net/http"
	"net/netip"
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

// RateKey returns the key used to limit a client by IP. It is ClientIP, except
// for IPv6, where it is the /64 network: a single customer gets a whole /64 and
// could otherwise use a new address for every request.
func RateKey(r *http.Request) string {
	ip := ClientIP(r)
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return ip
	}
	addr = addr.Unmap().WithZone("")
	if addr.Is4() {
		return addr.String()
	}
	p, err := addr.Prefix(64)
	if err != nil {
		return ip
	}
	return p.String()
}

// LocalPath returns to when it is a path of this site ("/orders?page=2") and
// fallback otherwise. Use it for every redirect target that comes from the
// request (?from=, ?next=). Browsers drop tabs and newlines and read "\\" as
// "/", so "/\t/evil.com" and "/\\evil.com" are external URLs too.
func LocalPath(to, fallback string) string {
	if !strings.HasPrefix(to, "/") || strings.HasPrefix(to, "//") {
		return fallback
	}
	for i := 0; i < len(to); i++ {
		if to[i] < 0x20 || to[i] == 0x7f || to[i] == '\\' {
			return fallback
		}
	}
	return to
}

// PathHasPrefix reports whether path is prefix or is inside it, by whole
// segments: "/api/hook" matches /api/hook and /api/hook/1 but not
// /api/hooks-admin. A prefix that ends in "*" matches any path starting with it.
func PathHasPrefix(path, prefix string) bool {
	prefix = strings.TrimSpace(prefix)
	if p, ok := strings.CutSuffix(prefix, "*"); ok {
		return p != "" && (strings.HasPrefix(path, p) || path == strings.TrimSuffix(p, "/"))
	}
	if prefix == "" {
		return false
	}
	p := strings.TrimSuffix(prefix, "/")
	return path == p || strings.HasPrefix(path, p+"/")
}
