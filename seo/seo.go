// Package seo builds sitemap.xml and robots.txt.
//
//	app.SEO(seo.Options{
//	    Sitemap: func(ctx context.Context, s *seo.Sitemap) error {
//	        posts, _ := model.All[Post](ctx)
//	        for _, p := range posts { s.Add("/blog/"+p.Slug, seo.LastMod(p.UpdatedAt)) }
//	        return nil
//	    },
//	})
//
// Static GET routes without parameters are added automatically, except
// private prefixes (DefaultDisallow) and routes marked with .NoIndex().
package seo

import (
	"context"
	"encoding/xml"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/seip25/bluebird-go/netutil"
)

// DefaultDisallow are excluded from the sitemap and disallowed in robots.txt.
var DefaultDisallow = []string{"/api/", "/admin", "/dashboard", "/login", "/register", "/logout", "/account", "/_bb/", "/password"}

// URL is a sitemap entry.
type URL struct {
	Loc        string
	LastMod    time.Time
	ChangeFreq string
	Priority   float64
	Alternates map[string]string // lang → absolute URL (hreflang)
}

// Option configures an entry.
type Option func(*URL)

// LastMod sets lastmod.
func LastMod(t time.Time) Option { return func(u *URL) { u.LastMod = t } }

// ChangeFreq sets changefreq (daily, weekly…).
func ChangeFreq(f string) Option { return func(u *URL) { u.ChangeFreq = f } }

// Priority sets priority (0.0–1.0).
func Priority(p float64) Option { return func(u *URL) { u.Priority = p } }

// Alternate adds an hreflang alternate.
func Alternate(lang, href string) Option {
	return func(u *URL) {
		if u.Alternates == nil {
			u.Alternates = map[string]string{}
		}
		u.Alternates[lang] = href
	}
}

// Sitemap collects URLs.
type Sitemap struct {
	Base string
	URLs []URL
	seen map[string]bool
}

// NewSitemap creates a sitemap for base ("https://example.com").
func NewSitemap(base string) *Sitemap {
	return &Sitemap{Base: strings.TrimRight(base, "/"), seen: map[string]bool{}}
}

// Add adds a path or absolute URL (duplicates are ignored).
func (s *Sitemap) Add(path string, opts ...Option) {
	loc := path
	if !strings.HasPrefix(path, "http://") && !strings.HasPrefix(path, "https://") {
		if !strings.HasPrefix(path, "/") {
			path = "/" + path
		}
		loc = s.Base + path
	}
	if s.seen == nil {
		s.seen = map[string]bool{}
	}
	if s.seen[loc] {
		return
	}
	s.seen[loc] = true
	u := URL{Loc: loc}
	for _, o := range opts {
		o(&u)
	}
	s.URLs = append(s.URLs, u)
}

// AddLocalized adds path for each language as /<lang><path> with hreflang
// alternates. The first language is also the "x-default" one.
func (s *Sitemap) AddLocalized(path string, langs []string, opts ...Option) {
	if path == "/" {
		path = ""
	} else if path != "" && !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	alts := map[string]string{}
	for i, l := range langs {
		alts[l] = s.Base + "/" + l + path
		if i == 0 && len(langs) > 1 {
			alts["x-default"] = alts[l]
		}
	}
	for _, l := range langs {
		o := append([]Option{}, opts...)
		for lang, href := range alts {
			o = append(o, Alternate(lang, href))
		}
		s.Add("/"+l+path, o...)
	}
}

// XML renders the sitemap.
func (s *Sitemap) XML() []byte { return urlset(s.URLs) }

// MaxURLs is the limit of a sitemap file; the search engines refuse longer ones.
const MaxURLs = 50000

// Pages is the number of files that the sitemap needs.
func (s *Sitemap) Pages() int { return max(1, (len(s.URLs)+MaxURLs-1)/MaxURLs) }

// PageXML renders the file n (from 1) of a long sitemap, nil if there is none.
func (s *Sitemap) PageXML(n int) []byte {
	if n < 1 || n > s.Pages() {
		return nil
	}
	return urlset(s.URLs[(n-1)*MaxURLs : min(n*MaxURLs, len(s.URLs))])
}

// IndexXML lists the files of a long sitemap, served at self?page=N.
func (s *Sitemap) IndexXML(self string) []byte {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n" + `<sitemapindex xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">` + "\n")
	for n := range s.Pages() {
		fmt.Fprintf(&b, "  <sitemap><loc>%s?page=%d</loc></sitemap>\n", esc(self), n+1)
	}
	b.WriteString("</sitemapindex>\n")
	return []byte(b.String())
}

func urlset(urls []URL) []byte {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	b.WriteString(`<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9" xmlns:xhtml="http://www.w3.org/1999/xhtml">` + "\n")
	for _, u := range urls {
		b.WriteString("  <url>\n    <loc>" + esc(u.Loc) + "</loc>\n")
		if !u.LastMod.IsZero() {
			b.WriteString("    <lastmod>" + u.LastMod.UTC().Format("2006-01-02") + "</lastmod>\n")
		}
		if u.ChangeFreq != "" {
			b.WriteString("    <changefreq>" + esc(u.ChangeFreq) + "</changefreq>\n")
		}
		if u.Priority > 0 {
			b.WriteString(fmt.Sprintf("    <priority>%.1f</priority>\n", u.Priority))
		}
		for _, lang := range slices.Sorted(maps.Keys(u.Alternates)) { // same output every time
			href := u.Alternates[lang]
			b.WriteString(`    <xhtml:link rel="alternate" hreflang="` + esc(lang) + `" href="` + esc(href) + `"/>` + "\n")
		}
		b.WriteString("  </url>\n")
	}
	b.WriteString("</urlset>\n")
	return []byte(b.String())
}

func esc(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

// Robots builds robots.txt.
type Robots struct {
	Allow    []string
	Disallow []string
	Sitemap  string
	Extra    string
}

// Text renders robots.txt.
func (r Robots) Text() string {
	var b strings.Builder
	b.WriteString("User-agent: *\n")
	for _, a := range r.Allow {
		b.WriteString("Allow: " + a + "\n")
	}
	for _, d := range r.Disallow {
		b.WriteString("Disallow: " + d + "\n")
	}
	if r.Sitemap != "" {
		b.WriteString("\nSitemap: " + r.Sitemap + "\n")
	}
	if r.Extra != "" {
		b.WriteString("\n" + r.Extra + "\n")
	}
	return b.String()
}

// Options for App.SEO.
type Options struct {
	Disallow []string // added to DefaultDisallow
	Allow    []string
	Exclude  []string                                    // paths not added automatically to the sitemap
	Sitemap  func(ctx context.Context, s *Sitemap) error // dynamic URLs
	NoAuto   bool                                        // do not add static routes automatically
}

// IsPrivate reports whether path is, or is inside, one of the prefixes:
// "/admin" matches /admin and /admin/users, but not /administracion. Use
// "/admin*" to match any path that starts with it.
func IsPrivate(path string, prefixes []string) bool {
	for _, p := range prefixes {
		if netutil.PathHasPrefix(path, p) {
			return true
		}
	}
	return false
}

// RobotsRules returns the robots.txt rules for the same prefixes as IsPrivate
// ("Disallow: /admin" alone would also hide /administracion from Google).
func RobotsRules(prefixes []string) []string {
	var out []string
	for _, p := range prefixes {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if strings.ContainsAny(p, "*$") || strings.HasSuffix(p, "/") {
			out = append(out, p)
			continue
		}
		out = append(out, p+"$", p+"/", p+"?")
	}
	return out
}
