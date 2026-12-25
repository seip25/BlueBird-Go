// Package apikeys provides scoped API keys backed by SQLite/SQL.
// Plaintext tokens are returned once on creation; only SHA-256 hashes are
// stored in the database. Supports expiration, instant revocation, and
// scope-checking middleware (`apikeys.Require("orders:read")`).
package apikeys

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/seip25/bluebird-go/db"
)

// ErrInvalidKey is returned when a key is missing, unknown, expired, or revoked.
var ErrInvalidKey = errors.New("apikeys: invalid or expired API key")

// Key represents a persisted API key (without the plaintext secret).
type Key struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Prefix     string     `json:"prefix"`
	OwnerID    int64      `json:"owner_id,omitempty"`
	Scopes     []string   `json:"scopes"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
	RevokedAt  *time.Time `json:"revoked_at,omitempty"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
}

// HasScope reports whether the key grants the requested scope.
// "*" grants everything and "orders:*" grants "orders:read", "orders:write", etc.
func (k *Key) HasScope(scope string) bool {
	if k == nil {
		return false
	}
	if scope == "" {
		return true
	}
	for _, s := range k.Scopes {
		if s == "*" || s == scope {
			return true
		}
		if strings.HasSuffix(s, ":*") && strings.HasPrefix(scope, strings.TrimSuffix(s, "*")) {
			return true
		}
		if strings.HasSuffix(s, ".*") && strings.HasPrefix(scope, strings.TrimSuffix(s, "*")) {
			return true
		}
	}
	return false
}

// CreateOptions configure Create.
type CreateOptions struct {
	Name      string
	OwnerID   int64
	Scopes    []string
	ExpiresIn time.Duration // 0 = never expires
	Prefix    string        // default "bbk_"
	DB        *db.DB        // default db.Default()
}

// Created wraps the newly generated Key and the one-time plaintext Token.
type Created struct {
	Key   Key    `json:"key"`
	Token string `json:"token"`
}

var ensuredDBs sync.Map

func getDB(ctx context.Context, explicit *db.DB) (*db.DB, error) {
	if explicit != nil {
		return explicit, nil
	}
	if d := db.ContextDB(ctx); d != nil {
		return d, nil
	}
	if db.IsOpen() {
		return db.Default(), nil
	}
	return nil, errors.New("apikeys: database not initialized")
}

// EnsureTable creates the bb_api_keys table if it does not exist.
func EnsureTable(ctx context.Context, d *db.DB) error {
	if d == nil {
		return errors.New("apikeys: nil database")
	}
	if _, ok := ensuredDBs.Load(d); ok {
		return nil
	}
	// VARCHAR: MySQL can neither index TEXT columns nor give them a default.
	ddl := `CREATE TABLE IF NOT EXISTS bb_api_keys (
		id VARCHAR(64) PRIMARY KEY,
		name VARCHAR(255) NOT NULL,
		prefix VARCHAR(64) NOT NULL,
		token_hash VARCHAR(128) NOT NULL UNIQUE,
		owner_id BIGINT NOT NULL DEFAULT 0,
		scopes VARCHAR(2048) NOT NULL DEFAULT '[]',
		expires_at VARCHAR(40) NOT NULL DEFAULT '',
		revoked_at VARCHAR(40) NOT NULL DEFAULT '',
		last_used_at VARCHAR(40) NOT NULL DEFAULT '',
		created_at VARCHAR(40) NOT NULL
	)`
	if _, err := d.Exec(ctx, ddl); err != nil {
		return err
	}
	ensuredDBs.Store(d, true)
	return nil
}

// HashToken returns the lowercase hex SHA-256 digest of a raw API token.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// Create generates a new API key, persists only its SHA-256 hash, and returns
// the plaintext token once.
func Create(ctx context.Context, opts CreateOptions) (*Created, error) {
	d, err := getDB(ctx, opts.DB)
	if err != nil {
		return nil, err
	}
	if err := EnsureTable(ctx, d); err != nil {
		return nil, err
	}
	prefix := opts.Prefix
	if prefix == "" {
		prefix = "bbk_"
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return nil, err
	}
	idBytes := make([]byte, 8)
	_, _ = rand.Read(idBytes)
	id := hex.EncodeToString(idBytes)
	secretPart := base64.RawURLEncoding.EncodeToString(raw)
	token := prefix + secretPart
	visiblePrefix := token
	if len(visiblePrefix) > len(prefix)+8 {
		visiblePrefix = visiblePrefix[:len(prefix)+8]
	}

	now := time.Now().UTC()
	var expPtr *time.Time
	expStr := ""
	if opts.ExpiresIn > 0 {
		t := now.Add(opts.ExpiresIn)
		expPtr = &t
		expStr = t.Format(time.RFC3339)
	}
	scopes := opts.Scopes
	if scopes == nil {
		scopes = []string{}
	}
	scopesJSON, _ := json.Marshal(scopes)

	_, err = d.Exec(ctx,
		`INSERT INTO bb_api_keys (id, name, prefix, token_hash, owner_id, scopes, expires_at, revoked_at, last_used_at, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, '', '', ?)`,
		id, opts.Name, visiblePrefix, HashToken(token), opts.OwnerID, string(scopesJSON), expStr, now.Format(time.RFC3339))
	if err != nil {
		return nil, err
	}
	return &Created{
		Key: Key{
			ID:        id,
			Name:      opts.Name,
			Prefix:    visiblePrefix,
			OwnerID:   opts.OwnerID,
			Scopes:    scopes,
			ExpiresAt: expPtr,
			CreatedAt: now,
		},
		Token: token,
	}, nil
}

const lastUsedPrecision = time.Minute

// Verify checks a plaintext token against the database, rejecting expired or
// revoked keys and updating last_used_at.
func Verify(ctx context.Context, token string, explicitDB ...*db.DB) (*Key, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, ErrInvalidKey
	}
	var ex *db.DB
	if len(explicitDB) > 0 {
		ex = explicitDB[0]
	}
	d, err := getDB(ctx, ex)
	if err != nil {
		return nil, err
	}
	if err := EnsureTable(ctx, d); err != nil {
		return nil, err
	}
	row, err := d.First(ctx,
		`SELECT id, name, prefix, owner_id, scopes, expires_at, revoked_at, last_used_at, created_at
		 FROM bb_api_keys WHERE token_hash = ?`, HashToken(token))
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			return nil, ErrInvalidKey
		}
		return nil, err
	}
	k := rowToKey(row)
	if k.RevokedAt != nil {
		return nil, ErrInvalidKey
	}
	if k.ExpiresAt != nil && time.Now().UTC().After(*k.ExpiresAt) {
		return nil, ErrInvalidKey
	}
	now := time.Now().UTC()
	if k.LastUsedAt == nil || now.Sub(*k.LastUsedAt) >= lastUsedPrecision { // not one write per request
		_, _ = d.Exec(ctx, `UPDATE bb_api_keys SET last_used_at = ? WHERE id = ?`, now.Format(time.RFC3339), k.ID)
		k.LastUsedAt = &now
	}
	return &k, nil
}

// Revoke immediately revokes an API key by its ID.
func Revoke(ctx context.Context, id string, explicitDB ...*db.DB) error {
	var ex *db.DB
	if len(explicitDB) > 0 {
		ex = explicitDB[0]
	}
	d, err := getDB(ctx, ex)
	if err != nil {
		return err
	}
	if err := EnsureTable(ctx, d); err != nil {
		return err
	}
	_, err = d.Exec(ctx, `UPDATE bb_api_keys SET revoked_at = ? WHERE id = ?`, time.Now().UTC().Format(time.RFC3339), id)
	return err
}

// List returns API keys (optionally filtered by ownerID when > 0).
func List(ctx context.Context, ownerID int64, explicitDB ...*db.DB) ([]Key, error) {
	var ex *db.DB
	if len(explicitDB) > 0 {
		ex = explicitDB[0]
	}
	d, err := getDB(ctx, ex)
	if err != nil {
		return nil, err
	}
	if err := EnsureTable(ctx, d); err != nil {
		return nil, err
	}
	var rows []map[string]any
	if ownerID > 0 {
		rows, err = d.Query(ctx, `SELECT id, name, prefix, owner_id, scopes, expires_at, revoked_at, last_used_at, created_at FROM bb_api_keys WHERE owner_id = ? ORDER BY created_at DESC`, ownerID)
	} else {
		rows, err = d.Query(ctx, `SELECT id, name, prefix, owner_id, scopes, expires_at, revoked_at, last_used_at, created_at FROM bb_api_keys ORDER BY created_at DESC`)
	}
	if err != nil {
		return nil, err
	}
	out := make([]Key, 0, len(rows))
	for _, r := range rows {
		out = append(out, rowToKey(r))
	}
	return out, nil
}

type ctxKey struct{}

// Current returns the verified API Key from the request context (nil if none).
func Current(r *http.Request) *Key {
	if r == nil {
		return nil
	}
	k, _ := r.Context().Value(ctxKey{}).(*Key)
	return k
}

// FromRequest extracts an API key from X-API-Key or Authorization: Bearer <token>.
func FromRequest(r *http.Request) string {
	if k := strings.TrimSpace(r.Header.Get("X-API-Key")); k != "" {
		return k
	}
	if authz := r.Header.Get("Authorization"); len(authz) > 7 && strings.EqualFold(authz[:7], "bearer ") {
		return strings.TrimSpace(authz[7:])
	}
	return ""
}

// Require returns a middleware enforcing a valid API key carrying all required scopes.
func Require(scopes ...string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			tok := FromRequest(r)
			key, err := Verify(r.Context(), tok)
			if err != nil {
				writeJSONError(w, http.StatusUnauthorized, "invalid or missing API key")
				return
			}
			for _, sc := range scopes {
				if !key.HasScope(sc) {
					writeJSONError(w, http.StatusForbidden, "missing required scope: "+sc)
					return
				}
			}
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, key)))
		})
	}
}

func writeJSONError(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "message": msg})
}

func rowToKey(row map[string]any) Key {
	var scopes []string
	_ = json.Unmarshal([]byte(fmt.Sprint(row["scopes"])), &scopes)
	parseTime := func(v any) *time.Time {
		s := strings.TrimSpace(fmt.Sprint(v))
		if s == "" || s == "<nil>" {
			return nil
		}
		if t, err := time.Parse(time.RFC3339, s); err == nil {
			return &t
		}
		return nil
	}
	k := Key{
		ID:         fmt.Sprint(row["id"]),
		Name:       fmt.Sprint(row["name"]),
		Prefix:     fmt.Sprint(row["prefix"]),
		Scopes:     scopes,
		ExpiresAt:  parseTime(row["expires_at"]),
		RevokedAt:  parseTime(row["revoked_at"]),
		LastUsedAt: parseTime(row["last_used_at"]),
	}
	if t := parseTime(row["created_at"]); t != nil {
		k.CreatedAt = *t
	}
	switch v := row["owner_id"].(type) {
	case int64:
		k.OwnerID = v
	case int:
		k.OwnerID = int64(v)
	case float64:
		k.OwnerID = int64(v)
	}
	return k
}
