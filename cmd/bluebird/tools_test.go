package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestDoctorChecks(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module testapp\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, ".env"), []byte("APP_KEY=12345678901234567890123456789012\n"), 0o600)
	_ = os.MkdirAll(filepath.Join(dir, "database"), 0o755)

	checks := runDoctorChecks(dir)
	for _, c := range checks {
		if !c.OK {
			t.Errorf("doctor check %q failed: %s", c.Name, c.Detail)
		}
	}
}

func TestI18nCheckDetectsMissingAndUndefined(t *testing.T) {
	dir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(dir, "resources", "lang"), 0o755)
	_ = os.MkdirAll(filepath.Join(dir, "resources", "views", "pages"), 0o755)

	_ = os.WriteFile(filepath.Join(dir, "resources", "lang", "es.json"), []byte(`{"home":{"title":"Inicio","sub":"Hola"}}`), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "resources", "lang", "en.json"), []byte(`{"home":{"title":"Home"}}`), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "resources", "views", "pages", "home.html"), []byte(`
		<h1>{{ .T "home.title" }}</h1>
		<p>{{ .T "orphan.key" }}</p>
		<span>{{ t "home.title" }}</span>
		{{ $id := or .id (print "f-" .name) }}
		{{ $v := default "default" .variant }}
		<x-select :options='list "user" "admin"' />
	`), 0o644)

	rep, err := checkI18n(dir)
	if err != nil {
		t.Fatalf("checkI18n: %v", err)
	}
	if len(rep.MissingByLang["en"]) != 1 || rep.MissingByLang["en"][0] != "home.sub" {
		t.Fatalf("expected en missing home.sub, got %+v", rep.MissingByLang)
	}
	if len(rep.UndefinedRefs) != 1 || rep.UndefinedRefs[0] != "orphan.key" {
		t.Fatalf("expected undefined orphan.key without false positives, got %+v", rep.UndefinedRefs)
	}
}

func TestBenchAndDesktopClean(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()

	res, err := runBench(srv.URL, 20, 4, srv.Client())
	if err != nil {
		t.Fatalf("runBench: %v", err)
	}
	if res.Errors != 0 || res.StatusCode[200] != 20 || res.ReqPerSec <= 0 {
		t.Fatalf("unexpected bench result: %+v", res)
	}

	dir := t.TempDir()
	origWD, _ := os.Getwd()
	_ = os.Chdir(dir)
	defer func() { _ = os.Chdir(origWD) }()

	_ = os.MkdirAll(filepath.Join(".bluebird", "build"), 0o755)
	_ = os.WriteFile(filepath.Join(".bluebird", "build", "temp.nsi"), []byte("x"), 0o644)
	if err := cmdDesktopClean(nil); err != nil {
		t.Fatalf("cmdDesktopClean: %v", err)
	}
	if _, err := os.Stat(filepath.Join(".bluebird", "build")); !os.IsNotExist(err) {
		t.Fatal("expected .bluebird/build to be removed")
	}
}
