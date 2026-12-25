package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const testFields = "name:string,sku:string!,notes:text,mail:email?,price:float,stock:int=3,due:date,at:datetime?,nick:string?,active:bool=true"

// TestGeneratedApps compiles the projects that the CLI creates and, for the web
// template, runs testdata/app_test.go.txt inside it.
func TestGeneratedApps(t *testing.T) {
	if testing.Short() {
		t.Skip("compiles three apps")
	}
	root, _ := filepath.Abs(filepath.Join("..", ".."))
	appTest, err := os.ReadFile(filepath.Join("testdata", "app_test.go.txt"))
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	base, _ := os.Getwd()
	refs := []string{"crud", "Sale", "--fields", "note:string,product:ref,seller:ref:User?,total:float"}
	apps := map[string][][]string{ // template → generators
		"web":     {{"crud", "Product", "--fields", testFields}, refs},
		"minimal": {{"model", "Note", "--fields", "title:string,due:date?"}, {"crud", "Note"}, {"crud", "Tag", "--uuid", "--soft"}, {"auth"}, {"admin"}},
		"api":     {{"crud", "Product", "--fields", testFields}, {"model", "Item"}, {"crud", "Order", "--fields", "product:ref"}},
		"react":   {{"auth", "--react"}, {"crud", "Product", "--react", "--fields", testFields}, append(refs, "--react")},
	}
	for tpl, gens := range apps {
		if err := cmdNew(append([]string{tpl, "--no-install", "--yes"}, map[bool][]string{true: {"--template", "minimal", "--react"}, false: {"--template", tpl}}[tpl == "react"]...)); err != nil {
			t.Fatal(err)
		}
		if err := os.Chdir(filepath.Join(base, tpl)); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command("go", "mod", "edit", "-require="+frameworkModule+"@v0.0.0", "-replace="+frameworkModule+"="+root).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
		for _, g := range gens {
			run := map[string]func([]string) error{"crud": cmdMakeCrud, "model": cmdMakeModel, "auth": cmdMakeAuth, "admin": cmdMakeAdmin}[g[0]]
			if err := run(append(g[1:], "--yes")); err != nil {
				t.Fatalf("%s: make:%s: %v", tpl, strings.Join(g, " "), err)
			}
		}
		if err := os.Chdir(base); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(base, "web", "app", "app_test.go"), appTest, 0o600); err != nil {
		t.Fatal(err)
	}
	for tpl := range apps {
		t.Run(tpl, func(t *testing.T) {
			t.Parallel()
			for _, args := range [][]string{{"mod", "tidy"}, {"vet", "./..."}, {"test", "./..."}} {
				cmd := exec.Command("go", args...)
				cmd.Dir = filepath.Join(base, tpl)
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("go %s: %v\n%s", strings.Join(args, " "), err, out)
				}
			}
		})
	}
}

func TestParseFieldSpecs(t *testing.T) {
	fields, err := parseFieldSpecs("Name:string!, due_date:date? ,ok:bool=true")
	if err != nil || len(fields) != 3 {
		t.Fatalf("%v %v", fields, err)
	}
	if f := fields[1]; f.Name != "DueDate" || f.Column != "due_date" || f.GoType != "*time.Time" || f.Required() {
		t.Errorf("%+v", f)
	}
	if tag := fields[0].ModelTag(); !strings.HasPrefix(tag, "`db:\"name,size:200,unique\"") {
		t.Errorf("the first value of the db tag must be the column: %s", tag)
	}
	for _, bad := range []string{"a:strng", "id:int", "base:string", "a:int,A:int", "a:bool=si", "a:int=x", "a b:int", "a:ref", "a:int:User", "a:string=`x`", "a:int?=3"} {
		if _, err := parseFieldSpecs(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

func TestModelFieldsOfAnExistingModel(t *testing.T) {
	src := "package models\ntype Item struct {\n\tmodel.UUIDBase\n\tTitle string `db:\"ttl,size:9\" json:\"title\" label:\"Título\"`\n\tPIN string `db:\"pin,hidden,hash\"`\n\tNote *string\n\tTags []string\n\tOwner *User\n\tPrice, Cost float64\n}\n"
	fields, uuid, err := modelFields([]byte(src), "Item")
	if err != nil || !uuid {
		t.Fatal(uuid, err)
	}
	got := ""
	for _, f := range fields {
		got += f.Name + "=" + f.Column + ":" + f.GoType + " "
	}
	if got != "Title=ttl:string Note=note:*string Price=price:float64 Cost=cost:float64 " || fields[0].Label != "Título" {
		t.Fatal(got)
	}
	if _, _, err := modelFields([]byte(src), "Other"); err == nil {
		t.Error("missing struct accepted")
	}
}

func TestEnsureGoImports(t *testing.T) {
	src := ensureGoImports([]byte("package a\n\nimport x \"b/x\"\n\nvar _ = x.Y\n"), `_ "c/d"`, `"b/x"`)
	if s := string(src); !strings.Contains(s, `x "b/x"`) || !strings.Contains(s, `_ "c/d"`) || strings.Count(s, "b/x") != 1 {
		t.Fatal(s)
	}
}

func TestNewOptions(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, bad := range [][]string{{"a", "--db", "oracle"}, {"a", "--lang", "xx"}} {
		if err := cmdNew(append(bad, "--no-install", "--yes")); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
	if err := cmdNew([]string{"shop", "--db", "postgres", "--lang", "en", "--no-install", "--yes"}); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{".env", ".env.example"} {
		b, _ := os.ReadFile(filepath.Join("shop", f))
		for _, want := range []string{"\nDB_TYPE=postgres\n", "\nLANG_DEFAULT=en\n", "\nDATABASE_URL=postgres://"} {
			if !strings.Contains(string(b), want) {
				t.Errorf("%s without %q", f, want)
			}
		}
	}
	if fi, _ := os.Stat("shop/.env"); fi.Mode().Perm() != 0o600 {
		t.Errorf(".env mode %v", fi.Mode())
	}
	if b, _ := os.ReadFile("shop/main.go"); !strings.Contains(string(b), `_ "github.com/jackc/pgx/v5/stdlib"`) {
		t.Errorf("main.go without the driver:\n%s", b)
	}
}
