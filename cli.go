package bluebird

import (
	"compress/gzip"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/seip25/bluebird-go/config"
	"github.com/seip25/bluebird-go/db"
	"github.com/seip25/bluebird-go/desktop"
	"github.com/seip25/bluebird-go/internal/textutil"
	"github.com/seip25/bluebird-go/migrate"
)

// DefaultCommand runs when the binary is started without arguments. Desktop
// builds set it with -ldflags "-X github.com/seip25/bluebird-go.DefaultCommand=desktop".
var DefaultCommand = "serve"

// Command is a CLI command of the application binary.
type Command struct {
	Name        string
	Description string
	Run         func(ctx context.Context, args []string) error
}

// Command registers a custom command: ./app user:create admin@x.com
func (a *App) Command(name, description string, run func(ctx context.Context, args []string) error) {
	a.commands[name] = &Command{Name: name, Description: description, Run: run}
}

// Run executes the command given in os.Args (default "serve") and exits
// with status 1 on error.
func (a *App) Run() {
	if err := a.RunArgs(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

// RunArgs executes a command. "make model" is the same as "make:model".
func (a *App) RunArgs(args []string) error {
	name := DefaultCommand
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		name, args = args[0], args[1:]
		if len(args) > 0 && a.commands[name+":"+args[0]] != nil {
			name, args = name+":"+args[0], args[1:]
		}
	}
	cmd := a.commands[name]
	if cmd == nil {
		names := make([]string, 0, len(a.commands))
		for n := range a.commands {
			names = append(names, n)
		}
		if s := textutil.Closest(name, names); s != "" {
			return fmt.Errorf("unknown command %q: did you mean %q?", name, s)
		}
		a.printHelp()
		return fmt.Errorf("unknown command %q", name)
	}
	ctx, cancel := signalContext()
	defer cancel()
	return cmd.Run(ctx, args)
}

func (a *App) printHelp() {
	fmt.Printf("BlueBird %s — %s\n\nUsage: %s <command> [options]\n\nCommands:\n", Version, config.AppName(), filepath.Base(os.Args[0]))
	names := make([]string, 0, len(a.commands))
	for n := range a.commands {
		names = append(names, n)
	}
	sort.Strings(names)
	w := tabwriter.NewWriter(os.Stdout, 0, 2, 3, ' ', 0)
	for _, n := range names {
		fmt.Fprintf(w, "  %s\t%s\n", n, a.commands[n].Description)
	}
	w.Flush()
}

// Migrator returns a migrator for the app's scoped DB (or default connection) and the project FS.
func (a *App) Migrator() *migrate.Migrator {
	d := a.DB
	if d == nil {
		d = db.Default()
	}
	m := migrate.New(d, a.FS)
	m.Log = func(format string, args ...any) { fmt.Printf(format+"\n", args...) }
	if d != nil && d.Dialect() == db.SQLite && config.Bool("MIGRATE_BACKUP", true) {
		m.BackupDir = config.Path("storage", "backups", "pre_migrate")
		m.BackupKeep = config.Int("MIGRATE_BACKUP_KEEP", 10)
	}
	return m
}

func (a *App) registerCommands() {
	a.Command("serve", "Start the HTTP server (--host, --port)", func(ctx context.Context, args []string) error {
		fs := flag.NewFlagSet("serve", flag.ContinueOnError)
		host := fs.String("host", config.Get("HOST", "127.0.0.1"), "host to listen on")
		port := fs.String("port", config.Get("PORT", config.Get("APP_PORT", "8000")), "port")
		if err := fs.Parse(args); err != nil {
			return err
		}
		return a.Serve(ctx, net.JoinHostPort(strings.Trim(*host, "[]"), *port))
	})
	a.Command("desktop", "Run as a desktop app (local server + browser window in app mode; --lan, --tray)", func(ctx context.Context, args []string) error {
		fs := flag.NewFlagSet("desktop", flag.ContinueOnError)
		addr := fs.String("addr", "", "listen address (e.g. 0.0.0.0:0 for LAN; default 127.0.0.1:0)")
		noIdle := fs.Bool("no-idle-exit", false, "keep running when all windows are closed")
		tray := fs.Bool("tray", false, "show system tray icon and keep running in background")
		lan := fs.Bool("lan", false, "allow LAN devices via QR + 6-digit OTP")
		if err := fs.Parse(args); err != nil {
			return err
		}
		o := a.opts.desktop
		if o.Name == "" {
			o.Name = config.Get("APP_TITLE", config.AppName())
		}
		if o.Version == "" {
			o.Version = Version
		}
		if *addr != "" {
			o.ListenAddr = *addr
		}
		if *noIdle {
			o.NoIdleExit = true
		}
		if *tray {
			o.Tray = true
		}
		if *lan || config.Bool("DESKTOP_LAN", false) {
			o.EnableLAN = true
			if o.LAN == nil {
				o.LAN = desktop.NewLANBridge()
			}
			a.Use(o.LAN.Middleware)
		}
		if o.OnBackup == nil {
			o.OnBackup = func(bctx context.Context) (string, error) {
				d := a.DB
				if d == nil {
					d = db.Default()
				}
				dir := o.BackupDir
				if dir == "" {
					dir = filepath.Join(o.DataDir, "backups")
				}
				return desktop.BackupNow(bctx, d, dir)
			}
		}
		if o.OnRestore == nil {
			o.OnRestore = func(rctx context.Context, backupPath string) error {
				d := a.DB
				if d == nil {
					d = db.Default()
				}
				dir := o.BackupDir
				if dir == "" {
					dir = filepath.Join(o.DataDir, "backups")
				}
				_, err := restoreDB(rctx, d, backupPath, dir)
				return err
			}
		}
		o.Register = func(p string, h http.Handler) { a.mux.Handle(p, h) }
		o.Serve = a.ServeListener
		return desktop.Run(ctx, o)
	})
	a.Command("routes", "List the registered routes", func(ctx context.Context, args []string) error {
		w := tabwriter.NewWriter(os.Stdout, 0, 2, 3, ' ', 0)
		fmt.Fprintln(w, "METHOD\tPATH\tNAME")
		for _, r := range a.Routes() {
			m := r.Method
			if m == "" {
				m = "ANY"
			}
			fmt.Fprintf(w, "%s\t%s\t%s\n", m, r.Path, r.name)
		}
		return w.Flush()
	})
	a.Command("migrate", "Run pending migrations", func(ctx context.Context, args []string) error {
		names, err := a.Migrator().Up(ctx)
		if err == nil && len(names) == 0 {
			fmt.Println("Nothing to migrate.")
		} else if err == nil {
			fmt.Printf("Applied %d migration(s).\n", len(names))
		}
		return err
	})
	a.Command("migrate:status", "Show the state of every migration", func(ctx context.Context, args []string) error {
		list, err := a.Migrator().Statuses(ctx)
		if err != nil {
			return err
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 2, 3, ' ', 0)
		fmt.Fprintln(w, "STATUS\tBATCH\tMIGRATION")
		for _, s := range list {
			st := "pending"
			if s.Applied {
				st = "applied"
			}
			if s.Missing {
				st = "missing file"
			}
			batch := "-"
			if s.Batch > 0 {
				batch = fmt.Sprint(s.Batch)
			}
			fmt.Fprintf(w, "%s\t%s\t%s\n", st, batch, s.Name)
		}
		return w.Flush()
	})
	a.Command("migrate:rollback", "Revert the last batch (--steps N)", func(ctx context.Context, args []string) error {
		fs := flag.NewFlagSet("migrate:rollback", flag.ContinueOnError)
		steps := fs.Int("steps", 1, "number of batches")
		if err := fs.Parse(args); err != nil {
			return err
		}
		names, err := a.Migrator().Rollback(ctx, *steps)
		if err == nil {
			fmt.Printf("Rolled back %d migration(s).\n", len(names))
		}
		return err
	})
	a.Command("migrate:fresh", "Drop every table and migrate again (--force in production, --seed)", func(ctx context.Context, args []string) error {
		fs := flag.NewFlagSet("migrate:fresh", flag.ContinueOnError)
		force := fs.Bool("force", false, "run in production")
		seed := fs.Bool("seed", false, "run seeds afterwards")
		if err := fs.Parse(args); err != nil {
			return err
		}
		if config.IsProduction() && !*force {
			return errors.New("migrate:fresh deletes every table: use --force in production")
		}
		if _, err := a.Migrator().Fresh(ctx); err != nil {
			return err
		}
		if *seed {
			_, err := a.Migrator().Seed(ctx, true)
			return err
		}
		return nil
	})
	a.Command("make:migration", "Generate a migration comparing the models with the database [name]", func(ctx context.Context, args []string) error {
		name := strings.Join(args, "_")
		file, err := a.Migrator().Make(ctx, filepath.Join(a.Dir, "database", "migrations"), name, nil)
		if errors.Is(err, migrate.ErrNoChanges) {
			fmt.Println("No changes: the models match the database.")
			return nil
		}
		if err != nil {
			return err
		}
		fmt.Println("Created", file)
		return nil
	})
	a.Command("seed", "Run pending seeds (--force to run all again) [names…]", func(ctx context.Context, args []string) error {
		fs := flag.NewFlagSet("seed", flag.ContinueOnError)
		force := fs.Bool("force", false, "run every seed again")
		if err := fs.Parse(args); err != nil {
			return err
		}
		names, err := a.Migrator().Seed(ctx, *force, fs.Args()...)
		if err == nil && len(names) == 0 {
			fmt.Println("Nothing to seed.")
		}
		return err
	})
	a.Command("make:seed", "Create database/seeds/<timestamp>_<name>.sql", func(ctx context.Context, args []string) error {
		if len(args) == 0 {
			return errors.New("usage: make:seed <name>")
		}
		file, err := migrate.WriteSeed(filepath.Join(a.Dir, "database", "seeds"), strings.Join(args, "_"))
		if err == nil {
			fmt.Println("Created", file)
		}
		return err
	})
	a.Command("key:generate", "Generate APP_KEY (--write saves it in .env; --force replaces an existing one)", func(ctx context.Context, args []string) error {
		fs := flag.NewFlagSet("key:generate", flag.ContinueOnError)
		var write bool
		fs.BoolVar(&write, "write", false, "save it in .env")
		fs.BoolVar(&write, "w", false, "same as --write")
		force := fs.Bool("force", false, "replace the current key")
		if err := fs.Parse(args); err != nil {
			return err
		}
		key := config.GenerateKey()
		if !write {
			fmt.Println(key)
			return nil
		}
		file := filepath.Join(a.Dir, ".env")
		if data, err := os.ReadFile(file); err == nil && !*force {
			if vals, err := config.Parse(string(data), nil); err == nil && vals["APP_KEY"] != "" {
				return errors.New(".env already has an APP_KEY. Replacing it logs everyone out and makes the 2FA secrets unreadable: use key:rotate, which keeps the old one readable (or --force to do it anyway)")
			}
		}
		if err := writeEnvKey(file, "APP_KEY", key); err != nil {
			return err
		}
		fmt.Println("APP_KEY written to .env")
		return nil
	})
	a.Command("key:rotate", "Replace APP_KEY in .env keeping the current one in APP_PREVIOUS_KEYS (nobody is logged out)", func(ctx context.Context, args []string) error {
		file := filepath.Join(a.Dir, ".env")
		data, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		vals, err := config.Parse(string(data), nil)
		if err != nil {
			return err
		}
		old := vals["APP_KEY"]
		if len(strings.TrimPrefix(old, "base64:")) < 32 {
			return errors.New(".env has no valid APP_KEY to rotate: use key:generate --write")
		}
		previous := old
		if p := strings.TrimSpace(vals["APP_PREVIOUS_KEYS"]); p != "" {
			previous += "," + p
		}
		// The old key first: a failure between the two writes loses nothing.
		if err := writeEnvKey(file, "APP_PREVIOUS_KEYS", previous); err != nil {
			return err
		}
		if err := writeEnvKey(file, "APP_KEY", config.GenerateKey()); err != nil {
			return err
		}
		fmt.Println("APP_KEY replaced; the old one is in APP_PREVIOUS_KEYS.")
		fmt.Println("Next: 1) restart the app  2) run key:reseal  3) after SESSION_TTL (7 days by default) empty APP_PREVIOUS_KEYS")
		return nil
	})
	a.Command("key:reseal", "Seal the stored 2FA secrets again with the current APP_KEY [table.column…]", func(ctx context.Context, args []string) error {
		n, err := a.resealColumns(ctx, args)
		if err != nil {
			return err
		}
		fmt.Printf("%d value(s) sealed with the current APP_KEY.\n", n)
		return nil
	})
	a.registerAccountCommands()
	a.registerJobCommands()
	a.Command("db:backup", "Copy the SQLite database to storage/backups (--gzip, --keep N, --out file)", func(ctx context.Context, args []string) error {
		fs := flag.NewFlagSet("db:backup", flag.ContinueOnError)
		useGzip := fs.Bool("gzip", false, "compress backup with gzip (.db.gz)")
		keep := fs.Int("keep", 0, "keep only the N most recent backups in storage/backups (0 = keep all)")
		outFile := fs.String("out", "", "custom output file path")
		if err := fs.Parse(args); err != nil {
			return err
		}
		d := a.DB
		if d == nil {
			d = db.Default()
		}
		if d.Dialect() != db.SQLite {
			return errors.New("db:backup supports SQLite only (use pg_dump / mysqldump)")
		}
		backupDir := config.Path("storage", "backups")
		baseName := "backup-" + time.Now().Format("20060102-150405") + ".db"
		rawPath := filepath.Join(backupDir, baseName)
		if *outFile != "" && !*useGzip {
			rawPath = *outFile
		} else if *outFile != "" && *useGzip {
			rawPath = strings.TrimSuffix(*outFile, ".gz") + ".tmp.db"
		}
		if err := d.BackupTo(ctx, rawPath); err != nil {
			return err
		}
		finalPath := rawPath
		if *useGzip {
			gzPath := *outFile
			if gzPath == "" {
				gzPath = rawPath + ".gz"
			}
			if !strings.HasSuffix(gzPath, ".gz") {
				gzPath += ".gz"
			}
			if err := gzipFile(rawPath, gzPath); err != nil {
				_ = os.Remove(rawPath)
				return err
			}
			_ = os.Remove(rawPath)
			finalPath = gzPath
		}
		if *keep > 0 {
			pruneBackups(backupDir, *keep)
		}
		fmt.Println("Backup:", finalPath)
		return nil
	})
	a.Command("db:restore", "Restore a SQLite database from a .db or .db.gz backup file", func(ctx context.Context, args []string) error {
		if len(args) == 0 {
			return errors.New("usage: db:restore <backup-file.db|.db.gz>")
		}
		src := args[0]
		if _, err := os.Stat(src); err != nil {
			return fmt.Errorf("backup file not found: %s", src)
		}
		d := a.DB
		if d == nil {
			d = db.Default()
		}
		if d.Dialect() != db.SQLite {
			return errors.New("db:restore supports SQLite only")
		}
		safety, err := restoreDB(ctx, d, src, config.Path("storage", "backups"))
		if safety != "" {
			fmt.Println("Safety backup:", safety)
		}
		if err != nil {
			return err
		}
		fmt.Println("Restored from", src)
		return nil
	})
	a.Command("version", "Show versions", func(ctx context.Context, args []string) error {
		fmt.Printf("%s (BlueBird %s)\n", config.AppName(), Version)
		return nil
	})
	a.Command("help", "Show this help", func(ctx context.Context, args []string) error {
		a.printHelp()
		return nil
	})
}

func writeEnvKey(file, key, value string) error {
	data, err := os.ReadFile(file)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	line := key + "=" + value
	s := string(data)
	re := regexp.MustCompile(`(?m)^(?:export )?` + regexp.QuoteMeta(key) + `=.*$`)
	if re.MatchString(s) {
		s = re.ReplaceAllLiteralString(s, line)
	} else {
		if s != "" && !strings.HasSuffix(s, "\n") {
			s += "\n"
		}
		s += line + "\n"
	}
	if err := os.WriteFile(file, []byte(s), 0o600); err != nil {
		return err
	}
	return os.Chmod(file, 0o600) // WriteFile keeps the mode of an existing file
}

func gzipFile(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	gw := gzip.NewWriter(out)
	if _, err := io.Copy(gw, in); err != nil {
		_ = gw.Close()
		_ = out.Close()
		return err
	}
	if err := gw.Close(); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// restoreDB replaces the content of d with a .db or .db.gz backup, without
// closing it. The current data is saved in dir first; when that fails nothing is
// restored.
func restoreDB(ctx context.Context, d *db.DB, src, dir string) (safety string, err error) {
	if strings.HasSuffix(strings.ToLower(src), ".gz") {
		tmp, err := gunzipTemp(src)
		if err != nil {
			return "", fmt.Errorf("db:restore gunzip: %w", err)
		}
		defer os.Remove(tmp)
		src = tmp
	}
	safety = filepath.Join(dir, "pre-restore-"+time.Now().Format("20060102-150405")+".db")
	if err := d.BackupTo(ctx, safety); err != nil {
		return "", fmt.Errorf("safety backup: %w", err)
	}
	return safety, d.RestoreFrom(ctx, src)
}

func gunzipTemp(src string) (string, error) {
	in, err := os.Open(src)
	if err != nil {
		return "", err
	}
	defer in.Close()
	gr, err := gzip.NewReader(in)
	if err != nil {
		return "", err
	}
	defer gr.Close()
	tmp, err := os.CreateTemp("", "bb-restore-*.db")
	if err != nil {
		return "", err
	}
	_, err = io.Copy(tmp, gr)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
		return "", err
	}
	return tmp.Name(), nil
}

func pruneBackups(dir string, keep int) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type item struct {
		path string
		mod  time.Time
	}
	var list []item
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		n := e.Name()
		if !strings.HasSuffix(n, ".db") && !strings.HasSuffix(n, ".db.gz") {
			continue
		}
		if info, err := e.Info(); err == nil {
			list = append(list, item{path: filepath.Join(dir, n), mod: info.ModTime()})
		}
	}
	sort.Slice(list, func(i, j int) bool { return list[i].mod.After(list[j].mod) })
	for i := keep; i < len(list); i++ {
		_ = os.Remove(list[i].path)
	}
}
