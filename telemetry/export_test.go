package telemetry

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestShutdownExportsTheLastSpans(t *testing.T) {
	var mu sync.Mutex
	got := ""
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		got += string(b)
		mu.Unlock()
	}))
	defer srv.Close()
	tr := New(Options{OTLPEndpoint: srv.URL})
	_, sp := tr.Start(context.Background(), "one")
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); sp.SetAttr("k", "v"); sp.RecordError(errors.New("x")) }()
	}
	wg.Wait()
	sp.End()
	if err := tr.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, `"one"`) {
		t.Fatalf("not exported: %q", got)
	}
}

func TestClientCannotCreateMetricsOrFakeTraces(t *testing.T) {
	tr := New()
	h := tr.Middleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	for _, m := range []string{"AAA", "BBB", "CCC"} {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(m, "/", nil))
	}
	if len(tr.reqCounts) != 1 {
		t.Errorf("metrics: %v", tr.reqCounts)
	}
	for _, p := range []string{"00-" + strings.Repeat("z", 32) + "-" + strings.Repeat("a", 16) + "-01", "00-" + strings.Repeat("0", 32) + "-" + strings.Repeat("a", 16) + "-01"} {
		if id, _ := parseTraceparent(p); id != "" {
			t.Errorf("accepted %s", p)
		}
	}
}
