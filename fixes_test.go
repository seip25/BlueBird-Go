package bluebird

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/seip25/bluebird-go/config"
)

func TestFormStringsAreNotTrimmed(t *testing.T) {
	ta := NewTestApp(t, WithCSRFExempt("/p"))
	type in struct {
		Password string `json:"password"`
		Name     string `json:"name" validate:"trim"`
		Age      int    `json:"age"`
	}
	ta.Post("/p", func(c *Ctx) error {
		v, err := Bind[in](c)
		if err != nil {
			return err
		}
		return c.JSON(v)
	})
	const want = `{"password":" a b ","name":"Ana","age":7}`
	form := ta.Call("POST", "/p", strings.NewReader("password=+a+b+&name=+Ana+&age=+7+"), "Content-Type", "application/x-www-form-urlencoded")
	js := ta.Call("POST", "/p", strings.NewReader(`{"password":" a b ","name":" Ana ","age":7}`), "Content-Type", "application/json")
	for _, res := range []*TestResponse{form, js} {
		if strings.TrimSpace(res.String()) != want {
			t.Errorf("%d %s", res.Code, res.String())
		}
	}
}

func TestUniqueViolationIs409(t *testing.T) {
	ta := NewTestApp(t)
	ta.Get("/dup", func(c *Ctx) error {
		_, _ = ta.DB.Exec(c, "CREATE TABLE u (e TEXT UNIQUE)")
		_, _ = ta.DB.Exec(c, "INSERT INTO u VALUES ('a')")
		_, err := ta.DB.Exec(c, "INSERT INTO u VALUES ('a')")
		return err
	})
	if res := ta.Call(http.MethodGet, "/dup", nil); res.Code != http.StatusConflict {
		t.Fatalf("%d %s", res.Code, res.String())
	}
}

func TestTasksStartAfterMigrations(t *testing.T) {
	ta := NewTestApp(t, WithConfig(map[string]string{"AUTO_MIGRATE": "true"}))
	dir := filepath.Join(ta.Dir, "database", "migrations")
	_ = os.MkdirAll(dir, 0o755)
	_ = os.WriteFile(filepath.Join(dir, "20260101000000_x.sql"), []byte("-- migrate:up\nCREATE TABLE x (id INTEGER);\n"), 0o600)
	first := make(chan error, 1)
	ta.Every(50*time.Microsecond, "count", func(ctx context.Context) error {
		_, err := ta.DB.Query(ctx, "SELECT * FROM x")
		select {
		case first <- err:
		default:
		}
		return nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := ta.runStart(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-first; err != nil {
		t.Fatalf("the task ran before the migrations: %v", err)
	}
}

func TestKeyGenerateDoesNotReplaceTheKey(t *testing.T) {
	ta := NewTestApp(t)
	env := filepath.Join(ta.Dir, ".env")
	_ = os.WriteFile(env, []byte("A=1\nAPP_KEY=\nB=2\n"), 0o644)
	if err := ta.RunArgs([]string{"key:generate", "--write"}); err != nil {
		t.Fatal(err)
	}
	first, _ := os.ReadFile(env)
	vals, _ := config.Parse(string(first), nil)
	if vals["APP_KEY"] == "" || vals["A"] != "1" || vals["B"] != "2" {
		t.Fatalf("%s", first)
	}
	if fi, _ := os.Stat(env); fi.Mode().Perm() != 0o600 {
		t.Errorf(".env mode = %v", fi.Mode())
	}
	if err := ta.RunArgs([]string{"key:generate", "--write"}); err == nil {
		t.Error("the key was replaced without --force")
	}
	if now, _ := os.ReadFile(env); string(now) != string(first) {
		t.Error(".env changed")
	}
	if err := ta.RunArgs([]string{"key:generate", "--write", "--force"}); err != nil {
		t.Fatal(err)
	}
	if now, _ := os.ReadFile(env); string(now) == string(first) {
		t.Error("--force did not replace the key")
	}
}

func TestUnknownCommandSuggestion(t *testing.T) {
	err := NewTestApp(t).RunArgs([]string{"migrte"})
	if err == nil || !strings.Contains(err.Error(), `"migrate"`) {
		t.Fatalf("%v", err)
	}
}

func TestRestoreCommandWithGzip(t *testing.T) {
	dir := t.TempDir()
	ta := NewTestApp(t, WithConfig(map[string]string{"APP_DATA_DIR": dir}))
	ctx := context.Background()
	_, _ = ta.DB.Exec(ctx, "CREATE TABLE t (v TEXT)")
	_, _ = ta.DB.Exec(ctx, "INSERT INTO t VALUES ('old')")
	file := filepath.Join(ta.Dir, "b.db.gz")
	if err := ta.RunArgs([]string{"db:backup", "--gzip", "--out", file}); err != nil {
		t.Fatal(err)
	}
	_, _ = ta.DB.Exec(ctx, "UPDATE t SET v = 'new'")
	if err := ta.RunArgs([]string{"db:restore", file}); err != nil {
		t.Fatal(err)
	}
	row, err := ta.DB.First(ctx, "SELECT v FROM t")
	if err != nil || row["v"] != "old" {
		t.Fatalf("%v %v", row, err)
	}
}
