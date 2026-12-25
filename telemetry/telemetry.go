// Package telemetry provides lightweight zero-dependency OpenTelemetry tracing
// (W3C traceparent propagation + OTLP/HTTP JSON exporter) and Prometheus-format
// /metrics exposure for BlueBird-Go applications.
package telemetry

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/seip25/bluebird-go/config"
)

// Options configures the Tracer and metrics collector.
type Options struct {
	ServiceName    string
	ServiceVersion string
	// OTLPEndpoint is the OTLP/HTTP traces URL (e.g. "http://localhost:4318/v1/traces").
	// Defaults to OTEL_EXPORTER_OTLP_ENDPOINT (+ "/v1/traces" if omitted).
	OTLPEndpoint string
	Headers      map[string]string
	HTTPClient   *http.Client
}

// Span represents a single traced operation.
type Span struct {
	TraceID    string
	SpanID     string
	ParentID   string
	Name       string
	StartTime  time.Time
	EndTime    time.Time
	StatusCode int // 0=unset, 1=ok, 2=error
	StatusMsg  string
	Attributes map[string]string

	tracer *Tracer
	mu     sync.Mutex // Attributes, StatusCode and StatusMsg
	ended  atomic.Bool
}

// SetAttr sets a string attribute on the span.
func (s *Span) SetAttr(k, v string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Attributes == nil {
		s.Attributes = map[string]string{}
	}
	s.Attributes[k] = v
}

// RecordError marks the span as errored.
func (s *Span) RecordError(err error) {
	if s == nil || err == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.StatusCode = 2
	s.StatusMsg = err.Error()
}

// End finishes the span and queues it for OTLP export (if configured).
func (s *Span) End() {
	if s == nil || !s.ended.CompareAndSwap(false, true) {
		return
	}
	s.EndTime = time.Now()
	if s.tracer != nil {
		s.tracer.recordSpan(s)
	}
}

type spanCtxKey struct{}

// SpanFromContext returns the active *Span in ctx, or nil.
func SpanFromContext(ctx context.Context) *Span {
	if ctx == nil {
		return nil
	}
	s, _ := ctx.Value(spanCtxKey{}).(*Span)
	return s
}

// Tracer creates spans, exports OTLP/HTTP JSON batches, and tracks HTTP metrics.
type Tracer struct {
	opts      Options
	startedAt time.Time

	mu      sync.Mutex
	pending []*Span
	timer   *time.Timer // pending export of an incomplete batch

	metricsMu    sync.RWMutex
	reqCounts    map[string]int64
	reqDurationS map[string]float64
	totalReqs    atomic.Int64
	errorReqs    atomic.Int64
}

// New creates a Tracer.
func New(opts ...Options) *Tracer {
	var o Options
	if len(opts) > 0 {
		o = opts[0]
	}
	if o.ServiceName == "" {
		o.ServiceName = config.Get("OTEL_SERVICE_NAME", config.AppName())
	}
	if o.ServiceVersion == "" {
		o.ServiceVersion = "1.0.0"
	}
	if o.OTLPEndpoint == "" {
		if ep := strings.TrimSpace(config.Get("OTEL_EXPORTER_OTLP_ENDPOINT")); ep != "" {
			if !strings.HasSuffix(ep, "/v1/traces") {
				ep = strings.TrimRight(ep, "/") + "/v1/traces"
			}
			o.OTLPEndpoint = ep
		}
	}
	if o.HTTPClient == nil {
		o.HTTPClient = &http.Client{Timeout: 5 * time.Second}
	}
	return &Tracer{
		opts:         o,
		startedAt:    time.Now(),
		reqCounts:    map[string]int64{},
		reqDurationS: map[string]float64{},
	}
}

// Start creates a child span (or a new root span) and attaches it to ctx.
func (t *Tracer) Start(ctx context.Context, name string) (context.Context, *Span) {
	parent := SpanFromContext(ctx)
	traceID := ""
	parentID := ""
	if parent != nil {
		traceID = parent.TraceID
		parentID = parent.SpanID
	} else {
		traceID = randHex(16)
	}
	sp := &Span{
		TraceID:    traceID,
		SpanID:     randHex(8),
		ParentID:   parentID,
		Name:       name,
		StartTime:  time.Now(),
		Attributes: map[string]string{},
		tracer:     t,
	}
	return context.WithValue(ctx, spanCtxKey{}, sp), sp
}

func (t *Tracer) recordSpan(s *Span) {
	if t.opts.OTLPEndpoint == "" {
		return
	}
	t.mu.Lock()
	if len(t.pending) >= maxPending { // the collector is down: do not grow forever
		t.pending = append(t.pending[:0], t.pending[1:]...)
	}
	t.pending = append(t.pending, s)
	full := len(t.pending)%batchSize == 0
	if !full && t.timer == nil {
		t.timer = time.AfterFunc(flushEvery, t.export)
	}
	t.mu.Unlock()
	if full {
		go t.export()
	}
}

const (
	batchSize  = 32
	maxPending = 2048
	flushEvery = 5 * time.Second
)

func (t *Tracer) export() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := t.Flush(ctx); err != nil {
		slog.Warn("telemetry: spans not exported", "error", err)
	}
}

// Shutdown exports the last spans. Register it so they are not lost:
//
//	app.OnShutdown(tracer.Shutdown)
func (t *Tracer) Shutdown(ctx context.Context) error { return t.Flush(ctx) }

// Flush exports all buffered spans to the configured OTLP/HTTP JSON endpoint.
func (t *Tracer) Flush(ctx context.Context) error {
	if t.opts.OTLPEndpoint == "" {
		return nil
	}
	t.mu.Lock()
	batch := t.pending
	t.pending = nil
	if t.timer != nil {
		t.timer.Stop()
		t.timer = nil
	}
	t.mu.Unlock()
	if len(batch) == 0 {
		return nil
	}

	otlpSpans := make([]map[string]any, 0, len(batch))
	for _, s := range batch {
		s.mu.Lock()
		attrs := make([]map[string]any, 0, len(s.Attributes))
		for k, v := range s.Attributes {
			attrs = append(attrs, map[string]any{
				"key":   k,
				"value": map[string]string{"stringValue": v},
			})
		}
		sp := map[string]any{
			"traceId":           s.TraceID,
			"spanId":            s.SpanID,
			"name":              s.Name,
			"kind":              2, // SPAN_KIND_SERVER
			"startTimeUnixNano": strconv.FormatInt(s.StartTime.UnixNano(), 10),
			"endTimeUnixNano":   strconv.FormatInt(s.EndTime.UnixNano(), 10),
			"attributes":        attrs,
			"status":            map[string]any{"code": s.StatusCode, "message": s.StatusMsg},
		}
		s.mu.Unlock()
		if s.ParentID != "" {
			sp["parentSpanId"] = s.ParentID
		}
		otlpSpans = append(otlpSpans, sp)
	}

	payload := map[string]any{
		"resourceSpans": []map[string]any{
			{
				"resource": map[string]any{
					"attributes": []map[string]any{
						{"key": "service.name", "value": map[string]string{"stringValue": t.opts.ServiceName}},
						{"key": "service.version", "value": map[string]string{"stringValue": t.opts.ServiceVersion}},
					},
				},
				"scopeSpans": []map[string]any{
					{
						"scope": map[string]string{"name": "bluebird-go/telemetry"},
						"spans": otlpSpans,
					},
				},
			},
		},
	}

	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.opts.OTLPEndpoint, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range t.opts.Headers {
		req.Header.Set(k, v)
	}
	resp, err := t.opts.HTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("telemetry: OTLP export returned %d", resp.StatusCode)
	}
	return nil
}

// Middleware extracts/propagates W3C traceparent headers, creates a server span,
// and records Prometheus HTTP counters and durations.
func (t *Tracer) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		traceID, parentID := parseTraceparent(r.Header.Get("Traceparent"))
		if traceID == "" {
			traceID = randHex(16)
		}
		sp := &Span{
			TraceID:   traceID,
			SpanID:    randHex(8),
			ParentID:  parentID,
			Name:      r.Method + " " + r.URL.Path,
			StartTime: time.Now(),
			Attributes: map[string]string{
				"http.request.method": r.Method,
				"url.path":            r.URL.Path,
			},
			tracer: t,
		}
		w.Header().Set("Traceparent", fmt.Sprintf("00-%s-%s-01", sp.TraceID, sp.SpanID))

		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		ctx := context.WithValue(r.Context(), spanCtxKey{}, sp)
		next.ServeHTTP(sw, r.WithContext(ctx))

		dur := time.Since(sp.StartTime)
		sp.SetAttr("http.response.status_code", strconv.Itoa(sw.status))
		sp.mu.Lock()
		if sw.status >= 500 {
			sp.StatusCode = 2
			t.errorReqs.Add(1)
		} else if sp.StatusCode == 0 { // keep the error of RecordError
			sp.StatusCode = 1
		}
		sp.mu.Unlock()
		sp.End()

		t.totalReqs.Add(1)
		key := fmt.Sprintf(`method=%q,status="%d"`, methodLabel(r.Method), sw.status)
		t.metricsMu.Lock()
		t.reqCounts[key]++
		t.reqDurationS[key] += dur.Seconds()
		t.metricsMu.Unlock()
	})
}

// MetricsHandler exposes Prometheus text format metrics at /metrics.
func (t *Tracer) MetricsHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		var b strings.Builder

		b.WriteString("# HELP bluebird_uptime_seconds Application uptime in seconds.\n")
		b.WriteString("# TYPE bluebird_uptime_seconds gauge\n")
		fmt.Fprintf(&b, "bluebird_uptime_seconds %.3f\n", time.Since(t.startedAt).Seconds())

		b.WriteString("# HELP bluebird_goroutines Current number of goroutines.\n")
		b.WriteString("# TYPE bluebird_goroutines gauge\n")
		fmt.Fprintf(&b, "bluebird_goroutines %d\n", runtime.NumGoroutine())

		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		b.WriteString("# HELP bluebird_memory_alloc_bytes Allocated heap bytes.\n")
		b.WriteString("# TYPE bluebird_memory_alloc_bytes gauge\n")
		fmt.Fprintf(&b, "bluebird_memory_alloc_bytes %d\n", ms.Alloc)

		b.WriteString("# HELP bluebird_http_requests_total Total HTTP requests.\n")
		b.WriteString("# TYPE bluebird_http_requests_total counter\n")
		t.metricsMu.RLock()
		keys := make([]string, 0, len(t.reqCounts))
		for k := range t.reqCounts {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Fprintf(&b, "bluebird_http_requests_total{%s} %d\n", k, t.reqCounts[k])
		}
		b.WriteString("# HELP bluebird_http_request_duration_seconds_sum Total HTTP request duration in seconds.\n")
		b.WriteString("# TYPE bluebird_http_request_duration_seconds_sum counter\n")
		for _, k := range keys {
			fmt.Fprintf(&b, "bluebird_http_request_duration_seconds_sum{%s} %.6f\n", k, t.reqDurationS[k])
		}
		t.metricsMu.RUnlock()

		_, _ = w.Write([]byte(b.String()))
	}
}

func parseTraceparent(h string) (traceID, spanID string) {
	parts := strings.Split(strings.TrimSpace(h), "-")
	if len(parts) < 4 || len(parts[1]) != 32 || len(parts[2]) != 16 {
		return "", ""
	}
	traceID, spanID = strings.ToLower(parts[1]), strings.ToLower(parts[2])
	if !validID(traceID) || !validID(spanID) {
		return "", ""
	}
	return traceID, spanID
}

// validID reports whether s is hexadecimal and not all zeros (W3C trace context).
func validID(s string) bool {
	_, err := hex.DecodeString(s)
	return err == nil && strings.Trim(s, "0") != ""
}

// methodLabel groups the methods that do not exist: the client chooses them, and
// each different one would be a new metric kept in memory forever.
func methodLabel(m string) string {
	switch m {
	case "GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS", "CONNECT", "TRACE":
		return m
	}
	return "OTHER"
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	if code >= 200 { // 1xx are not the final status
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
