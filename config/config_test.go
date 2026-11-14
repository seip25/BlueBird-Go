package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	src := "# comment\nA=1\nexport B=hello # inline\nC=\"multi\\nline ${A}\"\nD='raw ${A}'\nE=${MISSING:-def}\nF=\"x\ny\"\n"
	m, err := Parse(src, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"A": "1", "B": "hello", "C": "multi\nline 1", "D": "raw ${A}", "E": "def", "F": "x\ny"}
	for k, v := range want {
		if m[k] != v {
			t.Errorf("%s = %q, want %q", k, m[k], v)
		}
	}
}

func TestLoadPriority(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, ".env"), []byte("APP_ENV=staging\nX_ONE=env\nX_TWO=env\n"), 0o644)
	os.WriteFile(filepath.Join(dir, ".env.staging"), []byte("X_TWO=staging\n"), 0o644)
	t.Setenv("X_THREE", "real")
	if err := Load(dir); err != nil {
		t.Fatal(err)
	}
	if Get("X_ONE") != "env" || Get("X_TWO") != "staging" || Get("X_THREE") != "real" {
		t.Fatalf("priority wrong: %s %s %s", Get("X_ONE"), Get("X_TWO"), Get("X_THREE"))
	}
	Set("X_ONE", "override")
	defer Unset("X_ONE")
	if Get("X_ONE") != "override" {
		t.Fatal("Set must win")
	}
}

func TestDuration(t *testing.T) {
	for in, want := range map[string]time.Duration{"7d": 7 * 24 * time.Hour, "2w": 14 * 24 * time.Hour, "15m": 15 * time.Minute, "30": 30 * time.Second} {
		if d, err := ParseDuration(in); err != nil || d != want {
			t.Errorf("%s → %v %v", in, d, err)
		}
	}
}

func TestResetAndSnapshot(t *testing.T) {
	prev := Snapshot()
	defer Restore(prev)

	Reset()
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, ".env"), []byte("TEST_RESET_K=fileval\n"), 0o644)
	if err := Load(dir); err != nil {
		t.Fatal(err)
	}
	Set("TEST_RESET_O", "overval")
	if Get("TEST_RESET_K") != "fileval" || Get("TEST_RESET_O") != "overval" {
		t.Fatalf("unexpected loaded values: %q %q", Get("TEST_RESET_K"), Get("TEST_RESET_O"))
	}

	snap := Snapshot()
	Reset()
	if Get("TEST_RESET_K") != "" || Get("TEST_RESET_O") != "" {
		t.Fatalf("expected empty after Reset, got %q %q", Get("TEST_RESET_K"), Get("TEST_RESET_O"))
	}

	Restore(snap)
	if Get("TEST_RESET_K") != "fileval" || Get("TEST_RESET_O") != "overval" {
		t.Fatalf("expected restored values, got %q %q", Get("TEST_RESET_K"), Get("TEST_RESET_O"))
	}
}
