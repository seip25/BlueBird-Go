package export_test

import (
	"bytes"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/seip25/bluebird-go/export"
)

func TestSanitizeCellFormulaInjection(t *testing.T) {
	cases := map[string]string{
		"=CMD|' /C calc'!A0": "'=CMD|' /C calc'!A0",
		"+1+1":               "'+1+1",
		"-2+3":               "'-2+3",
		"@SUM(A1:A2)":        "'@SUM(A1:A2)",
		"\t=1":               "'\t=1",
		"  =HYPERLINK()":     "'  =HYPERLINK()",
		"normal text":        "normal text",
		"":                   "",
	}
	for in, want := range cases {
		if got := export.SanitizeCell(in); got != want {
			t.Errorf("SanitizeCell(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestStreamHTTPAndBOM(t *testing.T) {
	rec := httptest.NewRecorder()
	err := export.StreamHTTP(rec, "ventas 2026", []string{"Cliente", "Formula"}, func(sw *export.StreamWriter) error {
		return sw.WriteAny("José Pérez", "=1+1")
	})
	if err != nil {
		t.Fatalf("StreamHTTP: %v", err)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/csv; charset=utf-8" {
		t.Fatalf("unexpected content-type: %q", ct)
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, `filename="ventas2026.csv"`) {
		t.Fatalf("unexpected content-disposition: %q", cd)
	}
	raw := rec.Body.Bytes()
	if !bytes.HasPrefix(raw, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatal("expected UTF-8 BOM prefix")
	}
	body := string(raw[3:])
	if !strings.Contains(body, "José Pérez,'=1+1") {
		t.Fatalf("unexpected csv body: %q", body)
	}
}
