package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// cmdReactInit scaffolds React + Vite + TypeScript (or JS with --js) and the @bluebird client.
func cmdReactInit(args []string) error {
	fset := flag.NewFlagSet("react:init", flag.ContinueOnError)
	useJS := fset.Bool("js", false, "scaffold JavaScript (.jsx) instead of TypeScript (.tsx)")
	doInstall := fset.Bool("install", false, "run npm install after scaffolding")
	force := fset.Bool("force", false, "overwrite existing files")
	onlyClient := fset.Bool("client", false, "only update resources/react/client (the @bluebird module)")
	if err := fset.Parse(args); err != nil {
		return err
	}
	if *onlyClient {
		file := filepath.Join("resources", "react", "client", "bluebird.")
		_, err := os.Stat(file + "jsx")
		if js := err == nil; js {
			return writeFile(file+"jsx", []byte(reactClientCode(false)), true)
		}
		return writeFile(file+"tsx", []byte(reactClientCode(true)), true)
	}

	name := projectName()
	ext := "tsx"
	cfgExt := "ts"
	if *useJS {
		ext = "jsx"
		cfgExt = "js"
	}

	files := map[string]string{
		"package.json":                           reactPackageJSON(name, !*useJS),
		"vite.config." + cfgExt:                  reactViteConfig(ext),
		"resources/react/client/bluebird." + ext: reactClientCode(!*useJS),
		"resources/react/spa." + ext:             reactSPACode(!*useJS),
		"resources/react/main." + ext:            reactMainCode(!*useJS),
		"resources/react/pages/Home." + ext:      reactHomePage(!*useJS),
		"resources/react/types/bluebird.ts":      typesTS(nil),
		"resources/react/types/routes.ts":        routesTS([]parsedRoute{{Name: "home", Method: "GET", Path: "/"}}),
	}
	if !*useJS {
		files["tsconfig.json"] = reactTSConfig()
	}

	fmt.Println("Initializing BlueBird React + Vite hybrid stack…")
	keys := make([]string, 0, len(files))
	for k := range files {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if err := writeFile(filepath.FromSlash(k), []byte(files[k]), *force); err != nil {
			return err
		}
	}

	appendGitignoreEntries([]string{"node_modules/", "public/build/"})

	if *doInstall {
		fmt.Println("\nRunning npm install…")
		if err := run("npm", "install"); err != nil {
			return fmt.Errorf("npm install failed: %w", err)
		}
	}

	fmt.Println("\n✓ React hybrid stack ready.")
	fmt.Println("  1. Install UI kit:    bluebird react ui")
	fmt.Println("  2. Generate TS types: bluebird react types && bluebird react routes")
	fmt.Println("  3. Start dev mode:    bluebird react dev")
	fmt.Println("  4. Production build:  bluebird react build")
	return nil
}

// cmdReactDev runs Vite HMR and `bluebird dev` concurrently.
func cmdReactDev(args []string) error {
	if _, err := os.Stat("package.json"); err != nil {
		return errors.New("package.json not found — run `bluebird react init` first")
	}
	viteCmd := exec.Command("npm", "run", "dev")
	viteCmd.Stdout, viteCmd.Stderr = os.Stdout, os.Stderr
	// npm is only the parent of vite: killing it at once would leave vite, and
	// its port, behind.
	stop := func() {
		if viteCmd.Process == nil {
			return
		}
		if viteCmd.Process.Signal(os.Interrupt) != nil { // not supported on Windows
			_ = viteCmd.Process.Kill()
			return
		}
		done := make(chan struct{})
		go func() { _, _ = viteCmd.Process.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			_ = viteCmd.Process.Kill()
		}
	}

	if err := viteCmd.Start(); err != nil {
		return fmt.Errorf("start vite: %w", err)
	}
	defer stop()

	_ = os.Setenv("VITE_DEV_URL", "http://localhost:5173")

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sig
		stop()
		os.Exit(0)
	}()

	return cmdDev(args)
}

// cmdReactBuild builds the Vite production bundle into public/build for //go:embed.
func cmdReactBuild(args []string) error {
	if _, err := os.Stat("package.json"); err != nil {
		return errors.New("package.json not found — run `bluebird react init` first")
	}
	fmt.Println("Building React frontend into public/build…")
	if err := run("npm", "run", "build"); err != nil {
		return fmt.Errorf("react build failed: %w", err)
	}
	fmt.Println("✓ React build ready in public/build (embedded into the Go binary).")
	return nil
}

func hasReactProject() bool {
	if _, err := os.Stat("vite.config.ts"); err == nil {
		return true
	}
	if _, err := os.Stat("vite.config.js"); err == nil {
		return true
	}
	if st, err := os.Stat(filepath.Join("resources", "react")); err == nil && st.IsDir() {
		return true
	}
	return false
}

// ─── bluebird react types ────────────────────────────────────────────────────

type tsField struct {
	Name     string
	Type     string
	Optional bool
}

type tsInterface struct {
	Name   string
	Fields []tsField
}

// cmdReactTypes scans Go structs in app/models and app/handlers and generates
// resources/react/types/bluebird.ts.
func cmdReactTypes(args []string) error {
	fset := flag.NewFlagSet("react:types", flag.ContinueOnError)
	outPath := fset.String("out", filepath.Join("resources", "react", "types", "bluebird.ts"), "output .ts file path")
	if err := fset.Parse(args); err != nil {
		return err
	}

	set := &tsTypes{named: map[string]ast.Expr{}}
	for _, dir := range []string{filepath.Join("app", "models"), filepath.Join("app", "handlers")} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
				continue
			}
			if err := set.parse(filepath.Join(dir, e.Name())); err != nil {
				return err
			}
		}
	}
	ifaces := set.interfaces()
	if err := writeFile(*outPath, []byte(typesTS(ifaces)), true); err != nil {
		return err
	}
	fmt.Printf("✓ Generated %d TypeScript interfaces in %s\n", len(ifaces), *outPath)
	return nil
}

// sharedTS are the types of the props that every page gets (Ctx.React).
const sharedTS = `// Auto-generated by "bluebird react:types". Do not edit manually.

export interface AuthUser {
  id: number;
  name: string;
  email: string;
  role: string;
  perms: string[];
}

export interface FlashMessage {
  type: 'success' | 'error' | 'warning' | 'info' | (string & {});
  title?: string;
  message: string;
}

export interface SharedPageProps {
  auth: { user: AuthUser | null };
  flashes: FlashMessage[];
  lang: string;
  appName: string;
  [key: string]: unknown;
}

`

var jsIdentifier = regexp.MustCompile(`^[A-Za-z_$][\w$]*$`)

func typesTS(ifaces []tsInterface) string {
	var b strings.Builder
	b.WriteString(sharedTS)
	for _, it := range ifaces {
		fmt.Fprintf(&b, "export interface %s {\n", it.Name)
		for _, f := range it.Fields {
			name, opt := f.Name, ""
			if !jsIdentifier.MatchString(name) {
				name = strconv.Quote(name)
			}
			if f.Optional {
				opt = "?"
			}
			fmt.Fprintf(&b, "  %s%s: %s;\n", name, opt, f.Type)
		}
		b.WriteString("}\n\n")
	}
	return b.String()
}

// tsTypes holds the exported types of the application by name.
type tsTypes struct {
	names []string
	named map[string]ast.Expr
}

func (t *tsTypes) parse(filePath string) error {
	node, err := parser.ParseFile(token.NewFileSet(), filePath, nil, 0)
	if err != nil {
		return fmt.Errorf("parse %s: %w", filePath, err)
	}
	for _, decl := range node.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.TYPE {
			continue
		}
		for _, spec := range gd.Specs {
			ts, ok := spec.(*ast.TypeSpec)
			if !ok || !ts.Name.IsExported() {
				continue
			}
			name := ts.Name.Name
			if name == "AuthUser" || name == "FlashMessage" || name == "SharedPageProps" || t.named[name] != nil {
				continue // the first one wins
			}
			t.names = append(t.names, name)
			t.named[name] = ts.Type
		}
	}
	return nil
}

func (t *tsTypes) interfaces() []tsInterface {
	sort.Strings(t.names)
	var out []tsInterface
	for _, name := range t.names {
		if st, ok := t.named[name].(*ast.StructType); ok {
			out = append(out, tsInterface{Name: name, Fields: t.fields(st, map[string]bool{name: true})})
		}
	}
	return out
}

// fields returns the JSON fields of a struct, those of its embedded structs
// first. seen has the structs being expanded.
func (t *tsTypes) fields(st *ast.StructType, seen map[string]bool) []tsField {
	var fields []tsField
	own := map[string]bool{} // fields of the struct itself: they hide the embedded ones
	add := func(f tsField) {
		for i := range fields {
			if fields[i].Name == f.Name {
				if !own[f.Name] {
					fields[i] = f
				}
				return
			}
		}
		fields = append(fields, f)
	}
	addOwn := func(f tsField) {
		own[f.Name] = false
		add(f)
		own[f.Name] = true
	}
	for _, f := range st.Fields.List {
		tag := ""
		if f.Tag != nil {
			tag, _ = strconv.Unquote(f.Tag.Value)
		}
		jsonTag := reflect.StructTag(tag).Get("json")
		if jsonTag == "-" {
			continue
		}
		jsonName, opts, _ := strings.Cut(jsonTag, ",")
		if len(f.Names) == 0 && jsonName == "" {
			emb := exprString(f.Type)
			name := emb[strings.LastIndex(emb, ".")+1:]
			base, isStruct := t.named[name].(*ast.StructType)
			switch {
			case isStruct && !seen[name]:
				seen[name] = true
				for _, sub := range t.fields(base, seen) {
					add(sub)
				}
				delete(seen, name)
			case name == "UUIDBase", name == "UUIDModel":
				add(tsField{Name: "id", Type: "string"})
				add(tsField{Name: "created_at", Type: "string"})
				add(tsField{Name: "updated_at", Type: "string"})
			case name == "Base", name == "Model":
				add(tsField{Name: "id", Type: "number"})
				add(tsField{Name: "created_at", Type: "string"})
				add(tsField{Name: "updated_at", Type: "string"})
			case name == "SoftDeletes":
				add(tsField{Name: "deleted_at", Type: "string | null", Optional: true})
			}
			continue
		}
		tsType, isPtr := t.tsType(f.Type)
		opts = "," + opts + ","
		if strings.Contains(opts, ",string,") {
			tsType = "string"
		}
		optional := isPtr || strings.Contains(opts, ",omitempty,") || strings.Contains(opts, ",omitzero,")
		if len(f.Names) == 0 {
			addOwn(tsField{Name: jsonName, Type: tsType, Optional: optional})
		}
		for _, nm := range f.Names {
			if !nm.IsExported() {
				continue
			}
			name := jsonName
			if name == "" {
				name = nm.Name
			}
			addOwn(tsField{Name: name, Type: tsType, Optional: optional})
		}
	}
	return fields
}

func exprString(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.Ident:
		return x.Name
	case *ast.SelectorExpr:
		return exprString(x.X) + "." + x.Sel.Name
	case *ast.StarExpr:
		return exprString(x.X)
	default:
		return ""
	}
}

// tsType translates a Go type; the second result tells if it is a pointer.
// What JSON does not define here, such as the types of other packages, is unknown.
func (t *tsTypes) tsType(e ast.Expr) (string, bool) {
	switch x := e.(type) {
	case *ast.StarExpr:
		inner, _ := t.tsType(x.X)
		if inner == "unknown" || strings.HasSuffix(inner, " | null") {
			return inner, true
		}
		return inner + " | null", true
	case *ast.ArrayType:
		if ident, ok := x.Elt.(*ast.Ident); ok && x.Len == nil && (ident.Name == "byte" || ident.Name == "uint8") {
			return "string", false
		}
		inner, _ := t.tsType(x.Elt)
		if strings.Contains(inner, " | ") {
			inner = "(" + inner + ")"
		}
		return inner + "[]", false
	case *ast.MapType:
		v, _ := t.tsType(x.Value)
		return fmt.Sprintf("Record<string, %s>", v), false
	case *ast.ParenExpr:
		return t.tsType(x.X)
	case *ast.SelectorExpr:
		switch exprString(x) {
		case "time.Time":
			return "string", false
		case "time.Duration":
			return "number", false
		}
		if pkg, ok := x.X.(*ast.Ident); ok && (pkg.Name == "models" || pkg.Name == "handlers") {
			return t.tsType(x.Sel)
		}
	case *ast.Ident:
		switch x.Name {
		case "string":
			return "string", false
		case "bool":
			return "boolean", false
		case "int", "int8", "int16", "int32", "int64",
			"uint", "uint8", "uint16", "uint32", "uint64", "byte", "rune",
			"float32", "float64":
			return "number", false
		}
		switch def := t.named[x.Name].(type) {
		case *ast.StructType:
			return x.Name, false
		case *ast.Ident: // type Status string
			if def.Name != x.Name && t.named[def.Name] == nil {
				return t.tsType(def)
			}
		}
	}
	return "unknown", false
}

// ─── bluebird react routes ───────────────────────────────────────────────────

type parsedRoute struct {
	Name   string
	Method string
	Path   string
}

// cmdReactRoutes scans app/routes.go and generates resources/react/types/routes.ts.
func cmdReactRoutes(args []string) error {
	fset := flag.NewFlagSet("react:routes", flag.ContinueOnError)
	inPath := fset.String("in", filepath.Join("app", "routes.go"), "input routes.go file")
	outPath := fset.String("out", filepath.Join("resources", "react", "types", "routes.ts"), "output routes.ts file")
	if err := fset.Parse(args); err != nil {
		return err
	}

	routes, err := parseRoutesFile(*inPath)
	if err != nil {
		return err
	}

	if err := writeFile(*outPath, []byte(routesTS(routes)), true); err != nil {
		return err
	}
	fmt.Printf("✓ Generated %d routes in %s\n", len(routes), *outPath)
	return nil
}

func routesTS(routes []parsedRoute) string {
	var b strings.Builder
	b.WriteString("// Auto-generated by `bluebird react:routes`. Do not edit manually.\n\n")
	b.WriteString("export const ROUTES = {\n")
	usedKeys := map[string]int{}
	for _, r := range routes {
		key := r.Name
		if key == "" {
			key = routeKeyFromPath(r.Method, r.Path)
		}
		if usedKeys[key] > 0 {
			usedKeys[key]++
			key = fmt.Sprintf("%s_%d", key, usedKeys[key])
		} else {
			usedKeys[key] = 1
		}
		fmt.Fprintf(&b, "  %q: %q,\n", key, strings.ReplaceAll(r.Path, "{$}", ""))
	}
	b.WriteString("} as const;\n\n")
	b.WriteString("export type RouteName = keyof typeof ROUTES;\n\n")
	b.WriteString(`export function apiRoute(nameOrPath: RouteName | (string & {}), params?: Record<string, string | number>, query?: Record<string, string | number | boolean | undefined>): string {
  let url: string = (ROUTES as Record<string, string>)[nameOrPath] ?? nameOrPath;
  if (params) {
    for (const [k, v] of Object.entries(params)) {
      url = url.replace(` + "`{${k}}`" + `, encodeURIComponent(String(v)));
      url = url.replace(` + "`{${k}...}`" + `, String(v).split("/").map(encodeURIComponent).join("/")); // {path...}
    }
  }
  if (query) {
    const qs = new URLSearchParams();
    for (const [k, v] of Object.entries(query)) {
      if (v !== undefined && v !== null) qs.set(k, String(v));
    }
    const str = qs.toString();
    if (str) url += (url.includes("?") ? "&" : "?") + str;
  }
  return url;
}
`)

	return b.String()
}

func parseRoutesFile(filePath string) ([]parsedRoute, error) {
	fs := token.NewFileSet()
	node, err := parser.ParseFile(fs, filePath, nil, 0)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", filePath, err)
	}
	groups := map[string]string{} // variable → prefix
	join := func(prefix, p string) string {
		p = strings.TrimRight(prefix, "/") + "/" + strings.TrimLeft(p, "/")
		if len(p) > 1 && prefix != "" {
			p = strings.TrimSuffix(p, "/")
		}
		return p
	}
	// prefixOf resolves api, a.Group("/api") and a.Group("/api").Group("/v1").
	var prefixOf func(e ast.Expr) (string, bool)
	prefixOf = func(e ast.Expr) (string, bool) {
		call, ok := e.(*ast.CallExpr)
		if !ok {
			return groups[exprString(e)], true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "Group" || len(call.Args) == 0 {
			return "", false
		}
		p, ok := stringLit(call.Args[0])
		if !ok {
			return "", false
		}
		base, ok := prefixOf(sel.X)
		return join(base, p), ok
	}

	methods := map[string]string{"Get": "GET", "Page": "GET", "Post": "POST", "Put": "PUT", "Patch": "PATCH", "Delete": "DELETE", "Any": "ANY"}
	var routes []parsedRoute
	ast.Inspect(node, func(n ast.Node) bool {
		if as, ok := n.(*ast.AssignStmt); ok && len(as.Lhs) == 1 && len(as.Rhs) == 1 { // api := a.Group("/api")
			if id, ok := as.Lhs[0].(*ast.Ident); ok {
				if call, ok := as.Rhs[0].(*ast.CallExpr); ok {
					if p, ok := prefixOf(call); ok {
						groups[id.Name] = p
					}
				}
			}
			return true
		}
		stmt, ok := n.(*ast.ExprStmt)
		if !ok {
			return true
		}
		name := ""
		// a.Get("/", h).Name("home").NoIndex(): from the last call to the first
		for call, ok := stmt.X.(*ast.CallExpr); ok; {
			sel, isSel := call.Fun.(*ast.SelectorExpr)
			if !isSel {
				break
			}
			if method := methods[sel.Sel.Name]; method != "" && len(call.Args) > 0 {
				p, isLit := stringLit(call.Args[0])
				prefix, known := prefixOf(sel.X)
				if isLit && known {
					routes = append(routes, parsedRoute{Name: name, Method: method, Path: join(prefix, p)})
				}
				break
			}
			if sel.Sel.Name == "Name" && len(call.Args) == 1 {
				name, _ = stringLit(call.Args[0])
			}
			call, ok = sel.X.(*ast.CallExpr)
		}
		return true
	})
	return routes, nil
}

func stringLit(e ast.Expr) (string, bool) {
	lit, ok := e.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(lit.Value)
	return s, err == nil
}

func routeKeyFromPath(method, p string) string {
	clean := strings.Trim(p, "/")
	if clean == "" {
		return strings.ToLower(method) + ".home"
	}
	clean = strings.NewReplacer("{", "", "}", "", "...", "", "/", ".", "-", "_").Replace(clean)
	return strings.ToLower(method) + "." + clean
}

func appendGitignoreEntries(entries []string) {
	raw, _ := os.ReadFile(".gitignore")
	var add []string
	for _, e := range entries {
		if !bytes.Contains(raw, []byte(e)) {
			add = append(add, e)
		}
	}
	if len(add) == 0 {
		return
	}
	if len(raw) > 0 && raw[len(raw)-1] != '\n' {
		raw = append(raw, '\n')
	}
	raw = append(raw, []byte(strings.Join(add, "\n")+"\n")...)
	_ = os.WriteFile(".gitignore", raw, 0o644)
}

// ─── React Scaffold Templates ────────────────────────────────────────────────

func reactPackageJSON(name string, ts bool) string {
	devDeps := `    "@vitejs/plugin-react": "^4.3.4",
    "vite": "^6.2.0"`
	if ts {
		devDeps += `,
    "@types/react": "^19.0.0",
    "@types/react-dom": "^19.0.0",
    "typescript": "^5.7.3"`
	}
	return fmt.Sprintf(`{
  "name": %q,
  "private": true,
  "type": "module",
  "scripts": {
    "dev": "vite",
    "build": "vite build"
  },
  "dependencies": {
    "react": "^19.0.0",
    "react-dom": "^19.0.0"
  },
  "devDependencies": {
%s
  }
}
`, name, devDeps)
}

func reactViteConfig(ext string) string {
	return fmt.Sprintf(`import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import { fileURLToPath, URL } from "node:url";

export default defineConfig({
  plugins: [react()],
  base: "/build/",
  publicDir: false,
  resolve: {
    alias: {
      "@bluebird": fileURLToPath(new URL("./resources/react/client/bluebird.%s", import.meta.url)),
      "@": fileURLToPath(new URL("./resources/react", import.meta.url)),
    },
  },
  server: {
    port: 5173,
    strictPort: true,
    // Only pages of this computer may read the source code.
    cors: { origin: /^https?:\/\/(localhost|127\.0\.0\.1|\[::1\]|[\w-]+\.localhost)(:\d+)?$/ },
  },
  build: {
    outDir: "public/build",
    emptyOutDir: true,
    manifest: "manifest.json",
    rollupOptions: {
      input: "resources/react/main.%s",
    },
  },
});
`, ext, ext)
}

func reactTSConfig() string {
	return `{
  "compilerOptions": {
    "target": "ES2022",
    "lib": ["ES2022", "DOM", "DOM.Iterable"],
    "types": ["vite/client"],
    "module": "ESNext",
    "moduleResolution": "Bundler",
    "jsx": "react-jsx",
    "strict": true,
    "noEmit": true,
    "skipLibCheck": true,
    "baseUrl": ".",
    "paths": {
      "@bluebird": ["resources/react/client/bluebird.tsx"],
      "@/*": ["resources/react/*"]
    }
  },
  "include": ["resources/react/**/*"]
}
`
}

// reactClientCode is the @bluebird module. stubs/react_client.jsx is the .tsx
// without its types: regenerate it with TypeScript after a change
// (ts.transpileModule, target ES2022, jsx preserve).
func reactClientCode(ts bool) string {
	name := "stubs/react_client.jsx"
	if ts {
		name = "stubs/react_client.tsx"
	}
	code, err := templates.ReadFile(name)
	if err != nil {
		panic(err) // embedded in the binary
	}
	return string(code)
}

func reactSPACode(ts bool) string {
	if !ts {
		return `import React from "react";
import { BlueBirdProvider } from "@bluebird";

// The generators (make:crud --react, make:auth --react) write .tsx pages.
const pages = import.meta.glob("./pages/**/*.{jsx,tsx}", { eager: true });

function resolvePage(name) {
  const mod = pages["./pages/" + name + ".jsx"] || pages["./pages/" + name + ".tsx"];
  return mod ? mod.default : null;
}

export function App({ initialPage }) {
  return <BlueBirdProvider initialPage={initialPage} resolve={resolvePage} />;
}
`
	}
	return `import React from "react";
import { BlueBirdProvider, type PagePayload } from "@bluebird";

const pages = import.meta.glob<{ default: React.ComponentType<any> }>("./pages/**/*.tsx", { eager: true });

function resolvePage(name: string): React.ComponentType<any> | null {
  const mod = pages[` + "`./pages/${name}.tsx`" + `];
  return mod?.default ?? null;
}

export function App({ initialPage }: { initialPage: PagePayload }) {
  return <BlueBirdProvider initialPage={initialPage} resolve={resolvePage} />;
}
`
}

func reactMainCode(ts bool) string {
	if !ts {
		return `import React from "react";
import { createRoot } from "react-dom/client";
import { App } from "./spa";

const el = document.getElementById("app");
if (el) {
  const initialPage = JSON.parse(el.getAttribute("data-page") || "{}");
  createRoot(el).render(<App initialPage={initialPage} />);
}
`
	}
	return `import React from "react";
import { createRoot } from "react-dom/client";
import type { PagePayload } from "@bluebird";
import { App } from "./spa";

const el = document.getElementById("app");
if (el) {
  const initialPage: PagePayload = JSON.parse(el.getAttribute("data-page") || "{}");
  createRoot(el).render(<App initialPage={initialPage} />);
}
`
}

func reactHomePage(ts bool) string {
	sig := "export default function Home({ appName }) {"
	if ts {
		sig = "export default function Home({ appName }: { appName?: string }) {"
	}
	return `import React from "react";
import { Link } from "@bluebird";

` + sig + `
  return (
    <main className="mx-auto flex min-h-screen max-w-3xl flex-col items-center justify-center px-6 text-center">
      <span className="rounded-full border border-border bg-muted px-3 py-1 text-xs font-medium text-muted-foreground">
        BlueBird-Go + React + Vite
      </span>
      <h1 className="mt-4 text-4xl font-bold tracking-tight text-foreground sm:text-5xl">
        {appName || "BlueBird App"}
      </h1>
      <p className="mt-3 text-base text-muted-foreground">
        Modo híbrido activo: renderizado inicial con SEO desde Go y navegación SPA sin recargas.
      </p>
      <div className="mt-8 flex flex-wrap justify-center gap-3">
        <Link
          href="/"
          className="inline-flex h-10 items-center justify-center rounded-md bg-primary px-5 text-sm font-medium text-primary-foreground shadow-xs hover:opacity-90"
        >
          Explorar
        </Link>
      </div>
    </main>
  );
}
`
}
