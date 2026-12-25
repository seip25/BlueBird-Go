package bluebird_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/coder/websocket"
	bluebird "github.com/seip25/bluebird-go"
	"github.com/seip25/bluebird-go/admin"
	"github.com/seip25/bluebird-go/auth"
	"github.com/seip25/bluebird-go/config"
	"github.com/seip25/bluebird-go/middleware"
	"github.com/seip25/bluebird-go/model"
	"github.com/seip25/bluebird-go/ratelimit"
	"github.com/seip25/bluebird-go/render"
	"github.com/seip25/bluebird-go/seo"
	"github.com/seip25/bluebird-go/sse"
	"github.com/seip25/bluebird-go/table"
	"github.com/seip25/bluebird-go/upload"
	"github.com/seip25/bluebird-go/ws"
)

// These tests play the attacker against small but complete applications: a
// shop, a private area with uploads, an API, a chat and the admin panel. Each
// one sends real requests to a real server.

const scenarioKey = "0123456789abcdef0123456789abcdef-scenario"

type scItem struct {
	Name  string  `json:"name" validate:"trim,required"`
	Qty   int     `json:"qty" validate:"min=1,max=10"`
	Price float64 `json:"price" bind:"-"`
}

type scOrder struct {
	Items    []scItem          `json:"items"`
	Extra    map[string]scItem `json:"extra"`
	Gift     *scItem           `json:"gift"`
	Discount float64           `json:"discount" validate:"min=0,max=10"`
	Paid     bool              `json:"paid" bind:"-"`
}

type scProduct struct {
	model.Base
	Name   string `db:"name,size:100" json:"name"`
	Secret string `db:"secret,hidden" json:"-"`
}

func (scProduct) TableName() string { return "products" }

type scUser struct {
	model.Base
	Name     string `db:"name,size:100" json:"name"`
	Email    string `db:"email,unique" json:"email"`
	Password string `db:"password,hidden,hash" json:"-"`
	Role     string `db:"role,default:user" json:"role"`
	Active   bool   `db:"active,default:true" json:"active"`
}

func (scUser) TableName() string { return "users" }

type scenario struct {
	*bluebird.TestApp
	t   *testing.T
	srv *httptest.Server
}

func newScenario(t *testing.T, cfg map[string]string, routes func(a *bluebird.App)) *scenario {
	t.Helper()
	c := map[string]string{"APP_KEY": scenarioKey, "APP_DEBUG": "false", "APP_ENV": "production", "LOG_LEVEL": "error"}
	for k, v := range cfg {
		c[k] = v
	}
	fsys := fstest.MapFS{
		"public/css/app.css":              {Data: []byte("body{}")},
		"public/.env":                     {Data: []byte("SECRET=1")},
		"public/docs/a.txt":               {Data: []byte("a")},
		"app/secret.go":                   {Data: []byte("package app")},
		"resources/views/pages/echo.html": {Data: []byte(`<h1 title="{{ .q }}">{{ .q }}</h1><x-button :href=".q">go</x-button><x-input name="q" :value=".q" /><x-alert>{{ .q }}</x-alert>{{ datatable .rows "name" }}{{ carousel .slides }}<script>var q = {{ json .q }};</script>`)},
	}
	ta := bluebird.NewTestApp(t, bluebird.WithConfig(c), bluebird.WithFS(fsys))
	routes(ta.App)
	srv := httptest.NewServer(ta.App)
	t.Cleanup(srv.Close)
	return &scenario{TestApp: ta, t: t, srv: srv}
}

// raw sends the bytes as they are: http.Client would clean the path.
func (s *scenario) raw(request string) (status string, body string) {
	s.t.Helper()
	conn, err := net.Dial("tcp", s.srv.Listener.Addr().String())
	if err != nil {
		s.t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	_, _ = io.WriteString(conn, request)
	res, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		return "closed", ""
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.Status, string(b)
}

func (s *scenario) session(id auth.Identity) *http.Cookie {
	s.t.Helper()
	rec := httptest.NewRecorder()
	if _, err := auth.Login(rec, id); err != nil {
		s.t.Fatal(err)
	}
	return rec.Result().Cookies()[0]
}

func (s *scenario) do(r *http.Request) (*http.Response, string) {
	s.t.Helper()
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, Timeout: 20 * time.Second}
	res, err := c.Do(r)
	if err != nil {
		s.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res, string(b)
}

func (s *scenario) req(method, path, body string, kv ...string) *http.Request {
	s.t.Helper()
	r, err := http.NewRequest(method, s.srv.URL+path, strings.NewReader(body))
	if err != nil {
		s.t.Fatal(err)
	}
	for i := 0; i+1 < len(kv); i += 2 {
		if kv[i] == "Host" {
			r.Host = kv[i+1]
			continue
		}
		r.Header.Set(kv[i], kv[i+1])
	}
	return r
}

// ─── A shop: mass assignment, numbers that skip the validation ───────────────

func TestScenarioShopMassAssignment(t *testing.T) {
	var got scOrder
	s := newScenario(t, nil, func(a *bluebird.App) {
		a.SkipCSRF("/orders")
		a.Post("/orders", func(c *bluebird.Ctx) error {
			got = scOrder{}
			in, err := bluebird.Bind[scOrder](c)
			if err != nil {
				return err
			}
			got = in
			return c.OK("ok")
		})
	})
	post := func(body string) int {
		res, _ := s.do(s.req("POST", "/orders", body, "Content-Type", "application/json"))
		return res.StatusCode
	}
	if code := post(`{"paid":true,"Paid":true,"items":[{"name":"tv","qty":1,"price":0.01}],"gift":{"name":"x","qty":1,"price":1,"Price":1},"extra":{"a":{"name":"y","qty":1,"PRICE":1}}}`); code != 200 {
		t.Fatalf("a normal order: %d", code)
	}
	if got.Paid || got.Items[0].Price != 0 || got.Gift.Price != 0 || got.Extra["a"].Price != 0 {
		t.Errorf("the client filled protected fields: %+v gift=%+v", got, got.Gift)
	}
	for name, body := range map[string]string{
		"an invalid element of a list": `{"items":[{"name":"tv","qty":1},{"name":"tv","qty":-5}]}`,
		"an invalid element of a map":  `{"extra":{"a":{"name":"","qty":1}}}`,
		"NaN":                          `{"discount":"NaN"}`,
		"infinity":                     `{"discount":"Inf"}`,
		"an overflow":                  `{"discount":"1e999"}`,
		"another type":                 `{"items":"all"}`,
	} {
		if code := post(body); code != 422 && code != 400 {
			t.Errorf("%s was accepted: %d", name, code)
		}
	}
	deep := strings.Repeat(`{"items":[`, 20000)
	if code := post(deep); code != 400 {
		t.Errorf("deep JSON: %d", code)
	}
}

// ─── CSRF ────────────────────────────────────────────────────────────────────

func TestScenarioCSRF(t *testing.T) {
	var hits atomic.Int32
	s := newScenario(t, nil, func(a *bluebird.App) {
		h := func(c *bluebird.Ctx) error { hits.Add(1); return c.OK("done") }
		a.SkipCSRF("/api/hook")
		a.Post("/transfer", h, auth.Required())
		a.Post("/api/hook", h)
		a.Post("/api/hook/github", h)
		a.Post("/api/hooks-admin", h, auth.Required())
	})
	ck := s.session(auth.Identity{ID: 1, Name: "Ana"})
	attack := func(name, path string, body string, kv ...string) {
		r := s.req("POST", path, body, kv...)
		r.AddCookie(ck)
		before := hits.Load()
		if res, _ := s.do(r); res.StatusCode != 403 || hits.Load() != before {
			t.Errorf("%s: %d", name, res.StatusCode)
		}
	}
	form := "application/x-www-form-urlencoded"
	attack("form without token", "/transfer", "a=1", "Content-Type", form)
	attack("text/plain JSON", "/transfer", `{"a":1}`, "Content-Type", "text/plain", "Origin", "https://evil.com")
	attack("null origin", "/transfer", "a=1", "Content-Type", form, "Origin", "null")
	attack("invented bearer next to the cookie", "/transfer", "{}", "Authorization", "Bearer x", "Content-Type", "application/json")
	attack("invented API key next to the cookie", "/transfer", "{}", "X-API-Key", "x", "Content-Type", "application/json")
	attack("a route that starts like an exempt one", "/api/hooks-admin", "{}", "Content-Type", "application/json")
	attack("method override", "/transfer", "_method=GET", "Content-Type", form, "X-HTTP-Method-Override", "GET")
	attack("the token in the URL", "/transfer?_csrf=x", "", "Content-Type", form)
	for _, p := range []string{"/api/hook", "/api/hook/github"} {
		if res, _ := s.do(s.req("POST", p, "{}")); res.StatusCode != 200 {
			t.Errorf("exempt %s: %d", p, res.StatusCode)
		}
	}
	// ".." after an exempt prefix must not reach another route.
	for _, p := range []string{"/api/hook/../../transfer", "/api/hook/%2e%2e/%2e%2e/transfer", "/api/hook//../../transfer"} {
		before := hits.Load()
		s.raw("POST " + p + " HTTP/1.1\r\nHost: x\r\nCookie: " + ck.Name + "=" + ck.Value + "\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
		if hits.Load() != before {
			t.Errorf("%s reached a handler", p)
		}
	}
}

// ─── Sessions and tokens ─────────────────────────────────────────────────────

func TestScenarioSessionForgery(t *testing.T) {
	s := newScenario(t, map[string]string{"AUTH_REVOCATION": "memory"}, func(a *bluebird.App) {
		a.Get("/api/me", func(c *bluebird.Ctx) error { return c.JSON(c.User()) }, auth.Required())
		a.Post("/logout", func(c *bluebird.Ctx) error { c.Logout(); return c.OK("bye") })
	})
	status := func(token string, bearer bool) int {
		r := s.req("GET", "/api/me", "")
		if bearer {
			r.Header.Set("Authorization", "Bearer "+token)
		} else {
			r.AddCookie(&http.Cookie{Name: auth.CookieName(), Value: token})
		}
		res, _ := s.do(r)
		return res.StatusCode
	}
	ck := s.session(auth.Identity{ID: 7, Name: "Ana"})
	if status(ck.Value, false) != 200 {
		t.Fatal("the real session does not work")
	}
	b64 := base64.RawURLEncoding
	claims := b64.EncodeToString([]byte(`{"id":1,"role":"admin","exp":99999999999,"iat":1,"jti":"x"}`))
	none := b64.EncodeToString([]byte(`{"alg":"none"}`)) + "." + claims + "."
	hs := func(key string) string {
		u := b64.EncodeToString([]byte(`{"alg":"HS256"}`)) + "." + claims
		m := hmac.New(sha256.New, []byte(key))
		m.Write([]byte(u))
		return u + "." + b64.EncodeToString(m.Sum(nil))
	}
	flash, _ := auth.EncryptFor("flash", auth.Identity{ID: 1, SessionID: "x", IssuedAt: time.Now().Unix(), ExpiresAt: time.Now().Add(time.Hour).Unix()})
	plain, _ := auth.Encrypt("a 2FA secret")
	invite, _ := auth.SignJWT(map[string]any{"id": 1, "use": "invite", "exp": time.Now().Add(time.Hour).Unix()})
	raw, _ := b64.DecodeString(strings.TrimPrefix(ck.Value, "v1."))
	raw[len(raw)-1] ^= 1
	for name, tok := range map[string]string{
		"alg none": none, "HS256 with an empty key": hs(""), "HS256 with APP_KEY itself": hs(scenarioKey),
		"a token of another purpose": flash, "the same with the prefix of a session": strings.Replace(flash, "p1.", "v1.", 1),
		"a sealed value that is not a session": plain, "a JWT for another use": invite,
		"one bit changed": "v1." + b64.EncodeToString(raw), "empty": "v1.", "garbage": "v1.%%%", "dots": "...",
	} {
		if c := status(tok, false); c != 401 {
			t.Errorf("%s as a cookie: %d", name, c)
		}
		if c := status(tok, true); c != 401 {
			t.Errorf("%s as a bearer: %d", name, c)
		}
	}
	// A stolen cookie is useless once the user logs out.
	r := s.req("GET", "/api/me", "")
	r.AddCookie(ck)
	id, _ := auth.Parse(ck.Value)
	_ = auth.Revoke(id.SessionID, id.Expires())
	if res, _ := s.do(r); res.StatusCode != 401 {
		t.Errorf("replay after logout: %d", res.StatusCode)
	}
}

func TestScenarioKeyRotation(t *testing.T) {
	s := newScenario(t, map[string]string{"AUTH_REVOCATION": "memory"}, func(a *bluebird.App) {
		a.Get("/api/me", func(c *bluebird.Ctx) error { return c.JSON(c.User()) }, auth.Required())
	})
	ck := s.session(auth.Identity{ID: 7})
	jwt, _ := auth.IssueToken(auth.Identity{ID: 7}, time.Hour)
	secret, _ := auth.Encrypt("JBSWY3DP")
	env := filepath.Join(s.Dir, ".env")
	if err := os.WriteFile(env, []byte("APP_KEY="+scenarioKey+"\nAPP_NAME=x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.RunArgs([]string{"key:rotate"}); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(env)
	vals, _ := config.Parse(string(data), nil)
	if vals["APP_KEY"] == scenarioKey || vals["APP_PREVIOUS_KEYS"] != scenarioKey {
		t.Fatalf(".env after key:rotate:\n%s", data)
	}
	config.Set("APP_KEY", vals["APP_KEY"])
	for _, previous := range []string{scenarioKey, ""} {
		config.Set("APP_PREVIOUS_KEYS", previous)
		want := 200
		if previous == "" {
			want = 401
		}
		r := s.req("GET", "/api/me", "")
		r.AddCookie(ck)
		if res, _ := s.do(r); res.StatusCode != want {
			t.Errorf("session with previous=%q: %d", previous, res.StatusCode)
		}
		if res, _ := s.do(s.req("GET", "/api/me", "", "Authorization", "Bearer "+jwt)); res.StatusCode != want {
			t.Errorf("jwt with previous=%q: %d", previous, res.StatusCode)
		}
	}
	// key:reseal moves the stored secrets to the new key.
	config.Set("APP_PREVIOUS_KEYS", scenarioKey)
	ctx := context.Background()
	if _, err := s.DB.Exec(ctx, "CREATE TABLE users (id INTEGER PRIMARY KEY, totp_secret TEXT NOT NULL)"); err != nil {
		t.Fatal(err)
	}
	_, _ = s.DB.Exec(ctx, "INSERT INTO users VALUES (1, ?), (2, '')", secret)
	if err := s.RunArgs([]string{"key:reseal"}); err != nil {
		t.Fatal(err)
	}
	config.Set("APP_PREVIOUS_KEYS", "")
	var sealed, open string
	_ = s.DB.Value(ctx, &sealed, "SELECT totp_secret FROM users WHERE id = 1")
	if err := auth.Decrypt(sealed, &open); err != nil || open != "JBSWY3DP" {
		t.Errorf("after key:reseal: %q %v", open, err)
	}
}

// ─── Files: traversal and hidden files ───────────────────────────────────────

func TestScenarioStaticFiles(t *testing.T) {
	s := newScenario(t, nil, func(a *bluebird.App) {})
	up := filepath.Join(upload.Root(), "docs")
	_ = os.MkdirAll(up, 0o755)
	_ = os.WriteFile(filepath.Join(up, "x.txt"), []byte("mine"), 0o600)
	_ = os.WriteFile(filepath.Join(s.Dir, "outside.txt"), []byte("TOP-SECRET"), 0o600)
	_ = os.Symlink(filepath.Join(s.Dir, "outside.txt"), filepath.Join(up, "link.txt"))
	for _, p := range []string{
		"/.env", "/%2eenv", "/css/../.env", "/css/..%2f.env", "/..%2f..%2fapp/secret.go", "/../app/secret.go", "/%2e%2e/app/secret.go",
		"/css/", "/css", "/docs", "/..\\app\\secret.go", "/css/app.css%00.txt", "/_bb/../../go.mod", "/_bb/", "/_bb/debug", "/_bb/debug/api", "/_bb/dev-reload",
		"/uploads/", "/uploads/docs", "/uploads/docs/", "/uploads/../outside.txt", "/uploads/..%2foutside.txt", "/uploads/%2e%2e/outside.txt", "/uploads/docs/link.txt",
		"/uploads//etc/passwd", "/openapi.json", "/health/details",
	} {
		status, body := s.raw("GET " + p + " HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\r\n")
		if strings.HasPrefix(status, "200") || strings.Contains(body, "SECRET") || strings.Contains(body, "package app") || strings.Contains(body, `<a href="x.txt"`) {
			t.Errorf("%s: %s %.80q", p, status, body)
		}
	}
	if res, body := s.do(s.req("GET", "/uploads/docs/x.txt", "")); res.StatusCode != 200 || body != "mine" || !strings.HasPrefix(res.Header.Get("Content-Disposition"), "attachment") {
		t.Errorf("a normal upload: %d %q", res.StatusCode, body)
	}
	if _, body := s.do(s.req("GET", "/healthz", "")); strings.Contains(body, bluebird.Version) {
		t.Errorf("/healthz tells the version: %s", body)
	}
}

func TestScenarioUploads(t *testing.T) {
	s := newScenario(t, nil, func(a *bluebird.App) {
		a.SkipCSRF("/up")
		a.Post("/up", func(c *bluebird.Ctx) error {
			f, err := c.Upload("f", upload.Options{Types: []string{"*"}, Folder: c.R.FormValue("folder")})
			if err != nil {
				return bluebird.BadRequest(err.Error())
			}
			return c.JSON(f)
		})
	})
	send := func(filename, ctype, folder, content string) (int, upload.File) {
		var b bytes.Buffer
		w := multipart.NewWriter(&b)
		_ = w.WriteField("folder", folder)
		h := textproto.MIMEHeader{}
		h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="f"; filename=%q`, filename))
		h.Set("Content-Type", ctype)
		p, _ := w.CreatePart(h)
		_, _ = io.WriteString(p, content)
		_ = w.Close()
		res, body := s.do(s.req("POST", "/up", b.String(), "Content-Type", w.FormDataContentType()))
		var f upload.File
		_ = json.Unmarshal([]byte(body), &f)
		return res.StatusCode, f
	}
	for name, content := range map[string]string{
		"svg.png":  `<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"/>`,
		"page.jpg": "<!-- x --><html><script>alert(1)</script>",
		"a.php":    "<?php system($_GET['c']);",
		"bom.txt":  "\xEF\xBB\xBF<script>alert(1)</script>",
	} {
		if code, f := send(name, "image/png", "", content); code == 200 {
			t.Errorf("%s was accepted: %+v", name, f)
		}
	}
	png := "\x89PNG\r\n\x1a\n" + strings.Repeat("\x00", 64)
	for _, name := range []string{"../../../etc/cron.d/x", "..\\..\\x.exe", "a.php.png", "x.png\x00.php", strings.Repeat("a", 5000) + ".png"} {
		code, f := send(name, "text/html", "../../"+name, png)
		if code == 200 && (strings.Contains(f.Path, "..") || !strings.HasSuffix(f.Path, ".png")) {
			t.Errorf("%.40q stored as %q", name, f.Path)
		}
	}
	// Nothing was written outside the directory of uploads.
	entries, _ := os.ReadDir(filepath.Dir(upload.Root()))
	for _, e := range entries {
		if strings.Contains(e.Name(), "cron") || strings.HasSuffix(e.Name(), ".png") {
			t.Errorf("written outside: %s", e.Name())
		}
	}
}

// ─── A list with search and order: injection, hidden columns, huge pages ─────

func TestScenarioTableQueries(t *testing.T) {
	s := newScenario(t, nil, func(a *bluebird.App) {
		a.Get("/api/products", func(c *bluebird.Ctx) error {
			q := table.Parse(c.QueryValues(), table.Options{Sortable: []string{"id", "name"}, Filterable: []string{"name"}, DefaultSort: "id"})
			res, err := table.Paginate[scProduct](c, q, "name")
			if err != nil {
				return err
			}
			return c.JSON(res)
		})
	})
	ctx := context.Background()
	if _, err := s.DB.Exec(ctx, "CREATE TABLE products (id INTEGER PRIMARY KEY, name TEXT, secret TEXT, created_at DATETIME, updated_at DATETIME)"); err != nil {
		t.Fatal(err)
	}
	_, _ = s.DB.Exec(ctx, "INSERT INTO products VALUES (1,'100%','S3CR3T','2026-01-01 00:00:00','2026-01-01 00:00:00'),(2,'100x','S3CR3T','2026-01-01 00:00:00','2026-01-01 00:00:00')")
	total := func(q string) (int, string) {
		res, body := s.do(s.req("GET", "/api/products?"+q, ""))
		if res.StatusCode != 200 || strings.Contains(body, "S3CR3T") {
			t.Errorf("%s: %d %.200s", q, res.StatusCode, body)
		}
		var p struct {
			Total int               `json:"total"`
			Data  []json.RawMessage `json:"data"`
		}
		_ = json.Unmarshal([]byte(body), &p)
		return p.Total, body
	}
	for _, q := range []string{
		"sort=secret", "sort=id;DROP+TABLE+products", "sort=(SELECT+secret)", "dir=desc;--", "q='+OR+1=1--", "f_name='+OR+'1'='1",
		"f_secret=S3CR3T", "page=9223372036854775807&limit=100", "page=-1", "limit=1000000", "limit=-5", "page=1e9", "q=" + strings.Repeat("a", 7000),
	} {
		total(q)
	}
	if n, _ := total("q=100%25"); n != 1 {
		t.Errorf("%% is a wildcard in the search: %d", n)
	}
	if n, _ := total("f_secret=nope"); n != 2 {
		t.Errorf("a filter on a hidden column was applied: %d", n)
	}
}

// ─── XSS, redirects and headers ──────────────────────────────────────────────

func TestScenarioXSSAndRedirects(t *testing.T) {
	s := newScenario(t, nil, func(a *bluebird.App) {
		a.Get("/echo", func(c *bluebird.Ctx) error {
			q := c.Query("q")
			return c.Render("echo", bluebird.M{"q": q, "rows": []map[string]any{{"name": q}}, "slides": []any{map[string]any{"title": q, "image": q, "href": q}}},
				render.Title(q), render.Description(q), render.Canonical(q), render.Image(q), render.JSONLD(map[string]any{"name": q}))
		})
		a.Get("/go", func(c *bluebird.Ctx) error { return c.Redirect(bluebird.LocalURL(c.Query("next"), "/")) })
		a.Get("/back", func(c *bluebird.Ctx) error { return c.Back("/") })
		a.Get("/file", func(c *bluebird.Ctx) error { return c.SetHeader("X-Name", c.Query("q")).Text("ok") })
	})
	for _, q := range []string{`"><script>alert(1)</script>`, `</script><script>alert(1)</script>`, `' onmouseover='alert(1)`, `" autofocus onfocus="alert(1)`, `javascript:alert(1)`, " \tjava\nscript:alert(1)", "data:text/html,<script>alert(1)</script>"} {
		res, body := s.do(s.req("GET", "/echo?q="+url.QueryEscape(q), ""))
		if res.StatusCode != 200 {
			t.Fatalf("%q: %d %s", q, res.StatusCode, body)
		}
		low := strings.ToLower(body)
		for _, bad := range []string{"<script>alert(1)", `" onfocus=`, `" onmouseover=`, `href="javascript:`, `href="data:text`, "href=\" \tjava"} {
			if strings.Contains(low, bad) {
				t.Errorf("%q gives %q in the page", q, bad)
			}
		}
	}
	for _, next := range []string{"https://evil.com", "//evil.com", `/\evil.com`, "/\t/evil.com", "javascript:alert(1)", "/ok\r\nSet-Cookie: a=b", "http:evil.com", "///evil.com"} {
		res, _ := s.do(s.req("GET", "/go?next="+url.QueryEscape(next), ""))
		loc := res.Header.Get("Location")
		if loc != "/" || len(res.Header.Values("Set-Cookie")) > 1 {
			t.Errorf("next=%q goes to %q", next, loc)
		}
	}
	if res, _ := s.do(s.req("GET", "/back", "", "Referer", "https://evil.com/x")); res.Header.Get("Location") != "/" {
		t.Errorf("Back follows another site: %q", res.Header.Get("Location"))
	}
	if res, _ := s.do(s.req("GET", "/file?q=a%0d%0aSet-Cookie:%20x=1", "")); strings.Contains(fmt.Sprint(res.Header["Set-Cookie"]), "x=1") {
		t.Error("header injection")
	}
}

// ─── Caches between users ────────────────────────────────────────────────────

func TestScenarioPrivatePagesAreNotShared(t *testing.T) {
	s := newScenario(t, nil, func(a *bluebird.App) {
		page := func(c *bluebird.Ctx) error { return c.Render("echo", bluebird.M{"q": "x"}) }
		a.Get("/home", page, middleware.CacheControl("public, max-age=3600"))
		a.Get("/account", page)
		a.Get("/react", func(c *bluebird.Ctx) error { return c.React("Home", nil) })
	})
	ck := s.session(auth.Identity{ID: 3, Name: "Ana", Email: "ana@x.com", Data: map[string]any{"plan": "INTERNAL"}})
	for _, p := range []string{"/home", "/account", "/react"} {
		r := s.req("GET", p, "")
		r.AddCookie(ck)
		res, body := s.do(r)
		if cc := res.Header.Get("Cache-Control"); !strings.Contains(cc, "private") && !strings.Contains(cc, "no-store") {
			t.Errorf("%s of a logged-in user: Cache-Control %q", p, cc)
		}
		if id, _ := auth.Parse(ck.Value); p == "/react" && (strings.Contains(body, id.SessionID) || strings.Contains(body, "INTERNAL") || !strings.Contains(body, "ana@x.com")) {
			t.Errorf("the session in the React page: %s", body)
		}
	}
	if res, _ := s.do(s.req("GET", "/home", "")); !strings.Contains(res.Header.Get("Cache-Control"), "public") {
		t.Errorf("the public page is no longer cached: %q", res.Header.Get("Cache-Control"))
	}
}

func TestScenarioSitemapAndHost(t *testing.T) {
	routes := func(a *bluebird.App) {
		h := func(c *bluebird.Ctx) error { return c.Text("x") }
		for _, p := range []string{"/administracion", "/accounting", "/admin", "/admin/users", "/loginless", "/api/x"} {
			a.Get(p, h)
		}
		a.SEO(seo.Options{})
	}
	s := newScenario(t, map[string]string{"APP_URL": ""}, routes)
	res, body := s.do(s.req("GET", "/sitemap.xml", "", "Host", "evil.com", "X-Forwarded-Proto", "https"))
	if strings.Contains(res.Header.Get("Cache-Control"), "public") || strings.Contains(body, "https://") {
		t.Errorf("a sitemap made from the Host header must not be shared: %q %s", res.Header.Get("Cache-Control"), body)
	}
	for _, p := range []string{"/administracion", "/accounting", "/loginless"} {
		if !strings.Contains(body, p+"<") {
			t.Errorf("%s is public and is not in the sitemap", p)
		}
	}
	if strings.Contains(body, "/admin<") || strings.Contains(body, "/admin/") || strings.Contains(body, "/api/") {
		t.Errorf("private routes in the sitemap: %s", body)
	}
	_, robots := s.do(s.req("GET", "/robots.txt", ""))
	if !strings.Contains(robots, "Disallow: /admin/\n") || strings.Contains(robots, "Disallow: /admin\n") {
		t.Errorf("robots.txt:\n%s", robots)
	}

	s = newScenario(t, map[string]string{"APP_URL": "https://shop.com"}, routes)
	if _, body := s.do(s.req("GET", "/sitemap.xml", "", "Host", "evil.com")); strings.Contains(body, "evil.com") {
		t.Error("the Host header reached the sitemap")
	}
}

// ─── Content Security Policy ─────────────────────────────────────────────────

func TestScenarioStrictCSPDoesNotBlockTheFramework(t *testing.T) {
	s := newScenario(t, map[string]string{"TAILWIND_MODE": "play"}, func(a *bluebird.App) {
		a.Use(middleware.CSPWithNonce())
		a.Get("/", func(c *bluebird.Ctx) error { return c.Render("echo", bluebird.M{"q": `nonce="bb-x"`}) })
	})
	res, body := s.do(s.req("GET", "/", ""))
	csp := res.Header.Get("Content-Security-Policy")
	_, nonce, _ := strings.Cut(csp, "'nonce-")
	nonce, _, _ = strings.Cut(nonce, "'")
	if nonce == "" {
		t.Fatalf("no nonce: %q", csp)
	}
	for _, f := range []string{"bluebird.js", "tailwind.js"} {
		i := strings.Index(body, "/_bb/"+f)
		if i < 0 || !strings.Contains(body[i:i+strings.Index(body[i:], ">")], `nonce="`+nonce+`"`) {
			t.Errorf("%s has no nonce: the browser blocks it", f)
		}
	}
	if strings.Contains(body, "nonce=\"bb-") {
		t.Error("the internal mark reached the page")
	}
}

// ─── Chat and live updates after the session ends ────────────────────────────

func TestScenarioLiveConnectionsEndWithTheSession(t *testing.T) {
	hub := ws.NewHub(ws.Options{RequireAuth: true, PingInterval: 50 * time.Millisecond})
	var said atomic.Int32
	hub.On("chat", func(c *ws.Conn, m ws.Message) { said.Add(1) })
	broker := sse.NewBroker()
	broker.KeepAlive = 50 * time.Millisecond
	s := newScenario(t, map[string]string{"AUTH_REVOCATION": "memory"}, func(a *bluebird.App) {
		a.WS("/ws", hub)
		a.Get("/events", func(c *bluebird.Ctx) error { return broker.Serve(c.W, c.R, "news") }, auth.Required())
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	wsURL := "ws" + strings.TrimPrefix(s.srv.URL, "http") + "/ws"
	ck := s.session(auth.Identity{ID: 9})
	header := http.Header{"Cookie": {ck.Name + "=" + ck.Value}}

	if _, _, err := websocket.Dial(ctx, wsURL, nil); err == nil {
		t.Error("anonymous connection accepted")
	}
	evil := header.Clone()
	evil.Set("Origin", "https://evil.com")
	if _, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPHeader: evil}); err == nil {
		t.Error("connection from another site accepted")
	}
	c, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPHeader: header})
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	_ = c.Write(ctx, websocket.MessageText, []byte(`{"type":"join","room":"user:1"}`))
	_ = c.Write(ctx, websocket.MessageText, []byte(`{"type":"chat","data":"hi"}`))
	r := s.req("GET", "/events", "").WithContext(ctx)
	r.AddCookie(ck)
	stream, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Body.Close()
	time.Sleep(200 * time.Millisecond)
	if said.Load() != 1 {
		t.Fatalf("messages: %d", said.Load())
	}
	if hub.Count("user:1") != 0 {
		t.Error("the client joined the private room of another user")
	}

	if err := auth.RevokeUser(9); err != nil {
		t.Fatal(err)
	}
	for {
		_, _, err := c.Read(ctx)
		if err == nil {
			continue
		}
		if websocket.CloseStatus(err) != ws.StatusSessionEnded {
			t.Errorf("the socket did not end with the session: %v", err)
		}
		break
	}
	if _, err := io.Copy(io.Discard, stream.Body); err != nil {
		t.Errorf("the SSE stream did not end with the session: %v", err)
	}
}

// ─── The admin panel ─────────────────────────────────────────────────────────

func TestScenarioAdminDemotion(t *testing.T) {
	s := newScenario(t, map[string]string{"AUTH_REVOCATION": "memory"}, func(a *bluebird.App) {
		admin.Mount(a, admin.Options{Models: []any{&scUser{}}})
	})
	ctx := context.Background()
	if _, err := s.DB.Exec(ctx, "CREATE TABLE users (id INTEGER PRIMARY KEY, name TEXT, email TEXT UNIQUE, password TEXT, role TEXT DEFAULT 'user', active BOOLEAN DEFAULT 1, created_at TEXT, updated_at TEXT)"); err != nil {
		t.Fatal(err)
	}
	_, _ = s.DB.Exec(ctx, "INSERT INTO users VALUES (1,'Boss','boss@x.com','x','admin',1,'',''),(2,'Eve','eve@x.com','x','admin',1,'',''),(3,'<img src=x onerror=alert(1)>','c@x.com','x','user',1,'','')")
	boss, eve := auth.Identity{ID: 1, Role: "admin"}, s.session(auth.Identity{ID: 2, Role: "admin"})
	asEve := func() int {
		r := s.req("GET", "/admin/users", "")
		r.AddCookie(eve)
		res, _ := s.do(r)
		return res.StatusCode
	}
	if c := asEve(); c != 200 {
		t.Fatalf("eve is an admin: %d", c)
	}
	edit := func(form string) {
		t.Helper()
		r := s.AttachCSRF(s.NewRequest("POST", "/admin/users/2", strings.NewReader(form), "Content-Type", "application/x-www-form-urlencoded"))
		if res := s.DoAs(&boss, r); res.Code >= 400 {
			t.Fatalf("edit: %d %s", res.Code, res.String())
		}
	}
	edit("name=Eva&email=eve@x.com&role=admin&active=1")
	if c := asEve(); c != 200 {
		t.Errorf("changing the name closed the session: %d", c)
	}
	edit("name=Eva&email=eve@x.com&role=user&active=1")
	if c := asEve(); c == 200 {
		t.Error("a demoted admin still enters the panel with the old session")
	}
	user := s.session(auth.Identity{ID: 3, Role: "user"})
	for _, p := range []string{"/admin", "/admin/users", "/admin/users/rows", "/admin/users/2/edit", "/admin/2fa"} {
		r := s.req("GET", p, "")
		r.AddCookie(user)
		if res, _ := s.do(r); res.StatusCode == 200 {
			t.Errorf("a normal user opened %s", p)
		}
	}
	if res := s.DoAs(&boss, s.NewRequest("GET", "/admin/users/3/edit", nil)); strings.Contains(res.String(), "<img src=x") {
		t.Error("stored XSS in the form of the panel")
	}
}

// ─── Limits: forged addresses, simultaneous requests, big bodies ─────────────

func TestScenarioRateLimitEvasion(t *testing.T) {
	for proxies, headers := range map[string][]string{"0": {"X-Forwarded-For", "X-Real-IP", "Forwarded", "CF-Connecting-IP", "True-Client-IP"}, "1": {"X-Real-IP", "Forwarded", "CF-Connecting-IP"}} {
		var hits atomic.Int32
		s := newScenario(t, map[string]string{"TRUSTED_PROXIES": proxies}, func(a *bluebird.App) {
			a.SkipCSRF("/login")
			a.Post("/login", func(c *bluebird.Ctx) error { hits.Add(1); return c.OK("x") }, ratelimit.PerIP(5, time.Hour))
		})
		var wg sync.WaitGroup
		for i := 0; i < 60; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				r := s.req("POST", "/login", "")
				for _, h := range headers {
					r.Header.Set(h, fmt.Sprintf("10.0.0.%d", i))
				}
				if proxies == "1" { // the last entry is the one the proxy adds
					r.Header.Set("X-Forwarded-For", fmt.Sprintf("10.9.0.%d, 203.0.113.7", i))
				}
				s.do(r)
			}()
		}
		wg.Wait()
		if n := hits.Load(); n != 5 {
			t.Errorf("proxies=%s: %d requests got through, want 5", proxies, n)
		}
	}
}

func TestScenarioSharedRateLimit(t *testing.T) {
	s := newScenario(t, nil, func(a *bluebird.App) {})
	// Two processes with the same database: a limiter each.
	a, b := ratelimit.New(10, time.Hour).Shared("login", s.DB), ratelimit.New(10, time.Hour).Shared("login", s.DB)
	other := ratelimit.New(10, time.Hour).Shared("otp", s.DB)
	var allowed atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			l := a
			if i%2 == 0 {
				l = b
			}
			if l.Allow("ana@x.com").Allowed {
				allowed.Add(1)
			}
		}()
	}
	wg.Wait()
	if n := allowed.Load(); n != 10 {
		t.Errorf("%d attempts got through in two processes, want 10", n)
	}
	if !other.Allow("ana@x.com").Allowed || !a.Allow("bob@x.com").Allowed {
		t.Error("limiters or keys share the counter")
	}
	if r := a.Allow("ana@x.com"); r.Allowed || r.RetryAfter <= 0 {
		t.Errorf("%+v", r)
	}
	b.Reset("ana@x.com")
	if !a.Allow("ana@x.com").Allowed {
		t.Error("Reset of one process did not reach the other")
	}
}

func TestScenarioHeavyRequests(t *testing.T) {
	s := newScenario(t, map[string]string{"MAX_BODY_SIZE": "100000"}, func(a *bluebird.App) {
		a.SkipCSRF("/in")
		a.Post("/in", func(c *bluebird.Ctx) error {
			var m map[string]any
			if err := c.Decode(&m); err != nil {
				return err
			}
			return c.OK("ok")
		})
		a.Get("/lang", func(c *bluebird.Ctx) error { return c.Text(c.Lang()) })
	})
	pr, pw := io.Pipe() // chunked: no Content-Length to check
	go func() {
		for i := 0; i < 1000; i++ {
			if _, err := pw.Write(bytes.Repeat([]byte("a"), 1000)); err != nil {
				return
			}
		}
		pw.Close()
	}()
	r, _ := http.NewRequest("POST", s.srv.URL+"/in", pr)
	r.Header.Set("Content-Type", "application/json")
	if res, _ := s.do(r); res.StatusCode != 413 && res.StatusCode != 400 {
		t.Errorf("a body over the limit: %d", res.StatusCode)
	}
	var form strings.Builder
	for i := 0; i < 9000; i++ {
		fmt.Fprintf(&form, "k%d=1&", i)
	}
	start := time.Now()
	s.do(s.req("POST", "/in", form.String(), "Content-Type", "application/x-www-form-urlencoded"))
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("a form with many fields took %s", d)
	}
	for _, l := range []string{"../../etc/passwd", "<script>", strings.Repeat("x", 3000), "es\r\nSet-Cookie: a=b"} {
		res, body := s.do(s.req("GET", "/lang?lang="+url.QueryEscape(l), ""))
		if res.StatusCode != 200 || len(body) > 10 || strings.Contains(fmt.Sprint(res.Header["Set-Cookie"]), "a=b") {
			t.Errorf("lang=%.20q: %d %.40q", l, res.StatusCode, body)
		}
	}
}
