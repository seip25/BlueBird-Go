package mail

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
)

func TestFromEnvDefaults(t *testing.T) {
	t.Setenv("MAIL_DRIVER", "")
	t.Setenv("MAIL_HOST", "")
	t.Setenv("MAIL_FROM", "")
	c1 := FromEnv()
	if c1.Driver != "log" || c1.From != "no-reply@localhost" || c1.Port != 587 || c1.TLS != "starttls" {
		t.Fatalf("unexpected default FromEnv: %+v", c1)
	}

	t.Setenv("MAIL_HOST", "smtp.example.com")
	t.Setenv("MAIL_PORT", "2525")
	t.Setenv("MAIL_FROM", "app@example.com")
	c2 := FromEnv()
	if c2.Driver != "smtp" || c2.Host != "smtp.example.com" || c2.Port != 2525 || c2.From != "app@example.com" {
		t.Fatalf("unexpected smtp FromEnv: %+v", c2)
	}
}

func TestMemoryAndLogDriversAndValidation(t *testing.T) {
	m := New(Config{Driver: "memory", From: "app@example.com"})
	if err := m.Send(context.Background(), Message{Subject: "x", Text: "y"}); err == nil {
		t.Fatal("expected error for missing To")
	}
	if err := m.Send(context.Background(), Message{To: []string{"a@b.com"}, Text: "y"}); err == nil {
		t.Fatal("expected error for missing Subject")
	}
	if err := m.Send(context.Background(), Message{To: []string{"a@b.com"}, Subject: "Hi"}); err == nil {
		t.Fatal("expected error for empty body")
	}

	if err := m.Send(context.Background(), Message{
		To:      []string{"user@example.com"},
		Subject: "Welcome",
		Text:    "Hello",
	}); err != nil {
		t.Fatal(err)
	}
	if len(m.Sent()) != 1 || m.Sent()[0].Subject != "Welcome" {
		t.Fatalf("unexpected Sent(): %+v", m.Sent())
	}
	m.Reset()
	if len(m.Sent()) != 0 {
		t.Fatal("expected empty Sent() after Reset")
	}

	logMailer := New(Config{Driver: "log"})
	if err := logMailer.Send(context.Background(), Message{
		To:      []string{"user@example.com"},
		Subject: "Log test",
		Text:    "body",
	}); err != nil {
		t.Fatal(err)
	}
}

func TestBuildMIMEAndSanitization(t *testing.T) {
	raw, err := buildMIME(Config{
		From:     "bot@example.com\r\nBcc: evil@attacker.com",
		FromName: "BlueBird Año",
	}, Message{
		To:      []string{"ana@example.com\nCc: x@y.com"},
		CC:      []string{"cc@example.com"},
		ReplyTo: "reply@example.com\r\nX-Evil: 1",
		Subject: "Restablecer contraseña\r\nBcc: evil@x.com",
		Text:    "Texto plano",
		HTML:    "<p>HTML</p>",
		Headers: map[string]string{"X-Custom": "ok\r\nInjected: bad"},
	})
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	if strings.Contains(s, "\r\nBcc:") || strings.Contains(s, "\r\nInjected:") || strings.Contains(s, "\r\nX-Evil:") {
		t.Fatalf("header injection not stripped:\n%s", s)
	}
	for _, want := range []string{
		"Content-Type: multipart/alternative; boundary=\"bb_",
		"Content-Type: text/plain; charset=UTF-8",
		"Content-Type: text/html; charset=UTF-8",
		"Subject: =?utf-8?q?",
		"Cc: cc@example.com",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("MIME missing %q:\n%s", want, s)
		}
	}
}

func TestSMTPDriverAgainstMockServer(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	var (
		mu       sync.Mutex
		mailFrom string
		rcpts    []string
		dataBody string
		doneCh   = make(chan struct{})
	)
	go func() {
		defer close(doneCh)
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		r := bufio.NewReader(conn)
		write := func(s string) { _, _ = fmt.Fprint(conn, s+"\r\n") }
		write("220 localhost ESMTP test")
		inData := false
		var body strings.Builder
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimRight(line, "\r\n")
			if inData {
				if line == "." {
					inData = false
					mu.Lock()
					dataBody = body.String()
					mu.Unlock()
					write("250 OK")
					continue
				}
				body.WriteString(line + "\n")
				continue
			}
			upper := strings.ToUpper(line)
			switch {
			case strings.HasPrefix(upper, "EHLO"), strings.HasPrefix(upper, "HELO"):
				write("250-localhost")
				write("250 OK")
			case strings.HasPrefix(upper, "MAIL FROM:"):
				mu.Lock()
				mailFrom = line
				mu.Unlock()
				write("250 OK")
			case strings.HasPrefix(upper, "RCPT TO:"):
				mu.Lock()
				rcpts = append(rcpts, line)
				mu.Unlock()
				write("250 OK")
			case upper == "DATA":
				inData = true
				write("354 Start mail input")
			case upper == "QUIT":
				write("221 Bye")
				return
			default:
				write("250 OK")
			}
		}
	}()

	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)
	m := New(Config{
		Driver:   "smtp",
		Host:     host,
		Port:     port,
		From:     "noreply@example.com",
		FromName: "BlueBird",
		TLS:      "none",
	})
	err = m.Send(context.Background(), Message{
		To:      []string{"to@example.com"},
		CC:      []string{"cc@example.com"},
		BCC:     []string{"bcc@example.com"},
		Subject: "Test SMTP",
		Text:    "Hola mundo",
	})
	if err != nil {
		t.Fatal(err)
	}
	<-doneCh

	mu.Lock()
	defer mu.Unlock()
	if !strings.Contains(mailFrom, "noreply@example.com") {
		t.Fatalf("unexpected MAIL FROM: %q", mailFrom)
	}
	if len(rcpts) != 3 {
		t.Fatalf("expected 3 RCPT TO (To+CC+BCC), got %v", rcpts)
	}
	if !strings.Contains(dataBody, "Subject: Test SMTP") || !strings.Contains(dataBody, "Hola mundo") {
		t.Fatalf("unexpected DATA body:\n%s", dataBody)
	}
}
