package ratelimit

import (
	"context"
	"log/slog"
	"math"
	"sync"
	"time"

	"github.com/seip25/bluebird-go/db"
)

// Shared keeps the counters in the database (table bb_rate_limits) so that
// several processes or servers share the limit, and a restart does not reset
// it. name identifies the limiter: use a different one for each.
//
//	var attempts = ratelimit.New(10, 15*time.Minute).Shared("login")
//
// It costs a few queries per check: meant for logins, codes and other
// sensitive routes, not for every request. d defaults to db.Default(), which is
// resolved on first use. If the database fails, the limit goes on in memory.
func (l *Limiter) Shared(name string, d ...*db.DB) *Limiter {
	s := &sharedStore{name: name}
	if len(d) > 0 {
		s.db = d[0]
	}
	l.shared = s
	return l
}

type sharedStore struct {
	name  string
	db    *db.DB
	mu    sync.Mutex
	ready *db.DB // database where the table exists
	clean time.Time
	noted time.Time
}

const sharedTimeout = 5 * time.Second

func (s *sharedStore) conn(ctx context.Context) (*db.DB, error) {
	d := s.db
	if d == nil {
		var err error
		if d, err = db.FromContext(ctx); err != nil {
			return nil, err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ready == d {
		return d, nil
	}
	// k is a hash, so every database can index it.
	_, err := d.Exec(ctx, `CREATE TABLE IF NOT EXISTS bb_rate_limits (
		k VARCHAR(80) NOT NULL,
		win BIGINT NOT NULL,
		hits INTEGER NOT NULL,
		expires BIGINT NOT NULL,
		PRIMARY KEY (k, win)
	)`)
	if err != nil {
		return nil, err
	}
	s.ready = d
	return d, nil
}

func (s *sharedStore) key(key string) string { return hashKey(s.name + "\x00" + key) }

func (s *sharedStore) allow(l *Limiter, key string, now time.Time) (Result, error) {
	ctx, cancel := context.WithTimeout(context.Background(), sharedTimeout)
	defer cancel()
	d, err := s.conn(ctx)
	if err != nil {
		return Result{}, err
	}
	s.cleanup(ctx, d, now)
	k := s.key(key)
	win := now.UnixNano() / int64(l.window)
	start := time.Unix(0, win*int64(l.window))
	reset := start.Add(l.window)

	rows, err := d.Query(ctx, `SELECT win, hits FROM bb_rate_limits WHERE k = ? AND win >= ?`, k, win-1)
	if err != nil {
		return Result{}, err
	}
	var prev, count int64
	exists := false
	for _, r := range rows {
		hits, _ := r["hits"].(int64)
		if w, _ := r["win"].(int64); w == win {
			count, exists = hits, true
		} else if w == win-1 {
			prev = hits
		}
	}
	elapsed := float64(now.Sub(start)) / float64(l.window)
	// Hits that fit in the current window, given what the previous one weighs.
	allowed := int64(math.Floor(float64(l.max) - float64(prev)*(1-elapsed)))
	res := Result{Limit: l.max, Reset: reset}
	if allowed >= 1 {
		if !exists {
			// Another process may insert it first: then the update below counts.
			if _, err := d.Exec(ctx, insertIgnore(d), k, win, reset.Add(l.window).Unix()); err != nil {
				return Result{}, err
			}
		}
		// The condition is checked by the database: simultaneous requests cannot
		// go over the limit.
		up, err := d.Exec(ctx, `UPDATE bb_rate_limits SET hits = hits + 1 WHERE k = ? AND win = ? AND hits < ?`, k, win, allowed)
		if err != nil {
			return Result{}, err
		}
		if up.RowsAffected == 1 {
			res.Allowed = true
			res.Remaining = int(max(0, allowed-count-1))
			return res, nil
		}
	}
	res.RetryAfter = max(time.Until(reset), time.Second)
	return res, nil
}

func insertIgnore(d *db.DB) string {
	switch d.Dialect() {
	case db.MySQL:
		return `INSERT IGNORE INTO bb_rate_limits (k, win, hits, expires) VALUES (?, ?, 0, ?)`
	default:
		return `INSERT INTO bb_rate_limits (k, win, hits, expires) VALUES (?, ?, 0, ?) ON CONFLICT DO NOTHING`
	}
}

func (s *sharedStore) reset(key string) error {
	ctx, cancel := context.WithTimeout(context.Background(), sharedTimeout)
	defer cancel()
	d, err := s.conn(ctx)
	if err != nil {
		return err
	}
	_, err = d.Exec(ctx, `DELETE FROM bb_rate_limits WHERE k = ?`, s.key(key))
	return err
}

func (s *sharedStore) cleanup(ctx context.Context, d *db.DB, now time.Time) {
	s.mu.Lock()
	due := now.After(s.clean)
	if due {
		s.clean = now.Add(10 * time.Minute)
	}
	s.mu.Unlock()
	if due {
		_, _ = d.Exec(ctx, `DELETE FROM bb_rate_limits WHERE expires < ?`, now.Unix())
	}
}

func (s *sharedStore) warn(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if time.Since(s.noted) > time.Minute {
		s.noted = time.Now()
		slog.Warn("ratelimit: the shared counters are not available, limiting per process", "limiter", s.name, "error", err)
	}
}
