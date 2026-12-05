package bluebird_test

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/coder/websocket"
	bluebird "github.com/seip25/bluebird-go"
	"github.com/seip25/bluebird-go/auth"
	"github.com/seip25/bluebird-go/csrf"
	"github.com/seip25/bluebird-go/db"
	"github.com/seip25/bluebird-go/middleware"
	"github.com/seip25/bluebird-go/render"
	"github.com/seip25/bluebird-go/seo"
	"github.com/seip25/bluebird-go/ws"
)

type registerInput struct {
	Name  string `json:"name" validate:"trim,required,min=2"`
	Email string `json:"email" validate:"trim,lower,required,email"`
	Role  string `json:"role" bind:"-"`
}

func newTestApp(t *testing.T) (*bluebird.App, *httptest.Server, *http.Client) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("APP_ENV", "testing")
	t.Setenv("APP_DEBUG", "false")
	t.Setenv("APP_NAME", "Demo")
	t.Setenv("APP_KEY", strings.Repeat("k", 40))
	t.Setenv("APP_DATA_DIR", dir)
	t.Setenv("LOG_LEVEL", "error")
	t.Setenv("AUTH_REVOCATION", "memory")
	d, err := db.Open(db.Config{File: filepath.Join(dir, "app.db")})
	if err != nil {
		t.Fatal(err)
	}
	db.SetDefault(d)
	t.Cleanup(func() { d.Close(); db.SetDefault(nil) })

	project := fstest.MapFS{
		"resources/views/pages/home.html":  {Data: []byte(`<h1>{{ .T "hello" "name" .name }}</h1>{{ define "scripts" }}<script>window.x=1</script>{{ end }}`)},
		"resources/views/pages/form.html":  {Data: []byte(`<form method="post">{{ .CSRF }}</form>`)},
		"resources/views/pages/plain.html": {Data: []byte(`{{/* layout: none */}}<p>plain {{ .Path }}</p>`)},
		"resources/views/pages/me.html":    {Data: []byte(`{{ if .Auth }}hola {{ .User.Name }}{{ else }}guest{{ end }}`)},
		"resources/lang/es.json":           {Data: []byte(`{"hello": "Hola {name}"}`)},
		"public/css/app.css":               {Data: []byte(`body{}`)},
		"public/robots-not.txt":            {Data: []byte(`x`)},
	}
	app := bluebird.New(bluebird.WithFS(project), bluebird.WithDir(dir))
	app.Get("/", func(c *bluebird.Ctx) error {
		return c.Render("home", bluebird.M{"name": "Ana"}, render.Title("Inicio"), render.Description("Desc"), render.JSONLD(map[string]any{"@type": "WebPage", "name": "</script>"}))
	})
	app.Get("/form", func(c *bluebird.Ctx) error { return c.Render("form", nil) })
	app.Get("/plain", func(c *bluebird.Ctx) error { return c.Render("plain", nil) })
	app.Get("/me", func(c *bluebird.Ctx) error { return c.Render("me", nil) })
	app.Post("/register", func(c *bluebird.Ctx) error {
		in, err := bluebird.Bind[registerInput](c)
		if err != nil {
			return err
		}
		if in.Role != "" {
			t.Errorf("bind:\"-\" field was filled: %q", in.Role)
		}
		return c.OK("ok", in)
	})
	app.Post("/login", func(c *bluebird.Ctx) error {
		if _, err := c.Login(auth.Identity{ID: 7, Name: "Ana", Role: "admin"}); err != nil {
			return err
		}
		return c.Redirect("/me")
	})
	app.Post("/logout", func(c *bluebird.Ctx) error { c.Logout(); return c.Redirect("/me") })
	admin := app.Group("/admin", auth.Role("admin"))
	admin.Get("", func(c *bluebird.Ctx) error { return c.Text("admin area") })
	app.Get("/users/{id}", func(c *bluebird.Ctx) error {
		id, err := c.ParamInt("id")
		if err != nil {
			return err
		}
		return c.JSON(bluebird.M{"id": id})
	}).Name("user.show")
	app.Get("/panic", func(c *bluebird.Ctx) error { panic("boom") })
	hub := ws.NewHub()
	hub.On("echo", func(conn *ws.Conn, m ws.Message) { conn.Send("echo", m.Text()) })
	app.WS("/ws", hub)
	app.SEO(seo.Options{})

	srv := httptest.NewServer(app)
	t.Cleanup(srv.Close)
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return app, srv, client
}

func get(t *testing.T, c *http.Client, url string, headers ...string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest("GET", url, nil)
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	res, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	return res, string(b)
}

func TestRenderLayoutPartialAndSEO(t *testing.T) {
	app, srv, c := newTestApp(t)
	res, body := get(t, c, srv.URL+"/")
	if res.StatusCode != 200 {
		t.Fatalf("status %d: %s", res.StatusCode, body)
	}
	for _, want := range []string{"<title>Inicio - Demo</title>", `content="Desc"`, "<h1>Hola Ana</h1>", `data-bb-outlet`, `/_bb/bluebird.js?v=`, `<link rel="stylesheet" href="/css/app.css?v=`, `<script>window.x=1</script></main>`, `</script>`, `name="csrf-token" content="`} {
		if !strings.Contains(body, want) {
			t.Errorf("full page missing %q\n%s", want, body)
		}
	}
	if res.Header.Get("X-Content-Type-Options") != "nosniff" || res.Header.Get("X-Request-ID") == "" {
		t.Error("default security headers missing")
	}
	// Partial: only the page, no layout scripts.
	res, body = get(t, c, srv.URL+"/", "X-BB-Partial", "1", "X-BB-Layout", "base")
	if res.Header.Get("X-BB-Partial") != "1" || strings.Contains(body, "bluebird.js") || !strings.Contains(body, "<h1>Hola Ana</h1>") {
		t.Fatalf("partial wrong: %v\n%s", res.Header, body)
	}
	// Different layout requested → full page.
	res, _ = get(t, c, srv.URL+"/", "X-BB-Partial", "1", "X-BB-Layout", "admin")
	if res.Header.Get("X-BB-Partial") == "1" {
		t.Fatal("partial with a different layout")
	}
	_, body = get(t, c, srv.URL+"/plain")
	if strings.TrimSpace(body) != "<p>plain /plain</p>" {
		t.Fatalf("layout none: %q", body)
	}
	// Static + cache busting.
	res, body = get(t, c, srv.URL+"/css/app.css?v=1")
	if res.StatusCode != 200 || body != "body{}" || !strings.Contains(res.Header.Get("Cache-Control"), "immutable") {
		t.Fatalf("static: %d %q %v", res.StatusCode, body, res.Header)
	}
	if u := app.Views.AssetURL("css/app.css"); !regexp.MustCompile(`^/css/app.css\?v=[0-9a-f]{10}$`).MatchString(u) {
		t.Fatalf("asset url %s", u)
	}
	// 404 page and JSON.
	res, body = get(t, c, srv.URL+"/nope")
	if res.StatusCode != 404 || !strings.Contains(body, "404") {
		t.Fatalf("404 page: %d", res.StatusCode)
	}
	res, body = get(t, c, srv.URL+"/nope", "Accept", "application/json")
	if res.StatusCode != 404 || !strings.Contains(body, `"success":false`) {
		t.Fatalf("404 json: %s", body)
	}
	// Panic → 500.
	res, _ = get(t, c, srv.URL+"/panic")
	if res.StatusCode != 500 {
		t.Fatalf("panic status %d", res.StatusCode)
	}
	// Params and named routes.
	_, body = get(t, c, srv.URL+"/users/42")
	if !strings.Contains(body, `"id":42`) || app.URL("user.show", "id", 9) != "/users/9" {
		t.Fatalf("params: %s", body)
	}
	res, _ = get(t, c, srv.URL+"/users/abc")
	if res.StatusCode != 400 {
		t.Fatalf("bad param status %d", res.StatusCode)
	}
	// Trailing slash redirect.
	res, _ = get(t, c, srv.URL+"/form/")
	if res.StatusCode != 301 || res.Header.Get("Location") != "/form" {
		t.Fatalf("trailing slash: %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	// Sitemap & robots.
	_, body = get(t, c, srv.URL+"/sitemap.xml")
	if !strings.Contains(body, "/form</loc>") || strings.Contains(body, "/admin") || strings.Contains(body, "{id}") {
		t.Fatalf("sitemap:\n%s", body)
	}
	_, body = get(t, c, srv.URL+"/healthz")
	if !strings.Contains(body, `"ok"`) {
		t.Fatalf("healthz %s", body)
	}
}

func csrfToken(t *testing.T, c *http.Client, base string) string {
	_, body := get(t, c, base+"/form")
	m := regexp.MustCompile(`name="_csrf" value="([^"]+)"`).FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("no csrf input in %s", body)
	}
	return m[1]
}

func TestCSRFBindAndAuth(t *testing.T) {
	_, srv, c := newTestApp(t)
	token := csrfToken(t, c, srv.URL)

	post := func(path, ct, body string, headers ...string) (*http.Response, string) {
		req, _ := http.NewRequest("POST", srv.URL+path, strings.NewReader(body))
		req.Header.Set("Content-Type", ct)
		for i := 0; i+1 < len(headers); i += 2 {
			req.Header.Set(headers[i], headers[i+1])
		}
		res, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		return res, string(b)
	}
	// Without token → 403.
	res, _ := post("/register", "application/json", `{"name":"Ana","email":"a@b.co"}`, "Accept", "application/json")
	if res.StatusCode != 403 {
		t.Fatalf("csrf not enforced: %d", res.StatusCode)
	}
	// Cross-site browser request → 403 even with token.
	res, _ = post("/register", "application/json", `{}`, "X-CSRF-Token", token, "Sec-Fetch-Site", "cross-site")
	if res.StatusCode != 403 {
		t.Fatalf("cross origin allowed: %d", res.StatusCode)
	}
	// Validation errors → 422 with fields.
	res, body := post("/register", "application/json", `{"name":"A","email":"nope"}`, "X-CSRF-Token", token, "Accept", "application/json")
	if res.StatusCode != 422 {
		t.Fatalf("validation status %d %s", res.StatusCode, body)
	}
	var out struct {
		Errors []struct{ Field, Message string }
	}
	_ = json.Unmarshal([]byte(body), &out)
	if len(out.Errors) != 2 || out.Errors[0].Field != "name" || !strings.Contains(out.Errors[1].Message, "email") {
		t.Fatalf("errors: %s", body)
	}
	// Valid JSON with mass assignment attempt.
	res, body = post("/register", "application/json", `{"name":" Ana ","email":"ANA@X.COM","role":"admin"}`, "X-CSRF-Token", token)
	if res.StatusCode != 200 || !strings.Contains(body, `"email":"ana@x.com"`) || !strings.Contains(body, `"name":"Ana"`) {
		t.Fatalf("bind json: %d %s", res.StatusCode, body)
	}
	// Form encoded with _csrf field.
	form := url.Values{"_csrf": {token}, "name": {"Bob"}, "email": {"bob@x.com"}}
	res, body = post("/register", "application/x-www-form-urlencoded", form.Encode())
	if res.StatusCode != 200 || !strings.Contains(body, "bob@x.com") {
		t.Fatalf("bind form: %d %s", res.StatusCode, body)
	}

	// Auth: guarded route redirects to login.
	res, _ = get(t, c, srv.URL+"/admin")
	if res.StatusCode != 303 || !strings.HasPrefix(res.Header.Get("Location"), "/login?from=%2Fadmin") {
		t.Fatalf("guard: %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	res, _ = post("/login", "application/x-www-form-urlencoded", url.Values{"_csrf": {token}}.Encode())
	if res.StatusCode != 303 {
		t.Fatalf("login status %d", res.StatusCode)
	}
	_, body = get(t, c, srv.URL+"/me")
	if !strings.Contains(body, "hola Ana") {
		t.Fatalf("session not loaded: %s", body)
	}
	_, body = get(t, c, srv.URL+"/admin")
	if body != "admin area" {
		t.Fatalf("role guard: %s", body)
	}
	// bluebird.js actions get JSON redirects.
	_, body = post("/login", "application/json", `{}`, "X-CSRF-Token", token, "X-BB-Action", "1")
	if !strings.Contains(body, `"redirect":"/me"`) {
		t.Fatalf("action redirect: %s", body)
	}
	// Logout revokes the session even if the cookie is replayed.
	u, _ := url.Parse(srv.URL)
	old := c.Jar.Cookies(u)
	post("/logout", "application/x-www-form-urlencoded", url.Values{"_csrf": {token}}.Encode())
	c.Jar.SetCookies(u, old)
	_, body = get(t, c, srv.URL+"/me")
	if !strings.Contains(body, "guest") {
		t.Fatalf("revoked session still valid: %s", body)
	}
	// Bearer JWT.
	jwt, err := auth.IssueToken(auth.Identity{ID: 1, Name: "Api", Role: "admin"}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	plain := &http.Client{}
	_, body = get(t, plain, srv.URL+"/admin", "Authorization", "Bearer "+jwt)
	if body != "admin area" {
		t.Fatalf("bearer: %s", body)
	}
	_, body = get(t, plain, srv.URL+"/admin", "Authorization", "Bearer "+jwt+"x", "Accept", "application/json")
	if !strings.Contains(body, "Unauthorized") {
		t.Fatalf("tampered jwt accepted: %s", body)
	}
}

func TestWebSocket(t *testing.T) {
	_, srv, _ := newTestApp(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	read := func() map[string]any {
		_, data, err := conn.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		_ = json.Unmarshal(data, &m)
		return m
	}
	if m := read(); m["type"] != "welcome" {
		t.Fatalf("welcome: %v", m)
	}
	_ = conn.Write(ctx, websocket.MessageText, []byte(`{"type":"echo","data":"hola"}`))
	if m := read(); m["type"] != "echo" || m["data"] != "hola" {
		t.Fatalf("echo: %v", m)
	}
	_ = conn.Write(ctx, websocket.MessageText, []byte(`{"type":"ping"}`))
	if m := read(); m["type"] != "pong" {
		t.Fatalf("pong: %v", m)
	}
}

func TestRawBodyBindMapAttachmentAndCSRFExempt(t *testing.T) {
	ta := bluebird.NewTestApp(t,
		bluebird.WithCSRFExempt("/api/webhooks", "/api/nube/"),
	)
	ta.SkipCSRF("/dynamic-hook/")

	// Webhook verifies HMAC on RawBody() and then decodes JSON into map.
	ta.Post("/api/webhooks/mp", func(c *bluebird.Ctx) error {
		raw, err := c.RawBody()
		if err != nil {
			return err
		}
		// Calling RawBody twice returns cached bytes cleanly and keeps BindMap working.
		raw2, err := c.RawBody()
		if err != nil {
			return err
		}
		var m map[string]any
		if err := c.BindMap(&m); err != nil {
			return err
		}
		return c.JSON(bluebird.M{"len": len(raw), "same": string(raw) == string(raw2), "action": m["action"]})
	})

	ta.Post("/api/nube/sync", func(c *bluebird.Ctx) error {
		return c.JSON(bluebird.M{"ok": true})
	})
	ta.Post("/dynamic-hook/paypal", func(c *bluebird.Ctx) error {
		return c.JSON(bluebird.M{"ok": true})
	})

	// Form/JSON flexible config endpoint using Bind(&m).
	ta.Post("/api/configuracion", func(c *bluebird.Ctx) error {
		var m map[string]any
		if err := c.Bind(&m); err != nil {
			return err
		}
		return c.JSON(m)
	})

	// Query binding into map.
	ta.Get("/api/query-map", func(c *bluebird.Ctx) error {
		var m map[string]string
		if err := c.Decode(&m); err != nil {
			return err
		}
		return c.JSON(m)
	})

	// In-memory attachment download.
	ta.Get("/download", func(c *bluebird.Ctx) error {
		return c.AttachmentBytes("recibo \"01\".pdf\r\n", "application/pdf", []byte("%PDF-1.7 test"))
	})

	// Route wrapped with tiny body limit to verify RawBody enforces BodyLimit (413).
	ta.Post("/small-raw", func(c *bluebird.Ctx) error {
		_, err := c.RawBody()
		return err
	}, middleware.BodyLimit(5))

	// Exempt webhooks & SkipCSRF work without CSRF token.
	for _, p := range []string{"/api/webhooks/mp", "/api/nube/sync", "/dynamic-hook/paypal"} {
		res := ta.CallJSON(http.MethodPost, p, map[string]any{"action": "payment.created"})
		if res.Code != http.StatusOK {
			t.Fatalf("POST %s: got %d (%s), want 200", p, res.Code, res.String())
		}
		if p == "/api/webhooks/mp" {
			var out map[string]any
			if err := res.JSON(&out); err != nil {
				t.Fatal(err)
			}
			if out["same"] != true || out["action"] != "payment.created" {
				t.Fatalf("unexpected webhook output: %v", out)
			}
		}
	}

	// Non-exempt POST without CSRF token still gets 403.
	if res := ta.CallJSON(http.MethodPost, "/api/configuracion", map[string]any{"moneda": "UYU"}); res.Code != http.StatusForbidden {
		t.Fatalf("non-exempt POST without CSRF got %d, want 403", res.Code)
	}

	// Urlencoded form into Bind(&m) skips _csrf automatically.
	formReq := ta.NewRequest(http.MethodPost, "/api/configuracion",
		strings.NewReader("moneda=UYU&tema=dark&_csrf=should-not-leak"),
		"Content-Type", "application/x-www-form-urlencoded",
		"Accept", "application/json",
	)
	ta.AttachCSRF(formReq)
	formRes := ta.Do(formReq)
	if formRes.Code != http.StatusOK {
		t.Fatalf("form BindMap: got %d %s", formRes.Code, formRes.String())
	}
	var cfgOut map[string]any
	if err := formRes.JSON(&cfgOut); err != nil {
		t.Fatal(err)
	}
	if cfgOut["moneda"] != "UYU" || cfgOut["tema"] != "dark" || cfgOut["_csrf"] != nil {
		t.Fatalf("unexpected form map decode: %v", cfgOut)
	}

	// GET query string into map[string]string.
	qRes := ta.Call(http.MethodGet, "/api/query-map?empresa=Acme&pais=UY", nil)
	if qRes.Code != http.StatusOK || !strings.Contains(qRes.String(), `"empresa":"Acme"`) {
		t.Fatalf("query map: %d %s", qRes.Code, qRes.String())
	}

	// AttachmentBytes headers & content.
	dlRes := ta.Call(http.MethodGet, "/download", nil)
	if dlRes.Code != http.StatusOK {
		t.Fatalf("download status: %d", dlRes.Code)
	}
	if cd := dlRes.Header().Get("Content-Disposition"); cd != `attachment; filename="recibo 01.pdf"` {
		t.Fatalf("Content-Disposition = %q", cd)
	}
	if ct := dlRes.Header().Get("Content-Type"); ct != "application/pdf" {
		t.Fatalf("Content-Type = %q", ct)
	}
	if dlRes.String() != "%PDF-1.7 test" {
		t.Fatalf("download body = %q", dlRes.String())
	}

	// RawBody respects BodyLimit.
	bigReq := ta.NewRequest(http.MethodPost, "/small-raw", strings.NewReader("1234567890"), "Authorization", "Bearer CUY-tok")
	bigRes := ta.Do(bigReq)
	if bigRes.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for oversized RawBody, got %d (%s)", bigRes.Code, bigRes.String())
	}

	// SkipPrefixes helper works via WithCSRF too.
	ta2 := bluebird.NewTestApp(t, bluebird.WithoutDB(), bluebird.WithCSRF(csrf.SkipPrefixes("/hook/")))
	ta2.Post("/hook/ok", func(c *bluebird.Ctx) error { return c.Text("ok") })
	if r := ta2.Call(http.MethodPost, "/hook/ok", nil); r.Code != http.StatusOK {
		t.Fatalf("WithCSRF(SkipPrefixes) got %d, want 200", r.Code)
	}
}

func TestAppThemeMetaRendering(t *testing.T) {
	viewsFS := fstest.MapFS{
		"resources/views/pages/theme.html": {Data: []byte(`<p>themed</p>`)},
	}
	ta := bluebird.NewTestApp(t,
		bluebird.WithoutDB(),
		bluebird.WithFS(viewsFS),
		bluebird.WithConfig(map[string]string{"APP_THEME": "dark"}),
	)
	ta.Get("/", func(c *bluebird.Ctx) error {
		return c.Render("theme", nil, render.Title("Inicio"))
	})
	ta.Get("/light", func(c *bluebird.Ctx) error {
		return c.Render("theme", nil, render.Title("Claro"), render.Theme("light"))
	})

	res := ta.Call(http.MethodGet, "/", nil)
	if res.Code != http.StatusOK {
		t.Fatalf("theme render status %d: %s", res.Code, res.String())
	}
	body := res.String()
	if !strings.Contains(body, `class="dark"`) || !strings.Contains(body, `var d="dark"`) {
		t.Fatalf("expected SSR dark theme in HTML/script, got:\n%s", body)
	}

	resLight := ta.Call(http.MethodGet, "/light", nil)
	if !strings.Contains(resLight.String(), `var d="light"`) {
		t.Fatalf("expected render.Theme(light) override in script, got:\n%s", resLight.String())
	}
}

func TestParallelTestAppsIsolatedDB(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		label string
	}{
		{name: "alpha", label: "tenant-alpha"},
		{name: "beta", label: "tenant-beta"},
		{name: "gamma", label: "tenant-gamma"},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ta := bluebird.NewTestApp(t)
			ctx := ta.Context()
			if _, err := db.Exec(ctx, `CREATE TABLE items (id INTEGER PRIMARY KEY, label TEXT)`); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(ctx, `INSERT INTO items (label) VALUES (?)`, tc.label); err != nil {
				t.Fatal(err)
			}
			ta.Get("/items", func(c *bluebird.Ctx) error {
				rows, err := db.Query(c, `SELECT label FROM items`)
				if err != nil {
					return err
				}
				return c.JSON(rows)
			})
			ta.Get("/whoami", func(c *bluebird.Ctx) error {
				u := c.User()
				return c.JSON(bluebird.M{"id": u.ID, "name": u.Name})
			})

			res := ta.Call(http.MethodGet, "/items", nil)
			if res.Code != http.StatusOK || !strings.Contains(res.String(), tc.label) {
				t.Fatalf("%s: unexpected items response %d %s", tc.name, res.Code, res.String())
			}
			var rows []map[string]any
			if err := res.JSON(&rows); err != nil || len(rows) != 1 || rows[0]["label"] != tc.label {
				t.Fatalf("%s: DB isolation failed, got %v (err=%v)", tc.name, rows, err)
			}

			// DoAs attaches auth identity cleanly for handlers without global state.
			authRes := ta.DoAs(&auth.Identity{ID: 7, Name: tc.label}, ta.NewRequest(http.MethodGet, "/whoami", nil))
			if authRes.Code != http.StatusOK || !strings.Contains(authRes.String(), tc.label) {
				t.Fatalf("DoAs got %d %s", authRes.Code, authRes.String())
			}
		})
	}
}

func TestAppShutdownClosesLogFileAndScopedDB(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "app.log")
	t.Setenv("APP_ENV", "testing")
	t.Setenv("APP_DEBUG", "false")
	t.Setenv("LOG_FILE", logPath)
	t.Setenv("LOG_LEVEL", "info")

	d, err := db.Open(db.Config{File: filepath.Join(dir, "scoped.db")})
	if err != nil {
		t.Fatal(err)
	}

	app := bluebird.New(
		bluebird.WithDB(d),
		bluebird.WithDir(dir),
		bluebird.WithFS(fstest.MapFS{
			"resources/views/pages/hi.html": {Data: []byte(`<p>hi</p>`)},
		}),
	)
	app.Get("/hi", func(c *bluebird.Ctx) error { return c.Text("ok") })

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()

	ctx, cancel := context.WithCancel(context.Background())
	serveErr := make(chan error, 1)
	go func() {
		serveErr <- app.ServeListener(ctx, ln)
	}()

	// Wait for server to listen, then hit /hi so logger writes to LOG_FILE.
	var resp *http.Response
	for i := 0; i < 30; i++ {
		resp, err = http.Get("http://" + addr + "/hi")
		if err == nil {
			resp.Body.Close()
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		cancel()
		t.Fatalf("server did not respond: %v", err)
	}

	cancel()
	select {
	case err := <-serveErr:
		if err != nil {
			t.Fatalf("ServeListener returned error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("ServeListener did not shut down in time")
	}

	if err := os.Remove(logPath); err != nil {
		t.Fatalf("expected LOG_FILE handle to be closed on shutdown, Remove failed: %v", err)
	}
	if err := d.Ping(context.Background()); err == nil {
		t.Fatal("expected scoped a.DB to be closed on shutdown")
	}
}

func TestXFormComponent(t *testing.T) {
	viewsFS := fstest.MapFS{
		"resources/views/pages/forms.html": {Data: []byte(`
<x-form action="/save" toast="Listo" redirect="/done" class="custom-cls"><x-button type="submit">Go</x-button></x-form>
<x-form action="/items/1" method="PUT" multipart><x-button type="submit">Up</x-button></x-form>
<x-form action="/search" method="GET" navigate><x-button type="submit">Find</x-button></x-form>
<x-form action="/native" native><x-button type="submit">Raw</x-button></x-form>
`)},
	}
	ta := bluebird.NewTestApp(t, bluebird.WithoutDB(), bluebird.WithFS(viewsFS))
	ta.Get("/forms", func(c *bluebird.Ctx) error { return c.Render("forms", nil) })

	res := ta.Call(http.MethodGet, "/forms", nil)
	if res.Code != http.StatusOK {
		t.Fatalf("status %d: %s", res.Code, res.String())
	}
	body := strings.Join(strings.Fields(res.String()), " ")
	for _, want := range []string{
		`action="/save" method="post" data-bb-form novalidate data-toast="Listo" data-redirect="/done" class="custom-cls"`,
		`<input type="hidden" name="_csrf"`,
		`action="/items/1" method="post" data-method="PUT" data-bb-form novalidate enctype="multipart/form-data"`,
		`action="/search" method="get" data-navigate`,
		`action="/native" method="post" data-native`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in:\n%s", want, body)
		}
	}
	if strings.Contains(body, "custom-cls space-y-5") || strings.Contains(body, "space-y-5 custom-cls") {
		t.Errorf("custom class should not also add default space-y-5:\n%s", body)
	}
}

func TestFlashMessagesAndToast(t *testing.T) {
	viewsFS := fstest.MapFS{
		"resources/views/pages/done.html": {Data: []byte(`<p>done</p>`)},
	}
	ta := bluebird.NewTestApp(t,
		bluebird.WithoutDB(),
		bluebird.WithFS(viewsFS),
		bluebird.WithConfig(map[string]string{"APP_KEY": strings.Repeat("k", 40)}),
	)
	ta.Post("/save", func(c *bluebird.Ctx) error {
		c.Flash("Guardado ok", "success")
		return c.Redirect("/done")
	})
	ta.Get("/done", func(c *bluebird.Ctx) error {
		return c.Render("done", nil)
	})

	// POST /save with valid CSRF sets bb_flash cookie
	rDoneInit := ta.Call(http.MethodGet, "/done", nil)
	var csrfTok, csrfCookie string
	for _, ck := range rDoneInit.Cookies() {
		if ck.Name == "bb_csrf" {
			csrfCookie = ck.Value
		}
	}
	if m := regexp.MustCompile(`name="csrf-token"\s+content="([^"]+)"`).FindStringSubmatch(rDoneInit.String()); m != nil {
		csrfTok = m[1]
	}
	if csrfTok == "" || csrfCookie == "" {
		t.Fatalf("missing CSRF setup in /done: tok=%q cookie=%q", csrfTok, csrfCookie)
	}

	reqSave := ta.NewRequest(http.MethodPost, "/save", nil)
	reqSave.AddCookie(&http.Cookie{Name: "bb_csrf", Value: csrfCookie})
	reqSave.Header.Set("X-CSRF-Token", csrfTok)
	rSave := ta.Do(reqSave)
	if rSave.Code != http.StatusSeeOther {
		t.Fatalf("POST /save status = %d: %s", rSave.Code, rSave.String())
	}
	var flashCookie *http.Cookie
	for _, ck := range rSave.Cookies() {
		if ck.Name == "bb_flash" {
			flashCookie = ck
		}
	}
	if flashCookie == nil || flashCookie.Value == "" {
		t.Fatal("expected bb_flash cookie after POST /save")
	}

	// Prefetch must NOT consume the flash cookie.
	reqPrefetch := ta.NewRequest(http.MethodGet, "/done", nil)
	reqPrefetch.AddCookie(flashCookie)
	reqPrefetch.Header.Set("X-BB-Prefetch", "1")
	rPre := ta.Do(reqPrefetch)
	if strings.Contains(rPre.String(), "data-bb-toast") {
		t.Fatal("prefetch should not consume/render flash")
	}

	// Normal GET /done renders data-bb-toast and expires bb_flash.
	reqDone := ta.NewRequest(http.MethodGet, "/done", nil)
	reqDone.AddCookie(flashCookie)
	rDone := ta.Do(reqDone)
	if !strings.Contains(rDone.String(), `data-bb-toast`) ||
		!strings.Contains(rDone.String(), `data-type="success"`) ||
		!strings.Contains(rDone.String(), `data-title="Guardado ok"`) {
		t.Fatalf("expected rendered flash toast in /done, got:\n%s", rDone.String())
	}
	var cleared bool
	for _, ck := range rDone.Cookies() {
		if ck.Name == "bb_flash" && ck.MaxAge < 0 {
			cleared = true
		}
	}
	if !cleared {
		t.Fatal("expected bb_flash cookie to be cleared on render")
	}

	// Partial request (X-BB-Partial: 1) also renders data-bb-toast inside [data-bb-outlet].
	reqPartial := ta.NewRequest(http.MethodGet, "/done", nil)
	reqPartial.AddCookie(flashCookie)
	reqPartial.Header.Set("X-BB-Partial", "1")
	reqPartial.Header.Set("X-BB-Layout", "base")
	rPart := ta.Do(reqPartial)
	if !strings.Contains(rPart.String(), `data-bb-toast`) || !strings.Contains(rPart.String(), `Guardado ok`) {
		t.Fatalf("expected flash toast in partial response, got:\n%s", rPart.String())
	}
}

func TestHealthDetailsAndMetrics(t *testing.T) {
	ta := bluebird.NewTestApp(t, bluebird.WithConfig(map[string]string{
		"HEALTH_TOKEN": "super-secret-health-token",
	}))
	ta.Get("/ping", func(c *bluebird.Ctx) error { return c.Text("pong") })
	ta.Get("/missing", func(c *bluebird.Ctx) error { return bluebird.NotFound() })

	// Generate some traffic for metrics.
	if res := ta.Call(http.MethodGet, "/ping", nil); res.Code != http.StatusOK {
		t.Fatalf("/ping = %d", res.Code)
	}
	if res := ta.Call(http.MethodGet, "/missing", nil); res.Code != http.StatusNotFound {
		t.Fatalf("/missing = %d", res.Code)
	}

	// Unauthenticated without token in non-debug -> 401.
	if res := ta.Call(http.MethodGet, "/health/details", nil); res.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without auth/token, got %d", res.Code)
	}

	// Non-admin user -> 403.
	userRes := ta.DoAs(&auth.Identity{ID: 1, Role: "user"}, ta.NewRequest(http.MethodGet, "/health/details", nil))
	if userRes.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin user, got %d", userRes.Code)
	}

	// Admin user -> 200 with metrics & DB info.
	adminRes := ta.DoAs(&auth.Identity{ID: 1, Role: "admin"}, ta.NewRequest(http.MethodGet, "/health/details", nil))
	if adminRes.Code != http.StatusOK {
		t.Fatalf("expected 200 for admin, got %d: %s", adminRes.Code, adminRes.String())
	}
	var payload map[string]any
	if err := adminRes.JSON(&payload); err != nil {
		t.Fatal(err)
	}
	if payload["status"] != "ok" || payload["goroutines"].(float64) <= 0 {
		t.Fatalf("unexpected health payload: %v", payload)
	}
	dbMap := payload["db"].(map[string]any)
	if dbMap["ok"] != true || dbMap["dialect"] != "sqlite" {
		t.Fatalf("unexpected db health: %v", dbMap)
	}
	memMap := payload["memory"].(map[string]any)
	if memMap["sysMB"].(float64) <= 0 {
		t.Fatalf("expected sysMB > 0, got %v", memMap)
	}
	reqMap := payload["requests"].(map[string]any)
	if reqMap["total"].(float64) < 2 || reqMap["2xx"].(float64) < 1 || reqMap["4xx"].(float64) < 1 {
		t.Fatalf("unexpected request metrics: %v", reqMap)
	}

	// HEALTH_TOKEN via X-Health-Token and Authorization: Bearer.
	reqTok := ta.NewRequest(http.MethodGet, "/health/details", nil)
	reqTok.Header.Set("X-Health-Token", "super-secret-health-token")
	if res := ta.Do(reqTok); res.Code != http.StatusOK {
		t.Fatalf("X-Health-Token expected 200, got %d", res.Code)
	}
	reqBearer := ta.NewRequest(http.MethodGet, "/health/details", nil)
	reqBearer.Header.Set("Authorization", "Bearer super-secret-health-token")
	if res := ta.Do(reqBearer); res.Code != http.StatusOK {
		t.Fatalf("Bearer HEALTH_TOKEN expected 200, got %d", res.Code)
	}
}
