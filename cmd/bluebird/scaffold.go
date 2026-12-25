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
	Fields []modelFieldSpec
	Mode   string // of make:crud: html | react | api
}

func renderTpl(name, src string, d tplData) ([]byte, error) {
	t, err := template.New(name).Delims("[[", "]]").Funcs(template.FuncMap{"add": func(a, b int) int { return a + b }}).Parse(src)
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
	tmpl := fset.String("template", "web", "project template: web | minimal | api")
	dbType := fset.String("db", "sqlite", "database engine: sqlite | postgres | mysql")
	lang := fset.String("lang", "es", "default language: es | en")
	withReact := fset.Bool("react", false, "also scaffold React + Vite + TypeScript hybrid mode")
	yes := fset.Bool("yes", false, "skip interactive prompts")
	fset.BoolVar(yes, "y", false, "skip interactive prompts")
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
	if name == "" && !*yes && isInteractiveTerminal() {
		fmt.Println("BlueBird — asistente de nuevo proyecto")
		name = defaultPrompter.ask("Nombre del proyecto", "miapp")
		*tmpl = defaultPrompter.ask("Plantilla (web | minimal | api)", *tmpl)
		*dbType = defaultPrompter.ask("Base de datos (sqlite | postgres | mysql)", *dbType)
		*lang = defaultPrompter.ask("Idioma por defecto (es | en)", *lang)
		if *tmpl != "api" {
			*withReact = defaultPrompter.askBool("¿Incluir React + Vite + TypeScript (modo híbrido)?", false)
		}
	}
	if name == "" {
		return errors.New("usage: bluebird new <name> [--template web|minimal|api] [--db sqlite|postgres|mysql] [--react] [--yes]")
	}
	preset := strings.ToLower(strings.TrimSpace(*tmpl))
	if preset != "web" && preset != "minimal" && preset != "api" {
		return fmt.Errorf("unknown template %q (use web, minimal, or api)", *tmpl)
	}
	engine := strings.ToLower(strings.TrimSpace(*dbType))
	switch engine {
	case "", "sqlite", "sqlite3":
		engine = "sqlite"
	case "postgres", "postgresql", "pgsql":
		engine = "postgres"
	case "mysql", "mariadb":
		engine = "mysql"
	default:
		return fmt.Errorf("unknown database %q (use sqlite, postgres, or mysql)", *dbType)
	}
	language := strings.ToLower(strings.TrimSpace(*lang))
	if language == "" {
		language = "es"
	}
	if language != "es" && language != "en" {
		return fmt.Errorf("unknown language %q (use es or en)", *lang)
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
	fmt.Printf("Creating %s (module %s, template %s)\n", dir, d.Module, preset)
	err := fs.WalkDir(templates, "skeleton", func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		if skipForPreset(preset, p) {
			return nil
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
			out = bytes.Replace(out, []byte("DB_TYPE=sqlite"), []byte("DB_TYPE="+engine), 1)
			out = bytes.Replace(out, []byte("LANG_DEFAULT=es"), []byte("LANG_DEFAULT="+language), 1)
			if url := exampleDSN(engine, d.Name); url != "" {
				out = regexp.MustCompile(`(?m)^# DATABASE_URL=.*$`).ReplaceAllLiteral(out, []byte("DATABASE_URL="+url))
			}
			if err := writeFile(filepath.Join(dir, ".env"), out, false); err != nil {
				return err
			}
			if err := os.Chmod(filepath.Join(dir, ".env"), 0o600); err != nil { // it has APP_KEY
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
	if preset != "web" {
		if err := writePresetOverrides(dir, preset, d); err != nil {
			return err
		}
	}
	if pkg := driverPackage(engine); pkg != "" {
		main := filepath.Join(dir, "main.go")
		src, err := os.ReadFile(main)
		if err != nil {
			return err
		}
		if err := os.WriteFile(main, ensureGoImports(src, `_ "`+pkg+`"`), 0o644); err != nil {
			return err
		}
	}
	if *withReact && preset != "api" {
		origWD, _ := os.Getwd()
		if chErr := os.Chdir(dir); chErr == nil {
			_ = cmdReactInit(nil)
			_ = os.Chdir(origWD)
		}
	}
	if *noInstall {
		if preset == "web" {
			fmt.Println("\nDone. Next: cd", dir, "&& go mod tidy && bluebird make:migration create_users && bluebird migrate && bluebird dev")
		} else {
			fmt.Println("\nDone. Next: cd", dir, "&& go mod tidy && bluebird dev")
		}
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
	if preset == "web" && engine != "sqlite" {
		fmt.Printf(`
✓ Project created.

  cd %s
  (set DATABASE_URL in .env to your %s database)
  bluebird make:migration create_users && bluebird migrate
  bluebird dev          # http://localhost:8000 with live reload

`, dir, engine)
		return nil
	}
	if preset == "web" {
		fmt.Println("\nCreating the database…")
		if err := inDir("go", "run", ".", "make:migration", "create_users"); err != nil {
			return err
		}
		if err := inDir("go", "run", ".", "migrate"); err != nil {
			return err
		}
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

// driverPackage is the database/sql driver that the app must import.
func driverPackage(engine string) string {
	switch engine {
	case "postgres":
		return "github.com/jackc/pgx/v5/stdlib"
	case "mysql":
		return "github.com/go-sql-driver/mysql"
	}
	return ""
}

func exampleDSN(engine, name string) string {
	switch engine {
	case "postgres":
		return "postgres://user:pass@127.0.0.1:5432/" + name + "?sslmode=disable"
	case "mysql":
		return "user:pass@tcp(127.0.0.1:3306)/" + name + "?parseTime=true"
	}
	return ""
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
	fset := flag.NewFlagSet("make:model", flag.ContinueOnError)
	force := fset.Bool("force", false, "overwrite existing files")
	soft := fset.Bool("soft", false, "add SoftDeletes (deleted_at)")
	uuid := fset.Bool("uuid", false, "UUID primary key")
	fieldsRaw := fset.String("fields", "", "comma-separated fields: "+fieldsHelp)
	yes := fset.Bool("yes", false, "skip interactive prompts")
	fset.BoolVar(yes, "y", false, "skip interactive prompts")

	var raw string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		raw, args = args[0], args[1:]
	}
	if err := fset.Parse(args); err != nil {
		return err
	}
	if raw == "" {
		raw = fset.Arg(0)
	}
	if raw == "" && !*yes && isInteractiveTerminal() {
		raw = defaultPrompter.ask("Nombre del modelo (ej. Product)", "")
		*soft = defaultPrompter.askBool("¿Incluir SoftDeletes (deleted_at)?", *soft)
		*uuid = defaultPrompter.askBool("¿Usar UUID como clave primaria?", *uuid)
		*fieldsRaw = defaultPrompter.ask("Columnas (ej. Name:string,Price:float,SKU:string!,Note:string?)", *fieldsRaw)
	}
	d, err := names(raw)
	if err != nil {
		return err
	}
	d.Soft, d.UUID = *soft, *uuid

	if d.Fields, err = parseFieldSpecs(*fieldsRaw); err != nil {
		return err
	}
	if len(d.Fields) == 0 {
		d.Fields = defaultFields()
	}
	if err := generate(d, *force, map[string]string{"model.go.tmpl": modelFile(d)}); err != nil {
		return err
	}
	if err := registerModels(d.Module); err != nil {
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
	fset := flag.NewFlagSet("make:crud", flag.ContinueOnError)
	force := fset.Bool("force", false, "overwrite existing files")
	soft := fset.Bool("soft", false, "add SoftDeletes (deleted_at)")
	uuid := fset.Bool("uuid", false, "UUID primary key")
	useReact := fset.Bool("react", false, "generate React (.tsx) pages and c.React() handlers")
	useAPI := fset.Bool("api", false, "JSON endpoints only, without pages (default when the project has no resources/views)")
	fieldsRaw := fset.String("fields", "", "comma-separated fields: "+fieldsHelp)
	yes := fset.Bool("yes", false, "skip interactive prompts")
	fset.BoolVar(yes, "y", false, "skip interactive prompts")

	var raw string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		raw, args = args[0], args[1:]
	}
	if err := fset.Parse(args); err != nil {
		return err
	}
	if raw == "" {
		raw = fset.Arg(0)
	}
	if raw == "" && !*yes && isInteractiveTerminal() {
		raw = defaultPrompter.ask("Nombre del modelo para el CRUD (ej. Product)", "")
		*fieldsRaw = defaultPrompter.ask("Columnas (ej. name:string,price:float,due:date?; vacío = las del modelo o un ejemplo)", *fieldsRaw)
		*useReact = defaultPrompter.askBool("¿Generar vistas en React (--react)?", hasReactProject())
	}
	d, err := names(raw)
	if err != nil {
		return err
	}
	d.Soft, d.UUID, d.Mode = *soft, *uuid, "html"
	switch _, err := os.Stat(filepath.Join("resources", "views")); {
	case *useReact && *useAPI:
		return errors.New("use --react or --api, not both")
	case *useReact:
		d.Mode = "react"
	case *useAPI || os.IsNotExist(err):
		d.Mode = "api"
	}

	// Fields: --fields, else those of the existing model, else an example.
	if d.Fields, err = parseFieldSpecs(*fieldsRaw); err != nil {
		return err
	}
	if src, err := os.ReadFile(modelFile(d)); err == nil && !*force {
		if len(d.Fields) > 0 {
			return fmt.Errorf("%s already exists: remove --fields to use its columns, or add --force to replace it", modelFile(d))
		}
		if d.Fields, d.UUID, err = modelFields(src, d.Type); err != nil {
			return fmt.Errorf("%s: %w", modelFile(d), err)
		}
		fmt.Println("  · using the fields of", modelFile(d))
	}
	if len(d.Fields) == 0 {
		d.Fields = defaultFields()
	}

	files := map[string]string{
		"model.go.tmpl":        modelFile(d),
		"crud_handler.go.tmpl": filepath.Join("app", "handlers", d.Table+".go"),
	}
	switch d.Mode {
	case "html":
		files["crud_index.html.tmpl"] = filepath.Join("resources", "views", "pages", d.Table, "index.html")
		files["crud_form.html.tmpl"] = filepath.Join("resources", "views", "pages", d.Table, "form.html")
	case "react":
		files["crud_index.tsx.tmpl"] = filepath.Join("resources", "react", "pages", d.Plural, "Index.tsx")
		files["crud_form.tsx.tmpl"] = filepath.Join("resources", "react", "pages", d.Plural, "Form.tsx")
	}
	if err := generate(d, *force, files); err != nil {
		return err
	}
	if err := registerModels(d.Module); err != nil {
		return err
	}
	routes, err := stub("crud_routes.tmpl", d)
	if err != nil {
		return err
	}
	if err := addRoutes(routes, "handlers."+d.Plural+"List", `"`+frameworkModule+`/auth"`, `"`+d.Module+`/app/handlers"`); err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join("app", "handlers", "auth.go")); err != nil {
		fmt.Println("\nThe routes require a logged-in user (auth.Required). There is no login yet: run `bluebird make:auth`, or edit app/routes.go.")
	}
	url := "/" + d.Table
	if d.Mode == "api" {
		url = "/api" + url
	}
	fmt.Printf("\nNext: bluebird make:migration && bluebird migrate → http://localhost:8000%s\n", url)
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

func cmdMakeComponent(args []string) error {
	fset := flag.NewFlagSet("make:component", flag.ContinueOnError)
	force := fset.Bool("force", false, "overwrite existing component")
	var raw string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		raw, args = args[0], args[1:]
	}
	if err := fset.Parse(args); err != nil {
		return err
	}
	if raw == "" {
		raw = fset.Arg(0)
	}
	name := strings.Trim(strings.ToLower(raw), "/")
	if name == "" || !regexp.MustCompile(`^[a-z0-9_/-]+$`).MatchString(name) {
		return errors.New("usage: bluebird make:component <name> (e.g. alert-box, admin/row)")
	}
	tag := strings.ReplaceAll(name, "/", ".")
	d := tplData{Snake: name, Var: tag}
	out, err := stub("component.html.tmpl", d)
	if err != nil {
		return err
	}
	target := filepath.Join("resources", "views", "components", filepath.FromSlash(name)+".html")
	if err := writeFile(target, out, *force); err != nil {
		return err
	}
	fmt.Printf("\nUse it in templates as: <x-%s title=\"...\">...</x-%s>\n", tag, tag)
	return nil
}

func cmdMakeLayout(args []string) error {
	fset := flag.NewFlagSet("make:layout", flag.ContinueOnError)
	force := fset.Bool("force", false, "overwrite existing layout")
	var raw string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		raw, args = args[0], args[1:]
	}
	if err := fset.Parse(args); err != nil {
		return err
	}
	if raw == "" {
		raw = fset.Arg(0)
	}
	name := strings.Trim(strings.ToLower(raw), "/")
	if name == "" || !regexp.MustCompile(`^[a-z0-9_-]+$`).MatchString(name) {
		return errors.New("usage: bluebird make:layout <name> (e.g. admin)")
	}
	out, err := stub("layout.html.tmpl", tplData{Snake: name})
	if err != nil {
		return err
	}
	target := filepath.Join("resources", "views", "layouts", name+".html")
	if err := writeFile(target, out, *force); err != nil {
		return err
	}
	fmt.Printf("\nUse it in pages with: {{/* layout: %s */}}\n", name)
	return nil
}

func cmdMakeAuth(args []string) error {
	fset := flag.NewFlagSet("make:auth", flag.ContinueOnError)
	force := fset.Bool("force", false, "overwrite existing auth files")
	useReact := fset.Bool("react", false, "use React pages (resources/react/pages/Auth/) for login, register and 2FA")
	yes := fset.Bool("yes", false, "skip interactive prompts")
	fset.BoolVar(yes, "y", false, "skip interactive prompts")
	if err := fset.Parse(args); err != nil {
		return err
	}
	if !*yes && !*useReact && hasReactProject() && isInteractiveTerminal() {
		*useReact = defaultPrompter.askBool("¿Generar páginas de autenticación y 2FA en React?", true)
	}
	mod, err := projectModule()
	if err != nil {
		return err
	}
	d := tplData{Module: mod, Name: projectName()}
	if *useReact {
		d.Mode = "react"
		if old, err := os.ReadFile(filepath.Join("app", "handlers", "auth.go")); err == nil && !*force && !bytes.Contains(old, []byte(`c.React("Auth/Login"`)) {
			fmt.Println("! app/handlers/auth.go exists and renders HTML pages: use --force to replace it with the React version")
		}
	}
	files := map[string]string{
		"skeleton/app/models/user.go.tmpl":                            filepath.Join("app", "models", "user.go"),
		"skeleton/app/handlers/auth.go.tmpl":                          filepath.Join("app", "handlers", "auth.go"),
		"skeleton/app/handlers/dashboard.go.tmpl":                     filepath.Join("app", "handlers", "dashboard.go"),
		"skeleton/resources/views/pages/login.html.tmpl":              filepath.Join("resources", "views", "pages", "login.html"),
		"skeleton/resources/views/pages/register.html.tmpl":           filepath.Join("resources", "views", "pages", "register.html"),
		"skeleton/resources/views/pages/two-factor.html.tmpl":         filepath.Join("resources", "views", "pages", "two-factor.html"),
		"skeleton/resources/views/pages/account-2fa.html.tmpl":        filepath.Join("resources", "views", "pages", "account-2fa.html"),
		"skeleton/resources/views/pages/forgot-password.html.tmpl":    filepath.Join("resources", "views", "pages", "forgot-password.html"),
		"skeleton/resources/views/pages/reset-password.html.tmpl":     filepath.Join("resources", "views", "pages", "reset-password.html"),
		"skeleton/resources/views/pages/dashboard.html.tmpl":          filepath.Join("resources", "views", "pages", "dashboard.html"),
		"skeleton/resources/views/components/nav.html.tmpl":           filepath.Join("resources", "views", "components", "nav.html"),
	}
	for srcPath, target := range files {
		raw, err := fs.ReadFile(templates, srcPath)
		if err != nil {
			return err
		}
		out, err := renderTpl(srcPath, string(raw), d)
		if err != nil {
			return err
		}
		if err := writeFile(target, out, *force); err != nil {
			return err
		}
	}
	if *useReact {
		if err := generateReactAuthPages(*force); err != nil {
			return err
		}
	}

	if err := registerModels(mod); err != nil {
		return err
	}

	routes, err := stub("auth_routes.tmpl", d)
	if err != nil {
		return err
	}
	if err := addRoutes(routes, "handlers.LoginPage",
		`"time"`,
		`"`+frameworkModule+`/auth"`,
		`"`+frameworkModule+`/ratelimit"`,
		`"`+mod+`/app/handlers"`,
	); err != nil {
		return err
	}
	tidy := exec.Command("go", "mod", "tidy")
	if err := tidy.Run(); err != nil {
		fmt.Println("! run `go mod tidy` before migrating")
	}
	fmt.Println("\nNext: bluebird make:migration create_users && bluebird migrate")
	return nil
}

func cmdMakeAdmin(args []string) error {
	fset := flag.NewFlagSet("make:admin", flag.ContinueOnError)
	force := fset.Bool("force", false, "overwrite existing files")
	useReact := fset.Bool("react", false, "also write a React page (Admin/Dashboard.tsx) to start your own dashboard")
	no2FA := fset.Bool("no-2fa", false, "disable mandatory Google Authenticator 2FA on /admin")
	yes := fset.Bool("yes", false, "skip interactive prompts")
	fset.BoolVar(yes, "y", false, "skip interactive prompts")
	if err := fset.Parse(args); err != nil {
		return err
	}
	if _, err := projectModule(); err != nil {
		return err
	}
	require2FA := !*no2FA
	if !*yes && isInteractiveTerminal() {
		require2FA = defaultPrompter.askBool("¿Activar 2FA con Google Authenticator por defecto en /admin?", true)
		if !*useReact && hasReactProject() {
			*useReact = defaultPrompter.askBool("¿Generar página React del dashboard /admin?", true)
		}
	}
	if *useReact {
		if err := generateReactAdminPage(*force); err != nil {
			return err
		}
	}

	optsCode := "admin.Options{Require2FA: true}"
	if !require2FA {
		optsCode = "admin.Options{}"
	}
	routesPath := filepath.Join("app", "routes.go")
	src, err := os.ReadFile(routesPath)
	if err == nil && bytes.Contains(src, []byte(routesMarker)) && !bytes.Contains(src, []byte("admin.Mount")) {
		src = ensureGoImports(src, `"`+frameworkModule+`/admin"`)
		snippet := []byte("\tadmin.Mount(a, " + optsCode + ")\n")
		src = bytes.Replace(src, []byte("\t"+routesMarker), append(snippet, []byte("\t"+routesMarker)...), 1)
		if formatted, err := format.Source(src); err == nil {
			src = formatted
		}
		if err := os.WriteFile(routesPath, src, 0o644); err != nil {
			return err
		}
		fmt.Println("  ~ " + routesPath + " (admin.Mount added)")
	} else {
		fmt.Println("\nAdd this to app/routes.go:")
		fmt.Println(`  import "github.com/seip25/bluebird-go/admin"`)
		fmt.Printf("  admin.Mount(a, %s)\n", optsCode)
	}
	tidy := exec.Command("go", "mod", "tidy")
	if err := tidy.Run(); err != nil {
		fmt.Println("! run `go mod tidy` if admin package is not yet in go.sum")
	}
	fmt.Println("\nAdmin panel ready at: http://localhost:8000/admin (requires role=admin, 2FA enabled by default)")
	return nil
}

var singleImportRe = regexp.MustCompile(`(?m)^import ([^(\n]*"[^"\n]+")[ \t]*$`)

// ensureGoImports adds the imports that src lacks. An import may have a name:
// `_ "app/models"`.
func ensureGoImports(src []byte, imports ...string) []byte {
	if !bytes.Contains(src, []byte("import (\n")) { // import "x" → import ( "x" )
		src = singleImportRe.ReplaceAll(src, []byte("import (\n\t$1\n)"))
	}
	for _, imp := range imports {
		if !bytes.Contains(src, []byte(imp[strings.Index(imp, `"`):])) {
			src = bytes.Replace(src, []byte("import (\n"), []byte("import (\n\t"+imp+"\n"), 1)
		}
	}
	if formatted, err := format.Source(src); err == nil {
		src = formatted
	}
	return src
}

// addRoutes inserts routes at the marker of app/routes.go with the imports they
// need, or prints them when the file has no marker or already has them.
func addRoutes(routes []byte, already string, imports ...string) error {
	file := filepath.Join("app", "routes.go")
	src, err := os.ReadFile(file)
	if err == nil && bytes.Contains(src, []byte(already)) {
		fmt.Println("  · routes already in", file)
		return nil
	}
	if err != nil || !bytes.Contains(src, []byte("\t"+routesMarker)) {
		fmt.Printf("\nAdd these routes to app/routes.go:\n\n%s\n", routes)
		return nil
	}
	src = bytes.Replace(src, []byte("\t"+routesMarker), append(bytes.Clone(routes), []byte("\t"+routesMarker)...), 1)
	if err := os.WriteFile(file, ensureGoImports(src, imports...), 0o644); err != nil {
		return err
	}
	fmt.Println("  ~ " + file + " (routes added)")
	return nil
}

// registerModels makes app/app.go import app/models: without it make:migration
// does not see the models.
func registerModels(module string) error {
	file := filepath.Join("app", "app.go")
	src, err := os.ReadFile(file)
	if err != nil || bytes.Contains(src, []byte(`"`+module+`/app/models"`)) {
		return nil // another structure: nothing to do
	}
	if err := os.WriteFile(file, ensureGoImports(src, `_ "`+module+`/app/models"`), 0o644); err != nil {
		return err
	}
	fmt.Println("  ~ " + file + " (models import added)")
	return nil
}

func skipForPreset(preset, p string) bool {
	if preset == "web" {
		return false
	}
	if preset == "minimal" {
		switch p {
		case "skeleton/app/models/user.go.tmpl",
			"skeleton/app/handlers/auth.go.tmpl",
			"skeleton/app/handlers/dashboard.go.tmpl",
			"skeleton/resources/views/pages/login.html.tmpl",
			"skeleton/resources/views/pages/register.html.tmpl",
			"skeleton/resources/views/pages/two-factor.html.tmpl",
			"skeleton/resources/views/pages/account-2fa.html.tmpl",
			"skeleton/resources/views/pages/forgot-password.html.tmpl",
			"skeleton/resources/views/pages/reset-password.html.tmpl",
			"skeleton/resources/views/pages/dashboard.html.tmpl",
			"skeleton/resources/views/components/nav.html.tmpl":
			return true
		}
		return false
	}
	// api preset
	if strings.HasPrefix(p, "skeleton/resources/") ||
		strings.HasPrefix(p, "skeleton/public/") ||
		strings.HasPrefix(p, "skeleton/app/models/") ||
		strings.HasPrefix(p, "skeleton/app/handlers/") ||
		p == "skeleton/app/routes.go.tmpl" ||
		p == "skeleton/app/seeds.go.tmpl" ||
		p == "skeleton/app/app.go.tmpl" ||
		p == "skeleton/main.go.tmpl" {
		return true
	}
	return false
}

func writePresetOverrides(dir, preset string, d tplData) error {
	write := func(rel, content string) error {
		return writeFile(filepath.Join(dir, filepath.FromSlash(rel)), []byte(content), true)
	}
	if preset == "minimal" {
		if err := write("app/app.go", fmt.Sprintf(`package app

import (
	"io/fs"

	bluebird "github.com/seip25/bluebird-go"
	"github.com/seip25/bluebird-go/seo"
)

func New(files fs.FS) *bluebird.App {
	a := bluebird.New(bluebird.WithFS(files))
	Routes(a)
	a.SEO(seo.Options{})
	Seeds()
	return a
}
`)); err != nil {
			return err
		}
		if err := write("app/seeds.go", "package app\n\nfunc Seeds() {}\n"); err != nil {
			return err
		}
		if err := write("app/routes.go", fmt.Sprintf(`package app

import (
	bluebird "github.com/seip25/bluebird-go"

	"%s/app/handlers"
)

func Routes(a *bluebird.App) {
	a.Get("/", handlers.Home).Name("home")

	// bluebird:routes (no borrar: bluebird make:crud / make:auth agregan rutas aquí)
}
`, d.Module)); err != nil {
			return err
		}
		if err := write("resources/views/layouts/base.html", `<!DOCTYPE html>
<html lang="{{ .Page.Lang }}"{{ if eq .Page.Theme "dark" }} class="dark" data-theme="dark"{{ else if eq .Page.Theme "light" }} data-theme="light"{{ end }}>
<head>
  {{ template "bluebird/meta" . }}
  {{ tailwind }}
  {{ block "head" . }}{{ end }}
</head>
<body data-layout="{{ .Layout }}" class="min-h-screen flex flex-col bg-slate-50 text-slate-900 antialiased dark:bg-slate-950 dark:text-slate-100 {{ .Page.BodyClass }}">
  <main data-bb-outlet class="flex-1"><x-map :items=".Flashes" as="fl"><x-toast :type="$fl.Type" :title="$fl.Title" :description="$fl.Message" /></x-map>{{ template "content" . }}{{ block "scripts" . }}{{ end }}</main>
  {{ bluebird }}
  <script src="{{ asset "js/app.js" }}"></script>
</body>
</html>
`); err != nil {
			return err
		}
		return write("resources/views/pages/home.html", `<section class="mx-auto max-w-4xl px-4 py-20 text-center">
  <h1 class="text-4xl font-black tracking-tight sm:text-5xl">{{ .T "home.headline" }}</h1>
  <p class="mt-4 text-lg text-slate-600 dark:text-slate-400">{{ .T "home.subtitle" }}</p>
</section>
`)
	}

	// api preset
	if err := write("main.go", fmt.Sprintf(`package main

import (
	"embed"

	"%s/app"
)

//go:embed database/migrations database/seeds
var files embed.FS

func main() {
	app.New(files).Run()
}
`, d.Module)); err != nil {
		return err
	}
	if err := write("app/app.go", `package app

import (
	"io/fs"

	bluebird "github.com/seip25/bluebird-go"
)

func New(files fs.FS) *bluebird.App {
	a := bluebird.New(bluebird.WithFS(files))
	Routes(a)
	Seeds()
	return a
}
`); err != nil {
		return err
	}
	if err := write("app/seeds.go", "package app\n\nfunc Seeds() {}\n"); err != nil {
		return err
	}
	return write("app/routes.go", `package app

import bluebird "github.com/seip25/bluebird-go"

func Routes(a *bluebird.App) {
	a.Get("/api/ping", func(c *bluebird.Ctx) error {
		return c.JSON(bluebird.M{"ok": true})
	})

	// bluebird:routes (no borrar: bluebird make:crud agrega rutas aquí)
}
`)
}
