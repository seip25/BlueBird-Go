package render

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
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
