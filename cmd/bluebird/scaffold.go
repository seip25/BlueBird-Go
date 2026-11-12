package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"go/format"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"text/template"
	"unicode"

	"github.com/seip25/bluebird-go/assets"
	"github.com/seip25/bluebird-go/config"
	"github.com/seip25/bluebird-go/model"
	"github.com/seip25/bluebird-go/validate"
)

const frameworkModule = "github.com/seip25/bluebird-go"

// data available in templates ([[ ]] delimiters).
type tplData struct {
	Module string // go module of the project
	Name   string // project name (binary)
	Title  string
	Key    string
	// For generators.
	Type   string // Go type: Product
	Plural string // ProductItems
	Table  string // product_items
	Var    string // product
	Snake  string // product
	Soft   bool
	UUID   bool
}

func renderTpl(name, src string, d tplData) ([]byte, error) {
	t, err := template.New(name).Delims("[[", "]]").Parse(src)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	var b bytes.Buffer
	if err := t.Execute(&b, d); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return b.Bytes(), nil
}

func writeFile(file string, data []byte, force bool) error {
	if strings.HasSuffix(file, ".go") {
		if formatted, err := format.Source(data); err == nil {
			data = formatted
		}
	}
	if !force {
		if _, err := os.Stat(file); err == nil {
			fmt.Println("  · exists, skipped:", file)
			return nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(file, data, 0o644); err != nil {
		return err
	}
	fmt.Println("  + " + file)
	return nil
}

var slugRe = regexp.MustCompile(`[^a-z0-9_-]+`)

// ─── new ─────────────────────────────────────────────────────────────────────

func cmdNew(args []string) error {
	fset := flag.NewFlagSet("new", flag.ContinueOnError)
	module := fset.String("module", "", "Go module path (default: the project name)")
	local := fset.String("local", "", "path to a local copy of bluebird-go (adds a replace directive)")
	noInstall := fset.Bool("no-install", false, "do not download dependencies nor create the database")
	title := fset.String("title", "", "human name of the app")
	// Allow flags after the name.
	var name string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		name, args = args[0], args[1:]
	}
	if err := fset.Parse(args); err != nil {
		return err
	}
	if name == "" && fset.NArg() > 0 {
		name = fset.Arg(0)
	}
	if name == "" {
		return errors.New("usage: bluebird new <name>")
	}
	dir := name
	base := slugRe.ReplaceAllString(strings.ToLower(filepath.Base(name)), "-")
	if *module == "" {
		*module = base
	}
	if *title == "" {
		*title = humanize(base)
	}
	if entries, err := os.ReadDir(dir); err == nil && len(entries) > 0 {
		return fmt.Errorf("directory %s is not empty", dir)
	}
	d := tplData{Module: *module, Name: base, Title: *title, Key: config.GenerateKey()}
	fmt.Printf("Creating %s (module %s)\n", dir, d.Module)
	err := fs.WalkDir(templates, "skeleton", func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		src, err := fs.ReadFile(templates, p)
		if err != nil {
			return err
		}
		rel := strings.TrimSuffix(strings.TrimPrefix(p, "skeleton/"), ".tmpl")
		out, err := renderTpl(rel, string(src), d)
		if err != nil {
			return err
		}
		switch rel {
		case "env":
			if err := writeFile(filepath.Join(dir, ".env"), out, false); err != nil {
				return err
			}
			example := regexp.MustCompile(`(?m)^APP_KEY=.*$`).ReplaceAll(out, []byte("APP_KEY="))
			return writeFile(filepath.Join(dir, ".env.example"), example, false)
		case "gitignore":
			rel = ".gitignore"
		}
		return writeFile(filepath.Join(dir, filepath.FromSlash(rel)), out, false)
	})
	if err != nil {
		return err
	}
	if *noInstall {
		fmt.Println("\nDone. Next: cd", dir, "&& go mod tidy && bluebird make:migration create_users && bluebird migrate && bluebird dev")
		return nil
	}
	inDir := func(name string, args ...string) error {
		cmd := exec.Command(name, args...)
		cmd.Dir = dir
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		return cmd.Run()
	}
	fmt.Println("\nInstalling dependencies…")
	if *local != "" {
		abs, _ := filepath.Abs(*local)
		_ = inDir("go", "mod", "edit", "-require="+frameworkModule+"@v0.0.0", "-replace="+frameworkModule+"="+abs)
	} else {
		v := cliVersion()
		if v == "dev" || strings.Contains(v, "+") {
			v = "latest"
		}
		if err := inDir("go", "get", frameworkModule+"@"+v); err != nil {
			return fmt.Errorf("go get failed (offline?): run `go mod tidy` inside %s later: %w", dir, err)
		}
	}
	if err := inDir("go", "mod", "tidy"); err != nil {
		return err
	}
	fmt.Println("\nCreating the database…")
	if err := inDir("go", "run", ".", "make:migration", "create_users"); err != nil {
		return err
	}
	if err := inDir("go", "run", ".", "migrate"); err != nil {
		return err
	}
	fmt.Printf(`
✓ Project ready.

  cd %s
  bluebird dev          # http://localhost:8000 with live reload
  bluebird seed         # creates admin@example.com / Admin12345
  bluebird help

`, dir)
	return nil
}

func humanize(s string) string {
	parts := strings.FieldsFunc(s, func(r rune) bool { return r == '-' || r == '_' || r == ' ' })
	for i, p := range parts {
		r := []rune(p)
		r[0] = unicode.ToUpper(r[0])
		parts[i] = string(r)
	}
	return strings.Join(parts, " ")
}

// ─── project helpers ─────────────────────────────────────────────────────────

func projectModule() (string, error) {
	data, err := os.ReadFile("go.mod")
	if err != nil {
		return "", errors.New("go.mod not found: run this command inside a BlueBird project")
	}
	m := regexp.MustCompile(`(?m)^module\s+(\S+)`).FindSubmatch(data)
	if m == nil {
		return "", errors.New("module line not found in go.mod")
	}
	return string(m[1]), nil
}

func projectName() string {
	if n := config.Get("APP_NAME"); n != "" {
		return slugRe.ReplaceAllString(strings.ToLower(n), "-")
	}
	if mod, err := projectModule(); err == nil {
		return path.Base(mod)
	}
	wd, _ := os.Getwd()
	return filepath.Base(wd)
}

func names(raw string) (tplData, error) {
	if raw == "" {
		return tplData{}, errors.New("a name is required")
	}
	mod, err := projectModule()
	if err != nil {
		return tplData{}, err
	}
	typ := model.Pascal(raw)
	if !regexp.MustCompile(`^[A-Z][A-Za-z0-9]*$`).MatchString(typ) {
		return tplData{}, fmt.Errorf("invalid name %q", raw)
	}
	snake := validate.Snake(typ)
	table := model.Plural(snake)
	return tplData{Module: mod, Name: projectName(), Type: typ, Snake: snake, Table: table, Plural: model.Pascal(table),
		Var: strings.ToLower(typ[:1]) + typ[1:]}, nil
}

func stub(name string, d tplData) ([]byte, error) {
	src, err := fs.ReadFile(templates, "stubs/"+name)
	if err != nil {
		return nil, err
	}
	return renderTpl(name, string(src), d)
}

func generate(d tplData, force bool, files map[string]string) error {
	for stubName, target := range files {
		out, err := stub(stubName, d)
		if err != nil {
			return err
		}
		if err := writeFile(target, out, force); err != nil {
			return err
		}
	}
	return nil
}

func parseGen(name string, args []string) (tplData, *flag.FlagSet, bool, error) {
	fset := flag.NewFlagSet(name, flag.ContinueOnError)
	force := fset.Bool("force", false, "overwrite existing files")
	soft := fset.Bool("soft", false, "add SoftDeletes (deleted_at)")
	uuid := fset.Bool("uuid", false, "UUID primary key")
	var raw string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		raw, args = args[0], args[1:]
	}
	if err := fset.Parse(args); err != nil {
		return tplData{}, nil, false, err
	}
	if raw == "" {
		raw = fset.Arg(0)
	}
	d, err := names(raw)
	d.Soft, d.UUID = *soft, *uuid
	return d, fset, *force, err
}

// ─── make:* ──────────────────────────────────────────────────────────────────

func cmdMakeModel(args []string) error {
	d, _, force, err := parseGen("make:model", args)
	if err != nil {
		return err
	}
	if err := generate(d, force, map[string]string{"model.go.tmpl": filepath.Join("app", "models", d.Snake+".go")}); err != nil {
		return err
	}
	fmt.Println("\nNext: edit the fields and run `bluebird make:migration` + `bluebird migrate`.")
	return nil
}

func cmdMakeHandler(args []string) error {
	d, _, force, err := parseGen("make:handler", args)
	if err != nil {
		return err
	}
	if err := generate(d, force, map[string]string{"handler.go.tmpl": filepath.Join("app", "handlers", d.Snake+".go")}); err != nil {
		return err
	}
	fmt.Printf("\nRegister it in app/routes.go:  a.Get(\"/%s\", handlers.%s)\n", strings.ReplaceAll(d.Snake, "_", "-"), d.Type)
	return nil
}

func cmdMakeMiddleware(args []string) error {
	d, _, force, err := parseGen("make:middleware", args)
	if err != nil {
		return err
	}
	return generate(d, force, map[string]string{"middleware.go.tmpl": filepath.Join("app", "middleware", d.Snake+".go")})
}

func cmdMakePage(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: bluebird make:page <name> (e.g. about, blog/post)")
	}
	name := strings.Trim(strings.ToLower(args[0]), "/")
	if !regexp.MustCompile(`^[a-z0-9_/-]+$`).MatchString(name) {
		return fmt.Errorf("invalid page name %q", name)
	}
	d := tplData{Title: humanize(path.Base(name)), Snake: name}
	out, err := stub("page.html.tmpl", d)
	if err != nil {
		return err
	}
	if err := writeFile(filepath.Join("resources", "views", "pages", filepath.FromSlash(name)+".html"), out, false); err != nil {
		return err
	}
	fmt.Printf("\nRender it with c.Render(%q, nil) or a.Page(\"/%s\", %q).\n", name, name, name)
	return nil
}

const routesMarker = "// bluebird:routes"

func cmdMakeCrud(args []string) error {
	d, _, force, err := parseGen("make:crud", args)
	if err != nil {
		return err
	}
	err = generate(d, force, map[string]string{
		"model.go.tmpl":        filepath.Join("app", "models", d.Snake+".go"),
		"crud_handler.go.tmpl": filepath.Join("app", "handlers", d.Table+".go"),
		"crud_index.html.tmpl": filepath.Join("resources", "views", "pages", d.Table, "index.html"),
		"crud_form.html.tmpl":  filepath.Join("resources", "views", "pages", d.Table, "form.html"),
	})
	if err != nil {
		return err
	}
	routes, err := stub("crud_routes.tmpl", d)
	if err != nil {
		return err
	}
	file := filepath.Join("app", "routes.go")
	src, err := os.ReadFile(file)
	if err == nil && bytes.Contains(src, []byte(routesMarker)) && !bytes.Contains(src, []byte("handlers."+d.Plural+"Index")) {
		src = bytes.Replace(src, []byte("\t"+routesMarker), append(routes, []byte("\t"+routesMarker)...), 1)
		if err := os.WriteFile(file, src, 0o644); err != nil {
			return err
		}
		fmt.Println("  ~ " + file + " (routes added)")
	} else {
		fmt.Printf("\nAdd these routes to app/routes.go:\n\n%s\n", routes)
	}
	fmt.Printf("\nNext: bluebird make:migration && bluebird migrate → http://localhost:8000/%s\n", d.Table)
	return nil
}

func cmdMakeUI(args []string) error {
	force := false
	want := map[string]bool{}
	for _, a := range args {
		if a == "--force" {
			force = true
		} else {
			want[strings.TrimSuffix(a, ".html")] = true
		}
	}
	views := assets.Views()
	entries, err := fs.ReadDir(views, "components/ui")
	if err != nil {
		return err
	}
	for _, e := range entries {
		n := strings.TrimSuffix(e.Name(), ".html")
		if len(want) > 0 && !want[n] {
			continue
		}
		data, err := fs.ReadFile(views, "components/ui/"+e.Name())
		if err != nil {
			return err
		}
		if err := writeFile(filepath.Join("resources", "views", "components", "ui", e.Name()), data, force); err != nil {
			return err
		}
	}
	fmt.Println("\nThe copies in resources/views/components/ui override the framework ones.")
	return nil
}
