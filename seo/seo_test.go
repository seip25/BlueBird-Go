package seo

import (
	"encoding/xml"
	"strings"
	"testing"
	"time"
)

func TestSitemapAddLocalizedAndXML(t *testing.T) {
	sm := NewSitemap("https://example.com/")
	mod := time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC)

	sm.Add("about", LastMod(mod), ChangeFreq("weekly"), Priority(0.8), Alternate("es", "https://example.com/es/about"))
	sm.Add("/about") // duplicate ignored
	sm.Add("https://example.com/blog?a=1&b=2<3")

	if len(sm.URLs) != 2 {
		t.Fatalf("expected 2 deduplicated URLs, got %d", len(sm.URLs))
	}

	sm.AddLocalized("/pricing", []string{"es", "en"}, Priority(0.9))
	if len(sm.URLs) != 4 {
		t.Fatalf("expected 4 URLs after AddLocalized, got %d", len(sm.URLs))
	}

	raw := sm.XML()
	var parsed struct {
		XMLName xml.Name `xml:"urlset"`
		URLs    []struct {
			Loc        string  `xml:"loc"`
			LastMod    string  `xml:"lastmod"`
			ChangeFreq string  `xml:"changefreq"`
			Priority   float64 `xml:"priority"`
		} `xml:"url"`
	}
	if err := xml.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("invalid XML: %v\n%s", err, raw)
	}
	if len(parsed.URLs) != 4 {
		t.Fatalf("parsed %d URLs, want 4", len(parsed.URLs))
	}
	if parsed.URLs[0].Loc != "https://example.com/about" || parsed.URLs[0].LastMod != "2026-05-10" || parsed.URLs[0].ChangeFreq != "weekly" {
		t.Fatalf("unexpected first URL: %+v", parsed.URLs[0])
	}
	s := string(raw)
	if !strings.Contains(s, "a=1&amp;b=2&lt;3") {
		t.Fatalf("expected XML-escaped query chars in:\n%s", s)
	}
	if !strings.Contains(s, `hreflang="en" href="https://example.com/en/pricing"`) {
		t.Fatalf("expected hreflang alternate in:\n%s", s)
	}
}

func TestRobotsAndIsPrivate(t *testing.T) {
	txt := Robots{
		Allow:    []string{"/"},
		Disallow: []string{"/admin", "/api/"},
		Sitemap:  "https://example.com/sitemap.xml",
		Extra:    "Crawl-delay: 5",
	}.Text()

	for _, want := range []string{
		"User-agent: *",
		"Allow: /",
		"Disallow: /admin",
		"Disallow: /api/",
		"Sitemap: https://example.com/sitemap.xml",
		"Crawl-delay: 5",
	} {
		if !strings.Contains(txt, want) {
			t.Fatalf("robots.txt missing %q:\n%s", want, txt)
		}
	}

	prefixes := []string{"/admin", "/api/*", "/dashboard"}
	if !IsPrivate("/admin", prefixes) || !IsPrivate("/admin/users", prefixes) {
		t.Fatal("expected /admin and /admin/users to be private")
	}
	if !IsPrivate("/api", prefixes) || !IsPrivate("/api/v1/items", prefixes) {
		t.Fatal("expected /api* to match /api and /api/v1/items")
	}
	if IsPrivate("/about", prefixes) {
		t.Fatal("expected /about to be public")
	}
}

func TestPrivatePrefixesAreWholeSegments(t *testing.T) {
	private := []string{"/admin"}
	for path, want := range map[string]bool{"/admin": true, "/admin/users": true, "/administracion": false} {
		if IsPrivate(path, private) != want {
			t.Errorf("IsPrivate(%s) != %v", path, want)
		}
	}
	if got := strings.Join(RobotsRules([]string{"/admin", "/x/", "/y*", " "}), " "); got != "/admin$ /admin/ /admin? /x/ /y*" {
		t.Error(got)
	}
	var s Sitemap // the zero value works
	s.AddLocalized("blog", []string{"es", "en"})
	if xml := string(s.XML()); !strings.Contains(xml, "<loc>/es/blog</loc>") || !strings.Contains(xml, `hreflang="x-default" href="/es/blog"`) {
		t.Error(xml)
	}
}
