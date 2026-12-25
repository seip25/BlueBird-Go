package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAskBoolParsingAndReask(t *testing.T) {
	in := strings.NewReader("talvez\nY\nn\n\nsi\nNO\n")
	var out bytes.Buffer
	p := newPrompter(in, &out)

	if !p.askBool("¿Continuar?", false) {
		t.Fatal("expected true after invalid input then Y")
	}
	if !strings.Contains(out.String(), "Responde Y o N.") {
		t.Fatalf("expected re-ask message, got: %s", out.String())
	}
	if p.askBool("¿Seguro?", true) {
		t.Fatal("expected false on n")
	}
	if !p.askBool("¿Default true?", true) {
		t.Fatal("expected default true on empty line")
	}
	if !p.askBool("¿Si?", false) {
		t.Fatal("expected true on si")
	}
	if p.askBool("¿No?", true) {
		t.Fatal("expected false on NO")
	}
	if !strings.Contains(out.String(), "(Y/N) [y/N]") || !strings.Contains(out.String(), "(Y/N) [Y/n]") {
		t.Fatalf("expected (Y/N) prompt format, got: %s", out.String())
	}
}

func TestDeployWizardAndConfigRoundtrip(t *testing.T) {
	tmp := t.TempDir()
	origWD, _ := os.Getwd()
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(origWD) }()

	answers := strings.Join([]string{
		"n",                // VPS local? -> ssh
		"app.example.com",  // Domain
		"y",                // www?
		"deploy@10.0.0.10", // SSH
		"/opt/miapp",       // Path
		"miapp",            // User
		"8080",             // Port
		"amd64",            // Arch
		"y",                // Systemd
		"y",                // Nginx
		"y",                // Certbot
		"ops@example.com",  // Email
		"y",                // UFW
		"y",                // Migrate
		"y",                // Seed
	}, "\n") + "\n"

	var out bytes.Buffer
	d, err := runDeployWizard(newPrompter(strings.NewReader(answers), &out), "miapp")
	if err != nil {
		t.Fatal(err)
	}
	if err := writeDeployFiles(d); err != nil {
		t.Fatal(err)
	}

	parsed, err := parseDeployConfig(filepath.Join(tmp, "deploy", "config.env"))
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Mode != "ssh" || parsed.Domain != "app.example.com" || !parsed.WWW || parsed.SSH != "deploy@10.0.0.10" ||
		parsed.Port != "8080" || parsed.Proxy != "nginx" || !parsed.Certbot || !parsed.UFW || !parsed.Migrate || !parsed.Seed {
		t.Fatalf("unexpected parsed config: %+v", parsed)
	}

	for _, f := range []string{"config.env", "miapp.service", "nginx.conf", "setup.sh", "deploy.sh", "rollback.sh", ".env.production", "README.md"} {
		if _, err := os.Stat(filepath.Join(tmp, "deploy", f)); err != nil {
			t.Errorf("missing generated file deploy/%s: %v", f, err)
		}
	}

	// Also verify local mode wizard + script rendering (no CRLF)
	localAnswers := strings.Join([]string{
		"y",               // VPS local? -> local
		"local.test",      // Domain
		"n",               // www?
		"/opt/localapp",   // Path
		"localapp",        // User
		"8000",            // Port
		"arm64",           // Arch
		"y",               // Systemd
		"n",               // Nginx?
		"y",               // Caddy?
		"me@local.test",   // Email
		"n",               // UFW
		"y",               // Migrate
		"n",               // Seed
	}, "\n") + "\n"
	d2, err := runDeployWizard(newPrompter(strings.NewReader(localAnswers), &out), "localapp")
	if err != nil {
		t.Fatal(err)
	}
	if d2.Mode != "local" || d2.Proxy != "caddy" || d2.UFW || d2.Seed {
		t.Fatalf("unexpected local wizard config: %+v", d2)
	}
	script, err := renderDeployTpl("remote-deploy", remoteDeployTpl, struct {
		deployConfig
		Release     string
		FirstDeploy bool
		WithDB      bool
	}{d2, "20261205120000", true, false})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(script, "\r\n") {
		t.Fatal("rendered remote script must use LF, not CRLF")
	}
	if !strings.Contains(script, "Auto-rollback") {
		t.Fatal("expected auto-rollback logic in remoteDeployTpl")
	}
}

func TestVersionedReleasePackagingAndRollback(t *testing.T) {
	tmp := t.TempDir()
	deployDir := filepath.Join(tmp, "deploy")
	_ = os.MkdirAll(deployDir, 0o755)
	_ = os.WriteFile(filepath.Join(deployDir, ".env.production"), []byte("APP_ENV=production\n"), 0o600)

	bin := filepath.Join(tmp, "demo-linux-amd64")
	_ = os.WriteFile(bin, []byte("fake-elf-binary"), 0o755)

	d := deployConfig{Name: "demo", Arch: "amd64", Path: "/var/www/demo", User: "demo", Systemd: true}

	v1, err := nextLocalVersion(deployDir, "")
	if err != nil || v1 != "v1" {
		t.Fatalf("expected v1, got %q err=%v", v1, err)
	}
	_, meta1, err := packageLocalRelease(deployDir, d, v1, bin, deployOptions{})
	if err != nil {
		t.Fatalf("package v1: %v", err)
	}
	if meta1.Version != "v1" || len(meta1.SHA256) != 64 || !meta1.HasEnv || meta1.HasDB {
		t.Fatalf("unexpected meta1: %+v", meta1)
	}

	v2, err := nextLocalVersion(deployDir, "")
	if err != nil || v2 != "v2" {
		t.Fatalf("expected v2, got %q err=%v", v2, err)
	}
	_, _, err = packageLocalRelease(deployDir, d, v2, bin, deployOptions{})
	if err != nil {
		t.Fatalf("package v2: %v", err)
	}

	custom, err := nextLocalVersion(deployDir, "v2.1.0")
	if err != nil || custom != "v2.1.0" {
		t.Fatalf("expected v2.1.0, got %q", custom)
	}

	list := listLocalReleases(deployDir)
	if len(list) != 2 {
		t.Fatalf("expected 2 local releases, got %d", len(list))
	}

	rbScript, err := renderDeployTpl("rb", remoteRollbackTpl, struct {
		deployConfig
		TargetVersion string
	}{d, "v1"})
	if err != nil || !strings.Contains(rbScript, `TARGET="v1"`) {
		t.Fatalf("expected targeted v1 rollback script, got: %s (err=%v)", rbScript, err)
	}
}

func TestDeployInitNonInteractiveYes(t *testing.T) {
	tmp := t.TempDir()
	origWD, _ := os.Getwd()
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(origWD) }()

	if err := os.WriteFile("go.mod", []byte("module app\n\ngo 1.25\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := cmdDeployInit([]string{"--yes", "--domain", "app.test", "--ssh", "ubuntu@1.2.3.4"}); err != nil {
		t.Fatalf("cmdDeployInit --yes: %v", err)
	}

	parsed, err := parseDeployConfig(filepath.Join(tmp, "deploy", "config.env"))
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Domain != "app.test" || parsed.SSH != "ubuntu@1.2.3.4" || parsed.Mode != "ssh" || parsed.Proxy != "nginx" || !parsed.Certbot {
		t.Fatalf("unexpected non-interactive config: %+v", parsed)
	}
	for _, f := range []string{"config.env", "app.service", "nginx.conf", "setup.sh", "deploy.sh", "rollback.sh", ".env.production", "README.md"} {
		if _, err := os.Stat(filepath.Join(tmp, "deploy", f)); err != nil {
			t.Errorf("missing deploy/%s: %v", f, err)
		}
	}
}

