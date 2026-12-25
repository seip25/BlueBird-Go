package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"text/template"
	"time"

	"github.com/seip25/bluebird-go/config"
	"github.com/seip25/bluebird-go/db"
)

type deployConfig struct {
	Name, Mode, Domain, SSH, SSHPort, SSHKey, Path, User, Port, Proxy, Email, Arch string
	WWW, Systemd, Certbot, UFW, Migrate, Seed                                      bool
	Key                                                                            string
	KeepReleases                                                                   int
}

type releaseMeta struct {
	Version string `json:"version"`
	App     string `json:"app"`
	Commit  string `json:"commit,omitempty"`
	BuiltAt string `json:"built_at"`
	OS      string `json:"os"`
	Arch    string `json:"arch"`
	SHA256  string `json:"sha256"`
	HasEnv  bool   `json:"has_env"`
	HasDB   bool   `json:"has_db"`
}

type deployOptions struct {
	Tag       string
	WithDB    bool
	SyncEnv   bool
	Setup     bool
	SetupOnly bool
	Yes       bool
	NoBuild   bool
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

func (d deployConfig) sshTargetAndPort() (target, port string) {
	target = strings.TrimSpace(d.SSH)
	port = strings.TrimSpace(d.SSHPort)
	if idx := strings.LastIndex(target, ":"); idx > strings.LastIndex(target, "@") {
		if p := target[idx+1:]; p != "" {
			if _, err := strconv.Atoi(p); err == nil {
				if port == "" {
					port = p
				}
				target = target[:idx]
			}
		}
	}
	return target, port
}

func (d deployConfig) sshArgs(extra ...string) []string {
	target, port := d.sshTargetAndPort()
	var args []string
	if port != "" && port != "22" {
		args = append(args, "-p", port)
	}
	if d.SSHKey != "" {
		args = append(args, "-i", d.SSHKey)
	}
	args = append(args, target)
	args = append(args, extra...)
	return args
}

func (d deployConfig) scpArgs(localPath, remotePath string, download bool) []string {
	target, port := d.sshTargetAndPort()
	var args []string
	if port != "" && port != "22" {
		args = append(args, "-P", port)
	}
	if d.SSHKey != "" {
		args = append(args, "-i", d.SSHKey)
	}
	if download {
		args = append(args, target+":"+remotePath, localPath)
	} else {
		args = append(args, localPath, target+":"+remotePath)
	}
	return args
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
	fset := flag.NewFlagSet("deploy:init", flag.ContinueOnError)
	yes := fset.Bool("yes", false, "skip interactive prompts and use defaults/flags")
	fset.BoolVar(yes, "y", false, "skip interactive prompts and use defaults/flags")
	localMode := fset.Bool("local", false, "configure local VPS mode instead of SSH")
	domain := fset.String("domain", "example.com", "primary domain")
	www := fset.Bool("www", false, "also include www.<domain>")
	sshTarget := fset.String("ssh", "", "SSH server (user@host or user@host:port)")
	name := projectName()
	remotePath := fset.String("path", "/var/www/"+name, "deployment folder on server")
	appUser := fset.String("user", name, "system user running the app")
	port := fset.String("port", "8000", "internal app port")
	arch := fset.String("arch", "amd64", "server architecture (amd64 | arm64)")
	proxy := fset.String("proxy", "nginx", "reverse proxy (nginx | caddy | none)")
	email := fset.String("email", "", "email for Let's Encrypt")
	noSystemd := fset.Bool("no-systemd", false, "disable systemd service setup")
	noCertbot := fset.Bool("no-certbot", false, "disable Certbot SSL setup")
	noUFW := fset.Bool("no-ufw", false, "disable UFW firewall setup")
	noMigrate := fset.Bool("no-migrate", false, "disable running migrations during deploy")
	seed := fset.Bool("seed", false, "run seeds on first deploy")
	if err := fset.Parse(args); err != nil {
		return err
	}

	var (
		d   deployConfig
		err error
	)
	if *yes {
		mode := "ssh"
		sshVal := strings.TrimSpace(*sshTarget)
		if *localMode {
			mode = "local"
			sshVal = ""
		} else if sshVal == "" {
			sshVal = "root@" + *domain
		}
		proxyVal := strings.ToLower(strings.TrimSpace(*proxy))
		if proxyVal == "" {
			proxyVal = "nginx"
		}
		emailVal := strings.TrimSpace(*email)
		if emailVal == "" {
			emailVal = "admin@" + *domain
		}
		d = deployConfig{
			Name:         name,
			Mode:         mode,
			Domain:       *domain,
			WWW:          *www,
			SSH:          sshVal,
			Path:         *remotePath,
			User:         *appUser,
			Port:         *port,
			Arch:         *arch,
			Proxy:        proxyVal,
			Email:        emailVal,
			Systemd:      !*noSystemd,
			Certbot:      proxyVal == "nginx" && !*noCertbot,
			UFW:          !*noUFW,
			Migrate:      !*noMigrate,
			Seed:         *seed,
			Key:          config.GenerateKey(),
			KeepReleases: 5,
		}
	} else {
		d, err = runDeployWizard(defaultPrompter, name)
		if err != nil {
			return err
		}
	}
	if err := writeDeployFiles(d); err != nil {
		return err
	}
	fmt.Printf(`
✓ Archivos generados en deploy/ (revisalos, son tuyos).

  1. Revisá deploy/.env.production (APP_KEY generada, no la subas a git).
  2. Preparar el servidor (una sola vez):   bluebird deploy --setup
  3. Desplegar (versionado v1, v2, v3…):    bluebird deploy
  4. Ver versiones en servidor:             bluebird deploy:list
  5. Volver atrás:                          bluebird deploy:rollback [vN]
  6. Logs en vivo:                          bluebird deploy:logs -f
  7. Backup de base remota:                 bluebird deploy:backup --download
`)
	if !*yes && isInteractiveTerminal() {
		runSetupNow := defaultPrompter.askBool("¿Preparar el servidor ahora?", false)
		runDeployNow := defaultPrompter.askBool("¿Desplegar ahora?", false)
		if runSetupNow && !runDeployNow {
			return runSetup(d)
		}
		if runDeployNow {
			return runDeploy(d, deployOptions{Setup: runSetupNow})
		}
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
		d.SSH = p.ask("Servidor SSH (usuario@host o usuario@host:puerto)", "root@"+d.Domain)
	}
	d.Path = p.ask("Carpeta en el servidor", "/var/www/"+name)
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
	appendGitignoreEntries([]string{"deploy/.env.production", "deploy/v*/"})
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
	keep, _ := strconv.Atoi(m["KEEP_RELEASES"])
	if keep <= 0 {
		keep = 5
	}
	d := deployConfig{
		Name:         m["APP"],
		Mode:         m["MODE"],
		Domain:       m["DOMAIN"],
		SSH:          m["SSH"],
		SSHPort:      m["SSH_PORT"],
		SSHKey:       m["SSH_KEY"],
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
		KeepReleases: keep,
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
	fset := flag.NewFlagSet("deploy", flag.ContinueOnError)
	var opts deployOptions
	fset.StringVar(&opts.Tag, "tag", "", "custom release version tag (e.g. v1.2.0); defaults to auto-increment v1, v2, v3…")
	fset.BoolVar(&opts.WithDB, "with-db", false, "include local database/app.db (backs up remote DB before uploading)")
	fset.BoolVar(&opts.SyncEnv, "sync-env", false, "upload deploy/.env.production to shared/.env (asks confirmation)")
	fset.BoolVar(&opts.Setup, "setup", false, "provision systemd, nginx/caddy, certbot and UFW before deploying")
	fset.BoolVar(&opts.SetupOnly, "setup-only", false, "only provision the server without deploying a release")
	fset.BoolVar(&opts.Yes, "yes", false, "skip confirmation prompts")
	fset.BoolVar(&opts.Yes, "y", false, "skip confirmation prompts")
	fset.BoolVar(&opts.NoBuild, "no-build", false, "skip CSS/React frontend build step")
	if err := fset.Parse(args); err != nil {
		return err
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
	if opts.SetupOnly {
		return runSetup(d)
	}
	return runDeploy(d, opts)
}

func cmdDeployList(args []string) error {
	fmt.Println("Releases locales (deploy/v*):")
	local := listLocalReleases("deploy")
	if len(local) == 0 {
		fmt.Println("  (ninguno todavía)")
	} else {
		for _, r := range local {
			sha := r.SHA256
			if len(sha) > 12 {
				sha = sha[:12]
			}
			fmt.Printf("  %-10s  %s  %s/%s  sha256:%s  commit:%s\n", r.Version, r.BuiltAt, r.OS, r.Arch, sha, r.Commit)
		}
	}

	if _, err := os.Stat("deploy/config.env"); err != nil {
		return nil
	}
	d, err := parseDeployConfig("deploy/config.env")
	if err != nil {
		return err
	}
	if err := checkDeployPrereqs(d); err != nil {
		return err
	}
	fmt.Printf("\nReleases en servidor (%s — %s/releases):\n", deployTargetLabel(d), d.Path)
	script := fmt.Sprintf(`set -euo pipefail
CUR=""
if [ -L %s/current ]; then CUR=$(basename "$(readlink -f %s/current)"); fi
if [ ! -d %s/releases ]; then echo "  (sin releases en servidor)"; exit 0; fi
for r in $(ls -1t %s/releases); do
  if [ "$r" = "$CUR" ]; then
    echo "  * $r  (active -> current)"
  else
    echo "    $r"
  fi
done
`, shellQuote(d.Path), shellQuote(d.Path), shellQuote(d.Path), shellQuote(d.Path))
	return execRemoteScript(d, script)
}

func cmdRollback(args []string) error {
	if _, err := os.Stat("deploy/config.env"); err != nil {
		return errors.New("deploy/config.env not found: run `bluebird deploy:init` first")
	}
	d, err := parseDeployConfig("deploy/config.env")
	if err != nil {
		return err
	}
	if err := checkDeployPrereqs(d); err != nil {
		return err
	}
	targetVersion := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		targetVersion = sanitizeVersionTag(args[0])
	}
	data := struct {
		deployConfig
		TargetVersion string
	}{d, targetVersion}
	script, err := renderDeployTpl("remote-rollback", remoteRollbackTpl, data)
	if err != nil {
		return err
	}
	return execRemoteScript(d, script)
}

func cmdDeployLogs(args []string) error {
	if _, err := os.Stat("deploy/config.env"); err != nil {
		return errors.New("deploy/config.env not found: run `bluebird deploy:init` first")
	}
	fset := flag.NewFlagSet("deploy:logs", flag.ContinueOnError)
	follow := fset.Bool("f", false, "follow logs in real time")
	lines := fset.Int("n", 100, "number of log lines to display")
	if err := fset.Parse(args); err != nil {
		return err
	}
	d, err := parseDeployConfig("deploy/config.env")
	if err != nil {
		return err
	}
	if err := checkDeployPrereqs(d); err != nil {
		return err
	}
	cmdStr := fmt.Sprintf("journalctl -u %s -n %d --no-pager", shellQuote(d.Name), *lines)
	if *follow {
		cmdStr = fmt.Sprintf("journalctl -u %s -n %d -f", shellQuote(d.Name), *lines)
	}
	if d.Mode == "local" {
		return run("bash", "-c", cmdStr)
	}
	return run("ssh", d.sshArgs(cmdStr)...)
}

func cmdDeployBackup(args []string) error {
	if _, err := os.Stat("deploy/config.env"); err != nil {
		return errors.New("deploy/config.env not found: run `bluebird deploy:init` first")
	}
	fset := flag.NewFlagSet("deploy:backup", flag.ContinueOnError)
	download := fset.Bool("download", false, "download the backup file to local storage/backups/")
	if err := fset.Parse(args); err != nil {
		return err
	}
	d, err := parseDeployConfig("deploy/config.env")
	if err != nil {
		return err
	}
	if err := checkDeployPrereqs(d); err != nil {
		return err
	}
	ts := time.Now().Format("20060102-150405")
	remoteFile := fmt.Sprintf("%s/shared/storage/backups/%s-%s.db.gz", d.Path, d.Name, ts)
	asUser := ""
	if d.Systemd { // files created by root would not be writable by the app
		asUser = "sudo -u " + shellQuote(d.User) + " env APP_ENV=production "
	}
	script := fmt.Sprintf(`set -euo pipefail
`+asUser+`mkdir -p %s/shared/storage/backups
cd %s/shared
if [ -x %s/current/%s ]; then
  `+asUser+`%s/current/%s db:backup --gzip --out %s
else
  gzip -c %s/shared/database/app.db > %s
fi
echo "✓ Backup remoto creado: %s"
`, shellQuote(d.Path), shellQuote(d.Path), shellQuote(d.Path), shellQuote(d.Name),
		shellQuote(d.Path), shellQuote(d.Name), shellQuote(remoteFile),
		shellQuote(d.Path), shellQuote(remoteFile), remoteFile)

	if err := execRemoteScript(d, script); err != nil {
		return err
	}
	if *download {
		localDir := filepath.Join("storage", "backups")
		if err := os.MkdirAll(localDir, 0o755); err != nil {
			return err
		}
		localFile := filepath.Join(localDir, filepath.Base(remoteFile))
		fmt.Printf("→ Descargando backup a %s\n", localFile)
		if err := copyFromTarget(d, remoteFile, localFile); err != nil {
			return err
		}
		fmt.Println("✓ Backup descargado:", localFile)
	}
	return nil
}

// ─── Versioned local release packaging ───────────────────────────────────────

var versionNumRE = regexp.MustCompile(`^v(\d+)$`)

func nextLocalVersion(deployDir, customTag string) (string, error) {
	if strings.TrimSpace(customTag) != "" {
		clean := sanitizeVersionTag(customTag)
		if clean == "" {
			return "", fmt.Errorf("invalid release tag %q", customTag)
		}
		return clean, nil
	}
	entries, err := os.ReadDir(deployDir)
	if err != nil && !os.IsNotExist(err) {
		return "", err
	}
	highest := 0
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if m := versionNumRE.FindStringSubmatch(e.Name()); m != nil {
			if n, err := strconv.Atoi(m[1]); err == nil && n > highest {
				highest = n
			}
		}
	}
	return fmt.Sprintf("v%d", highest+1), nil
}

func sanitizeVersionTag(raw string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(raw) {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func packageLocalRelease(deployDir string, d deployConfig, version, binPath string, opts deployOptions) (string, *releaseMeta, error) {
	relDir := filepath.Join(deployDir, version)
	if err := os.MkdirAll(relDir, 0o755); err != nil {
		return "", nil, err
	}

	destBin := filepath.Join(relDir, d.Name)
	sha, err := copyFileAndHash(binPath, destBin, 0o755)
	if err != nil {
		return "", nil, fmt.Errorf("package binary: %w", err)
	}

	hasEnv := false
	envSrc := filepath.Join(deployDir, ".env.production")
	if _, err := os.Stat(envSrc); err == nil {
		if _, err := copyFileAndHash(envSrc, filepath.Join(relDir, ".env.production"), 0o600); err == nil {
			hasEnv = true
		}
	}

	hasDB := false
	if opts.WithDB {
		dbPath := config.Get("DB_FILE", filepath.Join("database", "app.db"))
		if _, err := os.Stat(dbPath); err != nil {
			return "", nil, fmt.Errorf("--with-db requested but %s does not exist", dbPath)
		}
		if err := snapshotDB(dbPath, filepath.Join(relDir, "app.db")); err != nil {
			return "", nil, fmt.Errorf("package db: %w", err)
		}
		hasDB = true
	}

	meta := &releaseMeta{
		Version: version,
		App:     d.Name,
		Commit:  gitShortCommit(),
		BuiltAt: time.Now().UTC().Format(time.RFC3339),
		OS:      "linux",
		Arch:    d.Arch,
		SHA256:  sha,
		HasEnv:  hasEnv,
		HasDB:   hasDB,
	}
	rawMeta, _ := json.MarshalIndent(meta, "", "  ")
	if err := os.WriteFile(filepath.Join(relDir, "release.json"), rawMeta, 0o644); err != nil {
		return "", nil, err
	}
	return relDir, meta, nil
}

// snapshotDB copies a SQLite database that may be in use. Copying the file would
// miss the changes that are still in the write-ahead log.
func snapshotDB(src, dst string) error {
	abs, err := filepath.Abs(dst)
	if err != nil {
		return err
	}
	if src, err = filepath.Abs(src); err != nil {
		return err
	}
	d, err := db.Open(db.Config{Type: db.SQLite, File: src})
	if err != nil {
		return err
	}
	defer d.Close()
	return d.BackupTo(context.Background(), abs)
}

func listLocalReleases(deployDir string) []releaseMeta {
	entries, err := os.ReadDir(deployDir)
	if err != nil {
		return nil
	}
	var out []releaseMeta
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		b, err := os.ReadFile(filepath.Join(deployDir, e.Name(), "release.json"))
		if err != nil {
			continue
		}
		var m releaseMeta
		if json.Unmarshal(b, &m) == nil && m.Version != "" {
			out = append(out, m)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].BuiltAt > out[j].BuiltAt })
	return out
}

func copyFileAndHash(src, dst string, mode os.FileMode) (string, error) {
	in, err := os.Open(src)
	if err != nil {
		return "", err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(out, h), in); err != nil {
		_ = out.Close()
		return "", err
	}
	if err := out.Close(); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func gitShortCommit() string {
	out, err := exec.Command("git", "rev-parse", "--short", "HEAD").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// ─── Setup & Deploy Execution ────────────────────────────────────────────────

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
	fmt.Println("✓ Servidor listo (systemd + " + d.Proxy + "). Ahora corré: bluebird deploy")
	return nil
}

func checkRemoteProvisioning(d deployConfig) (missing []string) {
	if d.Systemd && !remoteFileExists(d, "/etc/systemd/system/"+d.Name+".service") {
		missing = append(missing, "systemd ("+d.Name+".service)")
	}
	if d.Proxy == "nginx" && !remoteFileExists(d, "/etc/nginx/sites-available/"+d.Name) {
		missing = append(missing, "Nginx (/etc/nginx/sites-available/"+d.Name+")")
	}
	if d.Proxy == "nginx" && d.Certbot && !remoteFileExists(d, "/etc/letsencrypt/live/"+d.Domain+"/fullchain.pem") {
		missing = append(missing, "Certbot SSL ("+d.Domain+")")
	}
	return missing
}

func runDeploy(d deployConfig, opts deployOptions) error {
	if err := checkDeployPrereqs(d); err != nil {
		return err
	}

	if opts.Setup {
		if err := runSetup(d); err != nil {
			return err
		}
	} else {
		if missing := checkRemoteProvisioning(d); len(missing) > 0 {
			fmt.Printf("! Falta configurar en el servidor: %s\n", strings.Join(missing, ", "))
			if opts.Yes || (isInteractiveTerminal() && defaultPrompter.askBool("¿Querés configurar systemd / Nginx / Certbot automáticamente ahora?", true)) {
				if err := runSetup(d); err != nil {
					return err
				}
			}
		}
	}

	if !opts.NoBuild {
		if hasReactProject() {
			if err := cmdReactBuild(nil); err != nil {
				return err
			}
		}
		if _, err := os.Stat(filepath.Join("resources", "css", "app.css")); err == nil && config.Get("TAILWIND_MODE") != "play" {
			if err := cmdCSS([]string{"build"}); err != nil {
				return fmt.Errorf("css build: %w (use --no-build to deploy the current public/css/app.css)", err)
			}
		}
	}

	fmt.Printf("→ Compilando %s para linux/%s\n", d.Name, d.Arch)
	if err := cmdBuild([]string{"--os", "linux", "--arch", d.Arch, "--out", "dist", "--no-css"}); err != nil {
		return err
	}
	bin := filepath.Join("dist", fmt.Sprintf("%s-linux-%s", d.Name, d.Arch))

	version, err := nextLocalVersion("deploy", opts.Tag)
	if err != nil {
		return err
	}
	relLocalDir, meta, err := packageLocalRelease("deploy", d, version, bin, opts)
	if err != nil {
		return err
	}
	fmt.Printf("✓ Release local empaquetado en %s (sha256: %s)\n", relLocalDir, meta.SHA256[:12])

	releaseDir := d.Path + "/releases/" + version
	fmt.Printf("→ Subiendo release %s a %s:%s\n", version, deployTargetLabel(d), releaseDir)
	if err := ensureRemoteDir(d, releaseDir); err != nil {
		return err
	}
	if err := copyToTarget(d, filepath.Join(relLocalDir, d.Name), releaseDir+"/"+d.Name); err != nil {
		return err
	}
	_ = copyToTarget(d, filepath.Join(relLocalDir, "release.json"), releaseDir+"/release.json")

	// Handle .env.production safely: first deploy copies automatically; subsequent
	// deploys only overwrite if --sync-env is passed AND confirmed.
	firstDeploy := false
	remoteEnvExists, err := remoteFileCheck(d, d.Path+"/shared/.env")
	if err != nil { // do not take a connection error for a first deploy: it would replace the .env
		return err
	}
	if !remoteEnvExists {
		if _, err := os.Stat("deploy/.env.production"); err == nil {
			firstDeploy = true
			fmt.Println("→ Primer deploy: copiando deploy/.env.production a shared/.env")
			if err := ensureRemoteDir(d, d.Path+"/shared"); err != nil {
				return err
			}
			if err := copySecret(d, "deploy/.env.production", d.Path+"/shared/.env"); err != nil {
				return err
			}
		}
	} else if opts.SyncEnv {
		if _, err := os.Stat("deploy/.env.production"); err == nil {
			ok := opts.Yes || (isInteractiveTerminal() && defaultPrompter.askBool("¿Sobrescribir shared/.env en producción con deploy/.env.production?", false))
			if ok {
				if err := copySecret(d, "deploy/.env.production", d.Path+"/shared/.env"); err != nil {
					return err
				}
				fmt.Println("✓ shared/.env sincronizado")
			}
		}
	}

	// Optional database upload (ONLY when --with-db is explicitly specified, with mandatory remote backup first).
	if opts.WithDB {
		localDB := filepath.Join(relLocalDir, "app.db")
		fmt.Println("→ Subiendo la base de datos (la actual se respalda antes de reemplazarla)…")
		if err := copySecret(d, localDB, d.Path+"/shared/database/app.db.new"); err != nil {
			return err
		}
	}

	data := struct {
		deployConfig
		Release     string
		FirstDeploy bool
		WithDB      bool
	}{d, version, firstDeploy, opts.WithDB}
	script, err := renderDeployTpl("remote-deploy", remoteDeployTpl, data)
	if err != nil {
		return err
	}
	if err := execRemoteScript(d, script); err != nil {
		return err
	}
	fmt.Printf("✓ Desplegado %s → https://%s\n", version, d.Domain)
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
		cmd = exec.Command("ssh", d.sshArgs("bash -s")...)
	}
	cmd.Stdin = strings.NewReader(strings.ReplaceAll(script, "\r\n", "\n"))
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd.Run()
}

func ensureRemoteDir(d deployConfig, dir string) error {
	if d.Mode == "local" {
		return os.MkdirAll(dir, 0o755)
	}
	return run("ssh", d.sshArgs("mkdir -p "+shellQuote(dir))...)
}

func remoteFileExists(d deployConfig, path string) bool {
	if d.Mode == "local" {
		_, err := os.Stat(path)
		return err == nil
	}
	return exec.Command("ssh", d.sshArgs("test -f "+shellQuote(path))...).Run() == nil
}

// remoteFileCheck is remoteFileExists for the cases where a connection error
// must not be taken for a missing file (ssh exits with 255, test with 1).
func remoteFileCheck(d deployConfig, path string) (bool, error) {
	if d.Mode == "local" {
		return remoteFileExists(d, path), nil
	}
	err := exec.Command("ssh", d.sshArgs("test -f "+shellQuote(path))...).Run()
	var ee *exec.ExitError
	if err == nil {
		return true, nil
	}
	if errors.As(err, &ee) && ee.ExitCode() == 1 {
		return false, nil
	}
	return false, fmt.Errorf("checking %s on the server: %w", path, err)
}

// copySecret uploads a file that only its owner may read. It is never readable
// by others, not even during the upload, and an interrupted upload leaves the
// previous file in place.
func copySecret(d deployConfig, localPath, remotePath string) error {
	tmp := remotePath + ".new"
	if d.Mode == "local" {
		if err := os.MkdirAll(filepath.Dir(remotePath), 0o755); err != nil {
			return err
		}
		_ = os.Remove(tmp)
		if _, err := copyFileAndHash(localPath, tmp, 0o600); err != nil {
			return err
		}
		return os.Rename(tmp, remotePath)
	}
	if err := run("ssh", d.sshArgs("mkdir -p "+shellQuote(filepath.ToSlash(filepath.Dir(remotePath)))+" && install -m 600 /dev/null "+shellQuote(tmp))...); err != nil {
		return err
	}
	if err := run("scp", d.scpArgs(localPath, tmp, false)...); err != nil {
		return err
	}
	return run("ssh", d.sshArgs("mv -f "+shellQuote(tmp)+" "+shellQuote(remotePath))...)
}

func copyToTarget(d deployConfig, localPath, remotePath string) error {
	if d.Mode == "local" {
		if err := os.MkdirAll(filepath.Dir(remotePath), 0o755); err != nil {
			return err
		}
		_, err := copyFileAndHash(localPath, remotePath, 0o644)
		return err
	}
	return run("scp", d.scpArgs(localPath, remotePath, false)...)
}

func copyFromTarget(d deployConfig, remotePath, localPath string) error {
	if d.Mode == "local" {
		_, err := copyFileAndHash(remotePath, localPath, 0o644)
		return err
	}
	return run("scp", d.scpArgs(localPath, remotePath, true)...)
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
SSH_PORT=[[.SSHPort]]
SSH_KEY=[[.SSHKey]]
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
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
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
mkdir -p [[.Path]]/releases [[.Path]]/shared/database [[.Path]]/shared/storage/backups
chown -R [[.User]]:[[.User]] [[.Path]]/shared
mv /tmp/[[.Name]].service /etc/systemd/system/[[.Name]].service
systemctl daemon-reload
systemctl enable [[.Name]]
[[else]]
mkdir -p [[.Path]]/releases [[.Path]]/shared/database [[.Path]]/shared/storage/backups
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
mkdir -p [[.Path]]/shared/database [[.Path]]/shared/storage/backups
[[- if .WithDB]]

# Replace the database with the service stopped: writing over a file in use
# corrupts it. If anything fails later the previous one is put back.
DB=[[.Path]]/shared/database/app.db
BACKUP=[[.Path]]/shared/storage/backups/pre-[[.Release]]-$(date +%Y%m%d-%H%M%S).db
restore_db() {
  [[if .Systemd]]systemctl stop [[.Name]] || true[[end]]
  if [ -f "$BACKUP" ]; then
    echo "↺ Restoring the previous database"
    rm -f "$DB-wal" "$DB-shm"
    cp -p "$BACKUP" "$DB"
    if [ -f "$BACKUP-wal" ]; then cp -p "$BACKUP-wal" "$DB-wal"; fi
  fi
}
[[- if .Systemd]]
systemctl stop [[.Name]] 2>/dev/null || true
[[- end]]
if [ -f "$DB" ]; then
  cp -p "$DB" "$BACKUP"
  if [ -f "$DB-wal" ]; then cp -p "$DB-wal" "$BACKUP-wal"; fi
  echo "✓ Previous database saved in $BACKUP"
fi
trap 'restore_db[[if .Systemd]]; systemctl start [[.Name]] || true[[end]]' ERR
mv -f "$DB.new" "$DB"
rm -f "$DB-wal" "$DB-shm"
[[- end]]
[[if .Systemd]]chown -R [[.User]]:[[.User]] [[.Path]]/shared[[end]]
if [ -f [[.Path]]/shared/.env ]; then chmod 600 [[.Path]]/shared/.env; fi

PREV_TARGET=""
if [ -L [[.Path]]/current ]; then
  PREV_TARGET=$(readlink -f [[.Path]]/current || true)
fi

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
HEALTHY=0
for i in 1 2 3 4 5 6 7 8 9 10; do
  if [[if eq .Proxy "none"]]systemctl is-active --quiet [[.Name]][[else]]curl -fsS http://127.0.0.1:[[.Port]]/healthz[[end]] >/dev/null 2>&1; then
    HEALTHY=1
    echo "✓ healthy ([[.Release]])"
    break
  fi
  sleep 1
done
if [ "$HEALTHY" -ne 1 ]; then
  echo "✗ health check failed for [[.Release]]"
  journalctl -u [[.Name]] -n 30 --no-pager || true
  if [ -n "$PREV_TARGET" ] && [ -d "$PREV_TARGET" ]; then
    echo "↺ Auto-rollback → $PREV_TARGET"
    ln -sfn "$PREV_TARGET" [[.Path]]/current
    [[- if .WithDB]]
    restore_db
    [[- end]]
    systemctl restart [[.Name]] || true
  fi
  exit 1
fi
[[- end]]
[[- if .WithDB]]
trap - ERR
[[- end]]
cd [[.Path]]/releases && ls -1dt */ | tail -n +[[addKeep .KeepReleases]] | xargs -r rm -rf
`

const remoteRollbackTpl = `set -euo pipefail
cd [[.Path]]/releases
[[- if .TargetVersion]]
TARGET="[[.TargetVersion]]"
if [ ! -d "[[.Path]]/releases/$TARGET" ]; then
  echo "Release $TARGET not found in [[.Path]]/releases"
  exit 1
fi
[[- else]]
CURRENT=$(basename "$(readlink -f [[.Path]]/current)")
TARGET=$(ls -1t | grep -v "^$CURRENT$" | head -n 1)
if [ -z "$TARGET" ]; then echo "No previous release"; exit 1; fi
[[- end]]
ln -sfn [[.Path]]/releases/$TARGET [[.Path]]/current
[[if .Systemd]]systemctl restart [[.Name]][[end]]
echo "✓ Rolled back to $TARGET (migrations are not reverted automatically)"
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

Estructura local de releases:

    deploy/
    ├── config.env
    ├── .env.production
    ├── v1/ (binario + release.json)
    ├── v2/ (binario + release.json)
    └── v3/ …

Estructura en el servidor Ubuntu:

    [[.Path]]/
    ├── current -> releases/v1          # symlink a la versión activa
    ├── releases/v1/[[.Name]]           # binarios versionados (se guardan los últimos [[.KeepReleases]])
    └── shared/                         # sobrevive a los deploys
        ├── .env                        # copiado de deploy/.env.production la primera vez
        ├── database/app.db
        └── storage/uploads, backups…

Comandos:

    bluebird deploy --setup             # primera vez: usuario, carpetas, systemd, [[.Proxy]], certbot, ufw
    bluebird deploy                     # compila, empaqueta deploy/vN, sube, migra, valida /healthz y auto-rollback si falla
    bluebird deploy --tag v1.2.0        # usa una versión personalizada
    bluebird deploy --with-db           # incluye database/app.db (respalda antes la DB remota)
    bluebird deploy --sync-env          # actualiza shared/.env en producción (pide confirmación)
    bluebird deploy:list                # lista versiones locales y remotas (marca current)
    bluebird deploy:rollback [vN]       # vuelve a la versión anterior o a una específica
    bluebird deploy:logs -f             # logs en vivo desde systemd (journalctl)
    bluebird deploy:backup --download   # backup comprimido remoto + descarga local
`
