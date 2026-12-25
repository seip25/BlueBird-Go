package sse

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestDataCannotAddEvents(t *testing.T) {
	w := httptest.NewRecorder()
	s, err := New(w, httptest.NewRequest(http.MethodGet, "/", nil))
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Send("a\rb", "hi\r\revent: admin\rdata: x\r\nend")
	_ = s.Comment("x\n\nevent: y")
	if out := w.Body.String(); strings.Contains(out, "\r") || strings.Contains(out, "\nevent: ") && !strings.HasPrefix(out, "event: ab\n") || strings.Contains(out, "\nevent: admin") {
		t.Fatalf("%q", out)
	}
}

func TestReadTimeoutDoesNotCutTheStream(t *testing.T) {
	b := NewBroker()
	srv := httptest.NewUnstartedServer(b.Handler("t"))
	srv.Config.ReadTimeout, srv.Config.WriteTimeout = 150*time.Millisecond, 150*time.Millisecond
	srv.Start()
	defer srv.Close()
	defer b.Close()
	res, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	time.Sleep(400 * time.Millisecond)
	if n := b.Subscribers("t"); n != 1 {
		t.Fatalf("subscribers after READ_TIMEOUT = %d", n)
	}
	b.Publish("t", "late", "still here")
	time.AfterFunc(100*time.Millisecond, func() { b.Close() })
	body, _ := io.ReadAll(res.Body)
	if !strings.Contains(string(body), "still here") {
		t.Fatalf("%q", body)
	}
}
