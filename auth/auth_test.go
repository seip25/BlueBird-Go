package auth

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func setup(t *testing.T) {
	t.Setenv("APP_KEY", strings.Repeat("x", 40))
	t.Setenv("JWT_SECRET", "")
	SetStore(NewMemoryStore())
}

func TestSessionRoundTrip(t *testing.T) {
	setup(t)
	rec := httptest.NewRecorder()
	token, err := Login(rec, Identity{ID: 3, Role: "admin", Permissions: []string{"users.*"}})
	if err != nil {
		t.Fatal(err)
	}
	cookie := rec.Result().Cookies()[0]
	if !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode || cookie.Value != token {
		t.Fatalf("cookie flags: %+v", cookie)
	}
	req := httptest.NewRequest("GET", "/", nil)
	req.AddCookie(cookie)
	id := Current(req)
	if id == nil || id.ID != 3 || !id.HasRole("admin") || !id.Can("users.edit") || id.Can("posts.edit") {
		t.Fatalf("identity: %+v", id)
	}
	// Tampering is rejected.
	bad := token[:len(token)-3] + "AAA"
	if _, err := Parse(bad); err == nil {
		t.Fatal("tampered token accepted")
	}
	if err := Revoke(id.SessionID, id.Expires()); err != nil {
		t.Fatal(err)
	}
	if Current(req) != nil {
		t.Fatal("revoked session accepted")
	}
}

func TestJWT(t *testing.T) {
	setup(t)
	tok, err := IssueToken(Identity{ID: 9, Email: "a@b.c"}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	id, err := VerifyJWT(tok)
	if err != nil || id.ID != 9 || id.Email != "a@b.c" {
		t.Fatalf("verify: %+v %v", id, err)
	}
	parts := strings.Split(tok, ".")
	none := b64.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`)) + "." + parts[1] + "."
	if _, err := ParseJWT(none); err == nil {
		t.Fatal("alg none accepted")
	}
	expired, _ := IssueToken(Identity{ID: 1}, time.Millisecond)
	time.Sleep(1100 * time.Millisecond)
	if _, err := ParseJWT(expired); err == nil {
		t.Fatal("expired token accepted")
	}
}

func TestGuards(t *testing.T) {
	setup(t)
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	rec := httptest.NewRecorder()
	Required()(ok).ServeHTTP(rec, httptest.NewRequest("GET", "/dashboard?x=1", nil))
	if rec.Code != 303 || rec.Header().Get("Location") != "/login?from=%2Fdashboard%3Fx%3D1" {
		t.Fatalf("required redirect: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	rec = httptest.NewRecorder()
	Required()(ok).ServeHTTP(rec, httptest.NewRequest("GET", "/api/x", nil))
	if rec.Code != 401 {
		t.Fatalf("api 401: %d", rec.Code)
	}
	tok, _ := IssueToken(Identity{ID: 1, Role: "user"}, time.Minute)
	req := httptest.NewRequest("GET", "/admin", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	rec = httptest.NewRecorder()
	Role("admin")(ok).ServeHTTP(rec, req)
	if rec.Code != 403 {
		t.Fatalf("role 403: %d", rec.Code)
	}
}

func TestSessionOnlyAndWithRemember(t *testing.T) {
	setup(t)

	// WithRemember(false) issues a browser-session cookie (no Max-Age or Expires).
	rec := httptest.NewRecorder()
	tok, err := Login(rec, Identity{ID: 7, Email: "tmp@b.c"}, WithRemember(false))
	if err != nil {
		t.Fatal(err)
	}
	ck := rec.Result().Cookies()[0]
	if ck.MaxAge != 0 || !ck.Expires.IsZero() {
		t.Fatalf("SessionOnly cookie should omit MaxAge and Expires, got MaxAge=%d Expires=%v", ck.MaxAge, ck.Expires)
	}
	// Token itself is still valid and carries TTL expiration server-side.
	id, err := Parse(tok)
	if err != nil || id.ID != 7 || id.Expires().Before(time.Now()) {
		t.Fatalf("parsed SessionOnly identity invalid: %+v %v", id, err)
	}

	// WithRemember(true) persists cookie with MaxAge > 0.
	rec2 := httptest.NewRecorder()
	if _, err := Login(rec2, Identity{ID: 7}, WithRemember(true)); err != nil {
		t.Fatal(err)
	}
	ck2 := rec2.Result().Cookies()[0]
	if ck2.MaxAge <= 0 || ck2.Expires.IsZero() {
		t.Fatalf("Remember(true) should set MaxAge and Expires, got MaxAge=%d Expires=%v", ck2.MaxAge, ck2.Expires)
	}
}

func TestLoopbackMiddlewareAndMiddlewarePreserve(t *testing.T) {
	setup(t)
	t.Setenv("APP_ENV", "production")
	t.Setenv("APP_DEBUG", "false")
	t.Setenv("DESKTOP_MODE", "true")

	resolve := func(r *http.Request) (*Identity, error) {
		return &Identity{ID: 42, Name: "DesktopOwner", Role: "admin"}, nil
	}

	var got *Identity
	checkHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = Current(r)
		w.WriteHeader(http.StatusOK)
	})

	// Run Middleware inside LoopbackMiddleware AND LoopbackMiddleware inside Middleware.
	h := Middleware(LoopbackMiddleware(resolve)(checkHandler))
	hBefore := LoopbackMiddleware(resolve)(Middleware(checkHandler))

	// Direct IPv4 loopback in DESKTOP_MODE authenticates automatically.
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "127.0.0.1:54321"
	got = nil
	h.ServeHTTP(httptest.NewRecorder(), req)
	if got == nil || got.ID != 42 {
		t.Fatalf("expected loopback identity 42, got %+v", got)
	}

	// Ordering before Middleware also preserves identity.
	got = nil
	hBefore.ServeHTTP(httptest.NewRecorder(), req)
	if got == nil || got.ID != 42 {
		t.Fatalf("expected loopback identity 42 before Middleware, got %+v", got)
	}

	// IPv6 loopback [::1]:port works too.
	req6 := httptest.NewRequest(http.MethodGet, "/", nil)
	req6.RemoteAddr = "[::1]:12345"
	got = nil
	h.ServeHTTP(httptest.NewRecorder(), req6)
	if got == nil || got.ID != 42 {
		t.Fatalf("expected ::1 loopback identity 42, got %+v", got)
	}

	// Proxy headers block loopback auto-auth by default.
	reqProxied := httptest.NewRequest(http.MethodGet, "/", nil)
	reqProxied.RemoteAddr = "127.0.0.1:1234"
	reqProxied.Header.Set("X-Forwarded-For", "203.0.113.5")
	got = nil
	h.ServeHTTP(httptest.NewRecorder(), reqProxied)
	if got != nil {
		t.Fatalf("proxied loopback request must not auto-auth, got %+v", got)
	}

	// Non-loopback LAN client (e.g. mobile QR access) must not auto-auth.
	reqLAN := httptest.NewRequest(http.MethodGet, "/", nil)
	reqLAN.RemoteAddr = "192.168.1.25:5555"
	got = nil
	h.ServeHTTP(httptest.NewRecorder(), reqLAN)
	if got != nil {
		t.Fatalf("LAN client must not auto-auth, got %+v", got)
	}

	// Existing session identity is preserved rather than overwritten.
	tok, err := IssueToken(Identity{ID: 99, Role: "cashier"}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	reqExisting := httptest.NewRequest(http.MethodGet, "/", nil)
	reqExisting.RemoteAddr = "127.0.0.1:54321"
	reqExisting.Header.Set("Authorization", "Bearer "+tok)
	got = nil
	h.ServeHTTP(httptest.NewRecorder(), reqExisting)
	if got == nil || got.ID != 99 {
		t.Fatalf("expected existing session 99 preserved, got %+v", got)
	}

	// Non-desktop production refuses loopback auto-auth by default.
	t.Setenv("DESKTOP_MODE", "false")
	got = nil
	h.ServeHTTP(httptest.NewRecorder(), req)
	if got != nil {
		t.Fatalf("production non-desktop must not auto-auth by default, got %+v", got)
	}
}
