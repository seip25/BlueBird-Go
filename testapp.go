package bluebird

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/seip25/bluebird-go/auth"
	"github.com/seip25/bluebird-go/config"
	"github.com/seip25/bluebird-go/csrf"
	"github.com/seip25/bluebird-go/db"
)

// TestingT is the minimal subset of *testing.T required by NewTestApp.
// Using an interface avoids importing "testing" in non-test files, keeping
// -test.* flags out of compiled application binaries.
type TestingT interface {
	Helper()
	TempDir() string
	Cleanup(func())
	Fatal(args ...any)
	Fatalf(format string, args ...any)
}

// TestResponse captures the status, headers, and body of an HTTP test request
// without importing net/http/httptest into non-test binaries.
type TestResponse struct {
	Code    int
	Headers http.Header
	Body    *bytes.Buffer
}

// Header implements http.ResponseWriter.
func (r *TestResponse) Header() http.Header { return r.Headers }

// WriteHeader records the HTTP status code.
func (r *TestResponse) WriteHeader(code int) {
	if r.Code == 0 {
		r.Code = code
	}
}

// Write appends response body bytes, defaulting status to 200 OK.
func (r *TestResponse) Write(p []byte) (int, error) {
	if r.Code == 0 {
		r.Code = http.StatusOK
	}
	return r.Body.Write(p)
}

// String returns the response body as a string.
func (r *TestResponse) String() string { return r.Body.String() }

// Bytes returns the raw response body bytes.
func (r *TestResponse) Bytes() []byte { return r.Body.Bytes() }

// JSON decodes the response body JSON into dst.
func (r *TestResponse) JSON(dst any) error { return json.Unmarshal(r.Body.Bytes(), dst) }

// Cookies parses Set-Cookie headers from the response.
func (r *TestResponse) Cookies() []*http.Cookie {
	return (&http.Response{Header: r.Headers}).Cookies()
}

// TestApp wraps an isolated *App with its own temporary directory and SQLite
// database (never touching db.Default()), making parallel httptest suites safe.
type TestApp struct {
	*App
	T          TestingT
	Dir        string
	DB         *db.DB
	restoreCfg *config.State
	ownsDB     bool
}

// NewTestApp creates an isolated App bound to t.TempDir() and a dedicated
// SQLite database inside it (unless WithoutDB() or WithDB() is provided).
// Unlike bluebird.New, NewTestApp skips loading .env from the working directory
// by default unless WithDir(...) is explicitly supplied, and does not mutate db.Default().
func NewTestApp(t TestingT, opts ...Option) *TestApp {
	t.Helper()

	var probe options
	for _, fn := range opts {
		fn(&probe)
	}

	var prevCfg *config.State
	if probe.cleanConfig || len(probe.configOverrides) > 0 || probe.dir != "" {
		snap := config.Snapshot()
		prevCfg = &snap
	}

	dir := probe.dir
	if dir == "" {
		dir = t.TempDir()
	}

	var testDB *db.DB
	ownsDB := false
	if probe.db != nil {
		testDB = probe.db
	} else if !probe.noTestDB {
		d, err := db.Open(db.Config{
			Type: db.SQLite,
			File: filepath.Join(dir, "test.db"),
		})
		if err != nil {
			t.Fatalf("bluebird.NewTestApp: open test db: %v", err)
		}
		testDB = d
		ownsDB = true
	}

	merged := make([]Option, 0, len(opts)+6)
	merged = append(merged,
		withNoGlobalLogger(),
		WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))),
	)
	if probe.dir == "" {
		merged = append(merged, WithDir(dir), withSkipConfigLoad())
	}
	if testDB != nil && probe.db == nil {
		merged = append(merged, WithDB(testDB))
	}
	merged = append(merged, opts...)

	app := New(merged...)
	ta := &TestApp{
		App:        app,
		T:          t,
		Dir:        dir,
		DB:         testDB,
		restoreCfg: prevCfg,
		ownsDB:     ownsDB,
	}
	t.Cleanup(func() {
		ta.Close()
	})
	return ta
}

// Context returns a background context bound to the TestApp's isolated DB.
func (ta *TestApp) Context() context.Context {
	if ta.DB == nil {
		return context.Background()
	}
	return db.WithDB(context.Background(), ta.DB)
}

// Close closes the isolated test database (if owned) and restores any snapshotted config.
func (ta *TestApp) Close() {
	if ta.ownsDB && ta.DB != nil {
		_ = ta.DB.Close()
		ta.DB = nil
		ta.App.DB = nil
	}
	if ta.restoreCfg != nil {
		config.Restore(*ta.restoreCfg)
		ta.restoreCfg = nil
	}
}

// Do dispatches r through the App's full middleware and router stack.
func (ta *TestApp) Do(r *http.Request) *TestResponse {
	ta.T.Helper()
	if r.RemoteAddr == "" {
		r.RemoteAddr = "127.0.0.1:12345"
	}
	rec := &TestResponse{
		Headers: make(http.Header),
		Body:    &bytes.Buffer{},
	}
	ta.ServeHTTP(rec, r)
	if rec.Code == 0 {
		rec.Code = http.StatusOK
	}
	return rec
}

// Call builds and executes an HTTP request against the TestApp.
// Optional headers are passed as alternating key, value pairs.
func (ta *TestApp) Call(method, target string, body io.Reader, headers ...string) *TestResponse {
	ta.T.Helper()
	req := ta.NewRequest(method, target, body, headers...)
	return ta.Do(req)
}

// CallJSON marshals payload as JSON and executes an HTTP request against the TestApp.
func (ta *TestApp) CallJSON(method, target string, payload any, headers ...string) *TestResponse {
	ta.T.Helper()
	var body io.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			ta.T.Fatalf("bluebird.TestApp.CallJSON: %v", err)
		}
		body = bytes.NewReader(b)
	}
	req := ta.NewRequest(method, target, body, headers...)
	if req.Header.Get("Content-Type") == "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if req.Header.Get("Accept") == "" {
		req.Header.Set("Accept", "application/json")
	}
	return ta.Do(req)
}

// DoAs injects id into r's context before dispatching r through the TestApp.
func (ta *TestApp) DoAs(id *auth.Identity, r *http.Request) *TestResponse {
	ta.T.Helper()
	if id != nil {
		r = r.WithContext(auth.WithIdentity(r.Context(), id))
	}
	return ta.Do(r)
}

// NewRequest constructs an *http.Request targeting http://example.com with optional header pairs.
func (ta *TestApp) NewRequest(method, target string, body io.Reader, headers ...string) *http.Request {
	ta.T.Helper()
	if !strings.HasPrefix(target, "http://") && !strings.HasPrefix(target, "https://") {
		if !strings.HasPrefix(target, "/") {
			target = "/" + target
		}
		target = "http://example.com" + target
	}
	req, err := http.NewRequest(method, target, body)
	if err != nil {
		ta.T.Fatalf("bluebird.TestApp.NewRequest: %v", err)
	}
	req.RemoteAddr = "127.0.0.1:12345"
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	return req
}

// AttachCSRF fetches a fresh CSRF cookie from /healthz and attaches both the
// cookie and matching X-CSRF-Token header onto r, returning r for inline chaining.
func (ta *TestApp) AttachCSRF(r *http.Request) *http.Request {
	ta.T.Helper()
	res := ta.Call(http.MethodGet, "/healthz", nil)
	for _, ck := range res.Cookies() {
		if ck.Name == csrf.CookieName {
			r.AddCookie(ck)
			r.Header.Set("X-CSRF-Token", ck.Value)
			return r
		}
	}
	ta.T.Fatal("bluebird.TestApp.AttachCSRF: CSRF cookie not issued")
	return r
}
