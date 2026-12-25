package jobs

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/seip25/bluebird-go/db"
)

func newQueue(t *testing.T, o Options) *Queue {
	t.Helper()
	d, err := db.Open(db.Config{Type: db.SQLite, File: filepath.Join(t.TempDir(), "jobs.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return New(d, o)
}

func (q *Queue) mustGet(t *testing.T, id string) *Job {
	t.Helper()
	j, err := q.Get(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func TestRecoverJobsOfADeadProcess(t *testing.T) {
	ctx := context.Background()
	q := newQueue(t, Options{Lease: 40 * time.Millisecond})
	again, _ := q.Enqueue(ctx, "a", nil)
	last, _ := q.Enqueue(ctx, "a", nil, WithMaxAttempts(1))
	for i := 0; i < 2; i++ { // claimed, and the process dies
		if j, err := q.claimNext(ctx); err != nil || j == nil {
			t.Fatal(j, err)
		}
	}
	if n, _ := q.Recover(ctx); n != 0 {
		t.Fatalf("recovered %d jobs with a valid lease", n)
	}
	time.Sleep(60 * time.Millisecond)
	if n, err := q.Recover(ctx); n != 2 || err != nil {
		t.Fatalf("recovered %d, %v", n, err)
	}
	if s := q.mustGet(t, again).Status; s != StatusPending {
		t.Errorf("job with attempts left: %s", s)
	}
	if s := q.mustGet(t, last).Status; s != StatusFailed {
		t.Errorf("job without attempts left: %s", s)
	}
}

func TestLongJobKeepsItsLease(t *testing.T) {
	ctx := context.Background()
	q := newQueue(t, Options{Lease: 80 * time.Millisecond})
	id, _ := q.Enqueue(ctx, "slow", nil)
	recovered := int64(0)
	q.Register("slow", func(ctx context.Context, _ []byte) error {
		time.Sleep(250 * time.Millisecond)
		recovered, _ = q.Recover(ctx)
		if err := q.Retry(ctx, id); !errors.Is(err, ErrRunning) {
			t.Errorf("Retry of a running job = %v", err)
		}
		return nil
	})
	if ok, err := q.ProcessOne(ctx); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if recovered != 0 || q.mustGet(t, id).Status != StatusDone {
		t.Fatalf("recovered=%d status=%s", recovered, q.mustGet(t, id).Status)
	}
}

func TestShutdownDoesNotSpendAnAttempt(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	q := newQueue(t, Options{})
	id, _ := q.Enqueue(ctx, "a", nil, WithMaxAttempts(1))
	q.Register("a", func(ctx context.Context, _ []byte) error { cancel(); return ctx.Err() })
	_, _ = q.ProcessOne(ctx)
	if j := q.mustGet(t, id); j.Status != StatusPending || j.Attempts != 0 {
		t.Fatalf("status=%s attempts=%d", j.Status, j.Attempts)
	}
}

func TestPruneAndSchemaInRolledBackTx(t *testing.T) {
	ctx := context.Background()
	q := newQueue(t, Options{})
	_ = q.db.Tx(ctx, func(ctx context.Context) error {
		_, _ = q.Enqueue(ctx, "a", nil)
		return errors.New("rollback")
	})
	id, err := q.Enqueue(ctx, "a", nil)
	if err != nil {
		t.Fatalf("the table was lost with the transaction: %v", err)
	}
	q.Register("a", func(context.Context, []byte) error { return nil })
	_, _ = q.ProcessOne(ctx)
	if n, _ := q.Prune(ctx, time.Hour); n != 0 {
		t.Fatalf("pruned %d recent jobs", n)
	}
	time.Sleep(5 * time.Millisecond)
	if n, err := q.Prune(ctx, 0); n != 1 || err != nil {
		t.Fatalf("pruned %d, %v (job %s)", n, err, id)
	}
}

func TestLongErrorKeepsValidUTF8(t *testing.T) {
	ctx := context.Background()
	q := newQueue(t, Options{})
	id, _ := q.Enqueue(ctx, "a", nil, WithMaxAttempts(1))
	q.Register("a", func(context.Context, []byte) error { return errors.New("x" + strings.Repeat("ñ", 1500)) })
	_, _ = q.ProcessOne(ctx)
	if j := q.mustGet(t, id); j.Status != StatusFailed || strings.ContainsRune(j.LastError, '\uFFFD') {
		t.Fatalf("status=%s error=%q", j.Status, j.LastError)
	}
}
