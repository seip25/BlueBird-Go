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
	}{d2, "20261205120000", true})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(script, "\r\n") {
		t.Fatal("rendered remote script must use LF, not CRLF")
	}
}
