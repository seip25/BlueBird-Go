// Package mail sends transactional emails via SMTP, slog ("log"), or an
// in-memory store ("memory") for tests, with zero external dependencies.
package mail

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"mime/quotedprintable"
	"net"
	stdmail "net/mail"
	"net/smtp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/seip25/bluebird-go/config"
)

// Config configures a Mailer.
type Config struct {
	Driver   string        // "smtp" | "log" | "memory"
	Host     string        // SMTP host
	Port     int           // SMTP port (default 587)
	User     string        // SMTP username
	Pass     string        // SMTP password
	From     string        // sender email (default "no-reply@localhost")
	FromName string        // optional sender display name
	TLS      string        // "starttls" (default) | "ssl" | "none"
	Timeout  time.Duration // dial/send timeout (default 15s)
}

// FromEnv reads MAIL_* configuration from config / environment variables.
func FromEnv() Config {
	host := config.Get("MAIL_HOST")
	driver := strings.ToLower(strings.TrimSpace(config.Get("MAIL_DRIVER")))
	if driver == "" {
		if host != "" {
			driver = "smtp"
		} else {
			driver = "log"
		}
	}
	port := config.Int("MAIL_PORT", 587)
	if port <= 0 {
		port = 587
	}
	from := config.Get("MAIL_FROM", "no-reply@localhost")
	tlsMode := strings.ToLower(strings.TrimSpace(config.Get("MAIL_TLS", "starttls")))
	if tlsMode == "" {
		tlsMode = "starttls"
	}
	return Config{
		Driver:   driver,
		Host:     host,
		Port:     port,
		User:     config.Get("MAIL_USER"),
		Pass:     config.Get("MAIL_PASS"),
		From:     from,
		FromName: config.Get("MAIL_FROM_NAME"),
		TLS:      tlsMode,
		Timeout:  config.Duration("MAIL_TIMEOUT", 15*time.Second),
	}
}

// Message is an outgoing email.
type Message struct {
	To      []string
	CC      []string
	BCC     []string
	ReplyTo string
	Subject string
	Text    string
	HTML    string
	Headers map[string]string
}

// Mailer sends emails according to Config.
type Mailer struct {
	cfg  Config
	mu   sync.Mutex
	sent []Message
}

var (
	defMu  sync.RWMutex
	defMlr *Mailer
)

// New creates a Mailer.
func New(cfg Config) *Mailer {
	if cfg.Port <= 0 {
		cfg.Port = 587
	}
	if cfg.From == "" {
		cfg.From = "no-reply@localhost"
	}
	if cfg.TLS == "" {
		cfg.TLS = "starttls"
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 15 * time.Second
	}
	if cfg.Driver == "" {
		if cfg.Host != "" {
			cfg.Driver = "smtp"
		} else {
			cfg.Driver = "log"
		}
	}
	return &Mailer{cfg: cfg}
}

// Default returns the default Mailer (override via SetDefault or MAIL_* env vars).
func Default() *Mailer {
	defMu.RLock()
	m := defMlr
	defMu.RUnlock()
	if m != nil {
		return m
	}
	return New(FromEnv())
}

// SetDefault overrides the default Mailer (pass nil to revert to FromEnv).
func SetDefault(m *Mailer) {
	defMu.Lock()
	defMlr = m
	defMu.Unlock()
}

// Sent returns a copy of emails recorded by the "memory" driver.
func (m *Mailer) Sent() []Message {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Message, len(m.sent))
	copy(out, m.sent)
	return out
}

// Reset clears recorded emails in the "memory" driver.
func (m *Mailer) Reset() {
	m.mu.Lock()
	m.sent = nil
	m.mu.Unlock()
}

// Send validates and delivers msg using the configured driver.
func (m *Mailer) Send(ctx context.Context, msg Message) error {
	if len(msg.To) == 0 {
		return errors.New("mail: at least one To recipient is required")
	}
	if strings.TrimSpace(msg.Subject) == "" {
		return errors.New("mail: Subject is required")
	}
	if msg.Text == "" && msg.HTML == "" {
		return errors.New("mail: Text or HTML body is required")
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	switch strings.ToLower(m.cfg.Driver) {
	case "memory":
		m.mu.Lock()
		cp := msg
		cp.To = append([]string(nil), msg.To...)
		cp.CC = append([]string(nil), msg.CC...)
		cp.BCC = append([]string(nil), msg.BCC...)
		m.sent = append(m.sent, cp)
		m.mu.Unlock()
		return nil
	case "log":
		slog.Info("mail: sent (log driver)",
			"to", cleanList(msg.To),
			"subject", cleanHeader(msg.Subject),
			"text", msg.Text,
		)
		return nil
	case "smtp":
		return m.sendSMTP(ctx, msg)
	default:
		return fmt.Errorf("mail: unknown driver %q", m.cfg.Driver)
	}
}

func (m *Mailer) sendSMTP(ctx context.Context, msg Message) error {
	if strings.TrimSpace(m.cfg.Host) == "" {
		return errors.New("mail: MAIL_HOST is required for smtp driver")
	}
	raw, err := buildMIME(m.cfg, msg)
	if err != nil {
		return err
	}
	fromAddr, err := extractAddr(m.cfg.From)
	if err != nil {
		return fmt.Errorf("mail: invalid From %q: %w", m.cfg.From, err)
	}
	var rcpts []string
	for _, list := range [][]string{msg.To, msg.CC, msg.BCC} {
		for _, r := range list {
			addr, err := extractAddr(r)
			if err != nil {
				return fmt.Errorf("mail: invalid recipient %q: %w", r, err)
			}
			rcpts = append(rcpts, addr)
		}
	}

	addr := net.JoinHostPort(m.cfg.Host, strconv.Itoa(m.cfg.Port))
	dialer := net.Dialer{Timeout: m.cfg.Timeout}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("mail: dial %s: %w", addr, err)
	}
	deadline := time.Now().Add(m.cfg.Timeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = conn.SetDeadline(deadline)

	tlsCfg := &tls.Config{ServerName: m.cfg.Host, MinVersion: tls.VersionTLS12}
	var client *smtp.Client
	switch strings.ToLower(m.cfg.TLS) {
	case "ssl", "tls":
		tlsConn := tls.Client(conn, tlsCfg)
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			_ = conn.Close()
			return fmt.Errorf("mail: tls handshake: %w", err)
		}
		client, err = smtp.NewClient(tlsConn, m.cfg.Host)
	default:
		client, err = smtp.NewClient(conn, m.cfg.Host)
	}
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("mail: smtp client: %w", err)
	}
	defer client.Close()

	if strings.ToLower(m.cfg.TLS) == "starttls" {
		// Without this check, whoever removes STARTTLS from the server answer
		// would read the messages. Loopback servers (Mailpit, Mailhog) are exempt.
		if ok, _ := client.Extension("STARTTLS"); ok {
			if err := client.StartTLS(tlsCfg); err != nil {
				return fmt.Errorf("mail: starttls: %w", err)
			}
		} else if !isLoopback(conn.RemoteAddr()) {
			return errors.New("mail: the server does not offer STARTTLS (set MAIL_TLS=none to send without encryption)")
		}
	}
	if m.cfg.User != "" {
		auth := smtp.PlainAuth("", m.cfg.User, m.cfg.Pass, m.cfg.Host)
		if err := client.Auth(auth); err != nil {
			return fmt.Errorf("mail: auth: %w", err)
		}
	}
	if err := client.Mail(fromAddr); err != nil {
		return fmt.Errorf("mail: MAIL FROM: %w", err)
	}
	for _, r := range rcpts {
		if err := client.Rcpt(r); err != nil {
			return fmt.Errorf("mail: RCPT TO %s: %w", r, err)
		}
	}
	w, err := client.Data()
	if err != nil {
		return fmt.Errorf("mail: DATA: %w", err)
	}
	if _, err := w.Write(raw); err != nil {
		_ = w.Close()
		return fmt.Errorf("mail: write body: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("mail: close body: %w", err)
	}
	return client.Quit()
}

func isLoopback(a net.Addr) bool {
	t, ok := a.(*net.TCPAddr)
	return ok && t.IP.IsLoopback()
}

// messageID returns a unique Message-ID; mail without one is often marked as spam.
func messageID(from string) string {
	domain := "localhost"
	if addr, err := extractAddr(from); err == nil {
		if _, d, ok := strings.Cut(addr, "@"); ok && d != "" {
			domain = d
		}
	}
	return "<" + strings.ToLower(rand.Text()) + "@" + cleanHeader(domain) + ">"
}

func buildMIME(cfg Config, msg Message) ([]byte, error) {
	var b bytes.Buffer
	fromHeader := formatAddress(cfg.FromName, cfg.From)
	b.WriteString("From: " + fromHeader + "\r\n")
	b.WriteString("To: " + strings.Join(cleanList(msg.To), ", ") + "\r\n")
	if len(msg.CC) > 0 {
		b.WriteString("Cc: " + strings.Join(cleanList(msg.CC), ", ") + "\r\n")
	}
	if rt := cleanHeader(msg.ReplyTo); rt != "" {
		b.WriteString("Reply-To: " + rt + "\r\n")
	}
	b.WriteString("Subject: " + encodeHeader(cleanHeader(msg.Subject)) + "\r\n")
	b.WriteString("Date: " + time.Now().UTC().Format(time.RFC1123Z) + "\r\n")
	custom := false
	for k := range msg.Headers {
		custom = custom || strings.EqualFold(strings.TrimSpace(k), "Message-ID")
	}
	if !custom {
		b.WriteString("Message-ID: " + messageID(cfg.From) + "\r\n")
	}
	b.WriteString("MIME-Version: 1.0\r\n")
	for k, v := range msg.Headers {
		ck := cleanHeader(k)
		if ck == "" {
			continue
		}
		b.WriteString(ck + ": " + cleanHeader(v) + "\r\n")
	}

	switch {
	case msg.Text != "" && msg.HTML != "":
		boundary := randomBoundary()
		b.WriteString("Content-Type: multipart/alternative; boundary=\"" + boundary + "\"\r\n\r\n")
		b.WriteString("--" + boundary + "\r\n")
		writeQPPart(&b, "text/plain; charset=UTF-8", msg.Text)
		b.WriteString("--" + boundary + "\r\n")
		writeQPPart(&b, "text/html; charset=UTF-8", msg.HTML)
		b.WriteString("--" + boundary + "--\r\n")
	case msg.HTML != "":
		writeQPPart(&b, "text/html; charset=UTF-8", msg.HTML)
	default:
		writeQPPart(&b, "text/plain; charset=UTF-8", msg.Text)
	}
	return b.Bytes(), nil
}

func writeQPPart(b *bytes.Buffer, contentType, body string) {
	b.WriteString("Content-Type: " + contentType + "\r\n")
	b.WriteString("Content-Transfer-Encoding: quoted-printable\r\n\r\n")
	qw := quotedprintable.NewWriter(b)
	_, _ = qw.Write([]byte(body))
	_ = qw.Close()
	b.WriteString("\r\n")
}

func cleanHeader(s string) string {
	return strings.TrimSpace(strings.NewReplacer("\r", "", "\n", "").Replace(s))
}

func cleanList(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		if c := cleanHeader(s); c != "" {
			out = append(out, c)
		}
	}
	return out
}

func encodeHeader(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return mime.QEncoding.Encode("utf-8", s)
		}
	}
	return s
}

func formatAddress(name, addr string) string {
	cleanAddr := cleanHeader(addr)
	cleanName := cleanHeader(name)
	if cleanName == "" {
		return cleanAddr
	}
	return encodeHeader(cleanName) + " <" + cleanAddr + ">"
}

func extractAddr(raw string) (string, error) {
	clean := cleanHeader(raw)
	a, err := stdmail.ParseAddress(clean)
	if err != nil {
		return "", err
	}
	return a.Address, nil
}

func randomBoundary() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return "bb_" + hex.EncodeToString(b[:])
}
