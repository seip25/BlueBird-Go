package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReactInitTypesRoutesAndUI(t *testing.T) {
	dir := t.TempDir()
	origWD, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	if err := os.WriteFile("go.mod", []byte("module demo\n\ngo 1.25\n"), 0o644); err != nil {
		t.Fatalf("write go.mod: %v", err)
	}
	_ = os.MkdirAll(filepath.Join("app", "models"), 0o755)
	_ = os.MkdirAll(filepath.Join("app", "handlers"), 0o755)

	// 1. react init
	if err := cmdReactInit(nil); err != nil {
		t.Fatalf("cmdReactInit: %v", err)
	}
	for _, f := range []string{
		"package.json",
		"vite.config.ts",
		"tsconfig.json",
		"resources/react/main.tsx",
		"resources/react/spa.tsx",
		"resources/react/client/bluebird.tsx",
		"resources/react/pages/Home.tsx",
	} {
		if _, err := os.Stat(filepath.FromSlash(f)); err != nil {
			t.Fatalf("expected %s to exist: %v", f, err)
		}
	}
	viteCfg, _ := os.ReadFile("vite.config.ts")
	if !strings.Contains(string(viteCfg), "publicDir: false") || !strings.Contains(string(viteCfg), `manifest: "manifest.json"`) {
		t.Fatalf("unexpected vite.config.ts:\n%s", string(viteCfg))
	}
	tsCfg, _ := os.ReadFile("tsconfig.json")
	if !strings.Contains(string(tsCfg), `"types": ["vite/client"]`) || strings.Contains(string(tsCfg), `"vite.config.ts"`) {
		t.Fatalf("unexpected tsconfig.json:\n%s", string(tsCfg))
	}

	client := filepath.Join("resources", "react", "client", "bluebird.tsx")
	_ = os.WriteFile(client, []byte("old"), 0o644)
	if err := cmdReactInit([]string{"--client"}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(client); !strings.Contains(string(b), "export function useForm") {
		t.Fatal("--client did not update the module")
	}

	// 2. react types from Go struct (including model.Base and model.UUIDBase)
	modelSrc := `package models
import (
	"time"
	"github.com/seip25/bluebird-go/model"
)
type Product struct {
	model.Base
	model.SoftDeletes
	Title string ` + "`json:\"title\"`" + `
	Price float64 ` + "`json:\"price\"`" + `
	Note *string ` + "`json:\"note,omitempty\"`" + `
	Tags []string ` + "`json:\"tags\"`" + `
	Status Status ` + "`json:\"status\"`" + `
	Notes []*string ` + "`json:\"notes\"`" + `
	Total int64 ` + "`json:\"total,string\"`" + `
	Lang string ` + "`json:\"x-lang\"`" + `
	Extra sql.NullString ` + "`json:\"extra\"`" + `
	Owner *Session ` + "`json:\"owner\"`" + `
	Audit
	PublishedAt time.Time ` + "`json:\"published_at\"`" + `
}
type Status string
type Audit struct {
	By string ` + "`json:\"by\"`" + `
	Title int ` + "`json:\"title\"`" + `
}
type Session struct {
	model.UUIDBase
	Token string ` + "`json:\"token\"`" + `
}
`
	_ = os.WriteFile(filepath.Join("app", "models", "product.go"), []byte(modelSrc), 0o644)
	if err := cmdReactTypes(nil); err != nil {
		t.Fatalf("cmdReactTypes: %v", err)
	}
	tsBytes, err := os.ReadFile(filepath.Join("resources", "react", "types", "bluebird.ts"))
	if err != nil {
		t.Fatalf("read bluebird.ts: %v", err)
	}
	tsStr := string(tsBytes)
	for _, want := range []string{
		"export interface Product",
		"id: number;",
		"created_at: string;",
		"updated_at: string;",
		"title: string;",
		"price: number;",
		"note?: string | null;",
		"tags: string[];",
		"published_at: string;",
		"deleted_at?: string | null;",
		"export interface Session",
		"id: string;",
		"token: string;",
		"status: string;",
		"notes: (string | null)[];",
		"total: string;",
		`"x-lang": string;`,
		"extra: unknown;",
		"owner?: Session | null;",
		"by: string;",
	} {
		if !strings.Contains(tsStr, want) {
			t.Fatalf("bluebird.ts missing %q:\n%s", want, tsStr)
		}
	}

	// 3. react routes from app/routes.go (no trailing slash on group root "")
	routesSrc := `package app
import bluebird "github.com/seip25/bluebird-go"
func Routes(a *bluebird.App) {
	a.Get("/", nil).Name("home")
	panel := a.Group("/dashboard")
	panel.Get("", nil).Name("dashboard")
	api := a.Group("/api")
	api.Get("/products/{id}", nil).Name("products.show")
	api.Group("/v1").Get("/files/{path...}", nil).NoIndex().Name("files")
	a.Get("/raw/{$}", nil).Name("raw")
	a.Group("/x").Group("y").Post("z", nil)
	// bluebird:routes
}
`
	_ = os.WriteFile(filepath.Join("app", "routes.go"), []byte(routesSrc), 0o644)
	if err := cmdReactRoutes(nil); err != nil {
		t.Fatalf("cmdReactRoutes: %v", err)
	}
	routesTS, err := os.ReadFile(filepath.Join("resources", "react", "types", "routes.ts"))
	if err != nil {
		t.Fatalf("read routes.ts: %v", err)
	}
	if !strings.Contains(string(routesTS), `"products.show": "/api/products/{id}"`) ||
		!strings.Contains(string(routesTS), `"dashboard": "/dashboard"`) ||
		!strings.Contains(string(routesTS), `"files": "/api/v1/files/{path...}"`) ||
		!strings.Contains(string(routesTS), `"raw": "/raw/"`) ||
		!strings.Contains(string(routesTS), `"post.x.y.z": "/x/y/z"`) ||
		strings.Contains(string(routesTS), `"/dashboard/"`) ||
		!strings.Contains(string(routesTS), "export function apiRoute") {
		t.Fatalf("unexpected routes.ts:\n%s", string(routesTS))
	}

	// 4. react ui
	if err := cmdReactUI(nil); err != nil {
		t.Fatalf("cmdReactUI: %v", err)
	}
	for _, comp := range []string{"Button.tsx", "Card.tsx", "DataTable.tsx", "Dialog.tsx", "Drawer.tsx", "Toast.tsx", "ThemeToggle.tsx", "Form.tsx", "Carousel.tsx"} {
		if _, err := os.Stat(filepath.Join("resources", "react", "components", "ui", comp)); err != nil {
			t.Fatalf("expected react ui component %s: %v", comp, err)
		}
	}

	// 5. make:crud --react (valid Go handler + matching routes/TSX)
	if err := cmdMakeCrud([]string{"Order", "--react", "--yes"}); err != nil {
		t.Fatalf("cmdMakeCrud --react: %v", err)
	}
	handlerBytes, err := os.ReadFile(filepath.Join("app", "handlers", "orders.go"))
	if err != nil {
		t.Fatalf("expected app/handlers/orders.go: %v", err)
	}
	handlerStr := string(handlerBytes)
	for _, want := range []string{"OrdersStore", "OrdersList", "OrdersDestroy", "bluebird.Bind", "model.Save", "model.Delete"} {
		if !strings.Contains(handlerStr, want) {
			t.Fatalf("orders.go missing %q:\n%s", want, handlerStr)
		}
	}
	for _, bad := range []string{"BindAndValidate", "DeleteByID", "model.Update"} {
		if strings.Contains(handlerStr, bad) {
			t.Fatalf("orders.go must not contain %q:\n%s", bad, handlerStr)
		}
	}
	idxBytes, err := os.ReadFile(filepath.Join("resources", "react", "pages", "Orders", "Index.tsx"))
	if err != nil {
		t.Fatalf("expected Orders/Index.tsx: %v", err)
	}
	if !strings.Contains(string(idxBytes), "/api/orders/") {
		t.Fatalf("Orders/Index.tsx missing /api/orders/ delete endpoint:\n%s", string(idxBytes))
	}
	formBytes, err := os.ReadFile(filepath.Join("resources", "react", "pages", "Orders", "Form.tsx"))
	if err != nil {
		t.Fatalf("expected Orders/Form.tsx: %v", err)
	}
	if !strings.Contains(string(formBytes), "form.post") || strings.Contains(string(formBytes), "form.put") {
		t.Fatalf("Orders/Form.tsx should use form.post for create and update:\n%s", string(formBytes))
	}
}
