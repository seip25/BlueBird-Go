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

	// 2. react types from Go struct
	modelSrc := `package models
import (
	"time"
	"github.com/seip25/bluebird-go/model"
)
type Product struct {
	model.Model
	model.SoftDeletes
	Title string ` + "`json:\"title\"`" + `
	Price float64 ` + "`json:\"price\"`" + `
	Note *string ` + "`json:\"note,omitempty\"`" + `
	Tags []string ` + "`json:\"tags\"`" + `
	PublishedAt time.Time ` + "`json:\"published_at\"`" + `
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
		"title: string;",
		"price: number;",
		"note?: string | null;",
		"tags: string[];",
		"published_at: string;",
		"deleted_at?: string | null;",
	} {
		if !strings.Contains(tsStr, want) {
			t.Fatalf("bluebird.ts missing %q:\n%s", want, tsStr)
		}
	}

	// 3. react routes from app/routes.go
	routesSrc := `package app
import bluebird "github.com/seip25/bluebird-go"
func Routes(a *bluebird.App) {
	a.Get("/", nil).Name("home")
	api := a.Group("/api")
	api.Get("/products/{id}", nil).Name("products.show")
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
	if !strings.Contains(string(routesTS), `"products.show": "/api/products/{id}"`) || !strings.Contains(string(routesTS), "export function apiRoute") {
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

	// 5. make:crud --react
	if err := cmdMakeCrud([]string{"Order", "--react", "--yes"}); err != nil {
		t.Fatalf("cmdMakeCrud --react: %v", err)
	}
	if _, err := os.Stat(filepath.Join("resources", "react", "pages", "Orders", "Index.tsx")); err != nil {
		t.Fatalf("expected Orders/Index.tsx: %v", err)
	}
}
