package bluebird

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"math"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/seip25/bluebird-go/auth"
	"github.com/seip25/bluebird-go/i18n"
	"github.com/seip25/bluebird-go/netutil"
	"github.com/seip25/bluebird-go/ratelimit"
	"github.com/seip25/bluebird-go/render"
	"github.com/seip25/bluebird-go/sse"
	"github.com/seip25/bluebird-go/upload"
)

// Ctx is the request context passed to handlers. It implements
// context.Context, so it can be passed directly to db and model:
//
//	users, err := model.All[User](c)
type Ctx struct {
	W   http.ResponseWriter
	R   *http.Request
	App *App

	status      int
	store       map[string]any
	tw          *trackWriter
	rawBody     []byte
	rawBodyErr  error
	rawBodyDone bool
}

type trackWriter struct {
	http.ResponseWriter
	written bool
	status  int
}

func (t *trackWriter) WriteHeader(code int) {
	if !t.written {
		t.written, t.status = true, code
	}
	t.ResponseWriter.WriteHeader(code)
}

func (t *trackWriter) Write(b []byte) (int, error) {
	if !t.written {
		t.written, t.status = true, http.StatusOK
	}
	return t.ResponseWriter.Write(b)
}

func (t *trackWriter) Flush() {
	t.written = true
	_ = http.NewResponseController(t.ResponseWriter).Flush()
}

func (t *trackWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	t.written = true
	return http.NewResponseController(t.ResponseWriter).Hijack()
}

func (t *trackWriter) Unwrap() http.ResponseWriter { return t.ResponseWriter }

// ─── context.Context ─────────────────────────────────────────────────────────

func (c *Ctx) Deadline() (time.Time, bool) { return c.R.Context().Deadline() }
func (c *Ctx) Done() <-chan struct{}       { return c.R.Context().Done() }
func (c *Ctx) Err() error                  { return c.R.Context().Err() }
func (c *Ctx) Value(key any) any           { return c.R.Context().Value(key) }

// Context returns the request context.
func (c *Ctx) Context() context.Context { return c.R.Context() }

// WithContext replaces the request context (e.g. after db.Tx).
func (c *Ctx) WithContext(ctx context.Context) { c.R = c.R.WithContext(ctx) }

// Written reports whether the response has started.
func (c *Ctx) Written() bool { return c.tw != nil && c.tw.written }

// ─── Request ─────────────────────────────────────────────────────────────────

// Method returns the HTTP method.
func (c *Ctx) Method() string { return c.R.Method }

// Path returns the URL path.
func (c *Ctx) Path() string { return c.R.URL.Path }

// Param returns a path parameter: route "/users/{id}" → c.Param("id").
func (c *Ctx) Param(name string) string { return c.R.PathValue(name) }

// ParamInt returns a path parameter as int64 (400 if invalid).
func (c *Ctx) ParamInt(name string) (int64, error) {
	n, err := strconv.ParseInt(c.R.PathValue(name), 10, 64)
	if err != nil {
		return 0, BadRequest("invalid " + name)
	}
	return n, nil
}

// Query returns a query string value (or def).
func (c *Ctx) Query(key string, def ...string) string {
	if v := c.R.URL.Query().Get(key); v != "" {
		return v
	}
	return first(def)
}

// QueryInt returns a query value as int (or def).
func (c *Ctx) QueryInt(key string, def int) int {
	if n, err := strconv.Atoi(c.R.URL.Query().Get(key)); err == nil {
		return n
	}
	return def
}

// QueryValues returns all query values.
func (c *Ctx) QueryValues() url.Values { return c.R.URL.Query() }

// FormValue returns a form value (urlencoded or multipart).
func (c *Ctx) FormValue(key string) string {
	if c.R.Form == nil {
		_ = c.R.ParseMultipartForm(32 << 20)
	}
	return c.R.FormValue(key)
}

// Header returns a request header.
func (c *Ctx) Header(key string) string { return c.R.Header.Get(key) }

// SetHeader sets a response header.
func (c *Ctx) SetHeader(key, value string) *Ctx { c.W.Header().Set(key, value); return c }

// Cookie returns a cookie value ("" if missing).
func (c *Ctx) Cookie(name string) string {
	if ck, err := c.R.Cookie(name); err == nil {
		return ck.Value
	}
	return ""
}

// SetCookie sets a cookie (Path "/", HttpOnly and SameSite=Lax by default).
func (c *Ctx) SetCookie(ck *http.Cookie) {
	if ck.Path == "" {
		ck.Path = "/"
	}
	if ck.SameSite == 0 {
		ck.SameSite = http.SameSiteLaxMode
	}
	http.SetCookie(c.W, ck)
}

// IP returns the client IP (see TRUSTED_PROXIES).
func (c *Ctx) IP() string { return netutil.ClientIP(c.R) }

// IsPartial reports whether bluebird.js requested a partial page.
func (c *Ctx) IsPartial() bool { return c.R.Header.Get("X-BB-Partial") == "1" }

// IsAction reports whether the request comes from a bluebird.js form/action.
func (c *Ctx) IsAction() bool { return c.R.Header.Get("X-BB-Action") != "" }

// WantsJSON reports whether the client expects JSON (fetch, /api/*, Accept).
func (c *Ctx) WantsJSON() bool { return netutil.WantsJSON(c.R) }

// Set stores a value for the rest of the request.
func (c *Ctx) Set(key string, v any) {
	if c.store == nil {
		c.store = map[string]any{}
	}
	c.store[key] = v
}

// Get reads a value stored with Set.
func (c *Ctx) Get(key string) any { return c.store[key] }

// Lang returns the request language (see i18n).
func (c *Ctx) Lang() string { return i18n.FromContext(c.R.Context()) }

// T translates a key in the request language.
func (c *Ctx) T(key string, args ...any) string { return i18n.T(c.Lang(), key, args...) }

// ─── Auth ────────────────────────────────────────────────────────────────────

// User returns the logged in identity (nil for guests).
func (c *Ctx) User() *auth.Identity { return auth.Current(c.R) }

// Login starts a session (encrypted cookie) and returns the token.
func (c *Ctx) Login(id auth.Identity, opts ...auth.Options) (string, error) {
	return auth.Login(c.W, id, opts...)
}

// Logout revokes the session and deletes the cookie.
func (c *Ctx) Logout() { auth.Logout(c.W, c.R) }

// ─── Responses ───────────────────────────────────────────────────────────────

// Status sets the status for the next response method.
func (c *Ctx) Status(code int) *Ctx { c.status = code; return c }

func (c *Ctx) code(def int) int {
	if c.status != 0 {
		return c.status
	}
	return def
}

// JSON writes v as JSON.
func (c *Ctx) JSON(v any) error {
	c.W.Header().Set("Content-Type", "application/json; charset=utf-8")
	c.W.WriteHeader(c.code(http.StatusOK))
	return json.NewEncoder(c.W).Encode(v)
}

// OK answers {"success": true, "message": …, "data": …}.
func (c *Ctx) OK(message string, data ...any) error {
	body := M{"success": true, "message": message}
	if len(data) > 0 {
		body["data"] = data[0]
	}
	return c.JSON(body)
}

// Fail answers {"success": false, "message": …} (default status 400).
func (c *Ctx) Fail(message string, code ...int) error {
	if len(code) > 0 {
		c.status = code[0]
	} else if c.status == 0 {
		c.status = http.StatusBadRequest
	}
	return c.JSON(M{"success": false, "message": message})
}

// Invalid answers 422 with the validation errors.
func (c *Ctx) Invalid(err error) error {
	c.status = 0
	c.App.handleError(c, err)
	return nil
}

// Redirect sends a redirect (303 after POST, 302 otherwise). For bluebird.js
// actions it answers {"redirect": url} so the client navigates without reload.
func (c *Ctx) Redirect(url string, code ...int) error {
	if c.IsAction() {
		return c.JSON(M{"success": true, "redirect": url})
	}
	status := http.StatusFound
	if c.R.Method != http.MethodGet && c.R.Method != http.MethodHead {
		status = http.StatusSeeOther
	}
	if len(code) > 0 {
		status = code[0]
	}
	http.Redirect(c.W, c.R, url, status)
	return nil
}

// Back redirects to the Referer (same origin only) or fallback.
func (c *Ctx) Back(fallback string) error {
	ref := c.R.Referer()
	if u, err := url.Parse(ref); err == nil && ref != "" && (u.Host == "" || u.Host == c.R.Host) {
		return c.Redirect(LocalURL(u.RequestURI(), fallback))
	}
	return c.Redirect(fallback)
}

// LocalURL returns to when it is a path of this site and fallback otherwise.
// Use it before redirecting to a value of the request (prevents open
// redirects): c.Redirect(bluebird.LocalURL(c.Query("from"), "/dashboard")).
func LocalURL(to, fallback string) string { return netutil.LocalPath(to, fallback) }

// Throttle registers one attempt for key in l. When the limit is exceeded it
// sets Retry-After and returns a 429 error to return from the handler.
//
// Use it to limit by account the routes that check a password or a code
// (ratelimit.PerIP alone lets an attacker with many addresses keep guessing):
//
//	if err := c.Throttle(loginAttempts, in.Email); err != nil {
//		return err
//	}
func (c *Ctx) Throttle(l *ratelimit.Limiter, key string) error {
	res := l.Allow(key)
	if res.Allowed {
		return nil
	}
	c.SetHeader("Retry-After", strconv.Itoa(int(math.Ceil(res.RetryAfter.Seconds()))))
	return NewError(http.StatusTooManyRequests, c.T("bluebird.http.429"))
}

// HTML writes raw HTML.
func (c *Ctx) HTML(html string) error {
	c.W.Header().Set("Content-Type", "text/html; charset=utf-8")
	c.W.WriteHeader(c.code(http.StatusOK))
	_, err := io.WriteString(c.W, html)
	return err
}

// Text writes plain text.
func (c *Ctx) Text(s string) error {
	c.W.Header().Set("Content-Type", "text/plain; charset=utf-8")
	c.W.WriteHeader(c.code(http.StatusOK))
	_, err := io.WriteString(c.W, s)
	return err
}

// Blob writes bytes with a content type.
func (c *Ctx) Blob(contentType string, data []byte) error {
	c.W.Header().Set("Content-Type", contentType)
	c.W.WriteHeader(c.code(http.StatusOK))
	_, err := c.W.Write(data)
	return err
}

// NoContent answers 204.
func (c *Ctx) NoContent() error { c.W.WriteHeader(http.StatusNoContent); return nil }

// File serves a file from disk (Range and caching supported).
func (c *Ctx) File(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return NotFound()
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		return NotFound()
	}
	http.ServeContent(c.W, c.R, st.Name(), st.ModTime(), f)
	return nil
}

// Attachment serves a file as a download with the given name.
func (c *Ctx) Attachment(path, name string) error {
	if name == "" {
		name = filepath.Base(path)
	}
	setAttachmentDisposition(c.W, name)
	return c.File(path)
}

// AttachmentBytes writes in-memory bytes as a file download with Content-Disposition.
func (c *Ctx) AttachmentBytes(name, contentType string, data []byte) error {
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	setAttachmentDisposition(c.W, name)
	if c.W.Header().Get("X-Content-Type-Options") == "" {
		c.W.Header().Set("X-Content-Type-Options", "nosniff")
	}
	return c.Blob(contentType, data)
}

func setAttachmentDisposition(w http.ResponseWriter, name string) {
	clean := strings.NewReplacer(`"`, "", "\r", "", "\n", "").Replace(name)
	if clean == "" {
		clean = "download"
	}
	w.Header().Set("Content-Disposition", `attachment; filename="`+clean+`"`)
}

// RawBody reads and caches the request body (respecting middleware.BodyLimit),
// restoring c.R.Body afterwards so subsequent Bind/ParseForm calls still work.
func (c *Ctx) RawBody() ([]byte, error) {
	if c.rawBodyDone {
		return c.rawBody, c.rawBodyErr
	}
	c.rawBodyDone = true
	if c.R == nil || c.R.Body == nil {
		return nil, nil
	}
	b, err := io.ReadAll(c.R.Body)
	if err != nil {
		c.rawBodyErr = err
		return nil, err
	}
	_ = c.R.Body.Close()
	c.rawBody = b
	c.R.Body = io.NopCloser(bytes.NewReader(b))
	c.R.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(b)), nil
	}
	return c.rawBody, nil
}

// Render renders a page of resources/views/pages with the layout.
//
//	return c.Render("dashboard", bluebird.M{"users": users}, render.Title("Panel"))
func (c *Ctx) Render(name string, data M, opts ...render.Option) error {
	if c.status != 0 {
		opts = append([]render.Option{render.Status(c.status)}, opts...)
	}
	return c.App.Views.Render(c.W, c.R, name, data, opts...)
}

// Upload stores the file of a multipart field (see package upload).
func (c *Ctx) Upload(field string, o upload.Options) (*upload.File, error) {
	if err := c.parseMultipart(); err != nil {
		return nil, err
	}
	_, fh, err := c.R.FormFile(field)
	if err != nil {
		if err == http.ErrMissingFile {
			return nil, upload.ErrEmpty
		}
		return nil, err
	}
	return upload.Save(fh, o)
}

// Uploads stores every file of a multipart field.
func (c *Ctx) Uploads(field string, o upload.Options) ([]*upload.File, error) {
	if err := c.parseMultipart(); err != nil {
		return nil, err
	}
	return upload.SaveAll(c.R.MultipartForm.File[field], o)
}

// Files returns the raw multipart files of a field.
func (c *Ctx) Files(field string) []*multipart.FileHeader {
	if c.parseMultipart() != nil || c.R.MultipartForm == nil {
		return nil
	}
	return c.R.MultipartForm.File[field]
}

func (c *Ctx) parseMultipart() error {
	if c.R.MultipartForm != nil {
		return nil
	}
	return c.R.ParseMultipartForm(32 << 20)
}

// SSE opens a Server-Sent Events stream.
func (c *Ctx) SSE() (*sse.Stream, error) { return sse.New(c.W, c.R) }

// FormError handles a failed form: bluebird.js / API requests get the usual
// 422 JSON, classic form posts re-render page with data plus "Errors", so the
// template can show {{ .Err "email" }} and {{ .Old "email" }} (pass the input
// as data["Old"]).
//
//	return c.FormError("login", err, bluebird.M{"Old": in}, render.Title("Login"))
func (c *Ctx) FormError(page string, err error, data M, opts ...render.Option) error {
	if c.WantsJSON() {
		return err
	}
	var verr interface{ Get(string) string }
	if !asGetter(err, &verr) {
		return err
	}
	view := M{}
	for k, v := range data {
		view[k] = v
	}
	view["Errors"] = verr
	return c.Status(http.StatusUnprocessableEntity).Render(page, view, opts...)
}
