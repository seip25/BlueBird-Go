package telemetry_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/seip25/bluebird-go/telemetry"
)

func TestTracingOTLPAndMetrics(t *testing.T) {
	var received map[string]any
	otlp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&received)
		w.WriteHeader(http.StatusOK)
	}))
	defer otlp.Close()

	tr := telemetry.New(telemetry.Options{
		ServiceName:  "orders-svc",
		OTLPEndpoint: otlp.URL,
		HTTPClient:   otlp.Client(),
	})

	h := tr.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sp := telemetry.SpanFromContext(r.Context())
		if sp == nil || sp.TraceID == "" {
			t.Error("expected active span in context")
		}
		_, child := tr.Start(r.Context(), "db.select")
		child.SetAttr("db.system", "sqlite")
		child.End()
		_, _ = w.Write([]byte("ok"))
	}))

	req := httptest.NewRequest(http.MethodGet, "/orders", nil)
	req.Header.Set("Traceparent", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	tp := rec.Header().Get("Traceparent")
	if !strings.HasPrefix(tp, "00-4bf92f3577b34da6a3ce929d0e0e4736-") {
		t.Fatalf("expected propagated traceparent, got %q", tp)
	}

	if err := tr.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if received == nil || received["resourceSpans"] == nil {
		t.Fatalf("expected OTLP resourceSpans payload, got %+v", received)
	}

	mRec := httptest.NewRecorder()
	tr.MetricsHandler().ServeHTTP(mRec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := mRec.Body.String()
	if !strings.Contains(body, `bluebird_http_requests_total{method="GET",status="200"} 1`) {
		t.Fatalf("expected prometheus counter in metrics output:\n%s", body)
	}
}
