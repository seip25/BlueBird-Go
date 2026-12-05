package i18n

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"testing/fstest"
)

func TestLoadAddAndTranslate(t *testing.T) {
	Reset()
	t.Cleanup(Reset)
	t.Setenv("LANG_DEFAULT", "es")

	fsys := fstest.MapFS{
		"es.json": {Data: []byte(`{"greeting":"Hola {name}","nav":{"home":"Inicio"},"only_es":"Solo ES"}`)},
		"en.json": {Data: []byte(`{"greeting":"Hello {name}","nav":{"home":"Home"}}`)},
	}
	if err := Load(fsys, "."); err != nil {
		t.Fatal(err)
	}
	Add("pt", map[string]string{"nav.home": "Início"})

	if !Has("es") || !Has("en") || !Has("pt") || Has("fr") {
		t.Fatalf("unexpected Has results; langs=%v", Languages())
	}
	if got := Languages(); !reflect.DeepEqual(got, []string{"en", "es", "pt"}) {
		t.Fatalf("Languages() = %v", got)
	}

	// Dict returns a copy.
	d := Dict("es")
	d["nav.home"] = "mutated"
	if T("es", "nav.home") != "Inicio" {
		t.Fatal("Dict mutation affected internal dictionary")
	}

	// Translation with key-value args and single map arg.
	if got := T("en", "greeting", "name", "Ana"); got != "Hello Ana" {
		t.Fatalf("T key-val = %q", got)
	}
	if got := T("es", "greeting", map[string]any{"name": "Luis"}); got != "Hola Luis" {
		t.Fatalf("T map = %q", got)
	}
	// Fallback to default language, then raw key.
	if got := T("en", "only_es"); got != "Solo ES" {
		t.Fatalf("expected fallback to default lang, got %q", got)
	}
	if got := T("en", "missing.key"); got != "missing.key" {
		t.Fatalf("expected raw key fallback, got %q", got)
	}
	if v, ok := Lookup("en", "only_es"); !ok || v != "Solo ES" {
		t.Fatalf("Lookup fallback = (%q, %v)", v, ok)
	}
	if _, ok := Lookup("en", "missing.key"); ok {
		t.Fatal("Lookup missing key should be false")
	}
}

func TestDetectAndMiddleware(t *testing.T) {
	Reset()
	t.Cleanup(Reset)
	t.Setenv("LANG_DEFAULT", "es")

	Add("es", map[string]string{"hi": "Hola"})
	Add("en", map[string]string{"hi": "Hi"})

	// Priority: ?lang= > cookie > Accept-Language > default
	r := httptest.NewRequest(http.MethodGet, "/?lang=en", nil)
	r.AddCookie(&http.Cookie{Name: "lang", Value: "es"})
	r.Header.Set("Accept-Language", "es-AR,es;q=0.9")
	if got := Detect(r); got != "en" {
		t.Fatalf("Detect query priority = %q, want en", got)
	}

	// Invalid query lang falls back to cookie.
	r2 := httptest.NewRequest(http.MethodGet, "/?lang=xx", nil)
	r2.AddCookie(&http.Cookie{Name: "lang", Value: "en"})
	if got := Detect(r2); got != "en" {
		t.Fatalf("Detect cookie fallback = %q, want en", got)
	}

	// Accept-Language when no query/cookie.
	r3 := httptest.NewRequest(http.MethodGet, "/", nil)
	r3.Header.Set("Accept-Language", "fr-FR, en-US;q=0.8")
	if got := Detect(r3); got != "en" {
		t.Fatalf("Detect Accept-Language = %q, want en", got)
	}

	// Default when nothing matches.
	r4 := httptest.NewRequest(http.MethodGet, "/", nil)
	if got := Detect(r4); got != "es" {
		t.Fatalf("Detect default = %q, want es", got)
	}

	// Middleware sets cookie for ?lang= and stores in context.
	var ctxLang string
	h := Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctxLang = FromContext(r.Context())
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/?lang=en", nil))
	if ctxLang != "en" {
		t.Fatalf("FromContext = %q, want en", ctxLang)
	}
	var setLangCookie bool
	for _, c := range rec.Result().Cookies() {
		if c.Name == "lang" && c.Value == "en" {
			setLangCookie = true
		}
	}
	if !setLangCookie {
		t.Fatal("expected Middleware to set lang=en cookie")
	}
}
