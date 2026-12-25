// Package auth implements encrypted cookie sessions, JWT for APIs, session
// revocation and route guards.
//
// Sessions: the identity is serialized and encrypted with AES-256-GCM
// (authenticated encryption: the client can neither read nor modify it) using
// a key derived from APP_KEY. Every session has an id that can be revoked
// (logout), and RevokeUser closes every session of a user.
//
// APIs: IssueToken returns a JWT (HS256) for mobile apps / scripts that send
// "Authorization: Bearer <token>". Current() accepts the cookie and Bearer.
package auth

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/seip25/bluebird-go/config"
)

// Identity is the data stored in a session or token. Keep it small: it
// travels in every request.
type Identity struct {
	ID          int64          `json:"id"`
	Role        string         `json:"role,omitempty"`
	Name        string         `json:"name,omitempty"`
	Email       string         `json:"email,omitempty"`
	Permissions []string       `json:"perms,omitempty"`
	Data        map[string]any `json:"data,omitempty"`
	SessionID   string         `json:"sid,omitempty"`
	IssuedAt    int64          `json:"iat,omitempty"`
	ExpiresAt   int64          `json:"exp,omitempty"`
}

// HasRole reports whether the identity has one of roles.
func (i *Identity) HasRole(roles ...string) bool {
	if i == nil {
		return false
	}
	for _, r := range roles {
		if strings.EqualFold(i.Role, r) {
			return true
		}
	}
	return false
}

// Can reports whether the identity has a permission. "*" grants everything
// and "users.*" grants "users.edit", "users.delete"…
func (i *Identity) Can(perm string) bool {
	if i == nil {
		return false
	}
	for _, p := range i.Permissions {
		if p == "*" || p == perm {
			return true
		}
		if strings.HasSuffix(p, ".*") && strings.HasPrefix(perm, strings.TrimSuffix(p, "*")) {
			return true
		}
	}
	return false
}

// Expires returns the expiration time.
func (i *Identity) Expires() time.Time { return time.Unix(i.ExpiresAt, 0) }

// ErrNoKey is returned when APP_KEY is missing or too short in production.
var ErrNoKey = errors.New("auth: APP_KEY is not configured (run `key:generate` and put it in .env); at least 32 characters")

var (
	keyMu     sync.Mutex
	devKey    []byte
	warnedKey bool
)

func masterKey() ([]byte, error) {
	k := config.Get("APP_KEY", config.Get("JWT_SECRET"))
	k = strings.TrimPrefix(k, "base64:")
	if len(k) >= 32 {
		return []byte(k), nil
	}
	if config.IsProduction() {
		return nil, ErrNoKey
	}
	keyMu.Lock()
	defer keyMu.Unlock()
	if devKey == nil {
		devKey = make([]byte, 32)
		_, _ = rand.Read(devKey)
	}
	if !warnedKey {
		warnedKey = true
		slog.Warn("auth: APP_KEY missing or shorter than 32 chars; using a temporary key (sessions are lost on restart)")
	}
	return devKey, nil
}

func derive(purpose string) ([]byte, error) {
	k, err := masterKey()
	if err != nil {
		return nil, err
	}
	return deriveFrom(k, purpose), nil
}

// previousKeys returns the keys of APP_PREVIOUS_KEYS: they open what was
// sealed or signed with them, and never seal anything new.
func previousKeys() [][]byte {
	var out [][]byte
	for _, k := range config.List("APP_PREVIOUS_KEYS") {
		if k = strings.TrimPrefix(k, "base64:"); len(k) >= 32 {
			out = append(out, []byte(k))
		}
	}
	return out
}

func deriveFrom(k []byte, purpose string) []byte {
	m := hmac.New(sha256.New, k)
	m.Write([]byte("bluebird:" + purpose))
	return m.Sum(nil)
}

var b64 = base64.RawURLEncoding

const (
	sessionPrefix = "v1."
	sealedPrefix  = "p1."
)

// Encrypt seals any value with AES-256-GCM (key derived from APP_KEY).
//
// Tokens that grant something (password resets, pending logins, invitations…)
// should use EncryptFor: a token sealed for one purpose is useless for another.
func Encrypt(v any) (string, error) { return seal("session", sessionPrefix, v) }

// Decrypt opens a value sealed by Encrypt.
func Decrypt(token string, v any) error { return open("session", sessionPrefix, token, v) }

// EncryptFor is Encrypt bound to a purpose: only DecryptFor with the same
// purpose opens the token, so a password reset link can never be replayed as a
// session or as a pending 2FA login.
//
//	tok, err := auth.EncryptFor("password-reset", resetToken{…})
func EncryptFor(purpose string, v any) (string, error) {
	return seal("seal:"+purpose, sealedPrefix, v)
}

// DecryptFor opens a value sealed by EncryptFor with the same purpose.
func DecryptFor(purpose, token string, v any) error {
	return open("seal:"+purpose, sealedPrefix, token, v)
}

// Reseal seals a value of Encrypt (or of EncryptFor, giving its purpose) again
// with the current key when it was sealed with one of APP_PREVIOUS_KEYS, and
// returns it unchanged otherwise. Stored values such as 2FA secrets need it
// before the old key is removed: see the command key:reseal.
func Reseal(token string, purpose ...string) (sealed string, changed bool, err error) {
	name, prefix := "session", sessionPrefix
	if len(purpose) > 0 {
		name, prefix = purpose[0], sealedPrefix
	}
	var v json.RawMessage
	old, err := openAny(name, prefix, token, &v)
	if err != nil || !old {
		return token, false, err
	}
	fresh, err := seal(name, prefix, v)
	if err != nil {
		return token, false, err
	}
	return fresh, true, nil
}

func seal(purpose, prefix string, v any) (string, error) {
	key, err := derive(purpose)
	if err != nil {
		return "", err
	}
	plain, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	block, _ := aes.NewCipher(key)
	gcm, _ := cipher.NewGCM(block)
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nonce, nonce, plain, []byte("bluebird-v1"))
	return prefix + b64.EncodeToString(sealed), nil
}

func open(purpose, prefix, token string, v any) error {
	_, err := openAny(purpose, prefix, token, v)
	return err
}

// openAny reports whether the token was sealed with a previous key.
func openAny(purpose, prefix, token string, v any) (old bool, err error) {
	key, err := derive(purpose)
	if err != nil {
		return false, err
	}
	err = openWith(key, prefix, token, v)
	if err == nil {
		return false, nil
	}
	for _, k := range previousKeys() {
		if openWith(deriveFrom(k, purpose), prefix, token, v) == nil {
			return true, nil
		}
	}
	return false, err
}

func openWith(key []byte, prefix, token string, v any) error {
	raw, ok := strings.CutPrefix(token, prefix)
	if !ok {
		return errors.New("auth: invalid token")
	}
	data, err := b64.DecodeString(raw)
	if err != nil {
		return errors.New("auth: invalid token")
	}
	block, _ := aes.NewCipher(key)
	gcm, _ := cipher.NewGCM(block)
	if len(data) < gcm.NonceSize() {
		return errors.New("auth: invalid token")
	}
	plain, err := gcm.Open(nil, data[:gcm.NonceSize()], data[gcm.NonceSize():], []byte("bluebird-v1"))
	if err != nil {
		return errors.New("auth: invalid token")
	}
	return json.Unmarshal(plain, v)
}

func newSessionID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// ─── Login / logout ──────────────────────────────────────────────────────────

// Options for Login.
type Options struct {
	TTL         time.Duration // default SESSION_TTL or 7 days
	CookieName  string        // default SESSION_COOKIE or "bb_session"
	SessionOnly bool          // omit MaxAge/Expires so the browser deletes the cookie on exit
}

// WithRemember returns Options configuring cookie persistence.
// When remember is false, a browser-session cookie (SessionOnly) is issued.
func WithRemember(remember bool) Options {
	return Options{SessionOnly: !remember}
}

// CookieName returns the session cookie name.
func CookieName() string { return config.Get("SESSION_COOKIE", "bb_session") }

func ttl(o Options) time.Duration {
	if o.TTL > 0 {
		return o.TTL
	}
	return config.Duration("SESSION_TTL", 7*24*time.Hour)
}

// Login creates a session for id and writes the cookie. Returns the token
// (also usable as Bearer).
func Login(w http.ResponseWriter, id Identity, opts ...Options) (string, error) {
	var o Options
	if len(opts) > 0 {
		o = opts[0]
	}
	d := ttl(o)
	now := time.Now()
	id.SessionID = newSessionID()
	id.IssuedAt = issuedAt(id.ID, now)
	id.ExpiresAt = now.Add(d).Unix()
	token, err := Encrypt(id)
	if err != nil {
		return "", err
	}
	name := o.CookieName
	if name == "" {
		name = CookieName()
	}
	ck := &http.Cookie{
		Name:     name,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   config.SecureCookies(),
		SameSite: http.SameSiteLaxMode,
	}
	if !o.SessionOnly {
		ck.MaxAge = int(d.Seconds())
		ck.Expires = now.Add(d)
	}
	http.SetCookie(w, ck)
	return token, nil
}

// Logout revokes the current session and deletes the cookie.
func Logout(w http.ResponseWriter, r *http.Request) {
	if id := Current(r); id != nil && id.SessionID != "" {
		_ = Revoke(id.SessionID, id.Expires())
	}
	http.SetCookie(w, &http.Cookie{Name: CookieName(), Value: "", Path: "/", MaxAge: -1, Expires: time.Unix(0, 0),
		HttpOnly: true, Secure: config.SecureCookies(), SameSite: http.SameSiteLaxMode})
}

// Parse decodes a session token or JWT and checks expiration and revocation.
func Parse(token string) (*Identity, error) {
	var id Identity
	var err error
	if strings.HasPrefix(token, sessionPrefix) {
		err = Decrypt(token, &id)
		// Encrypt also seals values that are not sessions. Login always sets
		// these three fields: anything else is some other token.
		if err == nil && (id.SessionID == "" || id.IssuedAt == 0 || id.ExpiresAt == 0) {
			err = errors.New("auth: not a session token")
		}
	} else {
		var p *Identity
		p, err = VerifyJWT(token)
		if p != nil {
			id = *p
		}
	}
	if err != nil {
		return nil, err
	}
	if err := Check(&id); err != nil {
		return nil, err
	}
	return &id, nil
}

// Check reports whether an identity obtained earlier is still good: not
// expired, logged out nor revoked. Long connections (WebSocket, SSE) call it
// again while they are open; requests are already checked.
func Check(id *Identity) error {
	if id == nil {
		return errors.New("auth: no session")
	}
	if id.ExpiresAt != 0 && time.Now().Unix() > id.ExpiresAt {
		return errors.New("auth: session expired")
	}
	if id.SessionID != "" && IsRevoked(id.SessionID) {
		return errors.New("auth: session revoked")
	}
	// IssuedAt is 0 only in identities that do not come from a token (tests).
	if cut := userCutoff(id.ID); cut != 0 && id.IssuedAt != 0 && id.IssuedAt <= cut {
		return errors.New("auth: session revoked")
	}
	return nil
}

type ctxKey struct{}

type ctxValue struct {
	once sync.Once
	id   *Identity
	r    *http.Request
}

// TokenFromRequest returns the Bearer token or the session cookie.
func TokenFromRequest(r *http.Request) string {
	if h := r.Header.Get("Authorization"); len(h) > 7 && strings.EqualFold(h[:7], "bearer ") {
		return strings.TrimSpace(h[7:])
	}
	if c, err := r.Cookie(CookieName()); err == nil {
		return c.Value
	}
	return ""
}

// Current returns the authenticated identity or nil. The result is cached
// per request when the Middleware is installed.
func Current(r *http.Request) *Identity {
	if r == nil {
		return nil
	}
	if v, ok := r.Context().Value(ctxKey{}).(*ctxValue); ok {
		v.once.Do(func() { v.id = fromRequest(v.r) })
		return v.id
	}
	return fromRequest(r)
}

// FromContext returns the identity loaded by Middleware for a context.
func FromContext(ctx context.Context) *Identity {
	if v, ok := ctx.Value(ctxKey{}).(*ctxValue); ok {
		v.once.Do(func() { v.id = fromRequest(v.r) })
		return v.id
	}
	return nil
}

func fromRequest(r *http.Request) *Identity {
	token := TokenFromRequest(r)
	if token == "" {
		return nil
	}
	id, err := Parse(token)
	if err != nil {
		return nil
	}
	return id
}

// Middleware makes the identity available (lazily decoded once per request).
func Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if existing, ok := r.Context().Value(ctxKey{}).(*ctxValue); ok && existing != nil {
			next.ServeHTTP(w, r)
			return
		}
		v := &ctxValue{r: r}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, v)))
	})
}

// WithIdentity returns a context carrying id (tests, background jobs).
func WithIdentity(ctx context.Context, id *Identity) context.Context {
	v := &ctxValue{id: id}
	v.once.Do(func() {})
	return context.WithValue(ctx, ctxKey{}, v)
}
