// Package render is the HTML engine (html/template) of BlueBird.
//
// A page only contains its HTML: Render wraps it in a layout
// (layouts/base.html by default) and fills title, description, Open Graph,
// JSON-LD, styles and scripts from Options. Pages may define "head" and
// "scripts" blocks:
//
//	<!-- resources/views/pages/dashboard.html -->
//	{{/* layout: admin */}}            optional: pick a layout
//	<h1>{{ .T "dashboard.title" }}</h1>
//	{{ range .users }}<p>{{ .Name }}</p>{{ end }}
//	{{ define "scripts" }}<script src="{{ asset "js/chart.js" }}"></script>{{ end }}
//
// Templates are resolved in the project (resources/views) first and in the
// framework second, so you can override the default layout, error pages and
// components. Requests from bluebird.js with X-BB-Partial get only the page
// (no layout): navigation without full reloads, with View Transitions.
package render

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"net/http"
	"path"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
)

// Extensions recognized as templates.
var Extensions = []string{".html", ".gohtml", ".tmpl"}

// Config of an Engine.
type Config struct {
	// Sources are view roots, highest priority first (project, then framework).
	Sources []fs.FS
	// Public is the public/ directory (asset() cache busting).
	Public fs.FS
	// Debug re-parses templates on every render and injects the dev reload script.
	Debug bool
	// DefaultLayout name (default "base" → layouts/base.html).
	DefaultLayout string
	// Funcs are extra template functions.
	Funcs template.FuncMap
	// Globals returns request-scoped values merged into every view (user, csrf…).
	Globals func(r *http.Request) map[string]any
	// DevReloadPath is the SSE endpoint for live reload (default /_bb/dev-reload).
	DevReloadPath string
}

// Engine renders templates. Safe for concurrent use.
type Engine struct {
	cfg    Config
	mu     sync.RWMutex
	base   *template.Template
	pages  map[string]*compiled
	assets sync.Map // path → versioned URL
	bufs   sync.Pool
	cache  atomic.Bool
}

type compiled struct {
	tmpl     *template.Template
	layout   string // "" = no layout
	fullPage bool
}

// New creates an engine.
func New(cfg Config) *Engine {
	if cfg.DefaultLayout == "" {
		cfg.DefaultLayout = "base"
	}
	if cfg.DevReloadPath == "" {
		cfg.DevReloadPath = "/_bb/dev-reload"
	}
	e := &Engine{cfg: cfg, pages: map[string]*compiled{}}
	e.cache.Store(!cfg.Debug)
	e.bufs.New = func() any { return new(bytes.Buffer) }
	return e
}

// SetCache enables or disables template and asset URL caching.
func (e *Engine) SetCache(enabled bool) { e.cache.Store(enabled) }

// Debug reports whether the engine is in debug mode.
func (e *Engine) Debug() bool { return e.cfg.Debug }

// AddFuncs adds template functions (call before the first render).
func (e *Engine) AddFuncs(f template.FuncMap) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.cfg.Funcs == nil {
		e.cfg.Funcs = template.FuncMap{}
	}
	for k, v := range f {
		e.cfg.Funcs[k] = v
	}
	e.base = nil
	e.pages = map[string]*compiled{}
}

// SetGlobals sets the request-scoped values provider.
func (e *Engine) SetGlobals(fn func(r *http.Request) map[string]any) { e.cfg.Globals = fn }

// Reload drops every cached template and asset URL.
func (e *Engine) Reload() {
	e.mu.Lock()
	e.base = nil
	e.pages = map[string]*compiled{}
	e.mu.Unlock()
	e.assets.Clear()
}

func isTemplate(name string) bool {
	ext := path.Ext(name)
	for _, x := range Extensions {
		if ext == x {
			return true
		}
	}
	return false
}

func stripExt(name string) string { return strings.TrimSuffix(name, path.Ext(name)) }

var defineNameRe = regexp.MustCompile(`\{\{-?\s*define\s+"([^"]+)"\s*-?\}\}`)

type baseFile struct {
	name string
	path string
	src  string
}

// loadBase parses layouts, components and partials: every template file that
// is not under pages/ or errors/. Lower priority sources are parsed first so
// the project overrides the framework.
func (e *Engine) loadBase() (*template.Template, error) {
	var files []baseFile
	known := map[string]bool{}
	for i := len(e.cfg.Sources) - 1; i >= 0; i-- {
		src := e.cfg.Sources[i]
		if src == nil {
			continue
		}
		err := fs.WalkDir(src, ".", func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				if errors.Is(err, fs.ErrNotExist) {
					return nil
				}
				return err
			}
			if d.IsDir() {
				if p == "pages" || p == "errors" || strings.HasPrefix(d.Name(), ".") && p != "." {
					return fs.SkipDir
				}
				return nil
			}
			if !isTemplate(p) {
				return nil
			}
			data, err := fs.ReadFile(src, p)
			if err != nil {
				return err
			}
			s := string(data)
			name := stripExt(p)
			known[name] = true
			for _, m := range defineNameRe.FindAllStringSubmatch(s, -1) {
				known[m[1]] = true
			}
			files = append(files, baseFile{name: name, path: p, src: s})
			return nil
		})
		if err != nil {
			return nil, err
		}
	}

	root := template.New("bluebird").Funcs(e.funcs())
	for _, f := range files {
		compiled, err := compileXTags(f.src, f.path, func(n string) bool { return known[n] })
		if err != nil {
			return nil, fmt.Errorf("render: %s: %w", f.path, err)
		}
		if _, err := root.New(f.name).Parse(compiled); err != nil {
			return nil, fmt.Errorf("render: %s: %w", f.path, err)
		}
	}
	return root, nil
}

func (e *Engine) getBase() (*template.Template, error) {
	if e.cache.Load() {
		e.mu.RLock()
		b := e.base
		e.mu.RUnlock()
		if b != nil {
			return b, nil
		}
	}
	b, err := e.loadBase()
	if err != nil {
		return nil, err
	}
	if e.cache.Load() {
		e.mu.Lock()
		e.base = b
		e.mu.Unlock()
	}
	return b, nil
}

// findPage returns the source of a page: pages/<name>.<ext> or <name>.<ext>.
func (e *Engine) findPage(name string) (string, string, error) {
	name = strings.Trim(path.Clean("/"+name), "/")
	candidates := []string{"pages/" + name, name}
	if isTemplate(name) {
		candidates = []string{"pages/" + name, name}
	}
	for _, src := range e.cfg.Sources {
		if src == nil {
			continue
		}
		for _, c := range candidates {
			files := []string{c}
			if !isTemplate(c) {
				files = files[:0]
				for _, x := range Extensions {
					files = append(files, c+x)
				}
			}
			for _, f := range files {
				data, err := fs.ReadFile(src, f)
				if err == nil {
					return string(data), f, nil
				}
			}
		}
	}
	return "", "", fmt.Errorf("render: template %q not found (looked in resources/views/pages/)", name)
}

// Exists reports whether a page exists.
func (e *Engine) Exists(name string) bool {
	_, _, err := e.findPage(name)
	return err == nil
}

var (
	layoutDirective = regexp.MustCompile(`\{\{-?\s*/\*\s*layout:\s*([\w./-]+)\s*\*/\s*-?\}\}`)
	fullDocRe       = regexp.MustCompile(`(?is)^\s*(\{\{.*?\}\}\s*)*(<!doctype|<html[\s>])`)
)

func (e *Engine) compile(name string) (*compiled, error) {
	if e.cache.Load() {
		e.mu.RLock()
		c := e.pages[name]
		e.mu.RUnlock()
		if c != nil {
			return c, nil
		}
	}
	src, file, err := e.findPage(name)
	if err != nil {
		return nil, err
	}
	base, err := e.getBase()
	if err != nil {
		return nil, err
	}
	t, err := base.Clone()
	if err != nil {
		return nil, err
	}
	c := &compiled{layout: e.cfg.DefaultLayout}
	if m := layoutDirective.FindStringSubmatch(src); m != nil {
		c.layout = m[1]
	}
	if c.layout == "none" || c.layout == "false" {
		c.layout = ""
	}
	if fullDocRe.MatchString(src) {
		c.layout, c.fullPage = "", true
	}
	compiledSrc, err := compileXTags(src, file, func(n string) bool { return t.Lookup(n) != nil })
	if err != nil {
		return nil, fmt.Errorf("render: %s: %w", file, err)
	}
	t.Funcs(template.FuncMap{
		"xrender": func(tname string, data any) (template.HTML, error) {
			var b bytes.Buffer
			if err := t.ExecuteTemplate(&b, tname, data); err != nil {
				return "", err
			}
			return template.HTML(b.String()), nil
		},
	})
	if _, err := t.New("content").Parse(compiledSrc); err != nil {
		return nil, fmt.Errorf("render: %s: %w", file, err)
	}
	c.tmpl = t
	if e.cache.Load() {
		e.mu.Lock()
		e.pages[name] = c
		e.mu.Unlock()
	}
	return c, nil
}

// Render renders page name with data and writes it to w (status from
// options, default 200). The output is buffered: on error nothing is written.
func (e *Engine) Render(w http.ResponseWriter, r *http.Request, name string, data map[string]any, opts ...Option) error {
	out, page, err := e.render(r, name, data, opts...)
	if err != nil {
		return err
	}
	h := w.Header()
	if h.Get("Content-Type") == "" {
		h.Set("Content-Type", "text/html; charset=utf-8")
	}
	h.Add("Vary", "X-BB-Partial, X-BB-Layout")
	if page.partial {
		h.Set("X-BB-Partial", "1")
	}
	if page.Layout != "" {
		h.Set("X-BB-Layout", page.Layout)
	}
	switch cc := h.Get("Cache-Control"); {
	case e.cfg.Debug:
		h.Set("Cache-Control", "no-store")
	case page.private && (cc == "" || strings.Contains(strings.ToLower(cc), "public")):
		// The page of a logged-in user must not end in a CDN or proxy, not even
		// when a middleware marked the route as public.
		h.Set("Cache-Control", "private, no-cache")
	}
	status := page.Status
	if status == 0 {
		status = http.StatusOK
	}
	w.WriteHeader(status)
	_, err = w.Write(out)
	return err
}

// RenderString renders a page to a string (emails, PDFs…). r may be nil.
func (e *Engine) RenderString(r *http.Request, name string, data map[string]any, opts ...Option) (string, error) {
	out, _, err := e.render(r, name, data, opts...)
	return string(out), err
}

func (e *Engine) render(r *http.Request, name string, data map[string]any, opts ...Option) ([]byte, *Page, error) {
	c, err := e.compile(name)
	if err != nil {
		return nil, nil, err
	}
	view := View{}
	if r != nil && e.cfg.Globals != nil {
		for k, v := range e.cfg.Globals(r) {
			view[k] = v
		}
	}
	for k, v := range data {
		view[k] = v
	}
	page := newPage(r, view)
	page.Layout = c.layout
	for _, o := range opts {
		o(page)
	}
	if page.noLayout {
		page.Layout = ""
	}
	page.finalize(view, e)
	view["Page"] = page
	view["Layout"] = page.Layout
	view["Debug"] = e.cfg.Debug
	if r != nil {
		view["Request"] = r
		view["Path"] = r.URL.Path
	}

	partial := r != nil && r.Header.Get("X-BB-Partial") == "1" && page.Layout != "" &&
		r.Header.Get("X-BB-Layout") == page.Layout
	page.partial = partial
	page.private = view.Auth()
	entry := "content"
	switch {
	case partial:
		entry = "bluebird/partial"
	case page.Layout != "":
		entry = "layouts/" + page.Layout
		if c.tmpl.Lookup(entry) == nil {
			return nil, nil, fmt.Errorf("render: layout %q not found (resources/views/layouts/%s.html)", page.Layout, page.Layout)
		}
	}
	buf := e.bufs.Get().(*bytes.Buffer)
	buf.Reset()
	defer e.bufs.Put(buf)
	if err := c.tmpl.ExecuteTemplate(buf, entry, view); err != nil {
		return nil, nil, fmt.Errorf("render: %s: %w", name, err)
	}
	out := buf.Bytes()
	if e.cfg.Debug && !partial && (page.Layout != "" || c.fullPage) {
		out = injectBeforeBody(out, devReloadScript(e.cfg.DevReloadPath))
	}
	nonce, _ := view["CSPNonce"].(string)
	if nonce != "" {
		nonce = ` nonce="` + template.HTMLEscapeString(nonce) + `"`
	}
	out = bytes.ReplaceAll(out, []byte(nonceMark), []byte(nonce))
	return append([]byte(nil), out...), page, nil
}

// nonceMark stands in the tags written by the template functions ({{ bluebird }},
// {{ tailwind }}, {{ script }}) for the nonce of the request. Functions do not
// know the request; the random part keeps page contents from imitating it.
var nonceMark = func() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return ` nonce="bb-` + hex.EncodeToString(b) + `"`
}()

func injectBeforeBody(html []byte, snippet string) []byte {
	idx := bytes.LastIndex(bytes.ToLower(html), []byte("</body>"))
	if idx < 0 {
		return append(html, snippet...)
	}
	out := make([]byte, 0, len(html)+len(snippet))
	out = append(out, html[:idx]...)
	out = append(out, snippet...)
	return append(out, html[idx:]...)
}

// AssetURL returns /<path>?v=<content hash> for a file in public/.
func (e *Engine) AssetURL(p string) string {
	clean := strings.TrimLeft(p, "/")
	if strings.HasPrefix(p, "http://") || strings.HasPrefix(p, "https://") || strings.HasPrefix(p, "//") || strings.HasPrefix(p, "data:") {
		return p
	}
	if e.cache.Load() {
		if v, ok := e.assets.Load(clean); ok {
			return v.(string)
		}
	}
	url := "/" + clean
	if e.cfg.Public != nil {
		if f, err := e.cfg.Public.Open(clean); err == nil {
			h := sha256.New()
			_, _ = io.Copy(h, f)
			f.Close()
			url += "?v=" + hex.EncodeToString(h.Sum(nil))[:10]
		}
	}
	if e.cache.Load() {
		e.assets.Store(clean, url)
	}
	return url
}

// ErrorData is passed to error pages.
type ErrorData struct {
	Status  int
	Title   string
	Message string
	Detail  string // only in debug
}

// RenderError renders errors/<status> or errors/error.
func (e *Engine) RenderError(w http.ResponseWriter, r *http.Request, d ErrorData) error {
	name := fmt.Sprintf("errors/%d", d.Status)
	if !e.Exists(name) {
		name = "errors/error"
	}
	return e.Render(w, r, name, map[string]any{"Error": d}, Title(d.Title), Status(d.Status), Robots("noindex"))
}

func devReloadScript(endpoint string) string {
	return `<script` + nonceMark + `>(function(){if(window.__bbDevReload||!window.EventSource)return;window.__bbDevReload=true;var boot=null,es=null,t=null;` +
		`function c(){if(es){try{es.close()}catch(e){}es=null}}function go(){c();es=new EventSource(` + jsString(endpoint) + `);` +
		`es.onmessage=function(ev){try{var d=JSON.parse(ev.data);if(d.type==="reload"){c();location.reload();return}` +
		`if(d.type==="connected"){if(boot===null)boot=d.bootId;else if(boot!==d.bootId){c();location.reload()}}}catch(e){}};` +
		`es.onerror=function(){c();clearTimeout(t);t=setTimeout(go,500)}}window.addEventListener("beforeunload",c);go()})();</script>`
}

func jsString(s string) string {
	b := strings.Builder{}
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"', '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case '<':
			b.WriteString(`<`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// Template returns a compiled page template (advanced use).
func (e *Engine) Template(name string) (*template.Template, error) {
	c, err := e.compile(name)
	if err != nil {
		return nil, err
	}
	return c.tmpl, nil
}
