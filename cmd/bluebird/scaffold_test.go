package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNewMinimalAndMakeGenerators(t *testing.T) {
	tmp := t.TempDir()
	origWD, _ := os.Getwd()
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(origWD) }()

	if err := cmdNew([]string{"demo", "--template", "minimal", "--no-install"}); err != nil {
		t.Fatal(err)
	}

	demoDir := filepath.Join(tmp, "demo")
	if _, err := os.Stat(filepath.Join(demoDir, ".github", "workflows", "release-vps.yml")); err != nil {
		t.Fatalf("missing .github/workflows/release-vps.yml in minimal preset: %v", err)
	}
	// Minimal must not have auth files yet.
	if _, err := os.Stat(filepath.Join(demoDir, "app", "handlers", "auth.go")); err == nil {
		t.Fatal("minimal preset should not include auth.go")
	}

	if err := os.Chdir(demoDir); err != nil {
		t.Fatal(err)
	}

	if err := cmdMakeComponent([]string{"alert-box"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(demoDir, "resources", "views", "components", "alert-box.html")); err != nil {
		t.Fatalf("missing component file: %v", err)
	}

	if err := cmdMakeLayout([]string{"admin"}); err != nil {
		t.Fatal(err)
	}
	layoutBytes, err := os.ReadFile(filepath.Join(demoDir, "resources", "views", "layouts", "admin.html"))
	if err != nil {
		t.Fatalf("missing layout file: %v", err)
	}
	if !strings.Contains(string(layoutBytes), "layout: admin") || !strings.Contains(string(layoutBytes), ".Flashes") {
		t.Fatalf("unexpected layout content:\n%s", layoutBytes)
	}

	if err := cmdMakeAuth(nil); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{
		filepath.Join("app", "models", "user.go"),
		filepath.Join("app", "handlers", "auth.go"),
		filepath.Join("app", "handlers", "dashboard.go"),
		filepath.Join("resources", "views", "pages", "login.html"),
		filepath.Join("resources", "views", "pages", "two-factor.html"),
		filepath.Join("resources", "views", "pages", "account-2fa.html"),
		filepath.Join("resources", "views", "pages", "forgot-password.html"),
		filepath.Join("resources", "views", "pages", "reset-password.html"),
		filepath.Join("resources", "views", "components", "nav.html"),
	} {
		if _, err := os.Stat(filepath.Join(demoDir, f)); err != nil {
			t.Errorf("make:auth missing %s: %v", f, err)
		}
	}

	routesBytes, err := os.ReadFile(filepath.Join(demoDir, "app", "routes.go"))
	if err != nil {
		t.Fatal(err)
	}
	routesStr := string(routesBytes)
	for _, want := range []string{"handlers.LoginPage", "handlers.TwoFactorPage", "handlers.TwoFactorSettings", `"github.com/seip25/bluebird-go/ratelimit"`} {
		if !strings.Contains(routesStr, want) {
			t.Errorf("app/routes.go missing %q:\n%s", want, routesStr)
		}
	}

	appBytes, err := os.ReadFile(filepath.Join(demoDir, "app", "app.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(appBytes), `"demo/app/models"`) {
		t.Errorf("app/app.go missing models import:\n%s", appBytes)
	}

	if err := cmdMakeAdmin(nil); err != nil {
		t.Fatal(err)
	}
	routesAfterAdmin, err := os.ReadFile(filepath.Join(demoDir, "app", "routes.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(routesAfterAdmin), "admin.Mount(a, admin.Options{Require2FA: true})") ||
		!strings.Contains(string(routesAfterAdmin), `"github.com/seip25/bluebird-go/admin"`) {
		t.Fatalf("make:admin did not update app/routes.go:\n%s", routesAfterAdmin)
	}

	if err := cmdMakeModel([]string{"Invoice", "--fields", "Number:string!,Total:float,Notes:string?", "--yes"}); err != nil {
		t.Fatalf("cmdMakeModel --fields: %v", err)
	}
	invBytes, err := os.ReadFile(filepath.Join(demoDir, "app", "models", "invoice.go"))
	if err != nil {
		t.Fatalf("read invoice.go: %v", err)
	}
	if !strings.Contains(string(invBytes), "model.Base") || strings.Contains(string(invBytes), "model.Model") || !strings.Contains(string(invBytes), `db:"number,size:200,unique"`) || !strings.Contains(string(invBytes), `*string`) {
		t.Fatalf("unexpected generated model:\n%s", invBytes)
	}
}

func TestNewAPIPreset(t *testing.T) {
	tmp := t.TempDir()
	origWD, _ := os.Getwd()
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(origWD) }()

	if err := cmdNew([]string{"apiapp", "--template", "api", "--no-install"}); err != nil {
		t.Fatal(err)
	}
	apiDir := filepath.Join(tmp, "apiapp")
	if _, err := os.Stat(filepath.Join(apiDir, "resources")); err == nil {
		t.Fatal("api preset should not create resources/")
	}
	mainBytes, err := os.ReadFile(filepath.Join(apiDir, "main.go"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(mainBytes), "resources") {
		t.Fatalf("api main.go should not embed resources:\n%s", mainBytes)
	}
	routesBytes, err := os.ReadFile(filepath.Join(apiDir, "app", "routes.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(routesBytes), "/api/ping") {
		t.Fatalf("api routes.go missing /api/ping:\n%s", routesBytes)
	}
}
