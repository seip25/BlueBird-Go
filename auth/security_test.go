package auth

import (
	"context"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/seip25/bluebird-go/config"
	"github.com/seip25/bluebird-go/db"
)

func setKey(t *testing.T) {
	t.Helper()
	config.Set("APP_KEY", "0123456789abcdef0123456789abcdef")
	SetStore(NewMemoryStore())
	t.Cleanup(func() { config.Unset("APP_KEY"); SetStore(nil) })
}

func TestOtherTokensAreNotSessions(t *testing.T) {
	setKey(t)
	type pending struct {
		UID int64 `json:"uid"`
		Exp int64 `json:"exp"`
	}
	v := pending{UID: 1, Exp: time.Now().Add(time.Hour).Unix()}
	old, _ := Encrypt(v)
	if id, err := Parse(old); err == nil {
		t.Fatalf("a 2FA pending token was accepted as session: %+v", id)
	}
	tok, err := EncryptFor("password-reset", v)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Parse(tok); err == nil {
		t.Fatal("a purpose token was accepted as session")
	}
	var got pending
	if DecryptFor("2fa-pending", tok, &got) == nil || Decrypt(tok, &got) == nil {
		t.Fatal("the token opens with another purpose")
	}
	if err := DecryptFor("password-reset", tok, &got); err != nil || got != v {
		t.Fatalf("round trip: %+v %v", got, err)
	}
	if _, err := Parse(must(Login(httptest.NewRecorder(), Identity{ID: 1}))); err != nil {
		t.Fatalf("real session rejected: %v", err)
	}
}

func must(s string, err error) string {
	if err != nil {
		panic(err)
	}
	return s
}

func TestRevokeUser(t *testing.T) {
	setKey(t)
	a := must(Login(httptest.NewRecorder(), Identity{ID: 1}))
	api := must(IssueToken(Identity{ID: 1}, time.Hour))
	other := must(Login(httptest.NewRecorder(), Identity{ID: 2}))
	if err := RevokeUser(1); err != nil {
		t.Fatal(err)
	}
	for _, tok := range []string{a, api} {
		if _, err := Parse(tok); err == nil {
			t.Fatal("session still valid after RevokeUser")
		}
	}
	if _, err := Parse(other); err != nil {
		t.Fatalf("another user was revoked: %v", err)
	}
	if _, err := Parse(must(Login(httptest.NewRecorder(), Identity{ID: 1}))); err != nil {
		t.Fatalf("login in the same second as RevokeUser: %v", err)
	}
}

func TestDBStoreIsSharedBetweenProcesses(t *testing.T) {
	d, err := db.Open(db.Config{Type: db.SQLite, File: filepath.Join(t.TempDir(), "a.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	one, two := NewDBStore(d), NewDBStore(d)
	exp := time.Now().Add(time.Hour)
	two.IsRevoked("x") // loaded before the revocation
	if err := one.Revoke("sid", exp); err != nil {
		t.Fatal(err)
	}
	if err := one.RevokeUser(5, 100); err != nil {
		t.Fatal(err)
	}
	if err := one.RevokeUser(5, 200); err != nil {
		t.Fatal(err)
	}
	if err := two.load(); err != nil {
		t.Fatal(err)
	}
	if !two.IsRevoked("sid") || two.UserCutoff(5) != 200 {
		t.Fatalf("not shared: %v %d", two.IsRevoked("sid"), two.UserCutoff(5))
	}
	if n := 0; d.Value(context.Background(), &n, `SELECT COUNT(*) FROM _bluebird_revoked_users`) != nil || n != 1 {
		t.Fatalf("rows = %d", n)
	}
}
