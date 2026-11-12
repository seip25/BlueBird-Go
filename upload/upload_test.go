package upload

import (
	"bytes"
	"errors"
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
