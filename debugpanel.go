package bluebird

import (
	"context"
	"encoding/json"
	"html/template"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/seip25/bluebird-go/db"
	"github.com/seip25/bluebird-go/middleware"
)

// DebugEntry captures a single request for the /_bb/debug inspector.
type DebugEntry struct {
	ID         string            `json:"id"`
	Timestamp  time.Time         `json:"timestamp"`
	Method     string            `json:"method"`
	Path       string            `json:"path"`
	Status     int               `json:"status"`
	DurationMs float64           `json:"duration_ms"`
	Headers    map[string]string `json:"headers"`
	Queries    []db.QueryEvent   `json:"queries"`
}

type debugCollector struct {
	mu      sync.RWMutex
	max     int
	entries []DebugEntry
}

func newDebugCollector(maxEntries int) *debugCollector {
	if maxEntries <= 0 {
		maxEntries = 100
	}
	return &debugCollector{max: maxEntries}
}

func (dc *debugCollector) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/_bb/") {
			next.ServeHTTP(w, r)
			return
		}
		start := time.Now()
		var qmu sync.Mutex
		var queries []db.QueryEvent
		ctx := db.WithQueryObserver(r.Context(), func(_ context.Context, ev db.QueryEvent) {
			qmu.Lock()
			if len(queries) < 200 {
				queries = append(queries, ev)
			}
			qmu.Unlock()
		})
		sw := &debugStatusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(sw, r.WithContext(ctx))

		hdrs := map[string]string{}
		for k, vv := range r.Header {
			lk := strings.ToLower(k)
			if lk == "authorization" || lk == "cookie" || lk == "x-api-key" || lk == "x-csrf-token" {
				hdrs[k] = "[redacted]"
				continue
			}
			hdrs[k] = strings.Join(vv, ", ")
		}

		qmu.Lock()
		copiedQueries := append([]db.QueryEvent(nil), queries...)
		qmu.Unlock()

		entry := DebugEntry{
			ID:         middleware.GetRequestID(ctx),
			Timestamp:  start,
			Method:     r.Method,
			Path:       r.URL.RequestURI(),
			Status:     sw.status,
			DurationMs: float64(time.Since(start).Microseconds()) / 1000.0,
			Headers:    hdrs,
			Queries:    copiedQueries,
		}
		dc.add(entry)
	})
}

func (dc *debugCollector) add(e DebugEntry) {
	dc.mu.Lock()
	defer dc.mu.Unlock()
	dc.entries = append([]DebugEntry{e}, dc.entries...)
	if len(dc.entries) > dc.max {
		dc.entries = dc.entries[:dc.max]
	}
}

func (dc *debugCollector) snapshot() []DebugEntry {
	dc.mu.RLock()
	defer dc.mu.RUnlock()
	out := make([]DebugEntry, len(dc.entries))
	copy(out, dc.entries)
	return out
}

func (dc *debugCollector) apiHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"count":   len(dc.snapshot()),
		"entries": dc.snapshot(),
	})
}

var debugPanelTmpl = template.Must(template.New("bb-debug").Parse(`<!DOCTYPE html>
<html lang="es" class="dark">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>BlueBird Debug Panel</title>
<style>
:root{color-scheme:dark;--bg:#09090b;--card:#111114;--border:#27272a;--text:#fafafa;--muted:#a1a1aa;--accent:#2563eb;--ok:#22c55e;--warn:#f59e0b;--err:#ef4444;}
*{box-sizing:border-box}
body{margin:0;background:var(--bg);color:var(--text);font:14px/1.5 ui-sans-serif,system-ui,-apple-system,sans-serif}
header{position:sticky;top:0;z-index:10;background:rgba(9,9,11,.9);backdrop-filter:blur(8px);border-bottom:1px solid var(--border);padding:14px 24px;display:flex;align-items:center;justify-content:space-between}
h1{font-size:16px;margin:0;display:flex;align-items:center;gap:8px}
.badge{font-size:11px;font-family:ui-monospace,monospace;padding:2px 8px;border-radius:999px;border:1px solid var(--border);background:var(--card);color:var(--muted)}
main{max-width:1200px;margin:0 auto;padding:24px;display:grid;gap:12px}
.card{background:var(--card);border:1px solid var(--border);border-radius:12px;overflow:hidden}
.row{display:grid;grid-template-columns:72px 72px 1fr 90px 110px;gap:12px;align-items:center;padding:12px 16px;cursor:pointer}
.row:hover{background:#18181b}
.method{font-family:ui-monospace,monospace;font-weight:700;font-size:12px}
.status{font-family:ui-monospace,monospace;font-size:12px;font-weight:600}
.s2{color:var(--ok)}.s3{color:var(--accent)}.s4{color:var(--warn)}.s5{color:var(--err)}
.path{font-family:ui-monospace,monospace;font-size:13px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.meta{font-size:12px;color:var(--muted);text-align:right;font-family:ui-monospace,monospace}
.details{display:none;border-top:1px solid var(--border);padding:16px;background:#0c0c0f}
.card.open .details{display:block}
pre,code{font-family:ui-monospace,monospace;font-size:12px}
table{width:100%;border-collapse:collapse;margin-top:8px}
th,td{text-align:left;padding:6px 8px;border-bottom:1px solid var(--border);vertical-align:top;font-size:12px}
th{color:var(--muted);font-weight:500}
button{background:var(--card);color:var(--text);border:1px solid var(--border);border-radius:8px;padding:6px 12px;font-size:12px;cursor:pointer}
button:hover{background:#18181b}
</style>
</head>
<body>
<header>
  <h1>BlueBird Debug Panel <span class="badge">APP_DEBUG=true</span></h1>
  <div style="display:flex;gap:8px;align-items:center">
    <span class="badge">{{ len .Entries }} requests</span>
    <button onclick="location.reload()">Refrescar</button>
  </div>
</header>
<main>
{{ if not .Entries }}
  <div class="card" style="padding:32px;text-align:center;color:var(--muted)">Todavía no hay requests registrados. Navegá tu app y recargá esta página.</div>
{{ else }}
  {{ range .Entries }}
  <div class="card">
    <div class="row" onclick="this.parentElement.classList.toggle('open')">
      <span class="method">{{ .Method }}</span>
      <span class="status {{ if lt .Status 300 }}s2{{ else if lt .Status 400 }}s3{{ else if lt .Status 500 }}s4{{ else }}s5{{ end }}">{{ .Status }}</span>
      <span class="path">{{ .Path }}</span>
      <span class="meta">{{ printf "%.2f" .DurationMs }} ms</span>
      <span class="meta">{{ len .Queries }} SQL</span>
    </div>
    <div class="details">
      <div style="display:flex;justify-content:space-between;margin-bottom:12px;color:var(--muted);font-size:12px">
        <span>Request ID: <code>{{ .ID }}</code></span>
        <span>{{ .Timestamp.Format "15:04:05.000" }}</span>
      </div>
      {{ if .Queries }}
      <strong>SQL Queries ({{ len .Queries }})</strong>
      <table>
        <thead><tr><th>Query</th><th>Args</th><th>Time</th><th>Error</th></tr></thead>
        <tbody>
        {{ range .Queries }}
          <tr>
            <td><code>{{ .Query }}</code></td>
            <td>{{ .ArgCount }}</td>
            <td>{{ .Duration }}</td>
            <td style="color:var(--err)">{{ .Err }}</td>
          </tr>
        {{ end }}
        </tbody>
      </table>
      {{ end }}
      <div style="margin-top:14px">
        <strong>Headers</strong>
        <table>
          <tbody>
          {{ range $k, $v := .Headers }}
            <tr><th style="width:220px">{{ $k }}</th><td><code>{{ $v }}</code></td></tr>
          {{ end }}
          </tbody>
        </table>
      </div>
    </div>
  </div>
  {{ end }}
{{ end }}
</main>
</body>
</html>`))

func (dc *debugCollector) pageHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = debugPanelTmpl.Execute(w, map[string]any{"Entries": dc.snapshot()})
}

type debugStatusWriter struct {
	http.ResponseWriter
	status int
}

func (w *debugStatusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *debugStatusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
