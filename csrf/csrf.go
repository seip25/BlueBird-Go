// Package csrf protects state-changing requests.
//
// Two layers:
//  1. http.CrossOriginProtection (Go 1.25): rejects cross-site browser
//     requests using Sec-Fetch-Site / Origin.
//  2. A token: random value in an HttpOnly cookie that must be echoed in the
//     X-CSRF-Token header or the _csrf form field. Templates get it with
//     {{ .CSRF }} (hidden input) or {{ .CSRFToken }}; bluebird.js sends it
//     automatically from <meta name="csrf-token">.
//
// API clients ("Authorization: Bearer" or "X-API-Key", without a session cookie)
// skip the token check.
package csrf

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"html/template"
	"net/http"
	"strings"

	"github.com/seip25/bluebird-go/config"
	"github.com/seip25/bluebird-go/netutil"
)

// CookieName is the cookie that holds the token.
const CookieName = "bb_csrf"

type ctxKey struct{}

// Options configure the middleware.
type Options struct {
	// Exempt path prefixes (webhooks). Also CSRF_EXEMPT=/webhooks/,/api/public/
	Exempt []string
	// TrustedOrigins allowed for cross-origin requests ("https://admin.example.com").
	TrustedOrigins []string
	// Skip optionally exempts a request dynamically when it returns true.
	Skip func(*http.Request) bool
}

// SkipPrefixes returns Options that exempt any request whose URL path starts
// with one of the given prefixes.
func SkipPrefixes(prefixes ...string) Options {
	return Options{Exempt: prefixes}
}

// Middleware returns the CSRF middleware.
func Middleware(opts ...Options) func(http.Handler) http.Handler {
	var o Options
	if len(opts) > 0 {
		o = opts[0]
	}
	exempt := append(append([]string{}, o.Exempt...), config.List("CSRF_EXEMPT")...)
	cop := http.NewCrossOriginProtection()
	for _, origin := range append(append([]string{}, o.TrustedOrigins...), config.List("CSRF_TRUSTED_ORIGINS")...) {
		_ = cop.AddTrustedOrigin(origin)
	}
	isExempt := func(path string) bool {
		for _, p := range exempt {
			p = strings.TrimSpace(strings.TrimSuffix(p, "*"))
			if p != "" && strings.HasPrefix(path, p) {
				return true
			}
		}
		return false
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			token := ""
			if c, err := r.Cookie(CookieName); err == nil && len(c.Value) >= 32 {
				token = c.Value
			} else {
				token = newToken()
				http.SetCookie(w, &http.Cookie{Name: CookieName, Value: token, Path: "/", MaxAge: 7 * 86400,
					HttpOnly: true, Secure: config.SecureCookies(), SameSite: http.SameSiteLaxMode})
			}
			r = r.WithContext(context.WithValue(r.Context(), ctxKey{}, token))

			if isSafe(r.Method) || isExempt(r.URL.Path) || isAPIClient(r) || (o.Skip != nil && o.Skip(r)) {
				next.ServeHTTP(w, r)
				return
			}
			if err := cop.Check(r); err != nil {
				reject(w, r, "cross-origin request blocked")
				return
			}
			sent := r.Header.Get("X-CSRF-Token")
			if sent == "" {
				sent = r.Header.Get("X-XSRF-Token")
			}
			if sent == "" {
				ct := r.Header.Get("Content-Type")
				if strings.HasPrefix(ct, "application/x-www-form-urlencoded") || strings.HasPrefix(ct, "multipart/form-data") {
					sent = r.PostFormValue("_csrf") // parses the body; handlers can still read r.Form
				}
			}
			if sent == "" || subtle.ConstantTimeCompare([]byte(sent), []byte(token)) != 1 {
				reject(w, r, "invalid or missing CSRF token")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func isSafe(m string) bool {
	return m == http.MethodGet || m == http.MethodHead || m == http.MethodOptions || m == http.MethodTrace
}

func isAPIClient(r *http.Request) bool {
	h := r.Header.Get("Authorization")
	bearer := len(h) > 7 && strings.EqualFold(h[:7], "bearer ") && strings.TrimSpace(h[7:]) != ""
	if !bearer && strings.TrimSpace(r.Header.Get("X-API-Key")) == "" {
		return false
	}
	// A browser never adds these headers by itself, but a cookie-authenticated
	// form could; only skip when there is no non-empty session cookie.
	c, err := r.Cookie(config.Get("SESSION_COOKIE", "bb_session"))
	return err != nil || c.Value == ""
}

func reject(w http.ResponseWriter, r *http.Request, msg string) {
	if netutil.WantsJSON(r) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "message": "CSRF: " + msg})
		return
	}
	http.Error(w, "403 Forbidden — CSRF: "+msg+". Reload the page and try again.", http.StatusForbidden)
}

func newToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// Token returns the CSRF token of the request ("" without the middleware).
func Token(r *http.Request) string {
	if r == nil {
		return ""
	}
	t, _ := r.Context().Value(ctxKey{}).(string)
	return t
}

// Field returns <input type="hidden" name="_csrf" value="…">.
func Field(r *http.Request) template.HTML {
	return template.HTML(`<input type="hidden" name="_csrf" value="` + template.HTMLEscapeString(Token(r)) + `">`)
}
