package bluebird

import (
	"context"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strings"

	"github.com/seip25/bluebird-go/render"
)

// Route is a registered route.
type Route struct {
	Method  string
	Path    string // as written, with {params}
	Pattern string // net/http ServeMux pattern
	name    string
	noIndex bool
}

// Name gives the route a name for App.URL.
func (r *Route) Name(name string) *Route { r.name = name; return r }

// NoIndex excludes the route from the automatic sitemap.
func (r *Route) NoIndex() *Route { r.noIndex = true; return r }

// GetName returns the route name.
func (r *Route) GetName() string { return r.name }

// Router registers routes with a prefix and middlewares. Groups share the
// App's ServeMux (Go 1.22+ patterns: "GET /users/{id}", "/files/{path...}").
type Router struct {
	app    *App
	prefix string
	mws    []Middleware
}

// Group creates a sub-router: app.Group("/admin", auth.Role("admin")).
func (r *Router) Group(prefix string, mws ...Middleware) *Router {
	return &Router{app: r.app, prefix: joinPath(r.prefix, prefix), mws: append(append([]Middleware{}, r.mws...), mws...)}
}

// Use adds middlewares to the routes registered afterwards on this router.
// On the App it adds global middlewares (they run for every request,
// including static files and 404s).
func (r *Router) Use(mws ...Middleware) {
	if r == r.app.Router {
		r.app.mws = append(r.app.mws, mws...)
		return
	}
	r.mws = append(r.mws, mws...)
}

func joinPath(a, b string) string {
	if b == "" {
		if a == "" {
			return "/"
		}
		return a
	}
	p := "/" + strings.Trim(strings.TrimRight(a, "/")+"/"+strings.TrimLeft(b, "/"), "/")
	if strings.HasSuffix(b, "/") && !strings.HasSuffix(p, "/") && strings.Contains(b, "...") {
		p += "/"
	}
	return p
}

// Handle registers a handler. method "" matches every method.
func (r *Router) Handle(method, p string, h HandlerFunc, mws ...Middleware) *Route {
	return r.HandleHTTP(method, p, r.app.adapt(h), mws...)
}

// HandleHTTP registers a standard http.Handler.
func (r *Router) HandleHTTP(method, p string, h http.Handler, mws ...Middleware) *Route {
	full := joinPath(r.prefix, p)
	pat := full
	if pat == "/" {
		pat = "/{$}"
	}
	if method != "" {
		pat = strings.ToUpper(method) + " " + pat
	}
	all := append(append([]Middleware{}, r.mws...), mws...)
	for i := len(all) - 1; i >= 0; i-- {
		h = all[i](h)
	}
	r.app.mux.Handle(pat, h)
	route := &Route{Method: strings.ToUpper(method), Path: full, Pattern: pat}
	r.app.routes = append(r.app.routes, route)
	return route
}

// Get registers a GET (and HEAD) route.
func (r *Router) Get(p string, h HandlerFunc, mws ...Middleware) *Route {
	return r.Handle(http.MethodGet, p, h, mws...)
}

// Post registers a POST route.
func (r *Router) Post(p string, h HandlerFunc, mws ...Middleware) *Route {
	return r.Handle(http.MethodPost, p, h, mws...)
}

// Put registers a PUT route.
func (r *Router) Put(p string, h HandlerFunc, mws ...Middleware) *Route {
	return r.Handle(http.MethodPut, p, h, mws...)
}

// Patch registers a PATCH route.
func (r *Router) Patch(p string, h HandlerFunc, mws ...Middleware) *Route {
	return r.Handle(http.MethodPatch, p, h, mws...)
}

// Delete registers a DELETE route.
func (r *Router) Delete(p string, h HandlerFunc, mws ...Middleware) *Route {
	return r.Handle(http.MethodDelete, p, h, mws...)
}

// Options registers an OPTIONS route.
func (r *Router) Options(p string, h HandlerFunc, mws ...Middleware) *Route {
	return r.Handle(http.MethodOptions, p, h, mws...)
}

// Any registers a route for every method.
func (r *Router) Any(p string, h HandlerFunc, mws ...Middleware) *Route {
	return r.Handle("", p, h, mws...)
}

// Page registers a GET route that only renders a page:
// app.Page("/about", "about", render.Title("Nosotros")).
func (r *Router) Page(p, name string, opts ...render.Option) *Route {
	return r.Get(p, func(c *Ctx) error { return c.Render(name, nil, opts...) })
}

// WS registers a WebSocket endpoint (ws.Hub or any http.Handler).
func (r *Router) WS(p string, h http.Handler, mws ...Middleware) *Route {
	if s, ok := h.(interface{ Shutdown(context.Context) error }); ok {
		r.app.OnShutdown(s.Shutdown)
	}
	return r.HandleHTTP(http.MethodGet, p, h, mws...).NoIndex()
}

// Mount mounts an http.Handler under a prefix (the prefix is stripped).
func (r *Router) Mount(prefix string, h http.Handler, mws ...Middleware) {
	full := strings.TrimRight(joinPath(r.prefix, prefix), "/")
	r.HandleHTTP("", full+"/{path...}", http.StripPrefix(full, h), mws...).NoIndex()
}

// Static serves a filesystem under prefix: app.Static("/docs", os.DirFS("docs")).
func (r *Router) Static(prefix string, fsys fs.FS, mws ...Middleware) {
	r.Mount(prefix, staticHandler(fsys, r.app.Debug), mws...)
}

func staticHandler(fsys fs.FS, debug bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if name == "" || hasDotSegment(name) {
			http.NotFound(w, r)
			return
		}
		st, err := fs.Stat(fsys, name)
		if err != nil || st.IsDir() {
			http.NotFound(w, r)
			return
		}
		setCache(w, r, debug)
		http.ServeFileFS(w, r, fsys, name)
	})
}

func hasDotSegment(name string) bool {
	for _, seg := range strings.Split(name, "/") {
		if strings.HasPrefix(seg, ".") && seg != ".well-known" {
			return true
		}
	}
	return false
}

func setCache(w http.ResponseWriter, r *http.Request, debug bool) {
	switch {
	case r.URL.Query().Has("v"):
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	case debug:
		w.Header().Set("Cache-Control", "no-cache")
	default:
		w.Header().Set("Cache-Control", "public, max-age=3600")
	}
}

// Routes returns the registered routes sorted by path.
func (a *App) Routes() []*Route {
	out := append([]*Route(nil), a.routes...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// URL builds the path of a named route: app.URL("user.show", "id", 5).
func (a *App) URL(name string, params ...any) string {
	for _, r := range a.routes {
		if r.name != name {
			continue
		}
		p := r.Path
		for i := 0; i+1 < len(params); i += 2 {
			key := fmt.Sprint(params[i])
			val := fmt.Sprint(params[i+1])
			parts := strings.Split(val, "/") // {path...} takes several segments
			for i := range parts {
				parts[i] = url.PathEscape(parts[i])
			}
			p = strings.Replace(p, "{"+key+"...}", strings.Join(parts, "/"), 1)
			p = strings.Replace(p, "{"+key+"}", url.PathEscape(val), 1)
		}
		return strings.TrimSuffix(p, "{$}")
	}
	return "/"
}
