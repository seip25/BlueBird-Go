package render

import (
	"bufio"
	"context"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/seip25/bluebird-go/assets"
)

func TestFormatNumAndMoney(t *testing.T) {
	t.Setenv("NUMBER_FORMAT", "")
	t.Setenv("APP_CURRENCY", "")

	var ptrVal = int64(2500)
	var nilPtr *int64

	if got := formatNum(1234); got != "1.234" {
		t.Errorf("formatNum(1234) = %q, want 1.234", got)
	}
	if got := formatNum(int64(1234567)); got != "1.234.567" {
		t.Errorf("formatNum(1234567) = %q, want 1.234.567", got)
	}
	if got := formatNum(1234.56); got != "1.234,56" {
		t.Errorf("formatNum(1234.56) = %q, want 1.234,56", got)
	}
	if got := formatNum(1234, 2); got != "1.234,00" {
		t.Errorf("formatNum(1234, 2) = %q, want 1.234,00", got)
	}
	if got := formatNum(-123.45); got != "-123,45" {
		t.Errorf("formatNum(-123.45) = %q, want -123,45", got)
	}
	if got := formatNum(-0.001, 2); got != "0,00" {
		t.Errorf("formatNum(-0.001, 2) = %q, want 0,00", got)
	}
	if got := formatNum(&ptrVal); got != "2.500" {
		t.Errorf("formatNum(&ptrVal) = %q, want 2.500", got)
	}
	if got := formatNum(nilPtr); got != "" {
		t.Errorf("formatNum(nilPtr) = %q, want empty", got)
	}

	if got := formatMoney(1234.56); got != "$1.234,56" {
		t.Errorf("formatMoney(1234.56) = %q, want $1.234,56", got)
	}
	if got := formatMoney(-1234.5); got != "-$1.234,50" {
		t.Errorf("formatMoney(-1234.5) = %q, want -$1.234,50", got)
	}
	if got := formatMoney(1234.56, "UYU"); got != "UYU 1.234,56" {
		t.Errorf("formatMoney(1234.56, UYU) = %q, want UYU 1.234,56", got)
	}
	if got := formatMoney(1234.56, "$U "); got != "$U 1.234,56" {
		t.Errorf("formatMoney(1234.56, $U ) = %q, want $U 1.234,56", got)
	}

	// US format override
	t.Setenv("NUMBER_FORMAT", "us")
	t.Setenv("APP_CURRENCY", "US$")
	if got := formatMoney(1234.56); got != "US$1,234.56" {
		t.Errorf("US formatMoney = %q, want US$1,234.56", got)
	}
}

func TestSafeNumericTemplateHelpers(t *testing.T) {
	t.Setenv("NUMBER_FORMAT", "")
	t.Setenv("APP_CURRENCY", "$")

	fsys := fstest.MapFS{
		"layouts/base.html": {Data: []byte(`<!DOCTYPE html><html data-theme="{{ .Page.Theme }}">{{ template "content" . }}</html>`)},
		"pages/home.html": {Data: []byte(strings.Join([]string{
			`num={{ formatNum .Total }}`,
			`money={{ formatMoney .Amount }}`,
			`eq={{ numEq .ID 0 }}`,
			`gt={{ numGt .ID 0 }}`,
			`le={{ numLe .Small 5 }}`,
			`cast={{ eq (int .ID) 42 }}`,
			`cast64={{ eq .ID (int64 42) }}`,
		}, "|"))},
	}
	eng := New(Config{Sources: []fs.FS{fsys}})

	t.Setenv("APP_THEME", "dark")
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	err := eng.Render(rec, req, "home", map[string]any{
		"Total":  int64(2500),
		"Amount": 1234.56,
		"ID":     int64(42),
		"Small":  int32(5),
	})
	if err != nil {
		t.Fatal(err)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`data-theme="dark"`,
		`num=2.500`,
		`money=$1.234,56`,
		`eq=false`,
		`gt=true`,
		`le=true`,
		`cast=true`,
		`cast64=true`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("body missing %q:\n%s", want, body)
		}
	}

	// Render option Theme overrides APP_THEME.
	rec2 := httptest.NewRecorder()
	if err := eng.Render(rec2, req, "home", map[string]any{"ID": int64(0), "Small": 1, "Total": 0, "Amount": 0}, Theme("light")); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rec2.Body.String(), `data-theme="light"`) {
		t.Errorf("expected data-theme=light override, got:\n%s", rec2.Body.String())
	}
}

func TestEngineXTagsIntegration(t *testing.T) {
	fsys := fstest.MapFS{
		"components/ui/button.html": {Data: []byte(`{{ define "ui/button" }}{{ if .href }}<a href="{{ .href }}" class="btn-{{ or .variant "primary" }}">{{ or .slot .text }}</a>{{ else }}<button class="btn-{{ or .variant "primary" }}">{{ or .slot .text }}</button>{{ end }}{{ end }}`)},
		"components/ui/card.html":   {Data: []byte(`{{ define "ui/card" }}<div class="card"><h3>{{ .title }}</h3><div class="body">{{ or .slot .body }}</div>{{ with .footer }}<footer>{{ . }}</footer>{{ end }}</div>{{ end }}`)},
		"components/nav.html":       {Data: []byte(`<nav><x-button variant="nav">Home</x-button></nav>`)},
		"components/foo.html":       {Data: []byte(`<span class="foo">{{ .label }}:{{ .idx }}-{{ .slot }}</span>`)},
		"layouts/base.html":         {Data: []byte(`<!DOCTYPE html><html><body><x-component.nav />{{ template "content" . }}</body></html>`)},
		"pages/demo.html": {Data: []byte(strings.Join([]string{
			`<x-card title="Users">`,
			`  <x-map :items=".Users" as="u" index="i">`,
			`    <x-foo :label="$u.Role" :idx="$i">{{ .Name }}</x-foo><span>{{ $u.Name }}</span>`,
			`  <x-empty><p>None</p></x-empty>`,
			`  </x-map>`,
			`  <x-slot name="footer"><x-button variant="save">Save</x-button></x-slot>`,
			`</x-card>`,
			`<x-button href="/users/{{ .ID }}?q=100%20">Ver</x-button>`,
			`<x-datatable :rows=".Users" columns="Name:Nombre" id="dt-users" />`,
		}, "\n"))},
		"pages/empty.html": {Data: []byte(`<x-map :items=".Users" as="u"><p>{{ $u.Name }}</p><x-empty><p>EmptyList</p></x-empty></x-map>`)},
		"pages/bad.html": {Data: []byte("<x-card title=\"A\">\n<p>line2</p>\n</x-card>\n<p>{{ .Missing | noSuchFunc }}</p>")},
	}
	eng := New(Config{Sources: []fs.FS{fsys}})

	type user struct {
		Name string
		Role string
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	err := eng.Render(rec, req, "demo", map[string]any{
		"ID":    42,
		"Users": []user{{Name: "Ana", Role: "admin"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`<nav><button class="btn-nav">Home</button></nav>`,
		`<h3>Users</h3>`,
		`<span class="foo">admin:0-Ana</span>`,
		`<footer><button class="btn-save">Save</button></footer>`,
		`<a href="/users/42?q=100%20" class="btn-primary">Ver</a>`,
		`id="dt-users"`,
		`data-bb-datatable`,
		`"Ana"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("body missing %q:\n%s", want, body)
		}
	}

	// Empty branch of x-map
	rec2 := httptest.NewRecorder()
	if err := eng.Render(rec2, req, "empty", map[string]any{"Users": []user{}}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rec2.Body.String(), "<p>EmptyList</p>") {
		t.Errorf("expected EmptyList, got:\n%s", rec2.Body.String())
	}

	// Line number preserved on template parse error after multi-line component
	rec3 := httptest.NewRecorder()
	err = eng.Render(rec3, req, "bad", nil)
	if err == nil || !strings.Contains(err.Error(), ":4:") {
		t.Errorf("expected parse error at line 4, got: %v", err)
	}
}

func TestDebugCacheAndDevReload(t *testing.T) {
	dir := t.TempDir()
	mustWrite := func(rel, content string) {
		t.Helper()
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite("layouts/base.html", `<!DOCTYPE html><html><body>{{ template "content" . }}</body></html>`)
	mustWrite("pages/home.html", `<p>v1</p>`)

	eng := New(Config{Sources: []fs.FS{os.DirFS(dir)}, Debug: true})
	renderHome := func() (string, http.Header) {
		rec := httptest.NewRecorder()
		if err := eng.Render(rec, httptest.NewRequest(http.MethodGet, "/", nil), "home", nil); err != nil {
			t.Fatal(err)
		}
		return rec.Body.String(), rec.Header()
	}

	// Default Debug: uncached (edits seen immediately).
	b1, h1 := renderHome()
	if !strings.Contains(b1, "<p>v1</p>") || !strings.Contains(b1, "/_bb/dev-reload") || h1.Get("Cache-Control") != "no-store" {
		t.Fatalf("unexpected debug v1 render: hdr=%v body=%s", h1, b1)
	}
	mustWrite("pages/home.html", `<p>v2</p>`)
	b2, _ := renderHome()
	if !strings.Contains(b2, "<p>v2</p>") {
		t.Fatalf("expected uncached v2, got: %s", b2)
	}

	// With SetCache(true): edits are cached until Reload().
	eng.SetCache(true)
	_, _ = renderHome() // prime cache with v2
	mustWrite("pages/home.html", `<p>v3</p>`)
	bCached, _ := renderHome()
	if !strings.Contains(bCached, "<p>v2</p>") {
		t.Fatalf("expected cached v2 before Reload, got: %s", bCached)
	}
	eng.Reload()
	bReloaded, _ := renderHome()
	if !strings.Contains(bReloaded, "<p>v3</p>") {
		t.Fatalf("expected v3 after Reload, got: %s", bReloaded)
	}
}

func TestDevReloadWatchAndStop(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "view.html")
	if err := os.WriteFile(file, []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}

	var changed atomic.Int32
	dr := NewDevReload(dir)
	dr.Interval = 25 * time.Millisecond
	dr.OnChange = func() { changed.Add(1) }

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	doneStart := make(chan struct{})
	go func() {
		dr.Start(ctx)
		close(doneStart)
	}()

	srv := httptest.NewServer(dr)
	defer srv.Close()

	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	lines := make(chan string, 16)
	eof := make(chan error, 1)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			lines <- sc.Text()
		}
		eof <- sc.Err()
	}()

	// Wait for connected event.
	select {
	case l := <-lines:
		if !strings.Contains(l, `"type":"connected"`) {
			t.Fatalf("expected connected event, got %q", l)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for connected event")
	}

	// Modify file -> triggers OnChange and reload event.
	if err := os.WriteFile(file, []byte("ab"), 0o644); err != nil {
		t.Fatal(err)
	}
	var sawReload bool
	deadline := time.After(2 * time.Second)
	for !sawReload {
		select {
		case l := <-lines:
			if strings.Contains(l, `"type":"reload"`) {
				sawReload = true
			}
		case <-deadline:
			t.Fatal("timed out waiting for reload event")
		}
	}
	if changed.Load() == 0 {
		t.Fatal("expected OnChange callback to run")
	}

	// Cancelling ctx closes active SSE stream immediately.
	cancel()
	<-doneStart
	select {
	case <-eof:
	case <-time.After(2 * time.Second):
		t.Fatal("DevReload SSE stream did not close on Start context cancellation")
	}
}

func TestUIComponentsNoZgotmplZAndFaviconDetection(t *testing.T) {
	appViews := fstest.MapFS{
		"layouts/base.html": {Data: []byte(`<!DOCTYPE html><html><head>{{ template "bluebird/meta" . }}</head><body>{{ template "content" . }}</body></html>`)},
		"pages/form.html": {Data: []byte(`
			<x-input name="email" label="Email" />
			<x-input name="nick" :attrs='safeAttr "data-x=\"1\""' />
			<x-button type="submit">Send</x-button>
			<x-button href="/go" :attrs='safeAttr "data-x=\"2\""'>Go</x-button>
			<x-select name="role" :options='list "user" "admin"' />
			<x-textarea name="bio" />
			<x-checkbox name="ok" label="Ok" />
			<x-switch name="sw" label="Sw" />
			<x-otp-input name="code" />
		`)},
	}
	pubFS := fstest.MapFS{
		"favicon.svg": {Data: []byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`)},
	}

	eng := New(Config{
		Sources: []fs.FS{appViews, assets.Views()},
		Public:  pubFS,
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/form", nil)
	if err := eng.Render(rec, req, "form", map[string]any{
		"CSRFToken": "tok",
		"CSPNonce":  "",
	}); err != nil {
		t.Fatal(err)
	}
	body := rec.Body.String()
	lower := strings.ToLower(body)
	if strings.Contains(lower, "zgotmplz") {
		t.Fatalf("rendered HTML contains zgotmplz:\n%s", body)
	}
	for _, want := range []string{`data-x="1"`, `data-x="2"`, `<link rel="icon" href="/favicon.svg?v=`} {
		if !strings.Contains(body, want) {
			t.Fatalf("rendered HTML missing %q:\n%s", want, body)
		}
	}

	// When public/ has no favicon.*, do not emit a broken /favicon.ico link.
	engNoFav := New(Config{
		Sources: []fs.FS{appViews, assets.Views()},
		Public:  fstest.MapFS{},
	})
	rec2 := httptest.NewRecorder()
	if err := engNoFav.Render(rec2, req, "form", map[string]any{"CSRFToken": "tok"}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(rec2.Body.String(), `<link rel="icon"`) {
		t.Fatalf("expected no <link rel=\"icon\"> when public/ has no favicon, got:\n%s", rec2.Body.String())
	}
}
