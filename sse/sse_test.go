package sse

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestStreamFormatting(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/events", nil)
	s, err := New(rec, req)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Header().Get("Content-Type") != "text/event-stream" {
		t.Fatalf("unexpected Content-Type: %q", rec.Header().Get("Content-Type"))
	}
	if err := s.Retry(3 * time.Second); err != nil {
		t.Fatal(err)
	}
	if err := s.Comment("ping"); err != nil {
		t.Fatal(err)
	}
	if err := s.Send("message", "line1\nline2"); err != nil {
		t.Fatal(err)
	}
	if err := s.Send("notice", map[string]any{"ok": true}); err != nil {
		t.Fatal(err)
	}
	if err := s.Send("", []byte("raw")); err != nil {
		t.Fatal(err)
	}

	body := rec.Body.String()
	for _, want := range []string{
		"retry: 3000\n\n",
		": ping\n\n",
		"data: line1\ndata: line2\n\n",
		"event: notice\ndata: {\"ok\":true}\n\n",
		"data: raw\n\n",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("SSE output missing %q:\n%s", want, body)
		}
	}
}

func TestBrokerPubSubAndSlowSubscriber(t *testing.T) {
	b := NewBroker()
	ch1, cancel1 := b.Subscribe("news")
	defer cancel1()
	_, cancel2 := b.Subscribe("news") // never drained -> tests non-blocking publish
	defer cancel2()

	if got := b.Subscribers("news"); got != 2 {
		t.Fatalf("Subscribers = %d, want 2", got)
	}

	// Fill slow subscriber buffer (32) + extra messages without blocking.
	for i := 0; i < 40; i++ {
		b.Publish("news", "tick", i)
	}
	msg := <-ch1
	if msg.Event != "tick" || msg.Data != 0 {
		t.Fatalf("unexpected first message: %+v", msg)
	}

	cancel1()
	if got := b.Subscribers("news"); got != 1 {
		t.Fatalf("Subscribers after cancel = %d, want 1", got)
	}
}

func TestBrokerServeAndShutdown(t *testing.T) {
	b := NewBroker()
	b.KeepAlive = 50 * time.Millisecond
	srv := httptest.NewServer(b.Handler("updates"))
	defer srv.Close()

	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	lines := make(chan string, 16)
	doneRead := make(chan error, 1)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			lines <- sc.Text()
		}
		doneRead <- sc.Err()
	}()

	// Wait until subscribed, then publish an event.
	deadline := time.Now().Add(2 * time.Second)
	for b.Subscribers("updates") == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if b.Subscribers("updates") != 1 {
		t.Fatal("client did not subscribe in time")
	}

	b.Publish("updates", "alert", map[string]string{"msg": "hola"})

	var sawRetry, sawAlert bool
	timeout := time.After(2 * time.Second)
	for !(sawRetry && sawAlert) {
		select {
		case l := <-lines:
			if l == "retry: 3000" {
				sawRetry = true
			}
			if strings.Contains(l, `"msg":"hola"`) {
				sawAlert = true
			}
		case <-timeout:
			t.Fatalf("timed out waiting for SSE lines (retry=%v alert=%v)", sawRetry, sawAlert)
		}
	}

	// Shutdown must close active stream promptly so client sees EOF.
	if err := b.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-doneRead:
		if err != nil && err != io.EOF {
			t.Fatalf("unexpected scanner err after shutdown: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("active SSE stream did not close after Broker.Shutdown")
	}
}
