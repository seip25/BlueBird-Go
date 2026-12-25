// Package oauth implements OAuth 2.0 Authorization Code flow with PKCE (S256)
// and encrypted anti-CSRF state cookies for Google, GitHub, Discord, and any
// custom OAuth 2.0 provider—using only the Go standard library.
package oauth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/seip25/bluebird-go/auth"
	"github.com/seip25/bluebird-go/config"
	"github.com/seip25/bluebird-go/netutil"
)

const stateCookieName = "bb_oauth_state"

// Common errors returned during OAuth callback verification.
var (
	ErrMissingState  = errors.New("oauth: missing state cookie or parameter")
	ErrStateMismatch = errors.New("oauth: invalid state (possible CSRF)")
	ErrStateExpired  = errors.New("oauth: authorization session expired")
	ErrMissingCode   = errors.New("oauth: missing authorization code")
)

// ProviderConfig describes an OAuth 2.0 provider.
type ProviderConfig struct {
	Name         string
	ClientID     string
	ClientSecret string
	RedirectURL  string
	AuthURL      string
	TokenURL     string
	UserInfoURL  string
	EmailURL     string // Optional secondary endpoint (e.g. GitHub /user/emails)
	Scopes       []string
	ExtraParams  map[string]string
	HTTPClient   *http.Client
}

// UserInfo is the normalized profile returned by Callback.
type UserInfo struct {
	Provider string `json:"provider"`
	ID       string `json:"id"`
	Email    string `json:"email"`
	// EmailVerified: the provider confirmed that the user owns Email. Link the
	// login to an existing account by email only when it is true; otherwise
	// anyone could register that address at the provider and take the account.
	EmailVerified bool           `json:"email_verified"`
	Name          string         `json:"name"`
	AvatarURL     string         `json:"avatar_url,omitempty"`
	Raw           map[string]any `json:"raw,omitempty"`
}

// Result holds the normalized profile, provider tokens, and optional post-login path.
type Result struct {
	User         UserInfo `json:"user"`
	AccessToken  string   `json:"access_token"`
	RefreshToken string   `json:"refresh_token,omitempty"`
	TokenType    string   `json:"token_type,omitempty"`
	ExpiresIn    int      `json:"expires_in,omitempty"`
	Next         string   `json:"next,omitempty"`
}

// Google returns a preconfigured Google OAuth 2.0 / OIDC provider.
func Google(clientID, clientSecret, redirectURL string) ProviderConfig {
	return ProviderConfig{
		Name:         "google",
		ClientID:     clientID,
		ClientSecret: clientSecret,
		RedirectURL:  redirectURL,
		AuthURL:      "https://accounts.google.com/o/oauth2/v2/auth",
		TokenURL:     "https://oauth2.googleapis.com/token",
		UserInfoURL:  "https://openidconnect.googleapis.com/v1/userinfo",
		Scopes:       []string{"openid", "email", "profile"},
		ExtraParams:  map[string]string{"access_type": "offline", "prompt": "select_account"},
	}
}

// GitHub returns a preconfigured GitHub OAuth 2.0 provider.
func GitHub(clientID, clientSecret, redirectURL string) ProviderConfig {
	return ProviderConfig{
		Name:         "github",
		ClientID:     clientID,
		ClientSecret: clientSecret,
		RedirectURL:  redirectURL,
		AuthURL:      "https://github.com/login/oauth/authorize",
		TokenURL:     "https://github.com/login/oauth/access_token",
		UserInfoURL:  "https://api.github.com/user",
		EmailURL:     "https://api.github.com/user/emails",
		Scopes:       []string{"read:user", "user:email"},
	}
}

// Discord returns a preconfigured Discord OAuth 2.0 provider.
func Discord(clientID, clientSecret, redirectURL string) ProviderConfig {
	return ProviderConfig{
		Name:         "discord",
		ClientID:     clientID,
		ClientSecret: clientSecret,
		RedirectURL:  redirectURL,
		AuthURL:      "https://discord.com/api/oauth2/authorize",
		TokenURL:     "https://discord.com/api/oauth2/token",
		UserInfoURL:  "https://discord.com/api/users/@me",
		Scopes:       []string{"identify", "email"},
	}
}

type oauthState struct {
	State    string `json:"s"`
	Verifier string `json:"v"`
	Provider string `json:"p"`
	Next     string `json:"n,omitempty"`
	Exp      int64  `json:"e"`
}

// Flow executes Begin and Callback for a configured ProviderConfig.
type Flow struct {
	cfg ProviderConfig
}

// New creates a Flow for cfg.
func New(cfg ProviderConfig) *Flow {
	return &Flow{cfg: cfg}
}

func (f *Flow) client() *http.Client {
	if f.cfg.HTTPClient != nil {
		return f.cfg.HTTPClient
	}
	return &http.Client{Timeout: 15 * time.Second}
}

// Begin creates a cryptographic state + PKCE S256 verifier, stores them in an
// encrypted HttpOnly cookie, and returns the provider authorization URL.
// Use Redirect to send the HTTP 302 redirect directly.
func (f *Flow) Begin(w http.ResponseWriter, r *http.Request) (string, error) {
	if f.cfg.ClientID == "" || f.cfg.AuthURL == "" {
		return "", errors.New("oauth: ClientID and AuthURL are required")
	}
	state, err := randomURLSafe(32)
	if err != nil {
		return "", err
	}
	verifier, err := randomURLSafe(32)
	if err != nil {
		return "", err
	}
	next := sanitizeNext(r.URL.Query().Get("next"))

	sealed, err := auth.EncryptFor("oauth-state", oauthState{
		State:    state,
		Verifier: verifier,
		Provider: f.cfg.Name,
		Next:     next,
		Exp:      time.Now().Add(10 * time.Minute).Unix(),
	})
	if err != nil {
		return "", fmt.Errorf("oauth: seal state: %w", err)
	}

	http.SetCookie(w, &http.Cookie{
		Name:     stateCookieName,
		Value:    sealed,
		Path:     "/",
		MaxAge:   600,
		HttpOnly: true,
		Secure:   config.SecureCookies(),
		SameSite: http.SameSiteLaxMode,
	})

	u, err := url.Parse(f.cfg.AuthURL)
	if err != nil {
		return "", fmt.Errorf("oauth: parse auth url: %w", err)
	}
	q := u.Query()
	q.Set("client_id", f.cfg.ClientID)
	if f.cfg.RedirectURL != "" {
		q.Set("redirect_uri", f.cfg.RedirectURL)
	}
	q.Set("response_type", "code")
	if len(f.cfg.Scopes) > 0 {
		q.Set("scope", strings.Join(f.cfg.Scopes, " "))
	}
	q.Set("state", state)
	q.Set("code_challenge", pkceS256(verifier))
	q.Set("code_challenge_method", "S256")
	for k, v := range f.cfg.ExtraParams {
		q.Set(k, v)
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// Redirect starts the OAuth flow and redirects the browser to the provider.
func (f *Flow) Redirect(w http.ResponseWriter, r *http.Request) error {
	target, err := f.Begin(w, r)
	if err != nil {
		return err
	}
	http.Redirect(w, r, target, http.StatusFound)
	return nil
}

// Callback validates state, exchanges the authorization code with PKCE verifier,
// and fetches the normalized user profile.
func (f *Flow) Callback(w http.ResponseWriter, r *http.Request) (*Result, error) {
	// Always clear the state cookie on callback to prevent replay.
	http.SetCookie(w, &http.Cookie{
		Name:     stateCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		Expires:  time.Unix(0, 0),
		HttpOnly: true,
		Secure:   config.SecureCookies(),
		SameSite: http.SameSiteLaxMode,
	})

	if errParam := r.URL.Query().Get("error"); errParam != "" {
		desc := r.URL.Query().Get("error_description")
		if desc != "" {
			return nil, fmt.Errorf("oauth: provider error %s: %s", errParam, desc)
		}
		return nil, fmt.Errorf("oauth: provider error %s", errParam)
	}

	ck, err := r.Cookie(stateCookieName)
	if err != nil || ck.Value == "" {
		return nil, ErrMissingState
	}
	var st oauthState
	if err := auth.DecryptFor("oauth-state", ck.Value, &st); err != nil {
		return nil, ErrStateMismatch
	}
	if time.Now().Unix() > st.Exp {
		return nil, ErrStateExpired
	}
	gotState := r.URL.Query().Get("state")
	if gotState == "" || subtle.ConstantTimeCompare([]byte(gotState), []byte(st.State)) != 1 {
		return nil, ErrStateMismatch
	}
	if f.cfg.Name != "" && st.Provider != f.cfg.Name {
		return nil, ErrStateMismatch
	}

	code := r.URL.Query().Get("code")
	if code == "" {
		return nil, ErrMissingCode
	}

	tok, err := f.exchange(r.Context(), code, st.Verifier)
	if err != nil {
		return nil, err
	}
	user, err := f.fetchUser(r.Context(), tok.AccessToken)
	if err != nil {
		return nil, err
	}

	return &Result{
		User:         user,
		AccessToken:  tok.AccessToken,
		RefreshToken: tok.RefreshToken,
		TokenType:    tok.TokenType,
		ExpiresIn:    tok.ExpiresIn,
		Next:         st.Next,
	}, nil
}

type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int    `json:"expires_in"`
	Error        string `json:"error"`
	ErrorDesc    string `json:"error_description"`
}

func (f *Flow) exchange(ctx context.Context, code, verifier string) (tokenResponse, error) {
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("client_id", f.cfg.ClientID)
	if f.cfg.ClientSecret != "" {
		form.Set("client_secret", f.cfg.ClientSecret)
	}
	if f.cfg.RedirectURL != "" {
		form.Set("redirect_uri", f.cfg.RedirectURL)
	}
	form.Set("code_verifier", verifier)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.cfg.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return tokenResponse{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := f.client().Do(req)
	if err != nil {
		return tokenResponse{}, fmt.Errorf("oauth: token request: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return tokenResponse{}, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return tokenResponse{}, fmt.Errorf("oauth: token endpoint returned %d", resp.StatusCode)
	}

	var tr tokenResponse
	if strings.Contains(resp.Header.Get("Content-Type"), "application/x-www-form-urlencoded") || (len(body) > 0 && body[0] != '{') {
		vals, _ := url.ParseQuery(string(body))
		tr.AccessToken = vals.Get("access_token")
		tr.RefreshToken = vals.Get("refresh_token")
		tr.TokenType = vals.Get("token_type")
		tr.Error = vals.Get("error")
		tr.ErrorDesc = vals.Get("error_description")
		tr.ExpiresIn, _ = strconv.Atoi(vals.Get("expires_in"))
	} else {
		if err := json.Unmarshal(body, &tr); err != nil {
			return tokenResponse{}, fmt.Errorf("oauth: decode token: %w", err)
		}
	}
	if tr.Error != "" {
		return tokenResponse{}, fmt.Errorf("oauth: token error %s: %s", tr.Error, tr.ErrorDesc)
	}
	if tr.AccessToken == "" {
		return tokenResponse{}, errors.New("oauth: empty access_token in response")
	}
	return tr, nil
}

func (f *Flow) fetchUser(ctx context.Context, accessToken string) (UserInfo, error) {
	raw, err := f.getJSONMap(ctx, f.cfg.UserInfoURL, accessToken)
	if err != nil {
		return UserInfo{}, err
	}
	u := normalizeUser(f.cfg.Name, raw)
	if f.cfg.EmailURL != "" {
		verified := f.fetchVerifiedEmails(ctx, f.cfg.EmailURL, accessToken)
		if u.Email == "" && len(verified) > 0 {
			u.Email = verified[0]
		}
		u.EmailVerified = u.Email != "" && slices.ContainsFunc(verified, func(e string) bool { return strings.EqualFold(e, u.Email) })
	}
	return u, nil
}

func (f *Flow) getJSONMap(ctx context.Context, endpoint, accessToken string) (map[string]any, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "BlueBird-Go/1.0")

	resp, err := f.client().Do(req)
	if err != nil {
		return nil, fmt.Errorf("oauth: userinfo request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("oauth: userinfo endpoint returned %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		return nil, fmt.Errorf("oauth: decode userinfo: %w", err)
	}
	return m, nil
}

// fetchVerifiedEmails returns the verified emails, the primary one first.
func (f *Flow) fetchVerifiedEmails(ctx context.Context, endpoint, accessToken string) (out []string) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "BlueBird-Go/1.0")

	resp, err := f.client().Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil
	}
	var items []struct {
		Email    string `json:"email"`
		Primary  bool   `json:"primary"`
		Verified bool   `json:"verified"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&items); err != nil {
		return nil
	}
	for _, it := range items {
		if it.Verified && it.Primary {
			out = append([]string{it.Email}, out...)
		} else if it.Verified {
			out = append(out, it.Email)
		}
	}
	return out
}

func normalizeUser(provider string, raw map[string]any) UserInfo {
	u := UserInfo{
		Provider: provider,
		Raw:      raw,
	}
	str := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := raw[k]; ok && v != nil {
				switch x := v.(type) {
				case string:
					if x != "" {
						return x
					}
				case float64:
					return strconv.FormatInt(int64(x), 10)
				}
			}
		}
		return ""
	}

	u.ID = str("sub", "id")
	u.Email = str("email")
	for _, k := range []string{"email_verified", "verified"} { // OIDC, Discord
		if v, ok := raw[k]; ok && u.Email != "" {
			u.EmailVerified = v == true || v == "true"
			break
		}
	}
	u.Name = str("name", "global_name", "username", "login")
	u.AvatarURL = str("picture", "avatar_url")
	if provider == "discord" && u.AvatarURL == "" {
		if av := str("avatar"); av != "" && u.ID != "" {
			u.AvatarURL = fmt.Sprintf("https://cdn.discordapp.com/avatars/%s/%s.png", u.ID, av)
		}
	}
	return u
}

// PKCEChallenge computes the S256 code_challenge for a given verifier.
func pkceS256(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func randomURLSafe(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func sanitizeNext(next string) string {
	return netutil.LocalPath(strings.TrimSpace(next), "")
}
