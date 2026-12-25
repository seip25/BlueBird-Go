package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuildDesktopInstallerStaging(t *testing.T) {
	dir := t.TempDir()
	origWD, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(origWD) }()

	dummyBin := filepath.Join(dir, "dist", "demo-bin")
	if err := os.MkdirAll(filepath.Dir(dummyBin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dummyBin, []byte("fake-binary"), 0o755); err != nil {
		t.Fatal(err)
	}

	// Windows staging (NSIS + WiX)
	winRes, err := buildDesktopInstaller(installerSpec{
		Name: "acme", Version: "1.2.3", GOOS: "windows", GOARCH: "amd64", BinPath: dummyBin, OutDir: "dist",
	})
	if err != nil {
		t.Fatalf("windows installer staging failed: %v", err)
	}
	if winRes.StagedPath == "" {
		t.Fatal("expected staged path for windows")
	}
	nsiData, err := os.ReadFile(filepath.Join(".bluebird", "build", "windows-amd64", "acme.nsi"))
	if err != nil || !strings.Contains(string(nsiData), "acme.exe") {
		t.Fatalf("expected valid NSIS script, err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(".bluebird", "build", "windows-amd64", "acme.wxs")); err != nil {
		t.Fatalf("expected WiX manifest: %v", err)
	}

	// macOS staging (.app bundle)
	macRes, err := buildDesktopInstaller(installerSpec{
		Name: "acme", Version: "1.2.3", GOOS: "darwin", GOARCH: "arm64", BinPath: dummyBin, OutDir: "dist",
	})
	if err != nil {
		t.Fatalf("darwin installer staging failed: %v", err)
	}
	plistData, err := os.ReadFile(filepath.Join(macRes.StagedPath, "Contents", "Info.plist"))
	if err != nil || !strings.Contains(string(plistData), "com.bluebird.acme") {
		t.Fatalf("expected valid Info.plist, err=%v", err)
	}

	// Linux staging (AppDir)
	linRes, err := buildDesktopInstaller(installerSpec{
		Name: "acme", Version: "1.2.3", GOOS: "linux", GOARCH: "amd64", BinPath: dummyBin, OutDir: "dist",
	})
	if err != nil {
		t.Fatalf("linux installer staging failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(linRes.StagedPath, "AppRun")); err != nil {
		t.Fatalf("expected AppRun in AppDir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(linRes.StagedPath, "acme.desktop")); err != nil {
		t.Fatalf("expected acme.desktop in AppDir: %v", err)
	}
}

func TestInstallerIdentity(t *testing.T) {
	if a, b := upgradeCode("acme"), upgradeCode("other"); a == b || a != upgradeCode("acme") || len(a) != 36 {
		t.Errorf("upgrade codes: %s %s", a, b)
	}
	if got := bundleID("Mi App_ñ"); got != "com.bluebird.mi-app--" {
		t.Errorf("bundle id: %s", got)
	}
	for in, want := range map[string]string{"v1.2.3-rc1": "1.2.3", "2": "2.0.0", "1.x.99999": "1.0.0", "1.2.3.4": "1.2.3"} {
		if got := normalizeMSIversion(in); got != want {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
	}
}
