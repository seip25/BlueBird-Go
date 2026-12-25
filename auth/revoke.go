package auth

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"sync"
	"sync/atomic"
	"time"

	"github.com/seip25/bluebird-go/config"
	"github.com/seip25/bluebird-go/db"
)

// Store keeps revoked session ids until they expire.
type Store interface {
	Revoke(sid string, expires time.Time) error
	IsRevoked(sid string) bool
}

// UserStore is implemented by stores that can close every session of a user.
// MemoryStore and DBStore implement it.
type UserStore interface {
	// RevokeUser rejects sessions and tokens of uid issued up to cutoff (unix seconds).
	RevokeUser(uid, cutoff int64) error
	// UserCutoff returns the last cutoff of uid (0 = none).
	UserCutoff(uid int64) int64
}

// MemoryStore keeps revocations in memory (lost on restart).
type MemoryStore struct {
	mu    sync.RWMutex
	sids  map[string]int64
	users map[int64]int64
}

// NewMemoryStore creates an empty memory store.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{sids: map[string]int64{}, users: map[int64]int64{}}
}

// RevokeUser rejects the sessions of uid issued up to cutoff.
func (m *MemoryStore) RevokeUser(uid, cutoff int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.users[uid] = max(m.users[uid], cutoff)
	return nil
}

// UserCutoff returns the last cutoff of uid.
func (m *MemoryStore) UserCutoff(uid int64) int64 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.users[uid]
}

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

// Other processes sharing the database (several instances, a CLI command) see
// a revocation after at most this long.
const revocationRefresh = 10 * time.Second

// The store uses its own connection: inside a db.Tx on SQLite (one writer) a
// revocation would wait for that same transaction. Fail instead of hanging.
const revocationTimeout = 5 * time.Second

// DBStore persists revocations in the database and keeps a memory copy for
// fast checks. The copy is refreshed in the background every few seconds, so
// several processes can share the same revocations.
type DBStore struct {
	mem *MemoryStore

	mu         sync.Mutex
	db         *db.DB
	ready      atomic.Bool
	next       atomic.Int64 // unix nano of the next init retry / refresh
	refreshing atomic.Bool
	warned     bool
}

// NewDBStore creates a store on a connection (nil = db.Default()).
func NewDBStore(d *db.DB) *DBStore { return &DBStore{mem: NewMemoryStore(), db: d} }

// sync makes sure the tables exist and the memory copy is recent. While the
// database is not available it keeps working in memory and tries again later.
func (s *DBStore) sync() {
	if time.Now().UnixNano() < s.next.Load() {
		return
	}
	if s.ready.Load() {
		if s.refreshing.CompareAndSwap(false, true) {
			s.next.Store(time.Now().Add(revocationRefresh).UnixNano())
			go func() {
				defer s.refreshing.Store(false)
				_ = s.load()
			}()
		}
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ready.Load() || time.Now().UnixNano() < s.next.Load() {
		return
	}
	err := s.init()
	s.next.Store(time.Now().Add(revocationRefresh).UnixNano())
	if err != nil {
		if !s.warned {
			s.warned = true
			slog.Warn("auth: revocations kept in memory until the database is available", "error", err)
		}
		return
	}
	s.ready.Store(true)
	// Revocations made while the database was not available.
	s.mem.mu.RLock()
	sids, users := maps.Clone(s.mem.sids), maps.Clone(s.mem.users)
	s.mem.mu.RUnlock()
	for sid, exp := range sids {
		_ = s.saveSession(sid, exp)
	}
	for uid, cutoff := range users {
		_ = s.saveUser(uid, cutoff)
	}
}

func (s *DBStore) init() error {
	if s.db == nil {
		d, err := db.Get()
		if err != nil {
			return err
		}
		s.db = d
	}
	ctx, cancel := context.WithTimeout(context.Background(), revocationTimeout)
	defer cancel()
	for _, ddl := range []string{
		`CREATE TABLE IF NOT EXISTS _bluebird_revoked_sessions (sid VARCHAR(64) PRIMARY KEY, expires_at BIGINT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS _bluebird_revoked_users (user_id BIGINT PRIMARY KEY, cutoff BIGINT NOT NULL)`,
	} {
		if _, err := s.db.Exec(ctx, ddl); err != nil {
			return err
		}
	}
	_, _ = s.db.Exec(ctx, `DELETE FROM _bluebird_revoked_sessions WHERE expires_at < ?`, time.Now().Unix())
	return s.load()
}

func (s *DBStore) load() error {
	ctx := context.Background()
	rows, err := s.db.Query(ctx, `SELECT sid, expires_at FROM _bluebird_revoked_sessions WHERE expires_at >= ?`, time.Now().Unix())
	if err != nil {
		return err
	}
	users, err := s.db.Query(ctx, `SELECT user_id, cutoff FROM _bluebird_revoked_users`)
	if err != nil {
		return err
	}
	s.mem.mu.Lock()
	defer s.mem.mu.Unlock()
	for _, r := range rows {
		sid, _ := r["sid"].(string)
		exp, _ := r["expires_at"].(int64)
		s.mem.sids[sid] = exp
	}
	for _, r := range users {
		uid, _ := r["user_id"].(int64)
		cutoff, _ := r["cutoff"].(int64)
		s.mem.users[uid] = max(s.mem.users[uid], cutoff)
	}
	return nil
}

func (s *DBStore) saveSession(sid string, expires int64) error {
	ctx, cancel := context.WithTimeout(context.Background(), revocationTimeout)
	defer cancel()
	_, err := s.db.Exec(ctx, `INSERT INTO _bluebird_revoked_sessions (sid, expires_at) VALUES (?, ?)`, sid, expires)
	if err != nil && db.IsUniqueViolation(err) {
		return nil
	}
	return err
}

func (s *DBStore) saveUser(uid, cutoff int64) error {
	ctx, cancel := context.WithTimeout(context.Background(), revocationTimeout)
	defer cancel()
	_, err := s.db.Exec(ctx, `INSERT INTO _bluebird_revoked_users (user_id, cutoff) VALUES (?, ?)`, uid, cutoff)
	if err != nil && db.IsUniqueViolation(err) {
		_, err = s.db.Exec(ctx, `UPDATE _bluebird_revoked_users SET cutoff = ? WHERE user_id = ? AND cutoff < ?`, cutoff, uid, cutoff)
	}
	return err
}

// Revoke marks sid as revoked.
func (s *DBStore) Revoke(sid string, expires time.Time) error {
	s.sync()
	_ = s.mem.Revoke(sid, expires)
	if !s.ready.Load() {
		return nil
	}
	return s.saveSession(sid, expires.Unix())
}

// IsRevoked reports whether sid was revoked.
func (s *DBStore) IsRevoked(sid string) bool {
	s.sync()
	return s.mem.IsRevoked(sid)
}

// RevokeUser rejects the sessions of uid issued up to cutoff.
func (s *DBStore) RevokeUser(uid, cutoff int64) error {
	s.sync()
	_ = s.mem.RevokeUser(uid, cutoff)
	if !s.ready.Load() {
		return nil
	}
	return s.saveUser(uid, cutoff)
}

// UserCutoff returns the last cutoff of uid.
func (s *DBStore) UserCutoff(uid int64) int64 {
	s.sync()
	return s.mem.UserCutoff(uid)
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

// RevokeUser closes every session and API token issued to a user until now
// ("close all sessions", after a password change, when an account is disabled
// or its role changes). A Login afterwards works normally: to keep the current
// device open, call Login again right after RevokeUser.
//
// Call it outside of db.Tx. The id is Identity.ID: if you keep several kinds of accounts in different
// tables, two accounts with the same id are revoked together.
func RevokeUser(uid int64) error {
	us, ok := getStore().(UserStore)
	if !ok {
		return errors.New("auth: the revocation store does not implement UserStore")
	}
	return us.RevokeUser(uid, time.Now().Unix())
}

func userCutoff(uid int64) int64 {
	if us, ok := getStore().(UserStore); ok {
		return us.UserCutoff(uid)
	}
	return 0
}

// issuedAt returns the issue time of a new session. Times have a resolution of
// one second: a session created in the same second as RevokeUser moves past
// the cutoff so it is not born revoked.
func issuedAt(uid int64, now time.Time) int64 {
	return max(now.Unix(), userCutoff(uid)+1)
}
