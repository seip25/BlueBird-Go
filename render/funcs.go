package render

import (
	"encoding/json"
	"fmt"
	"html/template"
	"math"
	"reflect"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // timezones work on any OS (Windows desktop builds)
	"unicode"
	"unicode/utf8"

	"github.com/seip25/bluebird-go/config"
)

func (e *Engine) funcs() template.FuncMap {
	f := template.FuncMap{
		"asset": e.AssetURL,
		"style": func(p string) template.HTML {
			return template.HTML(`<link rel="stylesheet" href="` + template.HTMLEscapeString(e.AssetURL(p)) + `">`)
		},
		"script": func(p string) template.HTML {
			return template.HTML(`<script src="` + template.HTMLEscapeString(e.AssetURL(p)) + `"` + nonceMark + ` defer></script>`)
		},
		"bluebird": func() template.HTML {
			return template.HTML(`<script src="` + FrameworkAsset("bluebird.js") + `"` + nonceMark + `></script>`)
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
		"pageWindow": func(cur, total any) []int { return pageWindow(int(toI(cur)), int(toI(total))) }, // 0 = gap
		"upper":      strings.ToUpper,
		"lower":      strings.ToLower,
		"title":      titleCase,
		"trim":       strings.TrimSpace,
		"replace":    func(s, old, new string) string { return strings.ReplaceAll(s, old, new) },
		"contains":   strings.Contains,
		"hasPrefix":  strings.HasPrefix,
		"hasSuffix":  strings.HasSuffix,
		"split":      strings.Split,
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
		"date":        formatDate,
		"deref":       deref,
		"formatNum":   formatNum,
		"formatMoney": formatMoney,
		"int":         func(v any) int { return int(toI(v)) },
		"int64":       toI,
		"float":       toF,
		"numEq":       func(a, b any) bool { c, ok := cmpNum(a, b); return ok && c == 0 },
		"numNe":       func(a, b any) bool { c, ok := cmpNum(a, b); return ok && c != 0 },
		"numLt":       func(a, b any) bool { c, ok := cmpNum(a, b); return ok && c < 0 },
		"numLe":       func(a, b any) bool { c, ok := cmpNum(a, b); return ok && c <= 0 },
		"numGt":       func(a, b any) bool { c, ok := cmpNum(a, b); return ok && c > 0 },
		"numGe":       func(a, b any) bool { c, ok := cmpNum(a, b); return ok && c >= 0 },
		"now":         time.Now,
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
		"xrender": func(name string, data any) (template.HTML, error) {
			return "", fmt.Errorf("render: xrender %q called outside compiled template", name)
		},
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
	// plus shadcn/ui semantic design tokens so play mode matches compiled CSS.
	return template.HTML(`<script src="` + FrameworkAsset("tailwind.js") + `"` + nonceMark + `></script>` +
		`<style type="text/tailwindcss">` +
		`@custom-variant dark (&:where(.dark, .dark *));` +
		`:root{--background:#ffffff;--foreground:#09090b;--card:#ffffff;--card-foreground:#09090b;--popover:#ffffff;--popover-foreground:#09090b;--primary:#18181b;--primary-foreground:#fafafa;--secondary:#f4f4f5;--secondary-foreground:#18181b;--muted:#f4f4f5;--muted-foreground:#71717a;--accent:#f4f4f5;--accent-foreground:#18181b;--destructive:#dc2626;--destructive-foreground:#fafafa;--border:#e4e4e7;--input:#e4e4e7;--ring:#18181b;--radius:0.625rem}` +
		`.dark{--background:#09090b;--foreground:#fafafa;--card:#0c0c0f;--card-foreground:#fafafa;--popover:#0c0c0f;--popover-foreground:#fafafa;--primary:#fafafa;--primary-foreground:#18181b;--secondary:#27272a;--secondary-foreground:#fafafa;--muted:#27272a;--muted-foreground:#a1a1aa;--accent:#27272a;--accent-foreground:#fafafa;--destructive:#ef4444;--destructive-foreground:#fafafa;--border:#27272a;--input:#27272a;--ring:#d4d4d8}` +
		`@theme inline{--color-background:var(--background);--color-foreground:var(--foreground);--color-card:var(--card);--color-card-foreground:var(--card-foreground);--color-popover:var(--popover);--color-popover-foreground:var(--popover-foreground);--color-primary:var(--primary);--color-primary-foreground:var(--primary-foreground);--color-secondary:var(--secondary);--color-secondary-foreground:var(--secondary-foreground);--color-muted:var(--muted);--color-muted-foreground:var(--muted-foreground);--color-accent:var(--accent);--color-accent-foreground:var(--accent-foreground);--color-destructive:var(--destructive);--color-destructive-foreground:var(--destructive-foreground);--color-border:var(--border);--color-input:var(--input);--color-ring:var(--ring)}` +
		`</style>`)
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
	if _, i, isInt, ok := extractNum(v); ok {
		if isInt {
			return i
		}
		f, _, _, _ := extractNum(v)
		return int64(f)
	}
	return 0
}

func toF(v any) float64 {
	if f, i, isInt, ok := extractNum(v); ok {
		if isInt {
			return float64(i)
		}
		return f
	}
	return 0
}

func extractNum(v any) (f float64, i int64, isInt bool, ok bool) {
	if v == nil {
		return 0, 0, false, false
	}
	rv := reflect.ValueOf(v)
	for rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return 0, 0, false, false
		}
		rv = rv.Elem()
	}
	switch rv.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n := rv.Int()
		return float64(n), n, true, true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		u := rv.Uint()
		return float64(u), int64(u), u <= math.MaxInt64, true
	case reflect.Float32, reflect.Float64:
		return rv.Float(), 0, false, true
	case reflect.String:
		s := strings.TrimSpace(rv.String())
		if s == "" {
			return 0, 0, false, false
		}
		if n, err := strconv.ParseInt(s, 10, 64); err == nil {
			return float64(n), n, true, true
		}
		norm := s
		if strings.Count(norm, ",") == 1 && !strings.Contains(norm, ".") {
			norm = strings.Replace(norm, ",", ".", 1)
		}
		if fl, err := strconv.ParseFloat(norm, 64); err == nil {
			return fl, 0, false, true
		}
	}
	return 0, 0, false, false
}

func cmpNum(a, b any) (int, bool) {
	af, ai, aInt, aOk := extractNum(a)
	bf, bi, bInt, bOk := extractNum(b)
	if !aOk || !bOk {
		return 0, false
	}
	if aInt && bInt {
		switch {
		case ai < bi:
			return -1, true
		case ai > bi:
			return 1, true
		default:
			return 0, true
		}
	}
	if math.IsNaN(af) || math.IsNaN(bf) {
		return 0, false
	}
	switch {
	case af < bf:
		return -1, true
	case af > bf:
		return 1, true
	default:
		return 0, true
	}
}

func numberSeparators() (thousand, decimal string) {
	switch strings.ToLower(strings.TrimSpace(config.Get("NUMBER_FORMAT"))) {
	case "us", "en":
		return ",", "."
	default:
		return ".", ","
	}
}

// formatNum formats integers or decimals using local separators (default "1.234,56").
// An optional precision sets decimal digits (default 0 for ints, 2 for floats).
func formatNum(v any, decimals ...int) string {
	f, i, isInt, ok := extractNum(v)
	if !ok {
		return ""
	}
	prec := 2
	if len(decimals) > 0 {
		prec = max(0, decimals[0])
	} else if isInt {
		prec = 0
	}
	neg, formatted := formatAbsNum(f, i, isInt, prec)
	if formatted == "" {
		return ""
	}
	if neg {
		return "-" + formatted
	}
	return formatted
}

// formatMoney formats v as currency using APP_CURRENCY (default "$") and local
// separators ("$1.234,56" or "-$1.234,56"). Optional arg overrides the symbol.
func formatMoney(v any, currency ...string) string {
	f, i, isInt, ok := extractNum(v)
	if !ok {
		return ""
	}
	neg, formatted := formatAbsNum(f, i, isInt, 2)
	if formatted == "" {
		return ""
	}
	sym := config.Get("APP_CURRENCY", "$")
	if len(currency) > 0 {
		sym = currency[0]
	}
	if sym != "" {
		if r, _ := utf8.DecodeLastRuneInString(sym); unicode.IsLetter(r) {
			sym += " "
		}
	}
	if neg {
		return "-" + sym + formatted
	}
	return sym + formatted
}

func formatAbsNum(f float64, i int64, isInt bool, prec int) (neg bool, out string) {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return false, ""
	}
	thousand, decimal := numberSeparators()
	var intPart, fracPart string
	if isInt && prec == 0 {
		var u uint64
		if i < 0 {
			neg = true
			u = uint64(-i)
		} else {
			u = uint64(i)
		}
		intPart = strconv.FormatUint(u, 10)
	} else {
		val := f
		if isInt {
			val = float64(i)
		}
		neg = val < 0
		s := strconv.FormatFloat(math.Abs(val), 'f', prec, 64)
		intPart, fracPart, _ = strings.Cut(s, ".")
		if isAllZero(intPart) && isAllZero(fracPart) {
			neg = false
		}
	}
	grouped := insertThousands(intPart, thousand)
	if fracPart != "" {
		return neg, grouped + decimal + fracPart
	}
	return neg, grouped
}

func isAllZero(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] != '0' {
			return false
		}
	}
	return true
}

func insertThousands(digits, sep string) string {
	n := len(digits)
	if n <= 3 || sep == "" {
		return digits
	}
	var b strings.Builder
	b.Grow(n + (n-1)/3*len(sep))
	rem := n % 3
	if rem > 0 {
		b.WriteString(digits[:rem])
	}
	for i := rem; i < n; i += 3 {
		if b.Len() > 0 {
			b.WriteString(sep)
		}
		b.WriteString(digits[i : i+3])
	}
	return b.String()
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

// deref returns what a pointer points to, and "" for nil: the value of a
// nullable field in a form is {{ deref .item.Note }}.
func deref(v any) any {
	rv := reflect.ValueOf(v)
	for rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return ""
		}
		rv = rv.Elem()
	}
	if !rv.IsValid() {
		return ""
	}
	return rv.Interface()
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
	if config.Get("APP_TIMEZONE") != "" {
		t = t.In(config.Location())
	}
	return t.Format(layout)
}
