package apikeys

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/seip25/bluebird-go/db"
)

func openTestDB(t *testing.T) *db.DB {
	t.Helper()
	d, err := db.Open(db.Config{Type: "sqlite", File: filepath.Join(t.TempDir(), "test.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d
}

func TestAPIKeysLifecycleAndScopes(t *testing.T) {
	d := openTestDB(t)
	ctx := db.WithDB(context.Background(), d)

	created, err := Create(ctx, CreateOptions{
		Name:      "Orders Service",
		OwnerID:   42,
		Scopes:    []string{"orders:read", "invoices:*"},
		ExpiresIn: time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	if created.Token == "" || created.Key.ID == "" {
		t.Fatalf("expected token and id, got %+v", created)
	}

	// Only SHA-256 hash is stored in DB, never plaintext.
	row, err := d.First(ctx, `SELECT token_hash FROM bb_api_keys WHERE id = ?`, created.Key.ID)
	if err != nil {
		t.Fatal(err)
	}
	if row["token_hash"] == created.Token || row["token_hash"] != HashToken(created.Token) {
		t.Fatalf("expected hashed token in DB")
	}

	// Verify + scope checks via middleware.
	mw := Require("orders:read")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		k := Current(r)
		if k == nil || k.OwnerID != 42 || !k.HasScope("invoices:create") || k.HasScope("users:delete") {
			t.Fatalf("unexpected key in context: %+v", k)
		}
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/orders", nil).WithContext(ctx)
	req.Header.Set("X-API-Key", created.Token)
	rec := httptest.NewRecorder()
	mw.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}

	// Missing scope -> 403.
	mwWrite := Require("orders:write")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	rec403 := httptest.NewRecorder()
	mwWrite.ServeHTTP(rec403, req)
	if rec403.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for missing scope, got %d", rec403.Code)
	}

	// Revoke -> immediate 401.
	if err := Revoke(ctx, created.Key.ID); err != nil {
		t.Fatal(err)
	}
	rec401 := httptest.NewRecorder()
	mw.ServeHTTP(rec401, req)
	if rec401.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 after revocation, got %d", rec401.Code)
	}
}
