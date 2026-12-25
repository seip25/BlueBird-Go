package bluebird_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	bluebird "github.com/seip25/bluebird-go"
	"github.com/seip25/bluebird-go/auth"
	"github.com/seip25/bluebird-go/config"
	"github.com/seip25/bluebird-go/db"
	"github.com/seip25/bluebird-go/hash"
	"github.com/seip25/bluebird-go/jobs"
	"github.com/seip25/bluebird-go/migrate"
	"github.com/seip25/bluebird-go/model"
	"github.com/seip25/bluebird-go/seo"
)

// run executes a command with input as its standard input and returns its output.
func run(t *testing.T, a *bluebird.App, input string, args ...string) (string, error) {
	t.Helper()
	in, inW, _ := os.Pipe()
	outR, out, _ := os.Pipe()
	stdin, stdout := os.Stdin, os.Stdout
	os.Stdin, os.Stdout = in, out
	defer func() { os.Stdin, os.Stdout = stdin, stdout }()
	_, _ = inW.WriteString(input)
	_ = inW.Close()
	err := a.RunArgs(args)
	_ = out.Close()
	text, _ := io.ReadAll(outR)
	return string(text), err
}

func TestAccountCommands(t *testing.T) {
	model.Register(&scUser{})
	ta := bluebird.NewTestApp(t, bluebird.WithConfig(map[string]string{"APP_KEY": scenarioKey}))
	ctx := ta.Context()
	for _, stmt := range migrate.CreateTable(db.SQLite, model.MustMeta(&scUser{})) {
		if _, err := ta.DB.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	find := func() scUser {
		u, err := model.Query[scUser](ctx).WithHidden().WhereEq("email", "ana@test.com").First()
		if err != nil {
			t.Fatal(err)
		}
		return u
	}

	if _, err := run(t, ta.App, "short\n", "user:create", "ana@test.com", "--password-stdin"); err == nil {
		t.Error("a weak password was accepted")
	}
	if _, err := run(t, ta.App, "Secreta-123\n", "user:create", "Ana@Test.com", "--role", "admin", "--password-stdin"); err != nil {
		t.Fatal(err)
	}
	if u := find(); u.Role != "admin" || u.Name != "ana" || !u.Active || !hash.Verify("Secreta-123", u.Password) {
		t.Fatalf("%+v", u)
	}
	if _, err := run(t, ta.App, "Secreta-123\n", "user:create", "ANA@test.com", "--password-stdin"); err == nil {
		t.Error("a repeated email was accepted")
	}

	out, err := run(t, ta.App, "", "user:password", "ana@test.com")
	if err != nil {
		t.Fatal(err)
	}
	_, password, _ := strings.Cut(strings.TrimSpace(out), "only once): ")
	if u := find(); password == "" || !hash.Verify(password, u.Password) {
		t.Errorf("the generated password is not the stored one: %q", out)
	}
	if _, err := run(t, ta.App, "", "user:password", "nobody@test.com"); err == nil {
		t.Error("an unknown user was accepted")
	}
	if _, err := run(t, ta.App, "", "2fa:reset", "ana@test.com"); err == nil {
		t.Error("2fa:reset without 2FA must say so")
	}
}

func TestTwoFactorResetAndReseal(t *testing.T) {
	model.Register(&scUser{})
	ta := bluebird.NewTestApp(t, bluebird.WithConfig(map[string]string{"APP_KEY": scenarioKey}))
	ctx := ta.Context()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := ta.DB.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	for _, stmt := range migrate.CreateTable(db.SQLite, model.MustMeta(&scUser{})) {
		exec(stmt)
	}
	exec("CREATE TABLE vault (id INTEGER PRIMARY KEY, secret TEXT)")
	exec("CREATE TABLE bb_admin_2fa (user_id INTEGER PRIMARY KEY, totp_secret TEXT)")
	if _, err := run(t, ta.App, "", "user:create", "ana@test.com"); err != nil {
		t.Fatal(err)
	}
	sealed, err := auth.Encrypt("JBSWY3DP")
	if err != nil {
		t.Fatal(err)
	}
	exec("INSERT INTO vault VALUES (1, ?), (2, ''), (3, NULL)", sealed)
	exec("INSERT INTO bb_admin_2fa VALUES (1, ?)", sealed)

	const newKey = "another-key-of-more-than-32-characters-0123"
	config.Set("APP_KEY", newKey)
	config.Set("APP_PREVIOUS_KEYS", scenarioKey)
	if out, err := run(t, ta.App, "", "key:reseal", "vault.secret"); err != nil || !strings.HasPrefix(out, "1 ") {
		t.Fatalf("%q %v", out, err)
	}
	if out, err := run(t, ta.App, "", "key:reseal"); err != nil || !strings.HasPrefix(out, "1 ") {
		t.Fatalf("the default columns: %q %v", out, err)
	}
	if out, _ := run(t, ta.App, "", "key:reseal", "vault.secret"); !strings.HasPrefix(out, "0 ") {
		t.Errorf("sealed again: %q", out)
	}
	config.Set("APP_PREVIOUS_KEYS", "")
	var stored, plain string
	if err := ta.DB.Value(ctx, &stored, "SELECT secret FROM vault WHERE id = 1"); err != nil {
		t.Fatal(err)
	}
	if err := auth.Decrypt(stored, &plain); err != nil || plain != "JBSWY3DP" {
		t.Errorf("without the old key: %q %v", plain, err)
	}
	for _, bad := range []string{"nothing.secret", "vault.nothing", "vault"} {
		if _, err := run(t, ta.App, "", "key:reseal", bad); err == nil {
			t.Errorf("%s was accepted", bad)
		}
	}

	if _, err := run(t, ta.App, "", "2fa:reset", "ana@test.com"); err != nil {
		t.Fatal(err)
	}
	var left int64
	if _ = ta.DB.Value(ctx, &left, "SELECT COUNT(*) FROM bb_admin_2fa"); left != 0 {
		t.Error("the second factor of the panel is still there")
	}
}

func TestJobCommands(t *testing.T) {
	ta := bluebird.NewTestApp(t)
	ctx := ta.Context()
	q := jobs.New(ta.DB, jobs.Options{BaseBackoff: time.Millisecond})
	fail := true
	q.Register("mail", func(context.Context, []byte) error {
		if fail {
			return errors.New("smtp down")
		}
		return nil
	})
	if _, err := q.Enqueue(ctx, "mail", "x", jobs.WithMaxAttempts(1)); err != nil {
		t.Fatal(err)
	}
	if _, err := q.ProcessOne(ctx); err != nil {
		t.Fatal(err)
	}
	out, err := run(t, ta.App, "", "jobs:list", "--status", "failed")
	if err != nil || !strings.Contains(out, "smtp down") || !strings.Contains(out, "1 failed") {
		t.Fatalf("%q %v", out, err)
	}
	if _, err := run(t, ta.App, "", "jobs:retry"); err == nil {
		t.Error("jobs:retry without ids nor --all must fail")
	}
	if out, err := run(t, ta.App, "", "jobs:retry", "--all", "--name", "mail"); err != nil {
		t.Fatalf("%q %v", out, err)
	}
	fail = false
	if ok, err := q.ProcessOne(ctx); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if out, _ := run(t, ta.App, "", "jobs:list"); !strings.Contains(out, "1 done, 0 failed") {
		t.Errorf("%q", out)
	}
	if out, err := run(t, ta.App, "", "jobs:prune", "--age", "0s"); err != nil {
		t.Fatalf("%q %v", out, err)
	}
	if out, _ := run(t, ta.App, "", "jobs:list"); !strings.Contains(out, "0 done, 0 failed") {
		t.Errorf("after prune: %q", out)
	}
}

func TestNamedURLs(t *testing.T) {
	ta := bluebird.NewTestApp(t)
	h := func(c *bluebird.Ctx) error { return c.Text(c.Param("path")) }
	ta.Get("/files/{path...}", h).Name("files")
	ta.Get("/users/{name}", h).Name("user")
	for got, want := range map[string]string{
		ta.URL("files", "path", "a b/50%?.txt"): "/files/a%20b/50%25%3F.txt",
		ta.URL("user", "name", "a/b?x=ñ&{q}"):   "/users/a%2Fb%3Fx=%C3%B1&%7Bq%7D",
	} {
		if got != want {
			t.Errorf("%s, want %s", got, want)
		}
	}
	if res := ta.Call(http.MethodGet, ta.URL("files", "path", "a b/50%?.txt"), nil); res.String() != "a b/50%?.txt" {
		t.Errorf("%q", res.String())
	}
}

func TestLongSitemap(t *testing.T) {
	ta := bluebird.NewTestApp(t, bluebird.WithConfig(map[string]string{"APP_URL": "https://shop.test"}))
	n := seo.MaxURLs + 5
	ta.SEO(seo.Options{NoAuto: true, Sitemap: func(_ context.Context, s *seo.Sitemap) error {
		s.URLs = make([]seo.URL, n)
		for i := range s.URLs {
			s.URLs[i].Loc = "https://shop.test/p"
		}
		return nil
	}})
	get := func(path string) (int, string) {
		res := ta.Call(http.MethodGet, path, nil)
		return res.Code, res.String()
	}
	if _, body := get("/sitemap.xml"); !strings.Contains(body, "<sitemapindex") || !strings.Contains(body, "https://shop.test/sitemap.xml?page=2") {
		t.Errorf("index: %.300s", body)
	}
	if _, body := get("/sitemap.xml?page=2"); strings.Count(body, "<url>") != 5 {
		t.Errorf("page 2 has %d addresses", strings.Count(body, "<url>"))
	}
	for _, page := range []string{"0", "3", "x"} {
		if code, _ := get("/sitemap.xml?page=" + page); code != http.StatusNotFound {
			t.Errorf("page %s = %d", page, code)
		}
	}
	n = 3
	if _, body := get("/sitemap.xml"); strings.Count(body, "<url>") != 3 {
		t.Error("a short sitemap needs no index")
	}
}

func TestReactStatusAndNestedCSS(t *testing.T) {
	fsys := fstest.MapFS{"public/build/manifest.json": {Data: []byte(`{
		"resources/react/main.tsx": {"file": "assets/main.js", "isEntry": true, "imports": ["a"]},
		"a": {"file": "assets/a.js", "css": ["assets/a.css"], "imports": ["b", "a"]},
		"b": {"file": "assets/b.js", "css": ["assets/b.css"], "imports": ["a"]}}`)}}
	ta := bluebird.NewTestApp(t, bluebird.WithFS(fsys), bluebird.WithConfig(map[string]string{"APP_DEBUG": "false"}))
	ta.Get("/x", func(c *bluebird.Ctx) error { return c.React("X", nil) })
	body := ta.Call(http.MethodGet, "/x", nil).String()
	if !strings.Contains(body, "/build/assets/a.css") || !strings.Contains(body, "/build/assets/b.css") {
		t.Errorf("the CSS of the imports is missing:\n%s", body)
	}
}

func TestForeignKeyViolationIs409(t *testing.T) {
	ta := bluebird.NewTestApp(t)
	ta.Get("/del", func(c *bluebird.Ctx) error {
		for _, q := range []string{"CREATE TABLE a (id INTEGER PRIMARY KEY)", "CREATE TABLE b (a_id INTEGER REFERENCES a(id))", "INSERT INTO a VALUES (1)", "INSERT INTO b VALUES (1)"} {
			if _, err := ta.DB.Exec(c, q); err != nil {
				return err
			}
		}
		_, err := ta.DB.Exec(c, "DELETE FROM a")
		return err
	})
	if res := ta.Call(http.MethodGet, "/del", nil); res.Code != http.StatusConflict {
		t.Fatalf("%d %s", res.Code, res.String())
	}
}
