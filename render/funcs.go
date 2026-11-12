package render

import (
	"encoding/json"
	"fmt"
	"html/template"
	"reflect"
	"strings"
	"time"
	_ "time/tzdata" // timezones work on any OS (Windows desktop builds)
	"unicode"

	"github.com/seip25/bluebird-go/config"
)

func (e *Engine) funcs() template.FuncMap {
	f := template.FuncMap{
		"asset": e.AssetURL,
		"style": func(p string) template.HTML {
			return template.HTML(`<link rel="stylesheet" href="` + template.HTMLEscapeString(e.AssetURL(p)) + `">`)
		},
		"script": func(p string) template.HTML {
			return template.HTML(`<script src="` + template.HTMLEscapeString(e.AssetURL(p)) + `" defer></script>`)
		},
		"bluebird": func() template.HTML {
			return template.HTML(`<script src="` + FrameworkAsset("bluebird.js") + `"></script>`)
		},
		"tailwind": e.tailwind,
		"json": func(v any) template.JS {
			b, _ := json.Marshal(v) // escapes <, >, &, U+2028/9
			return template.JS(b)
		},
		"jsonAttr": func(v any) string { b, _ := json.Marshal(v); return string(b) },
		"safe":     func(s string) template.HTML { return template.HTML(s) },
		"safeURL":  func(s string) template.URL { return template.URL(s) },
		"safeAttr": func(s string) template.HTMLAttr { return template.HTMLAttr(s) },
		"safeJS":   func(s string) template.JS { return template.JS(s) },
		"dict":     dict,
		"list":     func(v ...any) []any { return v },
		"add":      func(a, b any) int64 { return toI(a) + toI(b) },
		"sub":      func(a, b any) int64 { return toI(a) - toI(b) },
		"mul":      func(a, b any) int64 { return toI(a) * toI(b) },
		"div": func(a, b any) int64 {
			if toI(b) == 0 {
				return 0
			}
			return toI(a) / toI(b)
		},
		"mod": func(a, b any) int64 {
			if toI(b) == 0 {
				return 0
			}
			return toI(a) % toI(b)
		},
		"seq": func(n any) []int {
			out := make([]int, max(0, int(toI(n))))
			for i := range out {
				out[i] = i + 1
			}
			return out
		},
		"upper":     strings.ToUpper,
		"lower":     strings.ToLower,
		"title":     titleCase,
		"trim":      strings.TrimSpace,
		"replace":   func(s, old, new string) string { return strings.ReplaceAll(s, old, new) },
		"contains":  strings.Contains,
		"hasPrefix": strings.HasPrefix,
		"hasSuffix": strings.HasSuffix,
		"split":     strings.Split,
		"join": func(sep string, v any) string {
			rv := reflect.ValueOf(v)
			if rv.Kind() != reflect.Slice {
				return fmt.Sprint(v)
			}
			parts := make([]string, rv.Len())
			for i := range parts {
				parts[i] = fmt.Sprint(rv.Index(i).Interface())
			}
			return strings.Join(parts, sep)
		},
		"truncate": func(n int, s string) string {
			r := []rune(s)
			if len(r) <= n {
				return s
			}
			return strings.TrimSpace(string(r[:n])) + "…"
		},
		"default": func(def, v any) any {
			if v == nil || reflect.ValueOf(v).IsZero() {
				return def
			}
			return v
		},
		"nl2br": func(s string) template.HTML {
			return template.HTML(strings.ReplaceAll(template.HTMLEscapeString(s), "\n", "<br>"))
		},
		"date": formatDate,
		"now":  time.Now,
		"initials": func(s string) string {
			var b strings.Builder
			for _, w := range strings.Fields(s) {
				for _, r := range w {
					b.WriteRune(unicode.ToUpper(r))
					break
				}
				if b.Len() >= 2 {
					break
				}
			}
			return b.String()
		},
		"config":    func(key string) string { return publicConfig(key) },
		"appName":   func() string { return config.Get("APP_TITLE", config.AppName()) },
		"datatable": datatable,
		"carousel":  carousel,
	}
	for k, v := range e.cfg.Funcs {
		f[k] = v
	}
	return f
}

// publicConfig exposes only non-secret settings to templates.
func publicConfig(key string) string {
	k := strings.ToUpper(key)
	for _, bad := range []string{"KEY", "SECRET", "PASSWORD", "TOKEN", "DATABASE_URL", "DSN"} {
		if strings.Contains(k, bad) {
			return ""
		}
	}
	return config.Get(k)
}

func (e *Engine) tailwind() template.HTML {
	mode := strings.ToLower(config.Get("TAILWIND_MODE", "auto"))
	compiled := config.Get("TAILWIND_CSS", "css/app.css")
	hasCompiled := false
	if e.cfg.Public != nil {
		if f, err := e.cfg.Public.Open(compiled); err == nil {
			f.Close()
			hasCompiled = true
		}
	}
	if mode == "build" || (mode == "auto" && !e.cfg.Debug && hasCompiled) {
		if hasCompiled {
			return template.HTML(`<link rel="stylesheet" href="` + template.HTMLEscapeString(e.AssetURL(compiled)) + `">`)
		}
	}
	// Browser runtime (development / no build step). Class-based dark mode
	// so the theme toggle works.
	return template.HTML(`<script src="` + FrameworkAsset("tailwind.js") + `"></script>` +
		`<style type="text/tailwindcss">@custom-variant dark (&:where(.dark, .dark *));</style>`)
}

// FrameworkAssetVersion is set by the app to the content hash of the
// embedded framework assets.
var FrameworkAssetVersion = func(name string) string { return "" }

// FrameworkAsset returns the URL of an embedded framework asset (/_bb/<name>).
func FrameworkAsset(name string) string {
	u := "/_bb/" + name
	if v := FrameworkAssetVersion(name); v != "" {
		u += "?v=" + v
	}
	return u
}

func dict(values ...any) (map[string]any, error) {
	if len(values)%2 != 0 {
		return nil, fmt.Errorf("dict: odd number of arguments")
	}
	m := make(map[string]any, len(values)/2)
	for i := 0; i < len(values); i += 2 {
		k, ok := values[i].(string)
		if !ok {
			return nil, fmt.Errorf("dict: key %v is not a string", values[i])
		}
		m[k] = values[i+1]
	}
	return m, nil
}

func toI(v any) int64 {
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return rv.Int()
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return int64(rv.Uint())
	case reflect.Float32, reflect.Float64:
		return int64(rv.Float())
	case reflect.String:
		var n int64
		fmt.Sscan(rv.String(), &n)
		return n
	}
	return 0
}

func titleCase(s string) string {
	words := strings.Fields(strings.ReplaceAll(s, "_", " "))
	for i, w := range words {
		r := []rune(w)
		r[0] = unicode.ToUpper(r[0])
		words[i] = string(r)
	}
	return strings.Join(words, " ")
}

// formatDate formats a time (or RFC3339/SQL string) in APP_TIMEZONE:
// {{ date "02/01/2006 15:04" .CreatedAt }}.
func formatDate(layout string, v any) string {
	var t time.Time
	switch x := v.(type) {
	case time.Time:
		t = x
	case *time.Time:
		if x == nil {
			return ""
		}
		t = *x
	case string:
		for _, l := range []string{time.RFC3339Nano, "2006-01-02 15:04:05", "2006-01-02"} {
			if p, err := time.Parse(l, x); err == nil {
				t = p
				break
			}
		}
	}
	if t.IsZero() {
		return ""
	}
	if tz := config.Get("APP_TIMEZONE"); tz != "" {
		if loc, err := time.LoadLocation(tz); err == nil {
			t = t.In(loc)
		}
	}
	return t.Format(layout)
}
