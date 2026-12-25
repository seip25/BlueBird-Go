package bluebird

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"html/template"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"sync"

	"github.com/seip25/bluebird-go/auth"
	"github.com/seip25/bluebird-go/config"
	"github.com/seip25/bluebird-go/csrf"
	"github.com/seip25/bluebird-go/i18n"
	"github.com/seip25/bluebird-go/middleware"
	"github.com/seip25/bluebird-go/render"
)

const (
	reactHeader         = "X-BlueBird-React"
	reactVersionHeader  = "X-BlueBird-Version"
	reactLocationHeader = "X-BlueBird-Location"
)

// ReactHead holds SEO/document head metadata sent on hybrid React navigations.
type ReactHead struct {
	Title       string `json:"title,omitempty"`
	FullTitle   string `json:"fullTitle,omitempty"`
	Description string `json:"description,omitempty"`
	Canonical   string `json:"canonical,omitempty"`
	Robots      string `json:"robots,omitempty"`
	Image       string `json:"image,omitempty"`
	Lang        string `json:"lang,omitempty"`
	Theme       string `json:"theme,omitempty"`
}

// ReactPage is the JSON payload serialized into data-page on initial load and
// returned directly when the client sends X-BlueBird-React: 1.
type ReactPage struct {
	Component string    `json:"component"`
	Props     M         `json:"props"`
	URL       string    `json:"url"`
	Version   string    `json:"version"`
	CSRF      string    `json:"csrf"`
	Head      ReactHead `json:"head"`
}

type viteManifestEntry struct {
	File    string   `json:"file"`
	Src     string   `json:"src"`
	IsEntry bool     `json:"isEntry"`
	CSS     []string `json:"css"`
	Imports []string `json:"imports"`
}

type reactManifestCache struct {
	mu      sync.RWMutex
	loaded  bool
	version string
	js      []string
	css     []string
}

var reactCaches sync.Map // *App -> *reactManifestCache

func (a *App) reactAssets() (version string, jsFiles, cssFiles []string, devURL string) {
	if a.Debug {
		dev := strings.TrimRight(config.Get("VITE_DEV_URL"), "/")
		if dev != "" {
			return "dev", nil, nil, dev
		}
		if v, js, css, ok := a.readViteManifest(); ok {
			return v, js, css, ""
		}
		return "dev", nil, nil, "http://localhost:5173"
	}

	raw, _ := reactCaches.LoadOrStore(a, &reactManifestCache{})
	cache := raw.(*reactManifestCache)
	cache.mu.RLock()
	if cache.loaded {
		v, js, css := cache.version, cache.js, cache.css
		cache.mu.RUnlock()
		return v, js, css, ""
	}
	cache.mu.RUnlock()

	cache.mu.Lock()
	defer cache.mu.Unlock()
	if !cache.loaded {
		if v, js, css, ok := a.readViteManifest(); ok {
			cache.version, cache.js, cache.css = v, js, css
		} else {
			cache.version = Version
		}
		cache.loaded = true
	}
	return cache.version, cache.js, cache.css, ""
}

func (a *App) readViteManifest() (version string, jsFiles, cssFiles []string, ok bool) {
	if a.Public == nil {
		return "", nil, nil, false
	}
	candidates := []string{"build/.vite/manifest.json", "build/manifest.json"}
	var data []byte
	for _, p := range candidates {
		if b, err := fs.ReadFile(a.Public, p); err == nil {
			data = b
			break
		}
	}
	if len(data) == 0 {
		return "", nil, nil, false
	}
	var manifest map[string]viteManifestEntry
	if err := json.Unmarshal(data, &manifest); err != nil {
		return "", nil, nil, false
	}

	sum := sha256.Sum256(data)
	version = hex.EncodeToString(sum[:8])

	// Prefer explicit main entry, otherwise first isEntry chunk.
	preferredKeys := []string{
		"resources/react/main.tsx",
		"resources/react/main.jsx",
		"resources/react/main.ts",
		"resources/react/main.js",
	}
	var entry viteManifestEntry
	found := false
	for _, k := range preferredKeys {
		if e, exists := manifest[k]; exists {
			entry, found = e, true
			break
		}
	}
	if !found {
		for _, e := range manifest {
			if e.IsEntry {
				entry, found = e, true
				break
			}
		}
	}
	if !found {
		return version, nil, nil, true
	}

	seenCSS := map[string]bool{}
	addCSS := func(f string) {
		u := "/build/" + strings.TrimLeft(path.Clean("/"+f), "/")
		if !seenCSS[u] {
			seenCSS[u] = true
			cssFiles = append(cssFiles, u)
		}
	}
	if entry.File != "" {
		jsFiles = append(jsFiles, "/build/"+strings.TrimLeft(path.Clean("/"+entry.File), "/"))
	}
	for _, c := range entry.CSS {
		addCSS(c)
	}
	seenImport := map[string]bool{}
	var follow func(imports []string)
	follow = func(imports []string) { // the imports of an import also have CSS
		for _, imp := range imports {
			dep, exists := manifest[imp]
			if !exists || seenImport[imp] {
				continue
			}
			seenImport[imp] = true
			for _, c := range dep.CSS {
				addCSS(c)
			}
			follow(dep.Imports)
		}
	}
	follow(entry.Imports)
	return version, jsFiles, cssFiles, true
}

// publicIdentity is what the browser gets of the session: not its id nor
// Data, which the cookie keeps encrypted.
func publicIdentity(id *auth.Identity) any {
	if id == nil {
		return nil
	}
	return M{"id": id.ID, "name": id.Name, "email": id.Email, "role": id.Role, "perms": append([]string{}, id.Permissions...)}
}

// IsReact reports whether the request is an internal hybrid React navigation
// sent by the @bluebird client (X-BlueBird-React: 1).
func (c *Ctx) IsReact() bool {
	return c.R.Header.Get(reactHeader) == "1"
}

// React renders a React page component in hybrid (Inertia/Lila) mode:
//   - Initial browser load returns a full HTML5 document with complete SEO/meta
//     tags, <div id="app" data-page="...">, and Vite assets (HMR in dev or
//     embedded /build/* in production).
//   - Internal SPA navigation with header X-BlueBird-React: 1 returns JSON
//     ({component, props, url, version, csrf, head}) and enforces asset version
//     checks (409 Conflict + X-BlueBird-Location on build mismatch).
func (c *Ctx) React(component string, props M, opts ...render.Option) error {
	version, jsFiles, cssFiles, devURL := c.App.reactAssets()

	// Asset version mismatch during SPA navigation triggers a clean full reload.
	if c.IsReact() {
		clientVer := strings.TrimSpace(c.R.Header.Get(reactVersionHeader))
		if clientVer != "" && version != "" && version != "dev" && clientVer != version {
			c.W.Header().Set(reactLocationHeader, c.R.URL.RequestURI())
			c.W.Header().Add("Vary", reactHeader)
			c.W.WriteHeader(http.StatusConflict)
			return nil
		}
	}

	lang := c.Lang()
	p := &render.Page{
		Lang:   lang,
		OGType: "website",
		Theme:  config.Get("APP_THEME", "system"),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(p)
		}
	}
	siteName := config.Get("APP_TITLE", config.AppName())
	if p.Title != "" {
		if tr, ok := i18n.Lookup(lang, p.Title); ok {
			p.Title = tr
		}
	}
	if p.Description == "" {
		p.Description = config.Get("APP_DESCRIPTION")
	} else if tr, ok := i18n.Lookup(lang, p.Description); ok {
		p.Description = tr
	}
	fullTitle := p.Title
	if fullTitle == "" {
		fullTitle = siteName
	} else if siteName != "" && !strings.Contains(fullTitle, siteName) {
		tpl := config.Get("TITLE_TEMPLATE", "{title} - {project}")
		fullTitle = strings.NewReplacer("{title}", fullTitle, "{project}", siteName).Replace(tpl)
	}

	merged := M{}
	for k, v := range props {
		merged[k] = v
	}
	if _, exists := merged["auth"]; !exists {
		merged["auth"] = M{"user": publicIdentity(auth.Current(c.R))}
	}
	if _, exists := merged["flashes"]; !exists {
		merged["flashes"] = FlashesFromContext(c.R.Context())
	}
	if _, exists := merged["lang"]; !exists {
		merged["lang"] = lang
	}
	if _, exists := merged["appName"]; !exists {
		merged["appName"] = siteName
	}

	payload := ReactPage{
		Component: component,
		Props:     merged,
		URL:       c.R.URL.RequestURI(),
		Version:   version,
		CSRF:      csrf.Token(c.R),
		Head: ReactHead{
			Title:       p.Title,
			FullTitle:   fullTitle,
			Description: p.Description,
			Canonical:   p.Canonical,
			Robots:      p.Robots,
			Image:       p.Image,
			Lang:        lang,
			Theme:       p.Theme,
		},
	}

	c.W.Header().Add("Vary", reactHeader)
	if c.IsReact() {
		c.W.Header().Set(reactHeader, "1")
		c.W.Header().Set("Cache-Control", "no-store")
		if p.Status != 0 {
			return c.Status(p.Status).JSON(payload)
		}
		return c.JSON(payload)
	}

	rawJSON, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	status := c.code(http.StatusOK)
	if p.Status != 0 {
		status = p.Status
	}

	entryFile := "resources/react/main.tsx"
	if c.App.FS != nil {
		if _, err := fs.Stat(c.App.FS, "resources/react/main.jsx"); err == nil {
			entryFile = "resources/react/main.jsx"
		}
	}

	var compiledCSS string
	if c.App.Public != nil {
		if _, err := fs.Stat(c.App.Public, "css/app.css"); err == nil {
			compiledCSS = c.App.Views.AssetURL("css/app.css")
		}
	}
	icon := config.Get("APP_ICON")
	if icon == "" && c.App.Public != nil {
		for _, candidate := range []string{"favicon.ico", "favicon.svg", "favicon.png"} {
			if f, err := c.App.Public.Open(candidate); err == nil {
				_ = f.Close()
				icon = candidate
				break
			}
		}
	}
	if icon != "" && c.App.Views != nil {
		icon = c.App.Views.AssetURL(icon)
	}

	var buf bytes.Buffer
	err = reactShellTmpl.Execute(&buf, map[string]any{
		"Page":        payload,
		"DataPage":    string(rawJSON),
		"SiteName":    siteName,
		"CSPNonce":    middleware.CSPNonce(c.R.Context()),
		"DevURL":      devURL,
		"EntryFile":   entryFile,
		"JSFiles":     jsFiles,
		"CSSFiles":    cssFiles,
		"CompiledCSS": compiledCSS,
		"Icon":        icon,
	})
	if err != nil {
		return fmt.Errorf("bluebird: render react shell: %w", err)
	}

	c.W.Header().Set("Content-Type", "text/html; charset=utf-8")
	if cc := c.W.Header().Get("Cache-Control"); auth.Current(c.R) != nil && (cc == "" || strings.Contains(strings.ToLower(cc), "public")) {
		c.W.Header().Set("Cache-Control", "private, no-cache")
	}
	c.W.WriteHeader(status)
	_, err = c.W.Write(buf.Bytes())
	return err
}

var reactShellTmpl = template.Must(template.New("bb-react-shell").Funcs(template.FuncMap{
	"escapeAttr": html.EscapeString,
}).Parse(`<!DOCTYPE html>
<html lang="{{ .Page.Head.Lang }}"{{ if eq .Page.Head.Theme "dark" }} class="dark" data-theme="dark"{{ else if eq .Page.Head.Theme "light" }} data-theme="light"{{ end }}>
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>{{ .Page.Head.FullTitle }}</title>
  {{ with .Page.Head.Description }}<meta name="description" content="{{ . }}">{{ end }}
  {{ with .Page.Head.Robots }}<meta name="robots" content="{{ . }}">{{ end }}
  {{ with .Page.Head.Canonical }}<link rel="canonical" href="{{ . }}">{{ end }}
  <meta name="csrf-token" content="{{ .Page.CSRF }}">
  <meta property="og:title" content="{{ .Page.Head.FullTitle }}">
  {{ with .Page.Head.Description }}<meta property="og:description" content="{{ . }}">{{ end }}
  {{ with .Page.Head.Image }}<meta property="og:image" content="{{ . }}">{{ end }}
  {{ with .Icon }}<link rel="icon" href="{{ . }}">{{ end }}
  <script{{ with .CSPNonce }} nonce="{{ . }}"{{ end }}>try{var d="{{ .Page.Head.Theme }}",t=localStorage.getItem("bb-theme");if(!t){t=d==="dark"||d==="light"?d:(matchMedia("(prefers-color-scheme: dark)").matches?"dark":"light")}if(t==="dark"){document.documentElement.classList.add("dark");document.documentElement.setAttribute("data-theme","dark")}else{document.documentElement.classList.remove("dark");document.documentElement.setAttribute("data-theme","light")}}catch(e){}</script>
  {{ with .CompiledCSS }}<link rel="stylesheet" href="{{ . }}">{{ end }}
  {{ range .CSSFiles }}<link rel="stylesheet" href="{{ . }}">{{ end }}
  {{ if .DevURL }}
  <script type="module"{{ with .CSPNonce }} nonce="{{ . }}"{{ end }}>
    import RefreshRuntime from "{{ .DevURL }}/@react-refresh";
    RefreshRuntime.injectIntoGlobalHook(window);
    window.$RefreshReg$ = () => {};
    window.$RefreshSig$ = () => (type) => type;
    window.__vite_plugin_react_preamble_installed__ = true;
  </script>
  <script type="module" src="{{ .DevURL }}/@vite/client"{{ with .CSPNonce }} nonce="{{ . }}"{{ end }}></script>
  <script type="module" src="{{ .DevURL }}/{{ .EntryFile }}"{{ with .CSPNonce }} nonce="{{ . }}"{{ end }}></script>
  {{ else }}
  {{ range .JSFiles }}<script type="module" src="{{ . }}"{{ with $.CSPNonce }} nonce="{{ . }}"{{ end }}></script>{{ end }}
  {{ end }}
</head>
<body class="min-h-screen bg-background text-foreground antialiased">
  <div id="app" data-page="{{ .DataPage }}"></div>
</body>
</html>
`))
