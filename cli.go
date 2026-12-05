package bluebird

import (
	"context"
	"errors"
	"flag"
	"fmt"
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
		return a.Serve(ctx, *host+":"+*port)
	})
	a.Command("desktop", "Run as a desktop app (local server + browser window in app mode)", func(ctx context.Context, args []string) error {
		fs := flag.NewFlagSet("desktop", flag.ContinueOnError)
		addr := fs.String("addr", "", "listen address (e.g. 0.0.0.0:0 for LAN; default 127.0.0.1:0)")
		noIdle := fs.Bool("no-idle-exit", false, "keep running when all windows are closed")
		tray := fs.Bool("tray", false, "show system tray icon and keep running in background")
		if err := fs.Parse(args); err != nil {
			return err
		}
		o := a.opts.desktop
		if o.Name == "" {
			o.Name = config.Get("APP_TITLE", config.AppName())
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
		o.Register = func(p string, h http.Handler) { a.mux.Handle("GET "+p, h) }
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
	a.Command("key:generate", "Generate APP_KEY (--write saves it in .env)", func(ctx context.Context, args []string) error {
		key := config.GenerateKey()
		if len(args) > 0 && (args[0] == "--write" || args[0] == "-w") {
			if err := writeEnvKey(filepath.Join(a.Dir, ".env"), "APP_KEY", key); err != nil {
				return err
			}
			fmt.Println("APP_KEY written to .env")
			return nil
		}
		fmt.Println(key)
		return nil
	})
	a.Command("db:backup", "Copy the SQLite database to storage/backups (VACUUM INTO)", func(ctx context.Context, args []string) error {
		d := a.DB
		if d == nil {
			d = db.Default()
		}
		if d.Dialect() != db.SQLite {
			return errors.New("db:backup supports SQLite only (use pg_dump / mysqldump)")
		}
		file := config.Path("storage", "backups", "backup-"+time.Now().Format("20060102-150405")+".db")
		if err := d.BackupTo(ctx, file); err != nil {
			return err
		}
		fmt.Println("Backup:", file)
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

var envKeyRe = regexp.MustCompile(`(?m)^APP_KEY=.*$`)

func writeEnvKey(file, key, value string) error {
	data, err := os.ReadFile(file)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	line := key + "=" + value
	s := string(data)
	if envKeyRe.MatchString(s) {
		s = envKeyRe.ReplaceAllString(s, line)
	} else {
		if s != "" && !strings.HasSuffix(s, "\n") {
			s += "\n"
		}
		s += line + "\n"
	}
	return os.WriteFile(file, []byte(s), 0o600)
}
