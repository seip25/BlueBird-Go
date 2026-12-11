package oauth_test

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/seip25/bluebird-go/config"
	"github.com/seip25/bluebird-go/oauth"
)

func TestOAuthFlowWithPKCE(t *testing.T) {
	prev := config.Snapshot()
	defer config.Restore(prev)
	config.Reset()
	config.Set("APP_KEY", strings.Repeat("o", 40))

	var seenChallenge, seenVerifier string

	providerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			if err := r.ParseForm(); err != nil {
				t.Errorf("parse form: %v", err)
			}
			if r.FormValue("code") != "auth-code-123" {
				http.Error(w, "bad code", http.StatusBadRequest)
				return
			}
			seenVerifier = r.FormValue("code_verifier")
			sum := sha256.Sum256([]byte(seenVerifier))
			gotChallenge := base64.RawURLEncoding.EncodeToString(sum[:])
			if gotChallenge != seenChallenge {
				http.Error(w, "pkce mismatch", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "tok-xyz",
				"token_type":   "Bearer",
				"expires_in":   3600,
			})
		case "/userinfo":
			if r.Header.Get("Authorization") != "Bearer tok-xyz" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"sub":     "g-999",
				"email":   "dev@example.com",
				"name":    "Ada Lovelace",
				"picture": "https://cdn.example.com/ada.png",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer providerSrv.Close()

	cfg := oauth.Google("cid", "csec", "https://app.local/auth/google/callback")
	cfg.AuthURL = providerSrv.URL + "/authorize"
	cfg.TokenURL = providerSrv.URL + "/token"
	cfg.UserInfoURL = providerSrv.URL + "/userinfo"
	cfg.HTTPClient = providerSrv.Client()

	flow := oauth.New(cfg)

	// 1. Begin
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/auth/google?next=/dashboard", nil)
	authURL, err := flow.Begin(rec, req)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	parsed, err := url.Parse(authURL)
	if err != nil {
		t.Fatalf("parse auth url: %v", err)
	}
	state := parsed.Query().Get("state")
	seenChallenge = parsed.Query().Get("code_challenge")
	if state == "" || seenChallenge == "" || parsed.Query().Get("code_challenge_method") != "S256" {
		t.Fatalf("missing pkce/state params in %s", authURL)
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("expected encrypted state cookie")
	}

	// 2. Callback with tampered state must fail
	badRec := httptest.NewRecorder()
	badReq := httptest.NewRequest(http.MethodGet, "/auth/google/callback?code=auth-code-123&state=tampered", nil)
	badReq.AddCookie(cookies[0])
	if _, err := flow.Callback(badRec, badReq); !errors.Is(err, oauth.ErrStateMismatch) {
		t.Fatalf("expected ErrStateMismatch, got %v", err)
	}

	// 3. Valid callback succeeds and verifies PKCE
	cbRec := httptest.NewRecorder()
	cbReq := httptest.NewRequest(http.MethodGet, "/auth/google/callback?code=auth-code-123&state="+url.QueryEscape(state), nil)
	cbReq.AddCookie(cookies[0])
	res, err := flow.Callback(cbRec, cbReq)
	if err != nil {
		t.Fatalf("callback: %v", err)
	}
	if res.User.ID != "g-999" || res.User.Email != "dev@example.com" || res.User.Name != "Ada Lovelace" {
		t.Fatalf("unexpected user: %+v", res.User)
	}
	if res.Next != "/dashboard" {
		t.Fatalf("expected next=/dashboard, got %q", res.Next)
	}
	if seenVerifier == "" {
		t.Fatal("expected code_verifier to be sent")
	}
}

func TestGitHubEmailFallback(t *testing.T) {
	prev := config.Snapshot()
	defer config.Restore(prev)
	config.Reset()
	config.Set("APP_KEY", strings.Repeat("g", 40))

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			w.Header().Set("Content-Type", "application/x-www-form-urlencoded")
			_, _ = w.Write([]byte("access_token=gho_123&token_type=bearer"))
		case "/user":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":42,"login":"octocat","avatar_url":"https://gh/a.png"}`))
		case "/user/emails":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[{"email":"private@example.com","primary":true,"verified":true}]`))
		}
	}))
	defer srv.Close()

	cfg := oauth.GitHub("cid", "csec", "https://app.local/cb")
	cfg.AuthURL = srv.URL + "/auth"
	cfg.TokenURL = srv.URL + "/token"
	cfg.UserInfoURL = srv.URL + "/user"
	cfg.EmailURL = srv.URL + "/user/emails"
	cfg.HTTPClient = srv.Client()

	flow := oauth.New(cfg)
	rec := httptest.NewRecorder()
	authURL, err := flow.Begin(rec, httptest.NewRequest(http.MethodGet, "/auth/github?next=https://evil.com", nil))
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	u, _ := url.Parse(authURL)
	cbReq := httptest.NewRequest(http.MethodGet, "/cb?code=c1&state="+url.QueryEscape(u.Query().Get("state")), nil)
	cbReq.AddCookie(rec.Result().Cookies()[0])

	res, err := flow.Callback(httptest.NewRecorder(), cbReq)
	if err != nil {
		t.Fatalf("callback: %v", err)
	}
	if res.User.ID != "42" || res.User.Email != "private@example.com" || res.User.Name != "octocat" {
		t.Fatalf("unexpected github user: %+v", res.User)
	}
	if res.Next != "" {
		t.Fatalf("open redirect next should have been stripped, got %q", res.Next)
	}
}
