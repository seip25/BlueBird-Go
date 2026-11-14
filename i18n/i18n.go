// Package i18n loads JSON translations and detects the request language.
//
// Files: resources/lang/es.json, resources/lang/en.json ... Nested objects are
// flattened with dots: {"auth": {"login": "Ingresar"}} → "auth.login".
package i18n

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"path"
	"sort"
	"strings"
	"sync"

	"github.com/seip25/bluebird-go/config"
)

var (
	mu    sync.RWMutex
	dicts = map[string]map[string]string{}
)

type ctxKey struct{}

// Load reads every *.json in dir of fsys. Existing keys are overwritten.
func Load(fsys fs.FS, dir string) error {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		data, err := fs.ReadFile(fsys, path.Join(dir, e.Name()))
		if err != nil {
			return err
		}
		var raw map[string]any
		if err := json.Unmarshal(data, &raw); err != nil {
			return fmt.Errorf("i18n: %s: %w", e.Name(), err)
		}
		lang := strings.TrimSuffix(e.Name(), ".json")
		flat := map[string]string{}
		flatten("", raw, flat)
		Add(lang, flat)
	}
	return nil
}

// Add merges translations for a language.
func Add(lang string, values map[string]string) {
	mu.Lock()
	defer mu.Unlock()
	d := dicts[lang]
	if d == nil {
		d = map[string]string{}
		dicts[lang] = d
	}
	for k, v := range values {
		d[k] = v
	}
}

func flatten(prefix string, in map[string]any, out map[string]string) {
	for k, v := range in {
		key := k
		if prefix != "" {
			key = prefix + "." + k
		}
		switch t := v.(type) {
		case map[string]any:
			flatten(key, t, out)
		case string:
			out[key] = t
		default:
			out[key] = fmt.Sprint(t)
		}
	}
}

// Default returns LANG_DEFAULT (default "es").
func Default() string { return config.Get("LANG_DEFAULT", "es") }

// Reset clears all loaded translations (useful in tests).
func Reset() {
	mu.Lock()
	dicts = map[string]map[string]string{}
	mu.Unlock()
}

// Languages returns the loaded languages, sorted.
func Languages() []string {
	mu.RLock()
	defer mu.RUnlock()
	out := make([]string, 0, len(dicts))
	for k := range dicts {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Has reports whether a language is loaded.
func Has(lang string) bool {
	mu.RLock()
	defer mu.RUnlock()
	_, ok := dicts[lang]
	return ok
}

// T translates key. args are "name", value pairs (or a single map) that
// replace {name} in the text. Falls back to the default language and then
// to the key itself.
func T(lang, key string, args ...any) string {
	mu.RLock()
	text, ok := dicts[lang][key]
	if !ok {
		text, ok = dicts[Default()][key]
	}
	mu.RUnlock()
	if !ok {
		text = key
	}
	return replace(text, args...)
}

// Lookup returns the translation of key (or the default language's) and
// whether it exists.
func Lookup(lang, key string) (string, bool) {
	mu.RLock()
	defer mu.RUnlock()
	if t, ok := dicts[lang][key]; ok {
		return t, true
	}
	t, ok := dicts[Default()][key]
	return t, ok
}

// Dict returns a copy of the dictionary of a language.
func Dict(lang string) map[string]string {
	mu.RLock()
	defer mu.RUnlock()
	out := make(map[string]string, len(dicts[lang]))
	for k, v := range dicts[lang] {
		out[k] = v
	}
	return out
}

func replace(text string, args ...any) string {
	if len(args) == 0 || !strings.Contains(text, "{") {
		return text
	}
	pairs := map[string]any{}
	if m, ok := args[0].(map[string]any); ok && len(args) == 1 {
		pairs = m
	} else {
		for i := 0; i+1 < len(args); i += 2 {
			pairs[fmt.Sprint(args[i])] = args[i+1]
		}
	}
	for k, v := range pairs {
		text = strings.ReplaceAll(text, "{"+k+"}", fmt.Sprint(v))
	}
	return text
}

// Detect picks the language: ?lang= → cookie "lang" → Accept-Language → default.
func Detect(r *http.Request) string {
	if l := normalize(r.URL.Query().Get("lang")); l != "" && (Has(l) || len(Languages()) == 0) {
		return l
	}
	if c, err := r.Cookie("lang"); err == nil {
		if l := normalize(c.Value); l != "" && (Has(l) || len(Languages()) == 0) {
			return l
		}
	}
	for _, part := range strings.Split(r.Header.Get("Accept-Language"), ",") {
		tag, _, _ := strings.Cut(strings.TrimSpace(part), ";")
		if l := normalize(tag); l != "" && Has(l) {
			return l
		}
	}
	return Default()
}

func normalize(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if len(s) < 2 {
		return ""
	}
	s = s[:2]
	for _, c := range s {
		if c < 'a' || c > 'z' {
			return ""
		}
	}
	return s
}

// Middleware stores the detected language in the request context and keeps
// ?lang= in a cookie.
func Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lang := Detect(r)
		if q := normalize(r.URL.Query().Get("lang")); q != "" && q == lang {
			http.SetCookie(w, &http.Cookie{Name: "lang", Value: lang, Path: "/", MaxAge: 365 * 86400, SameSite: http.SameSiteLaxMode})
		}
		next.ServeHTTP(w, r.WithContext(WithLang(r.Context(), lang)))
	})
}

// WithLang stores a language in ctx.
func WithLang(ctx context.Context, lang string) context.Context {
	return context.WithValue(ctx, ctxKey{}, lang)
}

// FromContext returns the language stored by Middleware (or the default).
func FromContext(ctx context.Context) string {
	if l, ok := ctx.Value(ctxKey{}).(string); ok && l != "" {
		return l
	}
	return Default()
}
