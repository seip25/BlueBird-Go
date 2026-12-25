package admin

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	bluebird "github.com/seip25/bluebird-go"
	"github.com/seip25/bluebird-go/auth"
	"github.com/seip25/bluebird-go/otp"
)

// enrolled mounts the panel with 2FA already active for the returned admin.
func enrolled(t *testing.T) (ta *bluebird.TestApp, p *Panel, id *auth.Identity, secret string, recovery []string) {
	t.Helper()
	ta = bluebird.NewTestApp(t, bluebird.WithConfig(map[string]string{"APP_KEY": strings.Repeat("a", 40)}))
	p = Mount(ta.App, Options{Models: []any{&Article{}}, Require2FA: true})
	id = &auth.Identity{ID: 7, Email: "admin@example.com", Role: "admin", SessionID: "sid-7"}
	secret = otp.GenerateSecret()
	// The code of the previous period, so the current one is still unused.
	code, _ := otp.Code(secret, time.Now().Add(-otp.Period*time.Second))
	st, recovery, ok, err := otp.Enroll(secret, code)
	if err != nil || !ok {
		t.Fatalf("enroll: ok=%v err=%v", ok, err)
	}
	if err := p.saveAdmin2FA(context.Background(), &admin2FARecord{UserID: id.ID, Enabled: true, State: st}); err != nil {
		t.Fatal(err)
	}
	return ta, p, id, secret, recovery
}

func postCode(t *testing.T, ta *bluebird.TestApp, id *auth.Identity, path, code, ip string) *bluebird.TestResponse {
	t.Helper()
	tok, ck := csrfFromHTML(t, ta.DoAs(id, ta.NewRequest(http.MethodGet, "/admin/2fa/verify", nil)))
	form := url.Values{"_csrf": {tok}, "code": {code}}
	req := ta.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: "bb_csrf", Value: ck})
	req.RemoteAddr = ip + ":1234"
	return ta.DoAs(id, req)
}

func verified(res *bluebird.TestResponse) bool {
	for _, c := range res.Cookies() {
		if c.Name == admin2FACookie && c.Value != "" {
			return true
		}
	}
	return false
}

func TestAdmin2FALimitsByAccountAcrossIPs(t *testing.T) {
	ta, _, id, secret, _ := enrolled(t)
	for i := 0; i < admin2FAMaxAttempts; i++ {
		path := "/admin/2fa/verify"
		if i%2 == 1 { // both routes check a code: they share the limit
			path = "/admin/2fa/disable"
		}
		if res := postCode(t, ta, id, path, "000000", fmt.Sprintf("203.0.113.%d", i+1)); res.Code != http.StatusUnprocessableEntity {
			t.Fatalf("attempt %d = %d", i, res.Code)
		}
	}
	res := postCode(t, ta, id, "/admin/2fa/verify", testGenerateTOTP(secret), "198.51.100.9")
	if res.Code != http.StatusTooManyRequests || res.Header().Get("Retry-After") == "" || verified(res) {
		t.Fatalf("new IP got past the account limit: %d", res.Code)
	}
	other := &auth.Identity{ID: 8, Role: "admin", SessionID: "sid-8"}
	if res := ta.DoAs(other, ta.NewRequest(http.MethodGet, "/admin/2fa", nil)); res.Code != http.StatusOK {
		t.Fatalf("another account was blocked: %d", res.Code)
	}
}

func TestAdmin2FACodesAreSingleUse(t *testing.T) {
	ta, p, id, secret, recovery := enrolled(t)
	for name, code := range map[string]string{"totp": testGenerateTOTP(secret), "recovery": recovery[0]} {
		p.attempts.Reset("7")
		var wg sync.WaitGroup
		var mu sync.Mutex
		wins := 0
		for i := 0; i < 4; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if verified(postCode(t, ta, id, "/admin/2fa/verify", code, fmt.Sprintf("203.0.113.%d", i+1))) {
					mu.Lock()
					wins++
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
		if wins != 1 {
			t.Errorf("%s: the same code was accepted %d times", name, wins)
		}
	}
}

func TestAdmin2FAFailsClosed(t *testing.T) {
	ta, _, id, _, _ := enrolled(t)
	if _, err := ta.DB.Exec(context.Background(), `DROP TABLE bb_admin_2fa`); err != nil {
		t.Fatal(err)
	}
	if res := ta.DoAs(id, ta.NewRequest(http.MethodGet, "/admin", nil)); res.Code != http.StatusServiceUnavailable {
		t.Fatalf("panel open without the 2FA state: %d", res.Code)
	}
}

func TestAdmin2FARedirectKeepsQueryAndStaysLocal(t *testing.T) {
	ta, _, id, _, recovery := enrolled(t)
	res := ta.DoAs(id, ta.NewRequest(http.MethodGet, "/admin/articles?q=a&page=2", nil))
	u, _ := url.Parse(res.Header().Get("Location"))
	if got := u.Query().Get("from"); got != "/admin/articles?q=a&page=2" {
		t.Fatalf("from = %q", got)
	}
	tok, ck := csrfFromHTML(t, ta.DoAs(id, ta.NewRequest(http.MethodGet, "/admin/2fa/verify", nil)))
	form := url.Values{"_csrf": {tok}, "code": {recovery[1]}, "from": {"/adminevil"}}
	req := ta.NewRequest(http.MethodPost, "/admin/2fa/verify", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: "bb_csrf", Value: ck})
	if loc := ta.DoAs(id, req).Header().Get("Location"); loc != "/admin" {
		t.Fatalf("Location = %q", loc)
	}
}
