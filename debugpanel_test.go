package bluebird_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/seip25/bluebird-go"
	"github.com/seip25/bluebird-go/db"
)

func TestDebugPanelInDebugMode(t *testing.T) {
	ta := bluebird.NewTestApp(t, bluebird.WithConfig(map[string]string{"APP_DEBUG": "true"}))
	ta.App.Get("/ping-db", func(c *bluebird.Ctx) error {
		var n int64
		if err := db.Value(c.Context(), &n, "SELECT 1"); err != nil {
			return err
		}
		return c.JSON(bluebird.M{"n": n})
	})

	req := httptest.NewRequest(http.MethodGet, "/ping-db", nil)
	req.Header.Set("Authorization", "Bearer secret-should-redact")
	rec := httptest.NewRecorder()
	ta.App.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}

	apiRec := httptest.NewRecorder()
	ta.App.ServeHTTP(apiRec, httptest.NewRequest(http.MethodGet, "/_bb/debug/api", nil))
	if apiRec.Code != http.StatusOK {
		t.Fatalf("expected 200 from debug api, got %d", apiRec.Code)
	}
	var payload struct {
		Count   int                   `json:"count"`
		Entries []bluebird.DebugEntry `json:"entries"`
	}
	if err := json.Unmarshal(apiRec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode debug api: %v", err)
	}
	if payload.Count == 0 || payload.Entries[0].Path != "/ping-db" {
		t.Fatalf("expected recorded /ping-db entry, got %+v", payload)
	}
	if len(payload.Entries[0].Queries) == 0 {
		t.Fatal("expected SQL query to be captured in debug entry")
	}
	if payload.Entries[0].Headers["Authorization"] != "[redacted]" {
		t.Fatalf("expected Authorization header to be redacted, got %q", payload.Entries[0].Headers["Authorization"])
	}

	htmlRec := httptest.NewRecorder()
	ta.App.ServeHTTP(htmlRec, httptest.NewRequest(http.MethodGet, "/_bb/debug", nil))
	if htmlRec.Code != http.StatusOK || !strings.Contains(htmlRec.Body.String(), "BlueBird Debug Panel") {
		t.Fatalf("expected debug HTML panel, got status=%d", htmlRec.Code)
	}
}

func TestDebugPanelDisabledInProduction(t *testing.T) {
	ta := bluebird.NewTestApp(t, bluebird.WithConfig(map[string]string{"APP_DEBUG": "false"}))
	rec := httptest.NewRecorder()
	ta.App.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/_bb/debug", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 when APP_DEBUG=false, got %d", rec.Code)
	}
}

func TestMethodNotAllowedNegotiation(t *testing.T) {
	ta := bluebird.NewTestApp(t)
	ta.App.Get("/api/items", func(c *bluebird.Ctx) error { return c.JSON(bluebird.M{"ok": true}) })
	ta.App.Post("/submit-only", func(c *bluebird.Ctx) error { return c.Text("ok") })

	req := httptest.NewRequest(http.MethodDelete, "/api/items", nil)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer test-token")
	rec := httptest.NewRecorder()
	ta.App.ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", rec.Code)
	}
	if !strings.Contains(rec.Header().Get("Allow"), "GET") {
		t.Fatalf("expected Allow header with GET, got %q", rec.Header().Get("Allow"))
	}
	if !strings.Contains(rec.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("expected JSON 405 for /api/*, got %q", rec.Header().Get("Content-Type"))
	}

	htmlReq := httptest.NewRequest(http.MethodGet, "/submit-only", nil)
	htmlReq.Header.Set("Accept", "text/html")
	htmlRec := httptest.NewRecorder()
	ta.App.ServeHTTP(htmlRec, htmlReq)
	if htmlRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected HTML 405, got %d", htmlRec.Code)
	}
	if !strings.Contains(htmlRec.Header().Get("Allow"), "POST") {
		t.Fatalf("expected Allow header with POST, got %q", htmlRec.Header().Get("Allow"))
	}
}
