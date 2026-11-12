package auth

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/seip25/bluebird-go/config"
	"github.com/seip25/bluebird-go/db"
)

// Store keeps revoked session ids until they expire.
type Store interface {
	Revoke(sid string, expires time.Time) error
	IsRevoked(sid string) bool
}

// MemoryStore keeps revocations in memory (lost on restart).
type MemoryStore struct {
	mu   sync.RWMutex
	sids map[string]int64
}

// NewMemoryStore creates an empty memory store.
func NewMemoryStore() *MemoryStore { return &MemoryStore{sids: map[string]int64{}} }

// Revoke marks sid as revoked.
func (m *MemoryStore) Revoke(sid string, expires time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().Unix()
	for k, exp := range m.sids {
		if exp < now {
			delete(m.sids, k)
		}
	}
	m.sids[sid] = expires.Unix()
	return nil
}

// IsRevoked reports whether sid was revoked.
func (m *MemoryStore) IsRevoked(sid string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	_, ok := m.sids[sid]
	return ok
}

// DBStore persists revocations in the table _bluebird_revoked_sessions and
// keeps a memory copy for fast checks.
type DBStore struct {
	mem  *MemoryStore
	db   *db.DB
	once sync.Once
	ok   bool
}

// NewDBStore creates a store on a connection (nil = db.Default()).
func NewDBStore(d *db.DB) *DBStore { return &DBStore{mem: NewMemoryStore(), db: d} }

func (s *DBStore) init() {
	s.once.Do(func() {
		d := s.db
		if d == nil {
			var err error
			if d, err = db.Get(); err != nil {
				slog.Warn("auth: revocations kept in memory only", "error", err)
				return
			}
			s.db = d
		}
		ctx := context.Background()
		if _, err := d.Exec(ctx, `CREATE TABLE IF NOT EXISTS _bluebird_revoked_sessions (sid VARCHAR(64) PRIMARY KEY, expires_at BIGINT NOT NULL)`); err != nil {
			slog.Warn("auth: revocations kept in memory only", "error", err)
			return
		}
		now := time.Now().Unix()
		_, _ = d.Exec(ctx, `DELETE FROM _bluebird_revoked_sessions WHERE expires_at < ?`, now)
		rows, err := d.Query(ctx, `SELECT sid, expires_at FROM _bluebird_revoked_sessions`)
		if err == nil {
			for _, r := range rows {
				sid, _ := r["sid"].(string)
				exp, _ := r["expires_at"].(int64)
				_ = s.mem.Revoke(sid, time.Unix(exp, 0))
			}
		}
		s.ok = true
	})
}

// Revoke marks sid as revoked.
func (s *DBStore) Revoke(sid string, expires time.Time) error {
	s.init()
	_ = s.mem.Revoke(sid, expires)
	if !s.ok {
		return nil
	}
	_, err := s.db.Exec(context.Background(), `INSERT INTO _bluebird_revoked_sessions (sid, expires_at) VALUES (?, ?)`, sid, expires.Unix())
	if err != nil && db.IsUniqueViolation(err) {
		return nil
	}
	return err
}

// IsRevoked reports whether sid was revoked.
func (s *DBStore) IsRevoked(sid string) bool {
	s.init()
	return s.mem.IsRevoked(sid)
}

var (
	storeMu sync.RWMutex
	store   Store
)

// SetStore replaces the revocation store.
func SetStore(s Store) {
	storeMu.Lock()
	store = s
	storeMu.Unlock()
}

func getStore() Store {
	storeMu.RLock()
	s := store
	storeMu.RUnlock()
	if s != nil {
		return s
	}
	storeMu.Lock()
	defer storeMu.Unlock()
	if store == nil {
		if config.Get("AUTH_REVOCATION", "db") == "memory" {
			store = NewMemoryStore()
		} else {
			store = NewDBStore(nil)
		}
	}
	return store
}

// Revoke invalidates a session id (until its expiration).
func Revoke(sid string, expires time.Time) error {
	if sid == "" {
		return nil
	}
	if expires.IsZero() {
		expires = time.Now().Add(30 * 24 * time.Hour)
	}
	return getStore().Revoke(sid, expires)
}

// RevokeToken revokes the session of a token (cookie value or JWT).
func RevokeToken(token string) error {
	id, err := Parse(token)
	if err != nil {
		return err
	}
	return Revoke(id.SessionID, id.Expires())
}

// IsRevoked reports whether a session id was revoked.
func IsRevoked(sid string) bool { return getStore().IsRevoked(sid) }
