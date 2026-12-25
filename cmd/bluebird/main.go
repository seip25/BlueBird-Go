// Command bluebird is the development CLI of the BlueBird framework.
//
//	go install github.com/seip25/bluebird-go/cmd/bluebird@latest
//
//	bluebird new miapp              create a project (landing, login, dashboard)
//	bluebird dev                    run with live reload
//	bluebird make:model Post        (also: bluebird make model Post)
//	bluebird make:crud Product      model + handlers + pages + routes
//	bluebird make:migration         diff models ↔ database (runs `go run .`)
//	bluebird css build              compile Tailwind without Node.js
//	bluebird build --all            binaries for every platform in dist/
//	bluebird deploy:init            systemd + nginx/caddy + certbot scripts
//
// Commands of the application binary (migrate, seed, routes, key:generate,
// db:backup, serve, desktop…) are forwarded to `go run .`.
package main

import (
	"embed"
	"fmt"
	"os"
	"os/exec"
	"runtime/debug"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/seip25/bluebird-go/config"
	"github.com/seip25/bluebird-go/internal/textutil"
)

//go:embed all:skeleton all:stubs
var templates embed.FS

type command struct {
	desc string
	run  func(args []string) error
}

var commands map[string]command

// App commands executed with `go run . <cmd>` inside the project.
var forwarded = map[string]string{
	"serve":            "Run the app (go run . serve)",
	"desktop":          "Run the app as a desktop window",
	"routes":           "List routes",
	"migrate":          "Run pending migrations",
	"migrate:status":   "Show migrations",
	"migrate:rollback": "Revert the last batch",
	"migrate:fresh":    "Drop all tables and migrate again",
	"make:migration":   "Generate a migration from the models",
	"make:seed":        "Create a SQL seed file",
	"seed":             "Run seeds",
	"key:generate":     "Generate APP_KEY (--write; --force replaces an existing one)",
	"key:rotate":       "New APP_KEY keeping the previous one valid (APP_PREVIOUS_KEYS)",
	"key:reseal":       "Encrypt stored secrets again with the current APP_KEY [table.column…]",
	"user:create":      "Create a user: user:create <email> [--name] [--role] [--password-stdin]",
	"user:password":    "Change the password of a user and close their sessions",
	"2fa:reset":        "Turn off the 2FA of a user who lost their device",
	"jobs:list":        "List the background jobs (--status failed, --limit 50)",
	"jobs:retry":       "Run failed jobs again: jobs:retry <id…> | --all [--name send-mail]",
	"jobs:prune":       "Delete the finished jobs older than --age (--failed: the failed ones)",
	"db:backup":        "Back up the SQLite database (--gzip, --keep N)",
	"db:restore":       "Restore a SQLite database from a .db or .db.gz backup",
}

func init() {
	commands = map[string]command{
		"new":             {"Create a new project: new <name> [--template web|minimal|api] [--db sqlite|postgres|mysql] [--react] [--yes]", cmdNew},
		"make:auth":       {"Add auth + 2FA models, handlers, pages and routes [--react] [--yes]", cmdMakeAuth},
		"make:admin":      {"Mount automatic /admin panel with 2FA enabled by default [--react] [--no-2fa] [--yes]", cmdMakeAdmin},
		"make:component":  {"Create a component: make:component alert-box", cmdMakeComponent},
		"make:layout":     {"Create a layout: make:layout admin", cmdMakeLayout},
		"make:model":      {"Create a model: make:model Post [--fields name:string!,price:float=0,notes:text?] [--soft] [--uuid] [--yes]", cmdMakeModel},
		"make:handler":    {"Create a handler: make:handler Contact", cmdMakeHandler},
		"make:middleware": {"Create a middleware: make:middleware Audit", cmdMakeMiddleware},
		"make:page":       {"Create a page: make:page about", cmdMakePage},
		"make:crud":       {"Create model + handlers + pages + routes: make:crud Product [--fields name:string!,price:float=0,notes:text?] [--api] [--react] [--yes]", cmdMakeCrud},
		"make:ui":         {"Copy UI components to resources/views/components/ui [names…] [--force]", cmdMakeUI},
		"react:init":      {"Initialize React + Vite + TypeScript hybrid stack [--js] [--install] [--client: only update the @bluebird module]", cmdReactInit},
		"react:dev":       {"Run Vite HMR and bluebird dev in parallel", cmdReactDev},
		"react:build":     {"Build React bundle to public/build for //go:embed", cmdReactBuild},
		"react:types":     {"Generate resources/react/types/bluebird.ts from Go structs", cmdReactTypes},
		"react:routes":    {"Generate resources/react/types/routes.ts from app/routes.go", cmdReactRoutes},
		"react:ui":        {"Copy shadcn/ui-styled React components to resources/react/components/ui/", cmdReactUI},
		"dev":             {"Run with live reload (rebuilds on .go changes)", cmdDev},
		"css":             {"Tailwind standalone: css build | css watch", cmdCSS},
		"build":           {"Build the binary: build [--os linux --arch amd64] [--all] [--desktop] [--installer] [--out dist]", cmdBuild},
		"deploy:init":     {"Interactive Y/N wizard: generate deploy/ (SSH/local, systemd, nginx|caddy, certbot)", cmdDeployInit},
		"deploy":          {"Build, package deploy/vN, upload via SSH, migrate, check /healthz (auto-rollback)", cmdDeploy},
		"deploy:list":     {"List local and remote releases and show the active current release", cmdDeployList},
		"deploy:rollback": {"Roll back to a specific version or previous release: deploy:rollback [vN]", cmdRollback},
		"deploy:logs":     {"View systemd service logs on the server: deploy:logs [-f] [-n 100]", cmdDeployLogs},
		"deploy:backup":   {"Run a compressed SQLite backup on the server: deploy:backup [--download]", cmdDeployBackup},
		"doctor":          {"Inspect project environment, .env, APP_KEY, DB permissions, port and toolchain", cmdDoctor},
		"i18n:check":      {"Detect missing or undefined translation keys across resources/lang/*.json", cmdI18nCheck},
		"bench":           {"Quick concurrent HTTP benchmark: bench [url] [-n 200] [-c 10]", cmdBench},
		"desktop:clean":   {"Clean temporary desktop build caches (.bluebird/build, .bluebird/tmp)", cmdDesktopClean},
		"version":         {"Show the CLI version", func([]string) error { fmt.Println("bluebird", cliVersion()); return nil }},
		"help":            {"Show this help", func([]string) error { help(); return nil }},
	}
}

func main() {
	_ = config.Load(".")
	args := os.Args[1:]
	if len(args) == 0 {
		help()
		return
	}
	name := args[0]
	args = args[1:]
	switch name {
	case "--help", "-h":
		help()
		return
	case "--version", "-v":
		fmt.Println("bluebird", cliVersion())
		return
	}
	// "make model X" → "make:model X", "migrate status" → "migrate:status".
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		joined := name + ":" + args[0]
		if _, ok := commands[joined]; ok {
			name, args = joined, args[1:]
		} else if _, ok := forwarded[joined]; ok {
			name, args = joined, args[1:]
		}
	}
	var err error
	if c, ok := commands[name]; ok {
		err = c.run(args)
	} else if _, ok := forwarded[name]; ok {
		err = forward(name, args)
	} else if _, statErr := os.Stat("go.mod"); statErr == nil && !strings.HasPrefix(name, "-") {
		// It may be a command of the app: a.Command("user:create", …).
		if err = forward(name, args); err != nil {
			if s := suggest(name); s != "" {
				err = fmt.Errorf("%q failed: did you mean `bluebird %s`?", name, s)
			}
		}
	} else if s := suggest(name); s != "" {
		err = fmt.Errorf("unknown command %q: did you mean %q?", name, s)
	} else {
		help()
		err = fmt.Errorf("unknown command %q", name)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "✗", err)
		os.Exit(1)
	}
}

// suggest returns the command most similar to a mistyped one.
func suggest(name string) string {
	var names []string
	for n := range commands {
		names = append(names, n)
	}
	for n := range forwarded {
		names = append(names, n)
	}
	return textutil.Closest(name, names)
}

func help() {
	fmt.Printf("BlueBird CLI %s\n\nUsage: bluebird <command> [args]   (\"make model X\" == \"make:model X\")\n\n", cliVersion())
	w := tabwriter.NewWriter(os.Stdout, 0, 2, 3, ' ', 0)
	var names []string
	for n := range commands {
		names = append(names, n)
	}
	sort.Strings(names)
	fmt.Fprintln(w, "Project:")
	for _, n := range names {
		fmt.Fprintf(w, "  %s\t%s\n", n, commands[n].desc)
	}
	names = names[:0]
	for n := range forwarded {
		names = append(names, n)
	}
	sort.Strings(names)
	fmt.Fprintln(w, "\nApp (go run . <command>):")
	for _, n := range names {
		fmt.Fprintf(w, "  %s\t%s\n", n, forwarded[n])
	}
	w.Flush()
}

func forward(name string, args []string) error {
	if _, err := os.Stat("go.mod"); err != nil {
		return fmt.Errorf("%s must run inside a project (go.mod not found)", name)
	}
	return run("go", append([]string{"run", ".", name}, args...)...)
}

func run(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Stdout, cmd.Stderr, cmd.Stdin = os.Stdout, os.Stderr, os.Stdin
	return cmd.Run()
}

func cliVersion() string {
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return "dev"
}
