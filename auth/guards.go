package auth

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"

	"github.com/seip25/bluebird-go/config"
	"github.com/seip25/bluebird-go/netutil"
)

// GuardOptions customize guards.
type GuardOptions struct {
	Redirect string // where to send browsers (default LOGIN_URL or /login)
	Message  string
}

func opt(opts []GuardOptions) GuardOptions {
	if len(opts) > 0 {
		return opts[0]
	}
	return GuardOptions{}
}

func deny(w http.ResponseWriter, r *http.Request, code int, msg, redirect string) {
	if netutil.WantsJSON(r) || redirect == "" {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "message": msg})
		return
	}
	http.Redirect(w, r, redirect, http.StatusSeeOther)
}

// Required lets only authenticated users through. Browsers are redirected to
// the login page with ?from=<original path>; API requests get 401 JSON.
func Required(opts ...GuardOptions) func(http.Handler) http.Handler {
	o := opt(opts)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if Current(r) != nil {
				next.ServeHTTP(w, r)
				return
			}
			login := o.Redirect
			if login == "" {
				login = config.Get("LOGIN_URL", "/login")
			}
			if r.Method == http.MethodGet && !strings.Contains(login, "?") {
				login += "?from=" + url.QueryEscape(r.URL.RequestURI())
			}
			msg := o.Message
			if msg == "" {
				msg = "Unauthorized"
			}
			deny(w, r, http.StatusUnauthorized, msg, login)
		})
	}
}

// Guest lets only anonymous users through (login, register). Authenticated
// users are redirected to HOME_URL (default /dashboard).
func Guest(opts ...GuardOptions) func(http.Handler) http.Handler {
	o := opt(opts)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if Current(r) == nil {
				next.ServeHTTP(w, r)
				return
			}
			home := o.Redirect
			if home == "" {
				home = config.Get("HOME_URL", "/dashboard")
			}
			deny(w, r, http.StatusForbidden, "Already authenticated", home)
		})
	}
}

// Role requires one of the roles (403 otherwise; 401 when not logged in).
func Role(roles ...string) func(http.Handler) http.Handler {
	return check(func(id *Identity) bool { return id.HasRole(roles...) })
}

// Can requires a permission (see Identity.Can).
func Can(perm string) func(http.Handler) http.Handler {
	return check(func(id *Identity) bool { return id.Can(perm) })
}

func check(ok func(*Identity) bool) func(http.Handler) http.Handler {
	required := Required()
	return func(next http.Handler) http.Handler {
		inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !ok(Current(r)) {
				deny(w, r, http.StatusForbidden, "Forbidden", "")
				return
			}
			next.ServeHTTP(w, r)
		})
		return required(inner)
	}
}
