// Package jobs provides a persistent SQL-backed background job queue with
// goroutine workers, delayed scheduling, exponential backoff retries, and
// panic recovery—running inside the single BlueBird binary with zero external
// brokers.
package jobs

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/seip25/bluebird-go/db"
)

// Job statuses.
const (
	StatusPending = "pending"
	StatusRunning = "running"
	StatusDone    = "done"
	StatusFailed  = "failed"
)

// ErrUnknownJob is returned when a dequeued job has no registered handler.
var ErrUnknownJob = errors.New("jobs: no handler registered for job")

// HandlerFunc processes a single job payload (JSON bytes).
type HandlerFunc func(ctx context.Context, payload []byte) error

// Job represents a persisted background job.
type Job struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Payload     string    `json:"payload"`
	Status      string    `json:"status"`
	Attempts    int       `json:"attempts"`
	MaxAttempts int       `json:"max_attempts"`
	RunAt       time.Time `json:"run_at"`
	LastError   string    `json:"last_error,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// Stats summarizes job counts by status.
type Stats struct {
	Pending int64 `json:"pending"`
	Running int64 `json:"running"`
	Done    int64 `json:"done"`
	Failed  int64 `json:"failed"`
	Total   int64 `json:"total"`
}

// Options configures a Queue.
type Options struct {
	// Workers is the number of concurrent worker goroutines (default 2).
	Workers int
	// PollInterval controls how often idle workers check for due jobs (default 500ms).
	PollInterval time.Duration
	// BaseBackoff is the initial retry delay (default 5s; doubles each attempt).
	BaseBackoff time.Duration
	// MaxBackoff caps exponential retry delay (default 15m).
	MaxBackoff time.Duration
	// DefaultMaxAttempts sets default retries when not overridden per job (default 3).
	DefaultMaxAttempts int
	// Logger receives worker diagnostics (default slog.Default()).
	Logger *slog.Logger
}

// EnqueueOption customizes an enqueued job.
type EnqueueOption func(*enqueueConfig)

type enqueueConfig struct {
	runAt       time.Time
	maxAttempts int
}

// WithDelay schedules a job to run after d.
func WithDelay(d time.Duration) EnqueueOption {
	return func(c *enqueueConfig) {
		c.runAt = time.Now().Add(d)
	}
}

// WithRunAt schedules a job to run at t.
func WithRunAt(t time.Time) EnqueueOption {
	return func(c *enqueueConfig) {
		c.runAt = t
	}
}

// WithMaxAttempts overrides the maximum attempt count for this job.
func WithMaxAttempts(n int) EnqueueOption {
	return func(c *enqueueConfig) {
		if n > 0 {
			c.maxAttempts = n
		}
	}
}

// Queue manages persistent jobs and worker goroutines.
type Queue struct {
	db   *db.DB
	opts Options

	mu       sync.RWMutex
	handlers map[string]HandlerFunc

	schemaMu sync.Mutex
	ready    bool

	claimMu sync.Mutex
	wg      sync.WaitGroup
	wake    chan struct{}
}

// New creates a persistent Queue backed by d (if nil, resolves from context/db.Default()).
func New(d *db.DB, opts ...Options) *Queue {
	var o Options
	if len(opts) > 0 {
		o = opts[0]
	}
	if o.Workers <= 0 {
		o.Workers = 2
	}
	if o.PollInterval <= 0 {
		o.PollInterval = 500 * time.Millisecond
	}
	if o.BaseBackoff <= 0 {
		o.BaseBackoff = 5 * time.Second
	}
	if o.MaxBackoff <= 0 {
		o.MaxBackoff = 15 * time.Minute
	}
	if o.DefaultMaxAttempts <= 0 {
		o.DefaultMaxAttempts = 3
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	return &Queue{
		db:       d,
		opts:     o,
		handlers: map[string]HandlerFunc{},
		wake:     make(chan struct{}, 1),
	}
}

func (q *Queue) conn(ctx context.Context) (*db.DB, error) {
	if q.db != nil {
		return q.db, nil
	}
	return db.FromContext(ctx)
}

// EnsureSchema creates the bb_jobs table and index if they do not exist.
func (q *Queue) EnsureSchema(ctx context.Context) error {
	q.schemaMu.Lock()
	defer q.schemaMu.Unlock()
	if q.ready {
		return nil
	}
	d, err := q.conn(ctx)
	if err != nil {
		return err
	}
	const ddl = `CREATE TABLE IF NOT EXISTS bb_jobs (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		payload TEXT NOT NULL,
		status TEXT NOT NULL DEFAULT 'pending',
		attempts INTEGER NOT NULL DEFAULT 0,
		max_attempts INTEGER NOT NULL DEFAULT 3,
		run_at BIGINT NOT NULL,
		last_error TEXT NOT NULL DEFAULT '',
		created_at BIGINT NOT NULL,
		updated_at BIGINT NOT NULL
	)`
	if _, err := d.Exec(ctx, ddl); err != nil {
		return fmt.Errorf("jobs: create table: %w", err)
	}
	_, _ = d.Exec(ctx, `CREATE INDEX IF NOT EXISTS idx_bb_jobs_due ON bb_jobs (status, run_at)`)
	q.ready = true
	return nil
}

// Register binds a job name to a handler function.
func (q *Queue) Register(name string, fn HandlerFunc) {
	q.mu.Lock()
	q.handlers[name] = fn
	q.mu.Unlock()
}

// RegisterJSON registers a typed JSON handler for a job name.
func RegisterJSON[T any](q *Queue, name string, fn func(ctx context.Context, payload T) error) {
	q.Register(name, func(ctx context.Context, raw []byte) error {
		var v T
		if len(raw) > 0 && string(raw) != "null" {
			if err := json.Unmarshal(raw, &v); err != nil {
				return fmt.Errorf("jobs: decode %s payload: %w", name, err)
			}
		}
		return fn(ctx, v)
	})
}

// Enqueue persists a new job and wakes idle workers.
func (q *Queue) Enqueue(ctx context.Context, name string, payload any, opts ...EnqueueOption) (string, error) {
	if name == "" {
		return "", errors.New("jobs: job name is required")
	}
	if err := q.EnsureSchema(ctx); err != nil {
		return "", err
	}
	d, err := q.conn(ctx)
	if err != nil {
		return "", err
	}
	now := time.Now()
	cfg := enqueueConfig{
		runAt:       now,
		maxAttempts: q.opts.DefaultMaxAttempts,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	var raw string
	switch v := payload.(type) {
	case nil:
		raw = "{}"
	case []byte:
		raw = string(v)
	case json.RawMessage:
		raw = string(v)
	case string:
		raw = v
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return "", fmt.Errorf("jobs: marshal payload: %w", err)
		}
		raw = string(b)
	}

	id := newJobID()
	nowMs := now.UnixMilli()
	runMs := cfg.runAt.UnixMilli()
	_, err = d.Exec(ctx,
		`INSERT INTO bb_jobs (id, name, payload, status, attempts, max_attempts, run_at, last_error, created_at, updated_at)
		 VALUES (?, ?, ?, ?, 0, ?, ?, '', ?, ?)`,
		id, name, raw, StatusPending, cfg.maxAttempts, runMs, nowMs, nowMs,
	)
	if err != nil {
		return "", fmt.Errorf("jobs: enqueue: %w", err)
	}
	q.notify()
	return id, nil
}

// EnqueueIn schedules a job to run after delay.
func (q *Queue) EnqueueIn(ctx context.Context, delay time.Duration, name string, payload any, opts ...EnqueueOption) (string, error) {
	all := append([]EnqueueOption{WithDelay(delay)}, opts...)
	return q.Enqueue(ctx, name, payload, all...)
}

func (q *Queue) notify() {
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

// Start launches the configured worker goroutines until ctx is canceled.
// Call Wait() during shutdown to wait for in-flight jobs to complete.
func (q *Queue) Start(ctx context.Context) {
	_ = q.EnsureSchema(ctx)
	for i := 0; i < q.opts.Workers; i++ {
		q.wg.Add(1)
		go q.worker(ctx, i+1)
	}
}

// Wait blocks until all worker goroutines launched by Start have exited.
func (q *Queue) Wait() {
	q.wg.Wait()
}

func (q *Queue) worker(ctx context.Context, id int) {
	defer q.wg.Done()
	ticker := time.NewTicker(q.opts.PollInterval)
	defer ticker.Stop()

	for {
		if ctx.Err() != nil {
			return
		}
		processed, err := q.ProcessOne(ctx)
		if err != nil && ctx.Err() == nil {
			q.opts.Logger.Error("jobs: worker error", "worker", id, "error", err)
		}
		if processed {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-q.wake:
		case <-ticker.C:
		}
	}
}

// ProcessOne claims and executes the next due pending job, if any.
// Returns (true, nil) if a job was claimed and processed (whether it succeeded or failed),
// or (false, nil) if no due job was available.
func (q *Queue) ProcessOne(ctx context.Context) (bool, error) {
	if err := q.EnsureSchema(ctx); err != nil {
		return false, err
	}
	job, err := q.claimNext(ctx)
	if err != nil || job == nil {
		return false, err
	}
	q.execute(ctx, job)
	return true, nil
}

func (q *Queue) claimNext(ctx context.Context) (*Job, error) {
	q.claimMu.Lock()
	defer q.claimMu.Unlock()

	d, err := q.conn(ctx)
	if err != nil {
		return nil, err
	}
	nowMs := time.Now().UnixMilli()
	rows, err := d.Query(ctx,
		`SELECT id, name, payload, status, attempts, max_attempts, run_at, last_error, created_at, updated_at
		 FROM bb_jobs
		 WHERE status = ? AND run_at <= ?
		 ORDER BY run_at ASC, created_at ASC
		 LIMIT 1`,
		StatusPending, nowMs,
	)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	j := rowToJob(rows[0])
	res, err := d.Exec(ctx,
		`UPDATE bb_jobs SET status = ?, attempts = attempts + 1, updated_at = ?
		 WHERE id = ? AND status = ?`,
		StatusRunning, nowMs, j.ID, StatusPending,
	)
	if err != nil {
		return nil, err
	}
	if res.RowsAffected == 0 {
		return nil, nil
	}
	j.Status = StatusRunning
	j.Attempts++
	return j, nil
}

func (q *Queue) execute(ctx context.Context, j *Job) {
	q.mu.RLock()
	fn := q.handlers[j.Name]
	q.mu.RUnlock()

	var runErr error
	if fn == nil {
		runErr = fmt.Errorf("%w: %s", ErrUnknownJob, j.Name)
	} else {
		func() {
			defer func() {
				if p := recover(); p != nil {
					runErr = fmt.Errorf("panic: %v", p)
				}
			}()
			runErr = fn(ctx, []byte(j.Payload))
		}()
	}

	d, err := q.conn(ctx)
	if err != nil {
		return
	}
	// Use background context for status persistence so graceful cancellation doesn't strand a completed job.
	saveCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	nowMs := time.Now().UnixMilli()

	if runErr == nil {
		_, _ = d.Exec(saveCtx,
			`UPDATE bb_jobs SET status = ?, last_error = '', updated_at = ? WHERE id = ?`,
			StatusDone, nowMs, j.ID,
		)
		return
	}

	errMsg := runErr.Error()
	if len(errMsg) > 2000 {
		errMsg = errMsg[:2000]
	}

	if j.Attempts < j.MaxAttempts && !errors.Is(runErr, ErrUnknownJob) {
		backoff := q.backoffFor(j.Attempts)
		nextRun := time.Now().Add(backoff).UnixMilli()
		_, _ = d.Exec(saveCtx,
			`UPDATE bb_jobs SET status = ?, run_at = ?, last_error = ?, updated_at = ? WHERE id = ?`,
			StatusPending, nextRun, errMsg, nowMs, j.ID,
		)
		q.opts.Logger.Warn("jobs: job failed, retrying", "id", j.ID, "name", j.Name, "attempt", j.Attempts, "max", j.MaxAttempts, "backoff", backoff, "error", errMsg)
		return
	}

	_, _ = d.Exec(saveCtx,
		`UPDATE bb_jobs SET status = ?, last_error = ?, updated_at = ? WHERE id = ?`,
		StatusFailed, errMsg, nowMs, j.ID,
	)
	q.opts.Logger.Error("jobs: job permanently failed", "id", j.ID, "name", j.Name, "attempts", j.Attempts, "error", errMsg)
}

func (q *Queue) backoffFor(attempt int) time.Duration {
	if attempt <= 1 {
		return q.opts.BaseBackoff
	}
	d := q.opts.BaseBackoff
	for i := 1; i < attempt; i++ {
		d *= 2
		if d >= q.opts.MaxBackoff {
			return q.opts.MaxBackoff
		}
	}
	return d
}

// Get fetches a job by ID.
func (q *Queue) Get(ctx context.Context, id string) (*Job, error) {
	if err := q.EnsureSchema(ctx); err != nil {
		return nil, err
	}
	d, err := q.conn(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := d.Query(ctx,
		`SELECT id, name, payload, status, attempts, max_attempts, run_at, last_error, created_at, updated_at
		 FROM bb_jobs WHERE id = ? LIMIT 1`, id)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, sql.ErrNoRows
	}
	return rowToJob(rows[0]), nil
}

// List returns jobs filtered by optional status (empty returns all), newest first.
func (q *Queue) List(ctx context.Context, status string, limit int) ([]*Job, error) {
	if err := q.EnsureSchema(ctx); err != nil {
		return nil, err
	}
	d, err := q.conn(ctx)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 50
	}
	var rows []db.Row
	if status != "" {
		rows, err = d.Query(ctx,
			`SELECT id, name, payload, status, attempts, max_attempts, run_at, last_error, created_at, updated_at
			 FROM bb_jobs WHERE status = ? ORDER BY created_at DESC LIMIT ?`, status, limit)
	} else {
		rows, err = d.Query(ctx,
			`SELECT id, name, payload, status, attempts, max_attempts, run_at, last_error, created_at, updated_at
			 FROM bb_jobs ORDER BY created_at DESC LIMIT ?`, limit)
	}
	if err != nil {
		return nil, err
	}
	out := make([]*Job, 0, len(rows))
	for _, r := range rows {
		out = append(out, rowToJob(r))
	}
	return out, nil
}

// Retry resets a failed job back to pending so workers pick it up immediately.
func (q *Queue) Retry(ctx context.Context, id string) error {
	if err := q.EnsureSchema(ctx); err != nil {
		return err
	}
	d, err := q.conn(ctx)
	if err != nil {
		return err
	}
	nowMs := time.Now().UnixMilli()
	res, err := d.Exec(ctx,
		`UPDATE bb_jobs SET status = ?, attempts = 0, run_at = ?, last_error = '', updated_at = ? WHERE id = ?`,
		StatusPending, nowMs, nowMs, id,
	)
	if err != nil {
		return err
	}
	if res.RowsAffected == 0 {
		return sql.ErrNoRows
	}
	q.notify()
	return nil
}

// Delete removes a job record by ID.
func (q *Queue) Delete(ctx context.Context, id string) error {
	if err := q.EnsureSchema(ctx); err != nil {
		return err
	}
	d, err := q.conn(ctx)
	if err != nil {
		return err
	}
	_, err = d.Exec(ctx, `DELETE FROM bb_jobs WHERE id = ?`, id)
	return err
}

// Stats returns counts of jobs grouped by status.
func (q *Queue) Stats(ctx context.Context) (Stats, error) {
	var s Stats
	if err := q.EnsureSchema(ctx); err != nil {
		return s, err
	}
	d, err := q.conn(ctx)
	if err != nil {
		return s, err
	}
	rows, err := d.Query(ctx, `SELECT status, COUNT(*) AS cnt FROM bb_jobs GROUP BY status`)
	if err != nil {
		return s, err
	}
	for _, r := range rows {
		cnt := toInt64(r["cnt"])
		switch fmt.Sprint(r["status"]) {
		case StatusPending:
			s.Pending = cnt
		case StatusRunning:
			s.Running = cnt
		case StatusDone:
			s.Done = cnt
		case StatusFailed:
			s.Failed = cnt
		}
		s.Total += cnt
	}
	return s, nil
}

func rowToJob(r db.Row) *Job {
	return &Job{
		ID:          toString(r["id"]),
		Name:        toString(r["name"]),
		Payload:     toString(r["payload"]),
		Status:      toString(r["status"]),
		Attempts:    int(toInt64(r["attempts"])),
		MaxAttempts: int(toInt64(r["max_attempts"])),
		RunAt:       time.UnixMilli(toInt64(r["run_at"])),
		LastError:   toString(r["last_error"]),
		CreatedAt:   time.UnixMilli(toInt64(r["created_at"])),
		UpdatedAt:   time.UnixMilli(toInt64(r["updated_at"])),
	}
}

func toString(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case []byte:
		return string(x)
	default:
		return fmt.Sprint(x)
	}
}

func toInt64(v any) int64 {
	switch x := v.(type) {
	case int64:
		return x
	case int:
		return int64(x)
	case int32:
		return int64(x)
	case float64:
		return int64(x)
	default:
		return 0
	}
}

func newJobID() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
