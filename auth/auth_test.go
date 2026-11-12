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
