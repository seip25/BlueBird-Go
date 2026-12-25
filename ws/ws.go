// Package ws is a WebSocket hub with rooms, authentication and typed events,
// running in the same binary as the web app.
//
//	hub := ws.NewHub(ws.Options{RequireAuth: true})
//	hub.OnConnect(func(c *ws.Conn) { c.Join("lobby") })
//	hub.On("chat", func(c *ws.Conn, msg ws.Message) {
//	    hub.Broadcast("lobby", "chat", map[string]any{"from": c.User.Name, "text": msg.Text()})
//	})
//	app.WS("/ws", hub)
//
// Protocol: JSON frames {"type": "...", "data": ..., "room": "..."}. Built-in
// client types: "ping" (answered with "pong"), "join"/"leave" (only when
// Options.CanJoin allows it). Authenticated users automatically join the room
// "user:<id>" so you can hub.ToUser(id, ...).
//
// The browser client (bluebird.ws) reconnects with backoff, queues messages
// while offline and re-joins rooms after reconnecting.
package ws

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/seip25/bluebird-go/auth"
	"github.com/seip25/bluebird-go/config"
)

// StatusSessionEnded is the close code sent when the session of a connection
// ended. bluebird.js does not reconnect after it.
const StatusSessionEnded websocket.StatusCode = 4401

// Message is a frame.
type Message struct {
	Type string          `json:"type"`
	Data json.RawMessage `json:"data,omitempty"`
	Room string          `json:"room,omitempty"`
}

// Text returns Data as a string (for {"data": "hello"}) or its raw JSON.
func (m Message) Text() string {
	var s string
	if json.Unmarshal(m.Data, &s) == nil {
		return s
	}
	return string(m.Data)
}

// Bind decodes Data into v.
func (m Message) Bind(v any) error { return json.Unmarshal(m.Data, v) }

// Options configure a hub.
type Options struct {
	RequireAuth    bool                            // reject anonymous connections (401)
	AllowedOrigins []string                        // extra origins (host patterns, e.g. "app.example.com"); same host is always allowed
	MaxMessageSize int64                           // default 64 KB
	PingInterval   time.Duration                   // default 25s
	SendBuffer     int                             // per-connection queue (default 64)
	CanJoin        func(c *Conn, room string) bool // authorize client "join" frames
	Authorize      func(r *http.Request) bool      // extra check before upgrading
	Logger         *slog.Logger
}

// Handler handles a message type.
type Handler func(c *Conn, msg Message)

// Hub keeps connections and rooms.
type Hub struct {
	opts      Options
	mu        sync.RWMutex
	conns     map[*Conn]struct{}
	rooms     map[string]map[*Conn]struct{}
	handlers  map[string]Handler
	onConnect []func(*Conn)
	onClose   []func(*Conn)
	ctx       context.Context
	cancel    context.CancelFunc
}

// NewHub creates a hub.
func NewHub(o ...Options) *Hub {
	var opts Options
	if len(o) > 0 {
		opts = o[0]
	}
	if opts.MaxMessageSize <= 0 {
		opts.MaxMessageSize = 64 << 10
	}
	if opts.PingInterval <= 0 {
		opts.PingInterval = 25 * time.Second
	}
	if opts.SendBuffer <= 0 {
		opts.SendBuffer = 64
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if len(opts.AllowedOrigins) == 0 {
		opts.AllowedOrigins = config.List("WS_ALLOWED_ORIGINS")
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Hub{opts: opts, conns: map[*Conn]struct{}{}, rooms: map[string]map[*Conn]struct{}{},
		handlers: map[string]Handler{}, ctx: ctx, cancel: cancel}
}

// On registers a handler for a message type.
func (h *Hub) On(typ string, fn Handler) { h.mu.Lock(); h.handlers[typ] = fn; h.mu.Unlock() }

// OnConnect registers a callback for new connections.
func (h *Hub) OnConnect(fn func(*Conn)) {
	h.mu.Lock()
	h.onConnect = append(h.onConnect, fn)
	h.mu.Unlock()
}

// OnDisconnect registers a callback for closed connections.
func (h *Hub) OnDisconnect(fn func(*Conn)) {
	h.mu.Lock()
	h.onClose = append(h.onClose, fn)
	h.mu.Unlock()
}

// Conn is a client connection.
type Conn struct {
	ID      string
	User    *auth.Identity // nil for anonymous
	Request *http.Request
	hub     *Hub
	ws      *websocket.Conn
	send    chan []byte
	mu      sync.Mutex
	rooms   map[string]struct{}
	values  map[string]any
	closed  bool
	done    chan struct{}
}

// ServeHTTP upgrades the request.
func (h *Hub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	user := auth.Current(r)
	if h.opts.RequireAuth && user == nil {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}
	if h.opts.Authorize != nil && !h.opts.Authorize(r) {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: h.opts.AllowedOrigins})
	if err != nil {
		return // Accept already wrote the error response
	}
	c.SetReadLimit(h.opts.MaxMessageSize)
	conn := &Conn{ID: newID(), User: user, Request: r, hub: h, ws: c, send: make(chan []byte, h.opts.SendBuffer),
		rooms: map[string]struct{}{}, values: map[string]any{}, done: make(chan struct{})}
	h.mu.Lock()
	h.conns[conn] = struct{}{}
	onConnect := append([]func(*Conn){}, h.onConnect...)
	h.mu.Unlock()
	if user != nil {
		conn.Join("user:" + strconv.FormatInt(user.ID, 10))
	}

	ctx, cancel := context.WithCancel(h.ctx)
	defer cancel()
	go conn.writeLoop(ctx)
	conn.Send("welcome", map[string]any{"id": conn.ID})
	for _, fn := range onConnect {
		safe(h, func() { fn(conn) })
	}
	conn.readLoop(ctx)
	h.remove(conn)
}

func (c *Conn) readLoop(ctx context.Context) {
	for {
		_, data, err := c.ws.Read(ctx)
		if err != nil {
			return
		}
		var msg Message
		if err := json.Unmarshal(data, &msg); err != nil || msg.Type == "" {
			c.Send("error", map[string]any{"message": "invalid message"})
			continue
		}
		if !c.alive() {
			return
		}
		switch msg.Type {
		case "ping":
			c.Send("pong", nil)
			continue
		case "join", "leave":
			room := msg.Room
			if room == "" {
				room = msg.Text()
			}
			if room == "" {
				continue
			}
			if msg.Type == "leave" {
				c.Leave(room)
				continue
			}
			if c.hub.opts.CanJoin != nil && c.hub.opts.CanJoin(c, room) {
				c.Join(room)
				c.Send("joined", map[string]any{"room": room})
			} else {
				c.Send("error", map[string]any{"message": "join not allowed", "room": room})
			}
			continue
		}
		c.hub.mu.RLock()
		fn := c.hub.handlers[msg.Type]
		if fn == nil {
			fn = c.hub.handlers["*"]
		}
		c.hub.mu.RUnlock()
		if fn != nil {
			safe(c.hub, func() { fn(c, msg) })
		}
	}
}

func (c *Conn) writeLoop(ctx context.Context) {
	ticker := time.NewTicker(c.hub.opts.PingInterval)
	defer ticker.Stop()
	defer c.ws.CloseNow()
	for {
		select {
		case <-ctx.Done():
			_ = c.ws.Close(websocket.StatusGoingAway, "server shutting down")
			return
		case <-c.done:
			_ = c.ws.Close(websocket.StatusNormalClosure, "")
			return
		case data := <-c.send:
			wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			err := c.ws.Write(wctx, websocket.MessageText, data)
			cancel()
			if err != nil {
				return
			}
		case <-ticker.C:
			if !c.alive() {
				return
			}
			pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			err := c.ws.Ping(pctx)
			cancel()
			if err != nil {
				return
			}
		}
	}
}

// alive closes the connection when the session that opened it ended (logout,
// revocation, expiration): the token was only checked on the way in.
func (c *Conn) alive() bool {
	if c.User == nil || auth.Check(c.User) == nil {
		return true
	}
	_ = c.ws.Close(StatusSessionEnded, "session ended")
	return false
}

func safe(h *Hub, fn func()) {
	defer func() {
		if p := recover(); p != nil {
			h.opts.Logger.Error("ws: handler panic", "error", p)
		}
	}()
	fn()
}

func (h *Hub) remove(c *Conn) {
	h.mu.Lock()
	if _, ok := h.conns[c]; !ok {
		h.mu.Unlock()
		return
	}
	delete(h.conns, c)
	for room := range c.rooms {
		if set := h.rooms[room]; set != nil {
			delete(set, c)
			if len(set) == 0 {
				delete(h.rooms, room)
			}
		}
	}
	onClose := append([]func(*Conn){}, h.onClose...)
	h.mu.Unlock()
	c.mu.Lock()
	if !c.closed {
		c.closed = true
		close(c.done)
	}
	c.mu.Unlock()
	for _, fn := range onClose {
		safe(h, func() { fn(c) })
	}
}

func encode(typ string, data any, room string) ([]byte, error) {
	var raw json.RawMessage
	if data != nil {
		b, err := json.Marshal(data)
		if err != nil {
			return nil, err
		}
		raw = b
	}
	return json.Marshal(Message{Type: typ, Data: raw, Room: room})
}

// Send queues a message for this connection. Slow clients whose queue is
// full are disconnected.
func (c *Conn) Send(typ string, data any) {
	b, err := encode(typ, data, "")
	if err != nil {
		return
	}
	c.sendRaw(b)
}

func (c *Conn) sendRaw(b []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	select {
	case c.send <- b:
	default:
		c.closed = true
		close(c.done)
	}
}

// DisconnectUser closes every connection of a user now, without waiting for
// the next check of the session (e.g. right after auth.RevokeUser).
func (h *Hub) DisconnectUser(id int64) int {
	h.mu.RLock()
	var list []*Conn
	for c := range h.conns {
		if c.User != nil && c.User.ID == id {
			list = append(list, c)
		}
	}
	h.mu.RUnlock()
	for _, c := range list {
		go c.ws.Close(StatusSessionEnded, "session ended")
	}
	return len(list)
}

// Join adds the connection to a room.
func (c *Conn) Join(room string) {
	h := c.hub
	h.mu.Lock()
	if _, open := h.conns[c]; !open { // already closed: nobody would remove it from the room
		h.mu.Unlock()
		return
	}
	if h.rooms[room] == nil {
		h.rooms[room] = map[*Conn]struct{}{}
	}
	h.rooms[room][c] = struct{}{}
	c.rooms[room] = struct{}{}
	h.mu.Unlock()
}

// Leave removes the connection from a room.
func (c *Conn) Leave(room string) {
	h := c.hub
	h.mu.Lock()
	if set := h.rooms[room]; set != nil {
		delete(set, c)
		if len(set) == 0 {
			delete(h.rooms, room)
		}
	}
	delete(c.rooms, room)
	h.mu.Unlock()
}

// Rooms returns the rooms of the connection.
func (c *Conn) Rooms() []string {
	c.hub.mu.RLock()
	defer c.hub.mu.RUnlock()
	out := make([]string, 0, len(c.rooms))
	for r := range c.rooms {
		out = append(out, r)
	}
	return out
}

// Set stores a value on the connection.
func (c *Conn) Set(key string, v any) { c.mu.Lock(); c.values[key] = v; c.mu.Unlock() }

// Get reads a value stored with Set.
func (c *Conn) Get(key string) any { c.mu.Lock(); defer c.mu.Unlock(); return c.values[key] }

// Close closes the connection.
func (c *Conn) Close() {
	c.mu.Lock()
	if !c.closed {
		c.closed = true
		close(c.done)
	}
	c.mu.Unlock()
}

// Broadcast sends to every connection in room ("" = everyone).
func (h *Hub) Broadcast(room, typ string, data any) {
	h.BroadcastExcept(room, typ, data, nil)
}

// BroadcastExcept is Broadcast skipping one connection (usually the sender).
func (h *Hub) BroadcastExcept(room, typ string, data any, except *Conn) {
	b, err := encode(typ, data, room)
	if err != nil {
		return
	}
	h.mu.RLock()
	var targets []*Conn
	if room == "" {
		for c := range h.conns {
			targets = append(targets, c)
		}
	} else {
		for c := range h.rooms[room] {
			targets = append(targets, c)
		}
	}
	h.mu.RUnlock()
	for _, c := range targets {
		if c != except {
			c.sendRaw(b)
		}
	}
}

// ToUser sends to every connection of an authenticated user.
func (h *Hub) ToUser(userID int64, typ string, data any) {
	h.Broadcast("user:"+strconv.FormatInt(userID, 10), typ, data)
}

// Count returns the number of connections ("" = all, or in a room).
func (h *Hub) Count(room string) int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if room == "" {
		return len(h.conns)
	}
	return len(h.rooms[room])
}

// Close disconnects everyone (called on shutdown).
func (h *Hub) Close() error {
	h.cancel()
	return nil
}

// Shutdown implements the App shutdown hook.
func (h *Hub) Shutdown(ctx context.Context) error {
	h.cancel()
	deadline := time.Now().Add(2 * time.Second)
	for h.Count("") > 0 && time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	if h.Count("") > 0 {
		return errors.New("ws: connections still open")
	}
	return nil
}

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
