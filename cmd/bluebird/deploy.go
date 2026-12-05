package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"text/template"
	"time"

	"github.com/seip25/bluebird-go/config"
)

type deployConfig struct {
	Name, Mode, Domain, SSH, Path, User, Port, Proxy, Email, Arch string
	WWW, Systemd, Certbot, UFW, Migrate, Seed                     bool
	Key                                                           string
	KeepReleases                                                  int
}

func (d deployConfig) Domains() string {
	if d.WWW {
		return d.Domain + " www." + d.Domain
	}
	return d.Domain
}

func (d deployConfig) DomainsComma() string { return strings.ReplaceAll(d.Domains(), " ", ", ") }

func (d deployConfig) CertbotDomains() string {
	s := "-d " + d.Domain
	if d.WWW {
		s += " -d www." + d.Domain
	}
	return s
}

type prompter struct {
	r *bufio.Reader
	w io.Writer
}

func newPrompter(r io.Reader, w io.Writer) *prompter {
	return &prompter{r: bufio.NewReader(r), w: w}
}

var defaultPrompter = newPrompter(os.Stdin, os.Stdout)

func (p *prompter) ask(question, def string) string {
	if def != "" {
		fmt.Fprintf(p.w, "%s [%s]: ", question, def)
	} else {
		fmt.Fprintf(p.w, "%s: ", question)
	}
	line, _ := p.r.ReadString('\n')
	line = strings.TrimSpace(line)
	if line == "" {
		return def
	}
	return line
}

func (p *prompter) askBool(question string, def bool) bool {
	hint := "y/N"
	if def {
		hint = "Y/n"
	}
	for {
		ans := strings.ToLower(p.ask(question+" (Y/N) ["+hint+"]", ""))
		if ans == "" {
			return def
		}
		switch ans {
		case "y", "yes", "s", "si", "sí":
			return true
		case "n", "no":
			return false
		default:
			fmt.Fprintln(p.w, "Responde Y o N.")
		}
	}
}

func cmdDeployInit(args []string) error {
	if _, err := projectModule(); err != nil {
		return err
	}
	d, err := runDeployWizard(defaultPrompter, projectName())
	if err != nil {
		return err
	}
	if err := writeDeployFiles(d); err != nil {
		return err
	}
	fmt.Printf(`
✓ Archivos generados en deploy/ (revisalos, son tuyos).

  1. Revisá deploy/.env.production (APP_KEY generada, no la subas a git).
  2. Preparar el servidor (una sola vez):   bluebird deploy --setup
  3. Desplegar (cada vez):                  bluebird deploy
  4. Volver atrás:                          bluebird deploy:rollback
`)
	runSetupNow := defaultPrompter.askBool("¿Preparar el servidor ahora?", false)
	runDeployNow := defaultPrompter.askBool("¿Desplegar ahora?", false)
	if runSetupNow && !runDeployNow {
		return runSetup(d)
	}
	if runDeployNow {
		return runDeploy(d, runSetupNow)
	}
	return nil
}

func runDeployWizard(p *prompter, name string) (deployConfig, error) {
	fmt.Fprintln(p.w, "BlueBird deploy — respondé las preguntas (Enter = valor por defecto)")
	d := deployConfig{Name: name, KeepReleases: 5}
	if p.askBool("¿Estás ejecutando esto en la VPS?", false) {
		d.Mode = "local"
	} else {
		d.Mode = "ssh"
	}
	d.Domain = p.ask("Dominio", "example.com")
	d.WWW = p.askBool("¿Incluir también www."+d.Domain+"?", false)
	if d.Mode == "ssh" {
		d.SSH = p.ask("Servidor SSH (usuario@host)", "root@"+d.Domain)
	}
	d.Path = p.ask("Carpeta en el servidor", "/opt/"+name)
	d.User = p.ask("Usuario de sistema que corre la app", name)
	d.Port = p.ask("Puerto interno de la app", "8000")
	defaultArch := "amd64"
	if d.Mode == "local" && runtime.GOARCH == "arm64" {
		defaultArch = "arm64"
	}
	d.Arch = p.ask("Arquitectura del servidor (amd64 | arm64)", defaultArch)
	d.Systemd = p.askBool("¿Crear usuario de sistema y servicio systemd?", true)

	if p.askBool("¿Instalar y configurar Nginx como proxy?", true) {
		d.Proxy = "nginx"
		d.Certbot = p.askBool("¿Configurar HTTPS con Certbot (Let's Encrypt)?", true)
	} else if p.askBool("¿Usar Caddy en lugar de Nginx (HTTPS automático)?", false) {
		d.Proxy = "caddy"
	} else {
		d.Proxy = "none"
	}
	if d.Certbot || d.Proxy == "none" || d.Proxy == "caddy" {
		d.Email = p.ask("Email para Let's Encrypt", "admin@"+d.Domain)
	}
	d.UFW = p.askBool("¿Configurar firewall UFW (22, 80, 443)?", true)
	d.Migrate = p.askBool("¿Ejecutar migraciones al desplegar?", true)
	d.Seed = p.askBool("¿Ejecutar seeds en el primer deploy?", false)
	d.Key = config.GenerateKey()
	return d, nil
}

func writeDeployFiles(d deployConfig) error {
	files := map[string]string{
		"deploy/config.env":      deployConfigTpl,
		"deploy/setup.sh":        setupTpl,
		"deploy/deploy.sh":       deployTpl,
		"deploy/rollback.sh":     rollbackTpl,
		"deploy/.env.production": envProdTpl,
		"deploy/README.md":       deployReadmeTpl,
	}
	if d.Systemd {
		files["deploy/"+d.Name+".service"] = serviceTpl
	}
	switch d.Proxy {
	case "nginx":
		files["deploy/nginx.conf"] = nginxTpl
	case "caddy":
		files["deploy/Caddyfile"] = caddyTpl
	}
	for file, src := range files {
		rendered, err := renderDeployTpl(file, src, d)
		if err != nil {
			return err
		}
		mode := os.FileMode(0o644)
		if strings.HasSuffix(file, ".sh") {
			mode = 0o755
		}
		if strings.HasSuffix(file, ".env.production") {
			mode = 0o600
		}
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(file, []byte(rendered), mode); err != nil {
			return err
		}
		fmt.Println("  + " + file)
	}
	gi, _ := os.ReadFile(".gitignore")
	if !strings.Contains(string(gi), "deploy/.env.production") {
		f, err := os.OpenFile(".gitignore", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err == nil {
			fmt.Fprintln(f, "deploy/.env.production")
			f.Close()
		}
	}
	return nil
}

func renderDeployTpl(name, src string, data any) (string, error) {
	t, err := template.New(name).Delims("[[", "]]").Funcs(template.FuncMap{
		"addKeep": func(n int) int {
			if n <= 0 {
				return 6
			}
			return n + 1
		},
	}).Parse(src)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	if err := t.Execute(&b, data); err != nil {
		return "", err
	}
	return strings.ReplaceAll(b.String(), "\r\n", "\n"), nil
}

func parseDeployConfig(path string) (deployConfig, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return deployConfig{}, err
	}
	m, err := config.Parse(string(raw), nil)
	if err != nil {
		return deployConfig{}, err
	}
	parseBool := func(k string, def bool) bool {
		v, ok := m[k]
		if !ok || v == "" {
			return def
		}
		return strings.EqualFold(v, "true") || v == "1" || strings.EqualFold(v, "yes")
	}
	d := deployConfig{
		Name:         m["APP"],
		Mode:         m["MODE"],
		Domain:       m["DOMAIN"],
		SSH:          m["SSH"],
		Path:         m["REMOTE"],
		User:         m["APP_USER"],
		Port:         m["PORT"],
		Arch:         m["ARCH"],
		Proxy:        m["PROXY"],
		Email:        m["EMAIL"],
		WWW:          parseBool("WWW", false),
		Systemd:      parseBool("SYSTEMD", true),
		Certbot:      parseBool("CERTBOT", false),
		UFW:          parseBool("UFW", false),
		Migrate:      parseBool("MIGRATE", true),
		Seed:         parseBool("SEED", false),
		KeepReleases: 5,
	}
	if d.Mode == "" {
		d.Mode = "ssh"
	}
	if d.Arch == "" {
		d.Arch = "amd64"
	}
	if d.Port == "" {
		d.Port = "8000"
	}
	if d.Proxy == "" {
		d.Proxy = "nginx"
	}
	return d, nil
}

func cmdDeploy(args []string) error {
	if _, err := projectModule(); err != nil {
		return err
	}
	setupOnly := false
	withSetup := false
	for _, a := range args {
		switch a {
		case "--setup":
			withSetup = true
		case "--setup-only":
			setupOnly = true
		default:
			return fmt.Errorf("unknown flag %s", a)
		}
	}

	if _, err := os.Stat("deploy/config.env"); os.IsNotExist(err) {
		d, err := runDeployWizard(defaultPrompter, projectName())
		if err != nil {
			return err
		}
		if err := writeDeployFiles(d); err != nil {
			return err
		}
	}

	d, err := parseDeployConfig("deploy/config.env")
	if err != nil {
		return err
	}
	if setupOnly {
		return runSetup(d)
	}
	return runDeploy(d, withSetup)
}

func cmdRollback(args []string) error {
	if _, err := os.Stat("deploy/config.env"); err != nil {
		return errors.New("deploy/config.env not found: run `bluebird deploy:init` first")
	}
	d, err := parseDeployConfig("deploy/config.env")
	if err != nil {
		return err
	}
	script, err := renderDeployTpl("remote-rollback", remoteRollbackTpl, d)
	if err != nil {
		return err
	}
	return execRemoteScript(d, script)
}

func runSetup(d deployConfig) error {
	if err := checkDeployPrereqs(d); err != nil {
		return err
	}
	fmt.Printf("→ Preparando servidor (%s)\n", deployTargetLabel(d))

	var upload []string
	if d.Systemd {
		svc := filepath.Join("deploy", d.Name+".service")
		if _, err := os.Stat(svc); err == nil {
			upload = append(upload, svc)
		}
	}
	switch d.Proxy {
	case "nginx":
		if _, err := os.Stat("deploy/nginx.conf"); err == nil {
			upload = append(upload, "deploy/nginx.conf")
		}
	case "caddy":
		if _, err := os.Stat("deploy/Caddyfile"); err == nil {
			upload = append(upload, "deploy/Caddyfile")
		}
	}
	for _, f := range upload {
		if err := copyToTarget(d, f, "/tmp/"+filepath.Base(f)); err != nil {
			return err
		}
	}

	script, err := renderDeployTpl("remote-setup", remoteSetupTpl, d)
	if err != nil {
		return err
	}
	if err := execRemoteScript(d, script); err != nil {
		return err
	}
	fmt.Println("✓ Servidor listo. Ahora corré: bluebird deploy")
	return nil
}

func runDeploy(d deployConfig, withSetup bool) error {
	if err := checkDeployPrereqs(d); err != nil {
		return err
	}
	if withSetup {
		if err := runSetup(d); err != nil {
			return err
		}
	}

	fmt.Printf("→ Compilando %s para linux/%s\n", d.Name, d.Arch)
	if err := cmdBuild([]string{"--os", "linux", "--arch", d.Arch, "--out", "dist"}); err != nil {
		return err
	}
	bin := filepath.Join("dist", fmt.Sprintf("%s-linux-%s", d.Name, d.Arch))

	release := time.Now().Format("20060102150405")
	releaseDir := d.Path + "/releases/" + release
	fmt.Printf("→ Subiendo release %s (%s)\n", release, deployTargetLabel(d))
	if err := ensureRemoteDir(d, releaseDir); err != nil {
		return err
	}
	if err := copyToTarget(d, bin, releaseDir+"/"+d.Name); err != nil {
		return err
	}

	firstDeploy := false
	if !remoteFileExists(d, d.Path+"/shared/.env") {
		if _, err := os.Stat("deploy/.env.production"); err == nil {
			firstDeploy = true
			fmt.Println("→ Primer deploy: copiando deploy/.env.production a shared/.env")
			if err := ensureRemoteDir(d, d.Path+"/shared"); err != nil {
				return err
			}
			if err := copyToTarget(d, "deploy/.env.production", d.Path+"/shared/.env"); err != nil {
				return err
			}
		}
	}

	data := struct {
		deployConfig
		Release     string
		FirstDeploy bool
	}{d, release, firstDeploy}
	script, err := renderDeployTpl("remote-deploy", remoteDeployTpl, data)
	if err != nil {
		return err
	}
	if err := execRemoteScript(d, script); err != nil {
		return err
	}
	fmt.Printf("✓ Desplegado %s → https://%s\n", release, d.Domain)
	return nil
}

func deployTargetLabel(d deployConfig) string {
	if d.Mode == "local" {
		return "local"
	}
	return d.SSH
}

func checkDeployPrereqs(d deployConfig) error {
	if d.Mode == "local" {
		if runtime.GOOS == "windows" {
			return errors.New("el modo local solo corre en Linux/VPS; usá modo SSH desde Windows")
		}
		if os.Geteuid() != 0 {
			fmt.Fprintln(os.Stderr, "! Advertencia: ejecutando en modo local sin root; systemd/nginx/ufw pueden fallar")
		}
		if _, err := exec.LookPath("bash"); err != nil {
			return errors.New("bash no encontrado en PATH")
		}
		return nil
	}
	if d.SSH == "" {
		return errors.New("SSH no configurado en deploy/config.env")
	}
	if _, err := exec.LookPath("ssh"); err != nil {
		return errors.New("ssh no encontrado en PATH (instalá OpenSSH Client)")
	}
	if _, err := exec.LookPath("scp"); err != nil {
		return errors.New("scp no encontrado en PATH (instalá OpenSSH Client)")
	}
	return nil
}

func execRemoteScript(d deployConfig, script string) error {
	var cmd *exec.Cmd
	if d.Mode == "local" {
		cmd = exec.Command("bash", "-s")
	} else {
		cmd = exec.Command("ssh", d.SSH, "bash -s")
	}
	cmd.Stdin = strings.NewReader(strings.ReplaceAll(script, "\r\n", "\n"))
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd.Run()
}

func ensureRemoteDir(d deployConfig, dir string) error {
	if d.Mode == "local" {
		return os.MkdirAll(dir, 0o755)
	}
	return run("ssh", d.SSH, "mkdir -p "+shellQuote(dir))
}

func remoteFileExists(d deployConfig, path string) bool {
	if d.Mode == "local" {
		_, err := os.Stat(path)
		return err == nil
	}
	return exec.Command("ssh", d.SSH, "test -f "+shellQuote(path)).Run() == nil
}

func copyToTarget(d deployConfig, localPath, remotePath string) error {
	if d.Mode == "local" {
		if err := os.MkdirAll(filepath.Dir(remotePath), 0o755); err != nil {
			return err
		}
		inFile, err := os.Open(localPath)
		if err != nil {
			return err
		}
		defer inFile.Close()
		outFile, err := os.Create(remotePath)
		if err != nil {
			return err
		}
		if _, err := io.Copy(outFile, inFile); err != nil {
			outFile.Close()
			return err
		}
		return outFile.Close()
	}
	return run("scp", localPath, d.SSH+":"+remotePath)
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'"
}

const deployConfigTpl = `# Generated by bluebird deploy:init
APP=[[.Name]]
MODE=[[.Mode]]
DOMAIN=[[.Domain]]
WWW=[[.WWW]]
SSH=[[.SSH]]
REMOTE=[[.Path]]
APP_USER=[[.User]]
PORT=[[.Port]]
ARCH=[[.Arch]]
PROXY=[[.Proxy]]
SYSTEMD=[[.Systemd]]
CERTBOT=[[.Certbot]]
EMAIL=[[.Email]]
UFW=[[.UFW]]
MIGRATE=[[.Migrate]]
SEED=[[.Seed]]
KEEP_RELEASES=[[.KeepReleases]]
`

const serviceTpl = `# /etc/systemd/system/[[.Name]].service — generated by bluebird deploy:init
[Unit]
Description=[[.Name]] (BlueBird)
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=[[.User]]
Group=[[.User]]
# .env, database/ and storage/ live in shared/ (they survive deploys)
WorkingDirectory=[[.Path]]/shared
ExecStart=[[.Path]]/current/[[.Name]] serve
Restart=always
RestartSec=2
KillSignal=SIGTERM
TimeoutStopSec=20
Environment=APP_ENV=production
[[- if eq .Proxy "none"]]
Environment=TLS_AUTOCERT=true
Environment=TLS_DOMAINS=[[.Domain]][[if .WWW]],www.[[.Domain]][[end]]
Environment=TLS_EMAIL=[[.Email]]
Environment=TRUSTED_PROXIES=0
AmbientCapabilities=CAP_NET_BIND_SERVICE
CapabilityBoundingSet=CAP_NET_BIND_SERVICE
[[- else]]
Environment=HOST=127.0.0.1
Environment=PORT=[[.Port]]
Environment=TRUSTED_PROXIES=1
[[- end]]

# Hardening
NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=strict
ProtectHome=true
ProtectKernelTunables=true
ProtectControlGroups=true
ReadWritePaths=[[.Path]]/shared
LimitNOFILE=65535

[Install]
WantedBy=multi-user.target
`

const nginxTpl = `# /etc/nginx/sites-available/[[.Name]] — generated by bluebird deploy:init
map $http_upgrade $connection_upgrade {
    default upgrade;
    ''      close;
}

server {
    listen 80;
    listen [::]:80;
    server_name [[.Domains]];

    client_max_body_size 32m;

    # Framework assets and public files are versioned (?v=hash): cache them.
    location /_bb/ {
        proxy_pass http://127.0.0.1:[[.Port]];
        proxy_set_header Host $host;
        expires 30d;
    }

    location / {
        proxy_pass http://127.0.0.1:[[.Port]];
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        # WebSocket (hub.Serve at /ws) and Server-Sent Events
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection $connection_upgrade;
        proxy_read_timeout 3600s;
        proxy_send_timeout 3600s;
    }
}
`

const caddyTpl = `# /etc/caddy/Caddyfile — generated by bluebird deploy:init (HTTPS is automatic)
{
    email [[.Email]]
}

[[.DomainsComma]] {
    encode zstd gzip
    reverse_proxy 127.0.0.1:[[.Port]]
}
`

const envProdTpl = `# Production .env — copied to [[.Path]]/shared/.env on the first deploy.
# Real environment variables from the systemd unit take precedence.
APP_NAME=[[.Name]]
APP_ENV=production
APP_DEBUG=false
APP_URL=https://[[.Domain]]
APP_KEY=[[.Key]]
LANG_DEFAULT=es
DB_TYPE=sqlite
DB_FILE=database/app.db
TAILWIND_MODE=auto
LOG_FORMAT=json
# ADMIN_EMAIL=
# ADMIN_PASSWORD=
# HEALTH_TOKEN=
# MAIL_DRIVER=smtp
# MAIL_HOST=
# MAIL_PORT=587
# MAIL_USER=
# MAIL_PASS=
# MAIL_FROM=no-reply@[[.Domain]]
`

const remoteSetupTpl = `set -euo pipefail
export DEBIAN_FRONTEND=noninteractive
[[if .Systemd]]
id -u [[.User]] >/dev/null 2>&1 || useradd --system --home [[.Path]] --shell /usr/sbin/nologin [[.User]]
mkdir -p [[.Path]]/releases [[.Path]]/shared/database [[.Path]]/shared/storage
chown -R [[.User]]:[[.User]] [[.Path]]/shared
mv /tmp/[[.Name]].service /etc/systemd/system/[[.Name]].service
systemctl daemon-reload
systemctl enable [[.Name]]
[[else]]
mkdir -p [[.Path]]/releases [[.Path]]/shared/database [[.Path]]/shared/storage
[[end]]
[[- if eq .Proxy "nginx"]]
apt-get update -y
apt-get install -y nginx[[if .Certbot]] certbot python3-certbot-nginx[[end]]
mv /tmp/nginx.conf /etc/nginx/sites-available/[[.Name]]
ln -sf /etc/nginx/sites-available/[[.Name]] /etc/nginx/sites-enabled/[[.Name]]
rm -f /etc/nginx/sites-enabled/default
nginx -t && systemctl reload nginx
[[- if .Certbot]]
certbot --nginx --non-interactive --agree-tos -m [[.Email]] [[.CertbotDomains]] --redirect || echo "! certbot failed: check that the DNS of [[.Domain]] points to this server and run it again"
[[- end]]
[[- end]]
[[- if eq .Proxy "caddy"]]
apt-get update -y
apt-get install -y debian-keyring debian-archive-keyring apt-transport-https curl gpg
curl -1sLf 'https://dl.cloudsmith.io/public/caddy/stable/gpg.key' | gpg --dearmor --yes -o /usr/share/keyrings/caddy-stable-archive-keyring.gpg
curl -1sLf 'https://dl.cloudsmith.io/public/caddy/stable/debian.deb.txt' > /etc/apt/sources.list.d/caddy-stable.list
apt-get update -y && apt-get install -y caddy
mv /tmp/Caddyfile /etc/caddy/Caddyfile
systemctl reload caddy || systemctl restart caddy
[[- end]]
[[- if .UFW]]
if command -v ufw >/dev/null; then
  ufw allow OpenSSH && ufw allow 80/tcp && ufw allow 443/tcp && ufw --force enable
fi
[[- end]]
`

const remoteDeployTpl = `set -euo pipefail
chmod +x [[.Path]]/releases/[[.Release]]/[[.Name]]
[[if .Systemd]]chown -R [[.User]]:[[.User]] [[.Path]]/shared[[end]]
if [ -f [[.Path]]/shared/.env ]; then chmod 600 [[.Path]]/shared/.env; fi
cd [[.Path]]/shared
[[- if .Migrate]]
[[if .Systemd]]sudo -u [[.User]] env APP_ENV=production [[.Path]]/releases/[[.Release]]/[[.Name]] migrate[[else]]env APP_ENV=production [[.Path]]/releases/[[.Release]]/[[.Name]] migrate[[end]]
[[- end]]
[[- if and .Seed .FirstDeploy]]
[[if .Systemd]]sudo -u [[.User]] env APP_ENV=production [[.Path]]/releases/[[.Release]]/[[.Name]] seed[[else]]env APP_ENV=production [[.Path]]/releases/[[.Release]]/[[.Name]] seed[[end]]
[[- end]]
ln -sfn [[.Path]]/releases/[[.Release]] [[.Path]]/current
[[- if .Systemd]]
systemctl restart [[.Name]]
sleep 1
for i in 1 2 3 4 5 6 7 8 9 10; do
  if [[if eq .Proxy "none"]]systemctl is-active --quiet [[.Name]][[else]]curl -fsS http://127.0.0.1:[[.Port]]/healthz[[end]] >/dev/null 2>&1; then
    echo "✓ healthy"; break
  fi
  if [ $i -eq 10 ]; then echo "✗ health check failed, run: bluebird deploy:rollback"; journalctl -u [[.Name]] -n 30 --no-pager; exit 1; fi
  sleep 1
done
[[- end]]
cd [[.Path]]/releases && ls -1dt */ | tail -n +[[addKeep .KeepReleases]] | xargs -r rm -rf
`

const remoteRollbackTpl = `set -euo pipefail
cd [[.Path]]/releases
CURRENT=$(basename "$(readlink -f [[.Path]]/current)")
PREVIOUS=$(ls -1t | grep -v "^$CURRENT$" | head -n 1)
if [ -z "$PREVIOUS" ]; then echo "No previous release"; exit 1; fi
ln -sfn [[.Path]]/releases/$PREVIOUS [[.Path]]/current
[[if .Systemd]]systemctl restart [[.Name]][[end]]
echo "✓ Rolled back to $PREVIOUS (migrations are not reverted automatically)"
`

const setupTpl = `#!/usr/bin/env bash
# Reference script generated by bluebird deploy:init (bluebird deploy --setup executes this via Go).
set -euo pipefail
cd "$(dirname "$0")"
source ./config.env
[[if eq .Mode "local"]]
cp ./$APP.service /tmp/ 2>/dev/null || true
cp ./nginx.conf /tmp/ 2>/dev/null || true
cp ./Caddyfile /tmp/ 2>/dev/null || true
bash -s <<'REMOTE'
` + remoteSetupTpl + `REMOTE
[[else]]
scp ./$APP.service [[if eq .Proxy "nginx"]]./nginx.conf[[end]][[if eq .Proxy "caddy"]]./Caddyfile[[end]] "$SSH:/tmp/"
ssh "$SSH" bash -s <<'REMOTE'
` + remoteSetupTpl + `REMOTE
[[end]]
`

const deployTpl = `#!/usr/bin/env bash
# Reference script generated by bluebird deploy:init (bluebird deploy executes this via Go).
set -euo pipefail
cd "$(dirname "$0")/.."
bluebird deploy "$@"
`

const rollbackTpl = `#!/usr/bin/env bash
# Reference script generated by bluebird deploy:init (bluebird deploy:rollback executes this via Go).
set -euo pipefail
cd "$(dirname "$0")/.."
bluebird deploy:rollback "$@"
`

const deployReadmeTpl = `# Deploy de [[.Name]]

Estructura en el servidor:

    [[.Path]]/
    ├── current -> releases/<fecha>     # symlink a la versión activa
    ├── releases/<fecha>/[[.Name]]      # binarios (se guardan los últimos 5)
    └── shared/                         # sobrevive a los deploys
        ├── .env                        # copiado de deploy/.env.production la primera vez
        ├── database/app.db
        └── storage/uploads, backups…

Comandos:

    bluebird deploy --setup     # primera vez: usuario, carpetas, systemd, [[.Proxy]], certbot, ufw
    bluebird deploy             # compila, sube, migra, reinicia y verifica /healthz (sin bash local en Windows)
    bluebird deploy:rollback    # vuelve a la versión anterior

En el servidor:

    systemctl status [[.Name]]
    journalctl -u [[.Name]] -f
    cd [[.Path]]/shared && sudo -u [[.User]] [[.Path]]/current/[[.Name]] db:backup
`
