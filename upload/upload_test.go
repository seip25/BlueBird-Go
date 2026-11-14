package upload

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var png = append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{0}, 64)...)

func TestSave(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APP_DATA_DIR", dir)
	f, err := SaveReader(bytes.NewReader(png), "foto.PNG", "image/png", Options{Folder: "avatars", Types: Images})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(f.URL, "/uploads/avatars/") || !strings.HasSuffix(f.Name, ".png") || f.MIME != "image/png" {
		t.Fatalf("file: %+v", f)
	}
	if _, err := os.Stat(filepath.Join(dir, "storage", "uploads", f.Path)); err != nil {
		t.Fatal(err)
	}
	if _, err := SaveReader(strings.NewReader("<html><script>alert(1)</script>"), "x.png", "image/png", Options{}); !errors.Is(err, ErrType) {
		t.Fatalf("html accepted: %v", err)
	}
	if _, err := SaveReader(bytes.NewReader(png), "x.png", "", Options{Folder: "../etc"}); !errors.Is(err, ErrFolder) {
		t.Fatalf("traversal accepted: %v", err)
	}
	if _, err := SaveReader(bytes.NewReader(png), "x.png", "", Options{MaxSize: 10, Types: Images}); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("size: %v", err)
	}
}

func TestAllowXML(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APP_DATA_DIR", dir)

	cfeXML := `<?xml version="1.0" encoding="UTF-8"?><CFE version="1.0"><Encabezado><IdDoc><TipoCFE>101</TipoCFE></IdDoc></Encabezado></CFE>`

	// Rejected by default.
	if _, err := SaveReader(strings.NewReader(cfeXML), "cfe.xml", "application/xml", Options{}); !errors.Is(err, ErrType) {
		t.Fatalf("expected XML rejected without AllowXML, got %v", err)
	}
	// Rejected even if caller sets Types: XML without AllowXML.
	if _, err := SaveReader(strings.NewReader(cfeXML), "cfe.xml", "application/xml", Options{Types: XML}); !errors.Is(err, ErrType) {
		t.Fatalf("expected XML rejected without AllowXML=true, got %v", err)
	}

	// Accepted with AllowXML: true (both UTF-8 plain and UTF-8 BOM, and XML without declaration).
	f1, err := SaveReader(strings.NewReader(cfeXML), "cfe.xml", "text/xml", Options{Folder: "cfe", AllowXML: true})
	if err != nil {
		t.Fatalf("expected XML accepted with AllowXML: %v", err)
	}
	if !strings.HasSuffix(f1.Name, ".xml") || !xmlTypes[f1.MIME] {
		t.Fatalf("unexpected xml file result: %+v", f1)
	}

	bomXML := "\xEF\xBB\xBF" + cfeXML
	f2, err := SaveReader(strings.NewReader(bomXML), "cfe-bom.xml", "application/xml", Options{Folder: "cfe", AllowXML: true, Types: XML})
	if err != nil {
		t.Fatalf("expected BOM XML accepted with AllowXML: %v", err)
	}
	if !strings.HasSuffix(f2.Name, ".xml") {
		t.Fatalf("expected .xml extension, got %+v", f2)
	}

	noDeclXML := `<CFE><Item>1</Item></CFE>`
	if _, err := SaveReader(strings.NewReader(noDeclXML), "nodecl.xml", "application/xml", Options{Folder: "cfe", AllowXML: true, Types: XML}); err != nil {
		t.Fatalf("expected XML without <?xml?> with declared MIME accepted: %v", err)
	}

	// HTML/SVG/JS/PHP must remain blocked under AllowXML: true.
	for name, tc := range map[string]struct{ ct, body string }{
		"xss.html":   {"text/html", `<!DOCTYPE html><html><script>alert(1)</script></html>`},
		"icon.svg":   {"text/xml", `<?xml version="1.0"?><svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"></svg>`},
		"poly.xml":   {"text/xml", `<?xml version="1.0"?><CFE><script>alert(1)</script></CFE>`},
		"xhtml.xml":  {"application/xhtml+xml", `<?xml version="1.0"?><html xmlns="http://www.w3.org/1999/xhtml"><p>hi</p></html>`},
		"shell.php":  {"text/xml", `<?xml version="1.0"?><?php system($_GET['c']); ?>`},
		"script.js":  {"text/xml", `alert(1);`},
		"script2.js": {"application/javascript", `<CFE/>`},
	} {
		if _, err := SaveReader(strings.NewReader(tc.body), name, tc.ct, Options{AllowXML: true}); !errors.Is(err, ErrType) {
			t.Errorf("%s (%s) should be rejected under AllowXML, got %v", name, tc.ct, err)
		}
	}

	// Uploaded XML is served as attachment + nosniff (never inline).
	h := http.StripPrefix(URLPrefix(), Handler())
	req := httptest.NewRequest(http.MethodGet, f1.URL, nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("Handler GET %s: got %d", f1.URL, rec.Code)
	}
	if got := rec.Header().Get("Content-Disposition"); got != "attachment" {
		t.Fatalf("Content-Disposition = %q, want attachment", got)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want nosniff", got)
	}
}
