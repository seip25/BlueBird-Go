// Package sse implements Server-Sent Events: one-way realtime updates over
// plain HTTP (notifications, progress, dashboards).
//
//	broker := sse.NewBroker()
//	app.Get("/events", func(c *bluebird.Ctx) error { return broker.Serve(c.W, c.R, "news") })
//	broker.Publish("news", "notice", map[string]any{"message": "Hola"})
//
// In the browser: <div data-sse="/events" data-sse-event="notice" data-sse-toast></div>
// or bluebird.sse("/events").on("notice", fn).
package sse

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/seip25/bluebird-go/auth"
)

var newlines = strings.NewReplacer("\r\n", "\n", "\r", "\n")

func oneLine(s string) string { return strings.NewReplacer("\r", "", "\n", "").Replace(s) }

// Stream is an open SSE connection.
type Stream struct {
	w  http.ResponseWriter
	rc *http.ResponseController
	r  *http.Request
	mu sync.Mutex
}

// New prepares the response for SSE.
func New(w http.ResponseWriter, r *http.Request) (*Stream, error) {
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no") // nginx: do not buffer
	rc := http.NewResponseController(w)
	// Without these, READ_TIMEOUT and WRITE_TIMEOUT would cut the stream.
	_ = rc.SetWriteDeadline(time.Time{})
	_ = rc.SetReadDeadline(time.Time{})
	w.WriteHeader(http.StatusOK)
	if err := rc.Flush(); err != nil {
		return nil, fmt.Errorf("sse: streaming not supported: %w", err)
	}
	return &Stream{w: w, rc: rc, r: r}, nil
}

// Done is closed when the client disconnects.
func (s *Stream) Done() <-chan struct{} { return s.r.Context().Done() }

// Send writes an event. data is sent as-is when it is a string, otherwise as JSON.
func (s *Stream) Send(event string, data any) error {
	var payload string
	switch v := data.(type) {
	case string:
		payload = v
	case []byte:
		payload = string(v)
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		payload = string(b)
	}
	var b strings.Builder
	if event != "" && event != "message" {
		b.WriteString("event: " + oneLine(event) + "\n")
	}
	// Browsers also end a line at "\r": left as is, the data could add events.
	for _, line := range strings.Split(newlines.Replace(payload), "\n") {
		b.WriteString("data: " + line + "\n")
	}
	b.WriteString("\n")
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.w.Write([]byte(b.String())); err != nil {
		return err
	}
	return s.rc.Flush()
}

// Comment writes a keep-alive comment.
func (s *Stream) Comment(text string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := fmt.Fprintf(s.w, ": %s\n\n", oneLine(text)); err != nil {
		return err
	}
	return s.rc.Flush()
}

// Retry tells the browser how long to wait before reconnecting.
func (s *Stream) Retry(d time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := fmt.Fprintf(s.w, "retry: %d\n\n", d.Milliseconds()); err != nil {
		return err
	}
	return s.rc.Flush()
}

// Message is a published event.
type Message struct {
	Event string
	Data  any
}

// Broker fans out events to subscribers of topics.
type Broker struct {
	mu     sync.RWMutex
	subs   map[string]map[chan Message]struct{}
	closed bool
	// KeepAlive interval (default 25s).
	KeepAlive time.Duration
}

// NewBroker creates a broker.
func NewBroker() *Broker {
	return &Broker{subs: map[string]map[chan Message]struct{}{}, KeepAlive: 25 * time.Second}
}

// Subscribe returns a channel of messages for topic and a cancel func.
func (b *Broker) Subscribe(topic string) (<-chan Message, func()) {
	ch := make(chan Message, 32)
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		close(ch)
		return ch, func() {}
	}
	if b.subs[topic] == nil {
		b.subs[topic] = map[chan Message]struct{}{}
	}
	b.subs[topic][ch] = struct{}{}
	b.mu.Unlock()
	return ch, func() {
		b.mu.Lock()
		if _, ok := b.subs[topic][ch]; ok {
			delete(b.subs[topic], ch)
			close(ch)
		}
		b.mu.Unlock()
	}
}

// Publish sends an event to every subscriber of topic (slow ones are skipped).
func (b *Broker) Publish(topic, event string, data any) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.closed {
		return
	}
	for ch := range b.subs[topic] {
		select {
		case ch <- Message{Event: event, Data: data}:
		default:
		}
	}
}

// Close closes every active subscriber stream.
func (b *Broker) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil
	}
	b.closed = true
	for topic, set := range b.subs {
		for ch := range set {
			delete(set, ch)
			close(ch)
		}
		delete(b.subs, topic)
	}
	return nil
}

// Shutdown implements the App shutdown hook.
func (b *Broker) Shutdown(context.Context) error { return b.Close() }

// Subscribers returns the number of subscribers of topic.
func (b *Broker) Subscribers(topic string) int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return len(b.subs[topic])
}

// Serve streams topic to the client until it disconnects.
func (b *Broker) Serve(w http.ResponseWriter, r *http.Request, topic string) error {
	s, err := New(w, r)
	if err != nil {
		return err
	}
	ch, cancel := b.Subscribe(topic)
	defer cancel()
	ka := b.KeepAlive
	if ka <= 0 {
		ka = 25 * time.Second
	}
	ticker := time.NewTicker(ka)
	defer ticker.Stop()
	_ = s.Retry(3 * time.Second)
	user := auth.Current(r)
	for {
		select {
		case <-s.Done():
			return nil
		case <-ticker.C:
			// The session was only checked when the stream opened.
			if user != nil && auth.Check(user) != nil {
				return nil
			}
			if err := s.Comment("ping"); err != nil {
				return nil
			}
		case m, ok := <-ch:
			if !ok {
				return nil
			}
			if err := s.Send(m.Event, m.Data); err != nil {
				return nil
			}
		}
	}
}

// Handler returns an http.Handler for a fixed topic.
func (b *Broker) Handler(topic string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _ = b.Serve(w, r, topic) })
}
