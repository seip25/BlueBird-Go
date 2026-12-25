// Package bluebird is a lightweight web framework on top of net/http.
//
//	func main() {
//	    app := bluebird.New(bluebird.WithFS(project.FS))
//	    app.Get("/", func(c *bluebird.Ctx) error {
//	        return c.Render("home", bluebird.M{"name": "Ana"}, render.Title("Inicio"))
//	    })
//	    app.Run() // serve | migrate | seed | desktop | routes | … (see `./app help`)
//	}
//
// The default stack includes request ids, logging, security headers, gzip,
// body limit, CSRF protection, sessions (auth), language detection, static
// files from public/, framework assets at /_bb/, uploads at /uploads and
// /healthz.
package bluebird

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/seip25/bluebird-go/assets"
	"github.com/seip25/bluebird-go/auth"
	"github.com/seip25/bluebird-go/config"
	"github.com/seip25/bluebird-go/csrf"
	"github.com/seip25/bluebird-go/db"
	"github.com/seip25/bluebird-go/desktop"
	"github.com/seip25/bluebird-go/i18n"
	"github.com/seip25/bluebird-go/middleware"
	"github.com/seip25/bluebird-go/netutil"
	"github.com/seip25/bluebird-go/render"
	"github.com/seip25/bluebird-go/seo"
	"github.com/seip25/bluebird-go/upload"
)

var frameworkAssetOnce sync.Once

// Version of the framework.
const Version = "0.1.0"

// M is a shortcut for template data and JSON objects.
type M = map[string]any

// HandlerFunc handles a request. Returned errors go to the error handler
// (JSON for APIs/fetch, error page for browsers).
type HandlerFunc func(c *Ctx) error

// Middleware is a standard net/http middleware.
type Middleware = func(http.Handler) http.Handler

// App is the application.
type App struct {
	*Router
	mux    *http.ServeMux
	mws    []Middleware
	routes []*Route

	// Views renders HTML (resources/views + framework views).
	Views *render.Engine
	// FS is the project filesystem (embed.FS in production, disk in debug).
	FS fs.FS
	// Public is FS/public, served at the site root.
	Public fs.FS
	// Dir is the project directory on disk (default ".").
	Dir string
	// Logger is the structured logger (slog).
	Logger *slog.Logger
	// Debug mirrors APP_DEBUG.
	Debug bool
	// ErrorHandler replaces the default error handling.
	ErrorHandler ErrorHandler
	// Server is the http.Server used by Serve (set before Run to customize).
	Server *http.Server
	// DB is an optional scoped database attached to the App (used by TestApp / multi-instance setups).
	DB *db.DB

	commands   map[string]*Command
	startHooks []func(context.Context) error
	stopHooks  []func(context.Context) error
	tasks      []task
	handler    http.Handler
	once       sync.Once
	devReload  *render.DevReload
	debugPanel *debugCollector
	opts       options
	csrfMu     sync.RWMutex
	csrfExempt []string
	startedAt  time.Time
	metrics    appMetrics
}

type options struct {
	fsys             fs.FS
	noDefaults       bool
	logger           *slog.Logger
	csrf             csrf.Options
	csrfSkipPrefixes []string
	desktop          desktop.Options
	db               *db.DB
	dir              string
	diskFS           bool
	configOverrides  map[string]string
	cleanConfig      bool
	skipConfigLoad   bool
	noGlobalLogger   bool
	noTestDB         bool
}

// Option configures New.
type Option func(*options)

// WithFS sets the project filesystem, usually an embed.FS with resources/,
// public/ and database/. In debug mode the files on disk are used instead
// (live reload) when they exist.
func WithFS(fsys fs.FS) Option { return func(o *options) { o.fsys = fsys } }

// WithDir sets the project directory on disk (default ".").
func WithDir(dir string) Option { return func(o *options) { o.dir = dir } }

// WithDiskFS always reads files from disk, even in production.
func WithDiskFS() Option { return func(o *options) { o.diskFS = true } }

// WithoutDefaults disables the default middleware stack.
func WithoutDefaults() Option { return func(o *options) { o.noDefaults = true } }

// WithLogger sets the logger.
func WithLogger(l *slog.Logger) Option { return func(o *options) { o.logger = l } }

// WithCSRF configures the CSRF middleware (exempt paths, trusted origins).
func WithCSRF(c csrf.Options) Option { return func(o *options) { o.csrf = c } }

// WithCSRFExempt exempts URL path prefixes from CSRF verification (e.g. webhooks or API endpoints).
func WithCSRFExempt(prefixes ...string) Option {
	return func(o *options) { o.csrfSkipPrefixes = append(o.csrfSkipPrefixes, prefixes...) }
}

// WithDesktop sets default options for the `desktop` command.
func WithDesktop(d desktop.Options) Option {
	return func(o *options) { o.desktop = d }
}

// WithDB attaches a scoped *db.DB to the App so request handlers, templates,
// Migrator() and /healthz use d instead of db.Default().
func WithDB(d *db.DB) Option {
	return func(o *options) { o.db = d }
}

// WithConfig applies runtime config overrides before initializing views/middlewares.
func WithConfig(kv map[string]string) Option {
	return func(o *options) {
		if o.configOverrides == nil {
			o.configOverrides = map[string]string{}
		}
		for k, v := range kv {
			o.configOverrides[k] = v
		}
	}
}

// WithCleanConfig resets config and i18n globals before initializing the App (useful in tests).
func WithCleanConfig() Option { return func(o *options) { o.cleanConfig = true } }

// WithoutDB skips creating an automatic per-test SQLite file in NewTestApp.
func WithoutDB() Option { return func(o *options) { o.noTestDB = true } }

func withSkipConfigLoad() Option { return func(o *options) { o.skipConfigLoad = true } }
func withNoGlobalLogger() Option { return func(o *options) { o.noGlobalLogger = true } }

// SkipCSRF dynamically adds URL path prefixes to skip in the CSRF middleware.
// They match whole segments: "/api/hook" does not exempt /api/hooks-admin
// ("/api/hook*" does).
func (a *App) SkipCSRF(prefixes ...string) {
	a.csrfMu.Lock()
	a.csrfExempt = append(a.csrfExempt, prefixes...)
	a.csrfMu.Unlock()
}

func (a *App) isCSRFExemptPath(p string) bool {
	a.csrfMu.RLock()
	defer a.csrfMu.RUnlock()
	for _, prefix := range a.csrfExempt {
		if netutil.PathHasPrefix(p, prefix) {
			return true
		}
	}
	return false
}

// New creates an App: loads .env, configures logging, views, i18n and the
// default middlewares.
func New(opts ...Option) *App {
	var o options
	for _, fn := range opts {
		fn(&o)
	}
	if o.dir == "" {
		o.dir = "."
	}
	if o.cleanConfig {
		config.Reset()
		i18n.Reset()
	}
	if !o.skipConfigLoad {
		_ = config.Load(o.dir)
	}
	for k, v := range o.configOverrides {
		config.Set(k, v)
	}
	a := &App{
		mux:        http.NewServeMux(),
		Dir:        o.dir,
		Debug:      config.IsDebug(),
		DB:         o.db,
		commands:   map[string]*Command{},
		opts:       o,
		csrfExempt: append([]string{}, o.csrfSkipPrefixes...),
		startedAt:  time.Now(),
	}
	a.Router = &Router{app: a}
	a.Logger = o.logger
	if a.Logger == nil {
		l, closer := newLogger(a.Debug)
		a.Logger = l
		if closer != nil {
			a.OnShutdown(func(context.Context) error { return closer.Close() })
		}
	}
	if !o.noGlobalLogger {
		slog.SetDefault(a.Logger)
	}

	// Project files: disk in debug (live reload) or when no embed is given.
	switch {
	case o.diskFS, o.fsys == nil, a.Debug && render.Exists(filepath.Join(o.dir, "resources")):
		a.FS = os.DirFS(o.dir)
	default:
		a.FS = o.fsys
	}
	if sub, err := fs.Sub(a.FS, "public"); err == nil && dirExists(a.FS, "public") {
		a.Public = sub
	}
	var views fs.FS
	if dirExists(a.FS, "resources/views") {
		views, _ = fs.Sub(a.FS, "resources/views")
	}
	a.Views = render.New(render.Config{Sources: []fs.FS{views, assets.Views()}, Public: a.Public, Debug: a.Debug})
	frameworkAssetOnce.Do(func() {
		render.FrameworkAssetVersion = assets.Hash
	})
	a.Views.SetGlobals(func(r *http.Request) map[string]any {
		return map[string]any{
			"User":      auth.Current(r),
			"CSRFToken": csrf.Token(r),
			"CSPNonce":  middleware.CSPNonce(r.Context()),
			"Lang":      i18n.FromContext(r.Context()),
			"Flashes":   FlashesFromContext(r.Context()),
			"AppName":   config.Get("APP_TITLE", config.AppName()),
			"AppURL":    config.AppURL(),
			"Desktop":   config.IsDesktop(),
		}
	})
	for lang, msgs := range frameworkMessages {
		i18n.Add(lang, msgs)
	}
	if dirExists(a.FS, "resources/lang") {
		if err := i18n.Load(a.FS, "resources/lang"); err != nil {
			a.Logger.Warn("i18n: could not load translations", "error", err)
		}
	}

	if a.Debug {
		a.debugPanel = newDebugCollector(100)
	}
	if !o.noDefaults {
		csrfOpts := o.csrf
		userSkip := csrfOpts.Skip
		csrfOpts.Exempt = append(append([]string{}, o.csrf.Exempt...), o.csrfSkipPrefixes...)
		csrfOpts.Skip = func(r *http.Request) bool {
			if userSkip != nil && userSkip(r) {
				return true
			}
			return a.isCSRFExemptPath(r.URL.Path)
		}
		a.Use(middleware.RequestID, a.metricsMiddleware)
		if a.debugPanel != nil {
			a.Use(a.debugPanel.middleware)
		}
		a.Use(middleware.Logger(a.Logger), middleware.Secure())
		if config.Bool("GZIP", true) {
			a.Use(middleware.Gzip)
		}
		a.Use(middleware.BodyLimit(config.Int64("MAX_BODY_SIZE", 32<<20)), csrf.Middleware(csrfOpts), auth.Middleware, flashMiddleware, i18n.Middleware)
	}
	a.registerInternal()
	a.registerCommands()
	return a
}

func newLogger(debug bool) (*slog.Logger, io.Closer) {
	level := slog.LevelInfo
	switch strings.ToLower(config.Get("LOG_LEVEL")) {
	case "debug":
		level = slog.LevelDebug
	case "warn":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	}
	if debug && config.Get("LOG_LEVEL") == "" {
		level = slog.LevelDebug
	}
	var closer io.Closer
	out := desktop.LogOutput()
	if file := config.Get("LOG_FILE"); file != "" {
		p := config.Path(file)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o640); err == nil {
			out = f
			closer = f
		}
	}
	ho := &slog.HandlerOptions{Level: level}
	if strings.ToLower(config.Get("LOG_FORMAT")) == "json" {
		return slog.New(slog.NewJSONHandler(out, ho)), closer
	}
	return slog.New(slog.NewTextHandler(out, ho)), closer
}

func dirExists(fsys fs.FS, dir string) bool {
	st, err := fs.Stat(fsys, dir)
	return err == nil && st.IsDir()
}

func (a *App) registerInternal() {
	js := assets.JS()
	a.mux.Handle("GET /_bb/{file...}", http.StripPrefix("/_bb/", staticHandler(js, false)))
	a.mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		status, code := "ok", http.StatusOK
		if healthDB := a.DB; healthDB != nil {
			ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
			defer cancel()
			if err := healthDB.Ping(ctx); err != nil {
				status, code = "db unavailable", http.StatusServiceUnavailable
			}
		} else if db.IsOpen() {
			ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
			defer cancel()
			if err := db.Default().Ping(ctx); err != nil {
				status, code = "db unavailable", http.StatusServiceUnavailable
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(map[string]any{"status": status}) // public: no version
	})
	a.mux.HandleFunc("GET /health/details", a.healthDetailsHandler)
	prefix := upload.URLPrefix()
	a.mux.Handle("GET "+prefix+"/{file...}", http.StripPrefix(prefix, upload.Handler()))
	if a.Debug {
		a.devReload = render.NewDevReload(filepath.Join(a.Dir, "resources"), filepath.Join(a.Dir, "public"))
		a.devReload.OnChange = func() {
			a.Views.Reload()
			if dirExists(a.FS, "resources/lang") {
				_ = i18n.Load(a.FS, "resources/lang")
			}
		}
		a.mux.Handle("GET /_bb/dev-reload", a.devReload)
		if a.debugPanel != nil {
			a.mux.HandleFunc("GET /_bb/debug", a.debugPanel.pageHandler)
			a.mux.HandleFunc("GET /_bb/debug/api", a.debugPanel.apiHandler)
		}
	}
	a.mux.HandleFunc("/", a.fallback)
}

// fallback serves public/ files, redirects trailing slashes and answers 404.
func (a *App) fallback(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	if (r.Method == http.MethodGet || r.Method == http.MethodHead) && a.Public != nil {
		name := strings.TrimPrefix(path.Clean("/"+p), "/")
		if name != "" && !hasDotSegment(name) {
			if st, err := fs.Stat(a.Public, name); err == nil && !st.IsDir() {
				setCache(w, r, a.Debug)
				http.ServeFileFS(w, r, a.Public, name)
				return
			}
		}
	}
	if len(p) > 1 && strings.HasSuffix(p, "/") && r.Method == http.MethodGet {
		r2 := r.Clone(r.Context())
		r2.URL.Path = strings.TrimRight(p, "/")
		if _, pattern := a.mux.Handler(r2); pattern != "/" && pattern != "" {
			target := r2.URL.Path
			if r.URL.RawQuery != "" {
				target += "?" + r.URL.RawQuery
			}
			http.Redirect(w, r, target, http.StatusMovedPermanently)
			return
		}
	}
	// Check if another HTTP method matches this exact path -> 405 Method Not Allowed.
	if allowed := a.allowedMethodsFor(r); len(allowed) > 0 {
		w.Header().Set("Allow", strings.Join(allowed, ", "))
		tw := &trackWriter{ResponseWriter: w}
		c := &Ctx{W: tw, R: r, App: a, tw: tw}
		a.handleError(c, MethodNotAllowed())
		return
	}
	tw := &trackWriter{ResponseWriter: w}
	c := &Ctx{W: tw, R: r, App: a, tw: tw}
	a.handleError(c, NotFound())
}

func (a *App) allowedMethodsFor(r *http.Request) []string {
	methods := []string{http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions}
	var allowed []string
	for _, m := range methods {
		if m == r.Method {
			continue
		}
		probe := r.Clone(r.Context())
		probe.Method = m
		if _, pattern := a.mux.Handler(probe); pattern != "" && pattern != "/" {
			allowed = append(allowed, m)
		}
	}
	return allowed
}

func (a *App) adapt(h HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tw := &trackWriter{ResponseWriter: w}
		c := &Ctx{W: tw, R: r, App: a, tw: tw}
		defer func() {
			if p := recover(); p != nil {
				a.handleError(c, newPanicError(p))
			}
		}()
		if err := h(c); err != nil {
			a.handleError(c, err)
		}
	})
}

func (a *App) handleError(c *Ctx, err error) {
	if a.ErrorHandler != nil {
		a.ErrorHandler(c, err)
		return
	}
	a.defaultErrorHandler(c, err)
}

// Handler returns the full http.Handler (middlewares + routes). Useful for
// tests with httptest and for embedding the app in another server.
func (a *App) Handler() http.Handler {
	a.once.Do(func() {
		var h http.Handler = a.mux
		for i := len(a.mws) - 1; i >= 0; i-- {
			h = a.mws[i](h)
		}
		inner := h
		a.handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if p := recover(); p != nil {
					if err, ok := p.(error); ok && errors.Is(err, http.ErrAbortHandler) {
						panic(p)
					}
					a.Logger.Error("panic in middleware", "error", p, "path", r.URL.Path)
					http.Error(w, "Internal Server Error", http.StatusInternalServerError)
				}
			}()
			if a.DB != nil && db.ContextDB(r.Context()) == nil {
				r = r.WithContext(db.WithDB(r.Context(), a.DB))
			}
			inner.ServeHTTP(w, r)
		})
	})
	return a.handler
}

// ServeHTTP implements http.Handler.
func (a *App) ServeHTTP(w http.ResponseWriter, r *http.Request) { a.Handler().ServeHTTP(w, r) }

// OnStart registers a function run before the server starts listening.
func (a *App) OnStart(fn func(ctx context.Context) error) { a.startHooks = append(a.startHooks, fn) }

// OnShutdown registers a function run during graceful shutdown.
func (a *App) OnShutdown(fn func(ctx context.Context) error) { a.stopHooks = append(a.stopHooks, fn) }

type task struct {
	name  string
	every time.Duration
	fn    func(ctx context.Context) error
}

// Every runs fn periodically while the server runs (cleanups, reports…).
// Panics and errors are logged; a slow run is never overlapped.
func (a *App) Every(every time.Duration, name string, fn func(ctx context.Context) error) {
	a.tasks = append(a.tasks, task{name: name, every: every, fn: fn})
}

func (a *App) startTasks(ctx context.Context) {
	for _, t := range a.tasks {
		go func(t task) {
			ticker := time.NewTicker(t.every)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					func() {
						defer func() {
							if p := recover(); p != nil {
								a.Logger.Error("task panic", "task", t.name, "error", p)
							}
						}()
						if err := t.fn(ctx); err != nil {
							a.Logger.Error("task failed", "task", t.name, "error", err)
						}
					}()
				}
			}
		}(t)
	}
}

// SEO registers /sitemap.xml and /robots.txt. Static GET routes are added to
// the sitemap automatically (except private prefixes and NoIndex routes).
func (a *App) SEO(o seo.Options) {
	disallow := append(append([]string{}, seo.DefaultDisallow...), o.Disallow...)
	base := func(r *http.Request) string {
		if u := config.AppURL(); u != "" {
			return u
		}
		scheme := "http"
		if netutil.IsSecure(r) {
			scheme = "https"
		}
		return scheme + "://" + r.Host
	}
	a.mux.HandleFunc("GET /sitemap.xml", func(w http.ResponseWriter, r *http.Request) {
		s := seo.NewSitemap(base(r))
		if !o.NoAuto {
			for _, rt := range a.Routes() {
				if rt.noIndex || (rt.Method != http.MethodGet && rt.Method != "") || strings.Contains(rt.Path, "{") {
					continue
				}
				if seo.IsPrivate(rt.Path, disallow) || seo.IsPrivate(rt.Path, o.Exclude) {
					continue
				}
				s.Add(rt.Path)
			}
		}
		if o.Sitemap != nil {
			if err := o.Sitemap(r.Context(), s); err != nil {
				a.Logger.Error("sitemap", "error", err)
				http.Error(w, "sitemap error", http.StatusInternalServerError)
				return
			}
		}
		out := s.XML
		if page := r.URL.Query().Get("page"); page != "" {
			n, _ := strconv.Atoi(page)
			body := s.PageXML(n)
			if body == nil {
				http.NotFound(w, r)
				return
			}
			out = func() []byte { return body }
		} else if s.Pages() > 1 {
			out = func() []byte { return s.IndexXML(s.Base + "/sitemap.xml") }
		}
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		if config.AppURL() != "" {
			w.Header().Set("Cache-Control", "public, max-age=3600")
		} else { // the links come from the Host header: a shared cache must not keep them
			w.Header().Set("Cache-Control", "private, no-cache")
		}
		_, _ = w.Write(out())
	})
	a.mux.HandleFunc("GET /robots.txt", func(w http.ResponseWriter, r *http.Request) {
		rb := seo.Robots{Allow: o.Allow, Disallow: seo.RobotsRules(disallow), Sitemap: base(r) + "/sitemap.xml"}
		if !config.IsProduction() && config.Bool("ROBOTS_BLOCK_NON_PROD", true) {
			rb = seo.Robots{Disallow: []string{"/"}}
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte(rb.Text()))
	})
}
