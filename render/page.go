package render

import (
	"encoding/json"
	"html/template"
	"net/http"
	"strings"

	"github.com/seip25/bluebird-go/config"
	"github.com/seip25/bluebird-go/i18n"
)

// Meta is an extra <meta> tag.
type Meta struct {
	Name     string
	Property string
	Content  string
}

// Page holds the SEO/head data of a render. Templates read it as .Page.
type Page struct {
	Title       string
	FullTitle   string
	Description string
	Keywords    string
	Author      string
	Image       string
	Canonical   string
	Robots      string
	OGType      string
	SiteName    string
	URL         string
	Lang        string
	Icon        string
	ThemeColor  string
	Theme       string
	Meta        []Meta
	JSONLD      template.HTML
	Styles      []string
	Scripts     []string
	Head        template.HTML
	BodyClass   string
	Layout      string
	Status      int

	jsonld    []any
	canonical bool
	noLayout  bool
	partial   bool
	private   bool // rendered for a logged-in user
}

// Option configures a render.
type Option func(*Page)

// Title sets the page title (an i18n key is translated automatically).
func Title(s string) Option { return func(p *Page) { p.Title = s } }

// Description sets the meta description (i18n key allowed).
func Description(s string) Option { return func(p *Page) { p.Description = s } }

// Keywords sets meta keywords.
func Keywords(s string) Option { return func(p *Page) { p.Keywords = s } }

// Author sets meta author.
func Author(s string) Option { return func(p *Page) { p.Author = s } }

// Image sets og:image / twitter:image (path in public/ or absolute URL).
func Image(s string) Option { return func(p *Page) { p.Image = s } }

// Canonical sets the canonical URL ("" = APP_URL + current path).
func Canonical(url string) Option {
	return func(p *Page) { p.canonical = true; p.Canonical = url }
}

// Robots sets the robots meta ("noindex, nofollow").
func Robots(s string) Option { return func(p *Page) { p.Robots = s } }

// NoIndex is Robots("noindex, nofollow").
func NoIndex() Option { return Robots("noindex, nofollow") }

// OGType sets og:type (default website).
func OGType(s string) Option { return func(p *Page) { p.OGType = s } }

// JSONLD adds a JSON-LD object (map/struct/raw JSON string). Can be repeated.
func JSONLD(v any) Option { return func(p *Page) { p.jsonld = append(p.jsonld, v) } }

// AddMeta adds <meta name|property="…" content="…">. Keys starting with og:,
// article: or fb: use property.
func AddMeta(name, content string) Option {
	return func(p *Page) {
		m := Meta{Content: content}
		if strings.HasPrefix(name, "og:") || strings.HasPrefix(name, "article:") || strings.HasPrefix(name, "fb:") {
			m.Property = name
		} else {
			m.Name = name
		}
		p.Meta = append(p.Meta, m)
	}
}

// Style adds stylesheets (paths in public/ or URLs) to the head.
func Style(paths ...string) Option { return func(p *Page) { p.Styles = append(p.Styles, paths...) } }

// Script adds deferred scripts to the head.
func Script(paths ...string) Option { return func(p *Page) { p.Scripts = append(p.Scripts, paths...) } }

// Head adds trusted raw HTML to the head.
func Head(html string) Option { return func(p *Page) { p.Head += template.HTML(html) } }

// BodyClass sets the class of <body>.
func BodyClass(s string) Option { return func(p *Page) { p.BodyClass = s } }

// Layout picks a layout (layouts/<name>.html).
func Layout(name string) Option {
	return func(p *Page) {
		if name == "" || name == "none" {
			p.noLayout = true
			return
		}
		p.Layout = name
	}
}

// NoLayout renders the page alone (fragments, htmx-like swaps).
func NoLayout() Option { return func(p *Page) { p.noLayout = true } }

// Status sets the HTTP status.
func Status(code int) Option { return func(p *Page) { p.Status = code } }

// ThemeColor sets <meta name="theme-color">.
func ThemeColor(c string) Option { return func(p *Page) { p.ThemeColor = c } }

// Theme sets the default initial theme ("dark", "light", or "system")
// used before localStorage overrides it (default APP_THEME or "system").
func Theme(t string) Option { return func(p *Page) { p.Theme = t } }

// Icon sets the favicon (default favicon.ico / favicon.svg if present).
func Icon(path string) Option { return func(p *Page) { p.Icon = path } }

func newPage(r *http.Request, view View) *Page {
	p := &Page{OGType: "website"}
	if l, ok := view["Lang"].(string); ok {
		p.Lang = l
	}
	if p.Lang == "" {
		p.Lang = i18n.Default()
	}
	if r != nil {
		p.URL = config.AppURL() + r.URL.Path
		if config.AppURL() == "" {
			scheme := "http"
			if r.TLS != nil {
				scheme = "https"
			}
			p.URL = scheme + "://" + r.Host + r.URL.Path
		}
	}
	return p
}

func (p *Page) finalize(view View, e *Engine) {
	tr := func(s string) string {
		if s == "" {
			return s
		}
		if t, ok := i18n.Lookup(p.Lang, s); ok {
			return t
		}
		return s
	}
	if p.Title == "" {
		if t, ok := view["title"].(string); ok {
			p.Title = t
		}
	}
	p.Title = tr(p.Title)
	if p.Description == "" {
		if d, ok := view["description"].(string); ok {
			p.Description = d
		} else {
			p.Description = config.Get("APP_DESCRIPTION")
		}
	}
	p.Description = tr(p.Description)
	if p.Keywords == "" {
		p.Keywords = config.Get("APP_KEYWORDS")
	}
	if p.Author == "" {
		p.Author = config.Get("APP_AUTHOR")
	}
	if p.Image == "" {
		p.Image = config.Get("OG_IMAGE")
	}
	if p.Image != "" && !strings.HasPrefix(p.Image, "http") {
		p.Image = config.AppURL() + e.AssetURL(p.Image)
	}
	p.SiteName = config.Get("APP_TITLE", config.AppName())
	p.FullTitle = formatTitle(p.Title, p.SiteName)
	if p.canonical && p.Canonical == "" {
		p.Canonical = p.URL
	}
	if p.Icon == "" {
		if cfgIcon := config.Get("APP_ICON"); cfgIcon != "" {
			p.Icon = cfgIcon
		} else if e != nil && e.cfg.Public != nil {
			for _, candidate := range []string{"favicon.ico", "favicon.svg", "favicon.png"} {
				if f, err := e.cfg.Public.Open(candidate); err == nil {
					_ = f.Close()
					p.Icon = candidate
					break
				}
			}
		} else {
			p.Icon = "favicon.ico"
		}
	}
	if p.Theme == "" {
		p.Theme = config.Get("APP_THEME", "system")
	}
	switch strings.ToLower(strings.TrimSpace(p.Theme)) {
	case "dark":
		p.Theme = "dark"
	case "light":
		p.Theme = "light"
	default:
		p.Theme = "system"
	}
	if p.Icon != "" {
		p.Icon = e.AssetURL(p.Icon)
	}
	for i, s := range p.Styles {
		p.Styles[i] = e.AssetURL(s)
	}
	for i, s := range p.Scripts {
		p.Scripts[i] = e.AssetURL(s)
	}
	var tags []string
	for _, v := range p.jsonld {
		var raw []byte
		switch x := v.(type) {
		case string:
			// Re-encode so the content is validated and HTML-escaped.
			var anyv any
			if json.Unmarshal([]byte(x), &anyv) != nil {
				continue
			}
			raw, _ = json.Marshal(anyv)
		default:
			var err error
			if raw, err = json.Marshal(x); err != nil {
				continue
			}
		}
		// json.Marshal escapes <, > and & so "</script>" cannot break out.
		tags = append(tags, `<script type="application/ld+json" data-bb-head>`+string(raw)+`</script>`)
	}
	p.JSONLD = template.HTML(strings.Join(tags, ""))
}

func formatTitle(title, project string) string {
	if title == "" {
		return project
	}
	if project == "" || title == project || strings.Contains(title, project) {
		return title
	}
	tpl := config.Get("TITLE_TEMPLATE", "{title} - {project}")
	return strings.NewReplacer("{title}", title, "{project}", project).Replace(tpl)
}
