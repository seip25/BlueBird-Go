package openapi_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/seip25/bluebird-go/openapi"
)

type CreateOrderReq struct {
	SKU      string  `json:"sku"`
	Quantity int     `json:"quantity"`
	Coupon   *string `json:"coupon,omitempty"`
}

type OrderResp struct {
	ID    int64   `json:"id"`
	Total float64 `json:"total"`
}

func TestOpenAPISpecAndDocs(t *testing.T) {
	spec := openapi.New(openapi.Info{Title: "Shop API", Version: "2.0.0"}).
		Server("https://api.example.com").
		Add(openapi.Operation{
			Method:     "POST",
			Path:       "/api/orders/{tenant}",
			Summary:    "Create an order",
			Tags:       []string{"Orders"},
			Request:    CreateOrderReq{},
			Response:   OrderResp{},
			StatusCode: 201,
			AuthBearer: true,
		})

	rec := httptest.NewRecorder()
	spec.SpecHandler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/openapi.json", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	var doc map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("unmarshal spec: %v", err)
	}
	if doc["openapi"] != "3.1.0" {
		t.Fatalf("expected openapi 3.1.0, got %v", doc["openapi"])
	}
	raw := rec.Body.String()
	if !strings.Contains(raw, `"CreateOrderReq"`) || !strings.Contains(raw, `"OrderResp"`) || !strings.Contains(raw, `"tenant"`) {
		t.Fatalf("missing expected schema/param in spec: %s", raw)
	}

	docsRec := httptest.NewRecorder()
	spec.DocsHandler("/openapi.json").ServeHTTP(docsRec, httptest.NewRequest(http.MethodGet, "/docs", nil))
	if docsRec.Code != http.StatusOK || !strings.Contains(docsRec.Body.String(), "Shop API") {
		t.Fatalf("unexpected docs response: status=%d", docsRec.Code)
	}
}
