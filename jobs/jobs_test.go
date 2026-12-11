package jobs_test

import (
	"context"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/seip25/bluebird-go/db"
	"github.com/seip25/bluebird-go/jobs"
)

func openTestDB(t *testing.T) *db.DB {
	t.Helper()
	d, err := db.Open(db.Config{Type: db.SQLite, File: filepath.Join(t.TempDir(), "jobs.db")})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d
}

func TestEnqueueAndProcessJSON(t *testing.T) {
	d := openTestDB(t)
	q := jobs.New(d, jobs.Options{BaseBackoff: 10 * time.Millisecond})

	type mailPayload struct {
		To      string `json:"to"`
		Subject string `json:"subject"`
	}
	var got mailPayload
	jobs.RegisterJSON(q, "send_mail", func(ctx context.Context, p mailPayload) error {
		got = p
		return nil
	})

	id, err := q.Enqueue(context.Background(), "send_mail", mailPayload{To: "ana@example.com", Subject: "Hola"})
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}

	ok, err := q.ProcessOne(context.Background())
	if err != nil || !ok {
		t.Fatalf("process: ok=%v err=%v", ok, err)
	}
	if got.To != "ana@example.com" || got.Subject != "Hola" {
		t.Fatalf("unexpected payload: %+v", got)
	}
	j, err := q.Get(context.Background(), id)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if j.Status != jobs.StatusDone || j.Attempts != 1 {
		t.Fatalf("expected done after 1 attempt, got %+v", j)
	}
}

func TestRetriesBackoffAndFail(t *testing.T) {
	d := openTestDB(t)
	q := jobs.New(d, jobs.Options{BaseBackoff: 15 * time.Millisecond, DefaultMaxAttempts: 2})

	var calls atomic.Int32
	q.Register("flaky", func(ctx context.Context, _ []byte) error {
		if calls.Add(1) < 2 {
			return errors.New("temporary timeout")
		}
		return nil
	})

	id, err := q.Enqueue(context.Background(), "flaky", nil)
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}

	// Attempt 1 fails and reschedules with backoff
	_, _ = q.ProcessOne(context.Background())
	j, _ := q.Get(context.Background(), id)
	if j.Status != jobs.StatusPending || j.Attempts != 1 || j.LastError == "" {
		t.Fatalf("expected pending retry, got %+v", j)
	}
	// Not due yet immediately
	ok, _ := q.ProcessOne(context.Background())
	if ok {
		t.Fatal("expected backoff to delay immediate retry")
	}

	time.Sleep(25 * time.Millisecond)
	ok, _ = q.ProcessOne(context.Background())
	if !ok {
		t.Fatal("expected second attempt to run after backoff")
	}
	j, _ = q.Get(context.Background(), id)
	if j.Status != jobs.StatusDone || j.Attempts != 2 {
		t.Fatalf("expected done on 2nd attempt, got %+v", j)
	}
}

func TestPermanentFailureAndManualRetry(t *testing.T) {
	d := openTestDB(t)
	q := jobs.New(d, jobs.Options{BaseBackoff: 5 * time.Millisecond})

	fail := true
	q.Register("boom", func(ctx context.Context, _ []byte) error {
		if fail {
			panic("unexpected crash")
		}
		return nil
	})

	id, _ := q.Enqueue(context.Background(), "boom", nil, jobs.WithMaxAttempts(1))
	_, _ = q.ProcessOne(context.Background())

	j, _ := q.Get(context.Background(), id)
	if j.Status != jobs.StatusFailed || j.LastError == "" {
		t.Fatalf("expected failed after panic, got %+v", j)
	}

	fail = false
	if err := q.Retry(context.Background(), id); err != nil {
		t.Fatalf("retry: %v", err)
	}
	_, _ = q.ProcessOne(context.Background())
	j, _ = q.Get(context.Background(), id)
	if j.Status != jobs.StatusDone {
		t.Fatalf("expected done after manual retry, got %+v", j)
	}
}

func TestWorkersAndStats(t *testing.T) {
	d := openTestDB(t)
	q := jobs.New(d, jobs.Options{Workers: 2, PollInterval: 10 * time.Millisecond})

	var count atomic.Int32
	q.Register("count", func(ctx context.Context, _ []byte) error {
		count.Add(1)
		return nil
	})

	ctx, cancel := context.WithCancel(context.Background())
	q.Start(ctx)
	for i := 0; i < 5; i++ {
		if _, err := q.Enqueue(ctx, "count", map[string]int{"i": i}); err != nil {
			t.Fatalf("enqueue %d: %v", i, err)
		}
	}

	deadline := time.Now().Add(2 * time.Second)
	for count.Load() < 5 && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
	}
	cancel()
	q.Wait()

	if count.Load() != 5 {
		t.Fatalf("expected 5 jobs processed, got %d", count.Load())
	}
	st, err := q.Stats(context.Background())
	if err != nil {
		t.Fatalf("stats: %v", err)
	}
	if st.Done != 5 || st.Total != 5 {
		t.Fatalf("unexpected stats: %+v", st)
	}
}
