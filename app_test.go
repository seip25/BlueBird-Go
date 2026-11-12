package bluebird_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/coder/websocket"
	bluebird "github.com/seip25/bluebird-go"
	"github.com/seip25/bluebird-go/auth"
	"github.com/seip25/bluebird-go/db"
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
