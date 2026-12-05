package ws

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func wsURL(httpURL string) string {
	return "ws" + strings.TrimPrefix(httpURL, "http")
}

func readMsg(t *testing.T, ctx context.Context, c *websocket.Conn) Message {
	t.Helper()
	_, data, err := c.Read(ctx)
	if err != nil {
		t.Fatalf("ws read: %v", err)
	}
	var m Message
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("ws unmarshal %q: %v", data, err)
	}
	return m
}

func writeMsg(t *testing.T, ctx context.Context, c *websocket.Conn, m Message) {
	t.Helper()
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Write(ctx, websocket.MessageText, b); err != nil {
		t.Fatalf("ws write: %v", err)
	}
}

func TestHubAuthAndAuthorize(t *testing.T) {
	h1 := NewHub(Options{RequireAuth: true})
	rec1 := httptest.NewRecorder()
	h1.ServeHTTP(rec1, httptest.NewRequest(http.MethodGet, "/ws", nil))
	if rec1.Code != http.StatusUnauthorized {
		t.Fatalf("RequireAuth unauthenticated = %d, want 401", rec1.Code)
	}

	h2 := NewHub(Options{Authorize: func(r *http.Request) bool { return false }})
	rec2 := httptest.NewRecorder()
	h2.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/ws", nil))
	if rec2.Code != http.StatusForbidden {
		t.Fatalf("Authorize false = %d, want 403", rec2.Code)
	}
}

func TestHubMessagingRoomsBroadcastAndShutdown(t *testing.T) {
	var mu sync.Mutex
	var events []string
	record := func(e string) {
		mu.Lock()
		events = append(events, e)
		mu.Unlock()
	}

	hub := NewHub(Options{
		CanJoin: func(c *Conn, room string) bool {
			return room == "public"
		},
	})
	hub.OnConnect(func(c *Conn) {
		c.Set("role", "guest")
		if c.Get("role") != "guest" {
			t.Errorf("Conn.Set/Get failed")
		}
		record("connect:" + c.ID)
	})
	hub.OnDisconnect(func(c *Conn) {
		record("disconnect:" + c.ID)
	})
	hub.On("echo", func(c *Conn, msg Message) {
		var payload struct {
			Msg string `json:"msg"`
		}
		if err := msg.Bind(&payload); err == nil && payload.Msg != "" {
			c.Send("echo", payload.Msg)
			return
		}
		c.Send("echo", msg.Text())
	})

	srv := httptest.NewServer(hub)
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	c1, _, err := websocket.Dial(ctx, wsURL(srv.URL), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c1.CloseNow()

	c2, _, err := websocket.Dial(ctx, wsURL(srv.URL), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c2.CloseNow()

	// Both receive welcome.
	if m := readMsg(t, ctx, c1); m.Type != "welcome" {
		t.Fatalf("expected welcome on c1, got %+v", m)
	}
	if m := readMsg(t, ctx, c2); m.Type != "welcome" {
		t.Fatalf("expected welcome on c2, got %+v", m)
	}

	if hub.Count("") != 2 {
		t.Fatalf("hub.Count(\"\") = %d, want 2", hub.Count(""))
	}

	// Built-in ping -> pong.
	writeMsg(t, ctx, c1, Message{Type: "ping"})
	if m := readMsg(t, ctx, c1); m.Type != "pong" {
		t.Fatalf("expected pong, got %+v", m)
	}

	// echo with JSON struct (Bind).
	writeMsg(t, ctx, c1, Message{Type: "echo", Data: json.RawMessage(`{"msg":"hola"}`)})
	if m := readMsg(t, ctx, c1); m.Type != "echo" || m.Text() != "hola" {
		t.Fatalf("expected echo hola, got %+v", m)
	}

	// CanJoin allow "public", deny "secret".
	writeMsg(t, ctx, c1, Message{Type: "join", Room: "secret"})
	if m := readMsg(t, ctx, c1); m.Type != "error" {
		t.Fatalf("expected error joining secret, got %+v", m)
	}
	writeMsg(t, ctx, c1, Message{Type: "join", Room: "public"})
	if m := readMsg(t, ctx, c1); m.Type != "joined" || m.Data == nil {
		t.Fatalf("expected joined public, got %+v", m)
	}
	writeMsg(t, ctx, c2, Message{Type: "join", Room: "public"})
	if m := readMsg(t, ctx, c2); m.Type != "joined" {
		t.Fatalf("expected joined public on c2, got %+v", m)
	}
	if hub.Count("public") != 2 {
		t.Fatalf("hub.Count(\"public\") = %d, want 2", hub.Count("public"))
	}

	// Broadcast to room "public".
	hub.Broadcast("public", "chat", "hi room")
	if m := readMsg(t, ctx, c1); m.Type != "chat" || m.Text() != "hi room" {
		t.Fatalf("c1 broadcast got %+v", m)
	}
	if m := readMsg(t, ctx, c2); m.Type != "chat" || m.Text() != "hi room" {
		t.Fatalf("c2 broadcast got %+v", m)
	}

	// Shutdown disconnects active clients cleanly.
	shutCtx, shutCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer shutCancel()
	if err := hub.Shutdown(shutCtx); err != nil {
		t.Fatalf("hub.Shutdown failed: %v", err)
	}
	if hub.Count("") != 0 {
		t.Fatalf("expected 0 connections after Shutdown, got %d", hub.Count(""))
	}

	mu.Lock()
	evStr := strings.Join(events, ",")
	mu.Unlock()
	if !strings.Contains(evStr, "connect:") || !strings.Contains(evStr, "disconnect:") {
		t.Fatalf("expected connect and disconnect callbacks, got: %s", evStr)
	}
}
