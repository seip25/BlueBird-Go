package bluebird

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/seip25/bluebird-go/auth"
	"github.com/seip25/bluebird-go/config"
	"github.com/seip25/bluebird-go/netutil"
)

const flashCookieName = "bb_flash"

type flashCtxKey struct{}

// FlashMessage is a one-time notification stored in a signed encrypted cookie.
type FlashMessage struct {
	Message string `json:"message"`
	Type    string `json:"type,omitempty"`
	Title   string `json:"title,omitempty"`
}

// Flash queues a one-time flash toast message for the next HTML response.
// typ can be "info" (default), "success", "warning", or "danger".
func (c *Ctx) Flash(message string, typ ...string) *Ctx {
	t := "info"
	if len(typ) > 0 && typ[0] != "" {
		t = typ[0]
	}
	return c.addFlash(FlashMessage{Message: message, Type: t})
}

// FlashTitle queues a one-time flash toast with a title and message.
func (c *Ctx) FlashTitle(title, message string, typ ...string) *Ctx {
	t := "info"
	if len(typ) > 0 && typ[0] != "" {
		t = typ[0]
	}
	return c.addFlash(FlashMessage{Title: title, Message: message, Type: t})
}

func (c *Ctx) addFlash(m FlashMessage) *Ctx {
	if c.store == nil {
		c.store = map[string]any{}
	}
	list, _ := c.store["_bb_flashes"].([]FlashMessage)
	list = append(list, m)
	c.store["_bb_flashes"] = list
	if tok, err := auth.EncryptFor("flash", list); err == nil {
		c.SetCookie(&http.Cookie{
			Name:     flashCookieName,
			Value:    tok,
			MaxAge:   60,
			HttpOnly: true,
			Secure:   config.SecureCookies(),
			SameSite: http.SameSiteLaxMode,
		})
	}
	return c
}

// Flashes returns the flash messages decoded for the current request.
func (c *Ctx) Flashes() []FlashMessage {
	return FlashesFromContext(c.R.Context())
}

// FlashesFromContext returns the flash messages attached to ctx.
func FlashesFromContext(ctx context.Context) []FlashMessage {
	list, _ := ctx.Value(flashCtxKey{}).([]FlashMessage)
	return list
}

func flashMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-BB-Prefetch") != "1" && !strings.HasPrefix(r.URL.Path, "/_bb/") && !netutil.WantsJSON(r) {
			if ck, err := r.Cookie(flashCookieName); err == nil && ck.Value != "" {
				var list []FlashMessage
				_ = auth.DecryptFor("flash", ck.Value, &list)
				http.SetCookie(w, &http.Cookie{
					Name:     flashCookieName,
					Value:    "",
					Path:     "/",
					MaxAge:   -1,
					Expires:  time.Unix(0, 0),
					HttpOnly: true,
					Secure:   config.SecureCookies(),
					SameSite: http.SameSiteLaxMode,
				})
				if len(list) > 0 {
					r = r.WithContext(context.WithValue(r.Context(), flashCtxKey{}, list))
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}
