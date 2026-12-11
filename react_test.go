package bluebird_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/seip25/bluebird-go"
	"github.com/seip25/bluebird-go/render"
)

func TestReactHybridRenderAndVersionControl(t *testing.T) {
	memFS := fstest.MapFS{
		"public/build/.vite/manifest.json": &fstest.MapFile{
			Data: []byte(`{
				"resources/react/main.tsx": {
					"file": "assets/main-abc123.js",
					"src": "resources/react/main.tsx",
					"isEntry": true,
					"css": ["assets/main-abc123.css"]
				}
			}`),
		},
	}

	ta := bluebird.NewTestApp(t,
		bluebird.WithFS(memFS),
		bluebird.WithConfig(map[string]string{"APP_DEBUG": "false", "APP_TITLE": "MiApp"}),
	)
	ta.App.Get("/users/{id}", func(c *bluebird.Ctx) error {
		return c.React("Users/Show", bluebird.M{"id": c.Param("id"), "name": "Ada"}, render.Title("Usuario"), render.Description("Perfil"))
	})

	// 1. Initial load -> full HTML with SEO + data-page + manifest assets
	rec := httptest.NewRecorder()
	ta.App.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/users/7", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	htmlBody := rec.Body.String()
	for _, want := range []string{
		`<title>Usuario - MiApp</title>`,
		`<meta name="description" content="Perfil">`,
		`<div id="app" data-page="`,
		`/build/assets/main-abc123.js`,
		`/build/assets/main-abc123.css`,
		`Users/Show`,
	} {
		if !strings.Contains(htmlBody, want) {
			t.Fatalf("initial HTML missing %q:\n%s", want, htmlBody)
		}
	}

	// 2. Internal React navigation -> JSON payload
	req2 := httptest.NewRequest(http.MethodGet, "/users/7", nil)
	req2.Header.Set("X-BlueBird-React", "1")
	rec2 := httptest.NewRecorder()
	ta.App.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("expected 200 JSON, got %d", rec2.Code)
	}
	if rec2.Header().Get("X-BlueBird-React") != "1" {
		t.Fatalf("expected X-BlueBird-React: 1 header")
	}
	var page bluebird.ReactPage
	if err := json.Unmarshal(rec2.Body.Bytes(), &page); err != nil {
		t.Fatalf("unmarshal react page: %v", err)
	}
	if page.Component != "Users/Show" || page.Props["name"] != "Ada" || page.Version == "" || page.CSRF == "" {
		t.Fatalf("unexpected react payload: %+v", page)
	}
	if page.Head.FullTitle != "Usuario - MiApp" {
		t.Fatalf("unexpected head: %+v", page.Head)
	}

	// 3. Stale X-BlueBird-Version -> 409 Conflict + X-BlueBird-Location
	req3 := httptest.NewRequest(http.MethodGet, "/users/7?tab=profile", nil)
	req3.Header.Set("X-BlueBird-React", "1")
	req3.Header.Set("X-BlueBird-Version", "stale-old-hash")
	rec3 := httptest.NewRecorder()
	ta.App.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusConflict {
		t.Fatalf("expected 409 on version mismatch, got %d", rec3.Code)
	}
	if loc := rec3.Header().Get("X-BlueBird-Location"); loc != "/users/7?tab=profile" {
		t.Fatalf("expected X-BlueBird-Location, got %q", loc)
	}
}
