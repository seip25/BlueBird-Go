package bluebird_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	bluebird "github.com/seip25/bluebird-go"
	"github.com/seip25/bluebird-go/middleware"
	"github.com/seip25/bluebird-go/sse"
)

// TestBrowser opens the applications in Chromium (testdata/browser.cjs). It
// needs Node and Playwright, and is skipped where they are not installed.
func TestBrowser(t *testing.T) {
	if testing.Short() {
		t.Skip("-short")
	}
	if err := exec.Command("node", "-e", `const p=require("playwright").chromium.executablePath();process.exit(require("fs").existsSync(p)?0:1)`).Run(); err != nil {
		t.Skip("Node with Playwright and Chromium is not available")
	}

	// Another site, which allows any origin to read it.
	var mu sync.Mutex
	last := http.Header{}
	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Access-Control-Allow-Origin", r.Header.Get("Origin"))
		h.Set("Access-Control-Allow-Credentials", "true")
		h.Set("Access-Control-Allow-Headers", r.Header.Get("Access-Control-Request-Headers"))
		h.Set("X-BB-Partial", "1")
		h.Set("Access-Control-Expose-Headers", "*")
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.URL.Path == "/last":
			_ = json.NewEncoder(w).Encode(last)
		case r.URL.Path == "/headers":
			last = r.Header.Clone()
			last["Asked"] = []string{r.Header.Get("Access-Control-Request-Headers")}
			_ = json.NewEncoder(w).Encode(last)
		default:
			h.Set("Content-Type", "text/html")
			fmt.Fprint(w, `<main data-bb-outlet>evil<script>window.pwned=1</script></main>`)
		}
	}))
	defer evil.Close()

	pages := fstest.MapFS{
		"resources/views/pages/home.html": {Data: []byte(`
<a id="to-evil" href="/to-evil">evil</a> <a id="to-second" href="/second">second</a> <button id="palette" type="button" data-toggle="command">search</button>
<div id="box"></div>
<form id="js-redirect" action="/answer?to=javascript:window.pwned=1" method="post" data-bb-form><button>a</button></form>
<form id="evil-redirect" action="/answer?to={{ .evil }}/x" method="post" data-bb-form><button>b</button></form>
<form id="native" action="/count" method="post" data-confirm>{{ .CSRF }}<button>c</button></form>
<form id="declarative" action="/count" method="post" data-bb-form data-confirm=""><button>d</button></form>
<form id="saved" action="/save" method="post" data-bb-form data-toast data-redirect="/other-layout" data-redirect-delay="0"><button>e</button></form>
<form id="odd" action="/echo" method="post" data-bb-form data-callback="odd"><input name="constructor" value="a"><input name="id" value="b"><button>f</button></form>
<div id="otp"><x-otp-input name="code" segmented /></div>
<div id="live" data-sse="/events" data-sse-swap="text"></div>
{{ datatable .rows "name" (dict "id" "t") }}
{{ define "scripts" }}<script{{ with .CSPNonce }} nonce="{{ . }}"{{ end }}>window.odd = (r) => { window.oddReply = r.data || r }</script>{{ end }}`)},
		"resources/views/pages/second.html":  {Data: []byte(`<h1>second</h1>{{ define "scripts" }}<script{{ with .CSPNonce }} nonce="{{ . }}"{{ end }}>window.seenPath = location.pathname</script>{{ if .CSPNonce }}<script>window.injected = 1</script>{{ end }}{{ end }}`)},
		"resources/views/pages/long.html":    {Data: []byte(`<a id="to-end" href="#end">end</a><div style="height:3000px"></div><p id="end">end</p><div style="height:3000px"></div>`)},
		"resources/views/pages/other.html":   {Data: []byte(`{{/* layout: other */}}<h1>other</h1>`)},
		"resources/views/layouts/other.html": {Data: []byte(`{{ define "layouts/other" }}<!DOCTYPE html><html lang="en"><head>{{ template "bluebird/meta" . }}</head><body data-layout="other"><main data-bb-outlet>{{ template "content" . }}</main>{{ bluebird }}</body></html>{{ end }}`)},
	}
	start := func(csp bool) string {
		ta := bluebird.NewTestApp(t, bluebird.WithFS(pages), bluebird.WithConfig(map[string]string{
			"APP_KEY": scenarioKey, "APP_DEBUG": "false", "APP_ENV": "production", "LOG_LEVEL": "error", "LANG_DEFAULT": "en", "TAILWIND_MODE": "play", "AUTH_REVOCATION": "memory",
		}))
		if csp {
			ta.Use(middleware.CSPWithNonce())
		}
		var count atomic.Int32
		rows := []map[string]any{}
		for i := 1; i <= 12; i++ {
			rows = append(rows, map[string]any{"id": i, "name": fmt.Sprintf("row-%d", i)})
		}
		view := func(name string) bluebird.HandlerFunc {
			return func(c *bluebird.Ctx) error {
				return c.Render(name, bluebird.M{"evil": evil.URL, "rows": rows})
			}
		}
		ta.Get("/", view("home"))
		ta.Get("/second", view("second"))
		ta.Get("/long", view("long"))
		ta.Get("/other-layout", view("other"))
		ta.Get("/to-evil", func(c *bluebird.Ctx) error { return c.Redirect(evil.URL + "/page") })
		ta.Post("/answer", func(c *bluebird.Ctx) error { return c.JSON(bluebird.M{"success": true, "redirect": c.Query("to")}) })
		ta.Post("/save", func(c *bluebird.Ctx) error { return c.OK("Saved!") })
		ta.Post("/headers", func(c *bluebird.Ctx) error { return c.JSON(c.R.Header) })
		ta.Post("/echo", func(c *bluebird.Ctx) error {
			var m map[string]any
			if err := c.Decode(&m); err != nil {
				return err
			}
			return c.JSON(m)
		})
		ta.Get("/count", func(c *bluebird.Ctx) error { return c.Text(fmt.Sprint(count.Load())) })
		ta.Post("/count", func(c *bluebird.Ctx) error { count.Add(1); return c.Redirect("/count") })
		broker := sse.NewBroker()
		ta.Get("/events", func(c *bluebird.Ctx) error { return broker.Serve(c.W, c.R, "x") })
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		go func() {
			for ctx.Err() == nil {
				broker.Publish("x", "message", "tick")
				time.Sleep(100 * time.Millisecond)
			}
		}()
		srv := httptest.NewServer(ta.App)
		t.Cleanup(func() { broker.Close(); srv.CloseClientConnections(); srv.Close() })
		return srv.URL
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "node", "testdata/browser.cjs", start(false), evil.URL, start(true)).CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(string(out), "\nran ") && !strings.HasPrefix(string(out), "ran ") {
		t.Fatalf("incomplete run:\n%s", out)
	}
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(line, "FAIL ") {
			t.Error(strings.TrimPrefix(line, "FAIL "))
		}
	}
}
