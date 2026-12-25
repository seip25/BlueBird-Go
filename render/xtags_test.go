package render

import (
	"io/fs"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/seip25/bluebird-go/assets"
)

func testKnown(names ...string) func(string) bool {
	m := map[string]bool{}
	for _, n := range names {
		m[n] = true
	}
	return func(n string) bool { return m[n] }
}

func TestCompileXTagsSelfClosingAndPaired(t *testing.T) {
	known := testKnown("ui/button", "ui/card")

	out, err := compileXTags(`<x-button variant="primary" disabled />`, "pages/home.html", known)
	if err != nil {
		t.Fatal(err)
	}
	want := `{{ xrender "ui/button" (dict "variant" "primary" "disabled" true "root" $) }}`
	if out != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}

	out, err = compileXTags(`<x-button variant="danger">Eliminar</x-button>`, "pages/home.html", known)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `{{ xrender "ui/button" (dict "variant" "danger" "root" $ "slot" (xrender "__bbslot_`) {
		t.Fatalf("missing xrender slot call: %s", out)
	}
	if !strings.Contains(out, `{{ define "__bbslot_`) || !strings.Contains(out, `Eliminar{{ end }}`) {
		t.Fatalf("missing slot define: %s", out)
	}
}

func TestCompileXTagsBoundAttrsAndSingleQuotes(t *testing.T) {
	known := testKnown("ui/input")
	src := `<x-input name="email" :label='.T "auth.email"' :value=".OldEmail" required />`
	out, err := compileXTags(src, "pages/login.html", known)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"label" (.T "auth.email")`) {
		t.Fatalf("missing bound label: %s", out)
	}
	if !strings.Contains(out, `"value" (.OldEmail)`) {
		t.Fatalf("missing bound value: %s", out)
	}
	if !strings.Contains(out, `"required" true`) {
		t.Fatalf("missing bare bool: %s", out)
	}
}

func TestCompileXTagsMustacheAttrHandling(t *testing.T) {
	known := testKnown("ui/button")
	// Pure {{ expr }} becomes bound attr
	out, err := compileXTags(`<x-button text="{{ .Label }}" />`, "p.html", known)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"text" (.Label)`) {
		t.Fatalf("expected single mustache attr to bind: %s", out)
	}

	// Mixed literal + {{ }} interpolates via printf
	out2, err := compileXTags(`<x-button href="/users/{{ .ID }}/edit" />`, "p.html", known)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out2, `"href" (printf "/users/%v/edit" (.ID))`) {
		t.Fatalf("expected printf interpolation, got: %s", out2)
	}

	// Literal % escaping + multiple expressions
	out3, err := compileXTags(`<x-button href="/search?q=100%20&id={{ .ID }}&tab={{ .Tab }}" />`, "p.html", known)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out3, `"href" (printf "/search?q=100%%20&id=%v&tab=%v" (.ID) (.Tab))`) {
		t.Fatalf("expected escaped %% and multiple args, got: %s", out3)
	}

	// Unterminated {{ returns error
	if _, err := compileXTags(`<x-button href="/users/{{ .ID" />`, "p.html", known); err == nil {
		t.Fatal("expected error on unterminated {{")
	}
}

func TestCompileXTagsNamedSlotsAndBlankDefault(t *testing.T) {
	known := testKnown("ui/card", "ui/button")
	src := `<x-card title="Perfil">
  <x-slot name="footer"><x-button>Guardar</x-button></x-slot>
</x-card>`
	out, err := compileXTags(src, "p.html", known)
	if err != nil {
		t.Fatal(err)
	}
	firstLine := strings.SplitN(out, "\n", 2)[0]
	if strings.Contains(firstLine, `"slot" (xrender`) {
		t.Fatalf("expected no default slot key on ui/card when only named slot is present: %s", firstLine)
	}
	if !strings.Contains(firstLine, `"footer" (xrender`) {
		t.Fatalf("expected footer slot key: %s", firstLine)
	}
}

func TestCompileXTagsMapAndEmpty(t *testing.T) {
	known := testKnown("ui/card", "ui/empty")
	src := `<x-map :items=".Users" as="u" index="i">
  <p>{{ $i }}: {{ $u.Name }}</p>
<x-empty>
  <x-empty title="Sin usuarios" />
</x-empty>
</x-map>`
	out, err := compileXTags(src, "p.html", known)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `{{ range $i, $u := (.Users) }}`) {
		t.Fatalf("missing range header: %s", out)
	}
	if !strings.Contains(out, `{{ else }}`) {
		t.Fatalf("missing else for x-empty: %s", out)
	}
	if !strings.Contains(out, `{{ xrender "ui/empty"`) {
		t.Fatalf("inner self-closing x-empty should still resolve ui/empty: %s", out)
	}
	if !strings.Contains(out, `{{ end }}`) {
		t.Fatalf("missing range end: %s", out)
	}
}

func TestCompileXTagsResolution(t *testing.T) {
	known := testKnown("ui/button", "components/nav", "components/foo", "components/admin/row")

	cases := []struct {
		src  string
		want string
	}{
		{`<x-button />`, `"ui/button"`},
		{`<x-foo />`, `"components/foo"`},
		{`<x-component.nav />`, `"components/nav"`},
		{`<x-components.admin.row />`, `"components/admin/row"`},
		{`<x-admin.row />`, `"components/admin/row"`},
	}
	for _, tc := range cases {
		out, err := compileXTags(tc.src, "p.html", known)
		if err != nil {
			t.Fatalf("%s: %v", tc.src, err)
		}
		if !strings.Contains(out, tc.want) {
			t.Fatalf("%s: got %s, want %s", tc.src, out, tc.want)
		}
	}

	if _, err := compileXTags(`<x-missing />`, "pages/test.html", known); err == nil || !strings.Contains(err.Error(), "pages/test.html:1") {
		t.Fatalf("expected file:line error for unknown component, got %v", err)
	}
}

func TestCompileXTagsDatatableAndCarousel(t *testing.T) {
	out, err := compileXTags(`<x-datatable :rows=".Users" columns="id,name:Nombre" :rowsPerPage="25" edit="editUser" />`, "p.html", nil)
	if err != nil {
		t.Fatal(err)
	}
	want := `{{ datatable (.Users) "id,name:Nombre" (dict "rowsPerPage" (25) "edit" "editUser") }}`
	if out != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}

	out2, err := compileXTags(`<x-carousel :slides=".Slides" :autoplay="5000" />`, "p.html", nil)
	if err != nil {
		t.Fatal(err)
	}
	if out2 != `{{ carousel (.Slides) (dict "autoplay" (5000)) }}` {
		t.Fatalf("got: %s", out2)
	}
}

func TestCompileXTagsIgnoredInGoActionsAndLineNumbers(t *testing.T) {
	known := testKnown("ui/card")
	src := strings.Join([]string{
		`{{/* <x-unknown /> should be ignored */}}`,
		`<x-card title="A">`,
		`  <span>line3</span>`,
		`  <span>line4</span>`,
		`</x-card>`,
		`<p>after</p>`,
	}, "\n")
	out, err := compileXTags(src, "p.html", known)
	if err != nil {
		t.Fatal(err)
	}
	// Check that <p>after</p> is still on line 6 (before appended __bbslot defs).
	lines := strings.Split(out, "\n")
	if len(lines) < 6 || lines[5] != `<p>after</p>` {
		t.Fatalf("line 6 should be <p>after</p>, got lines:\n%s", out)
	}
}

func TestPaginationKeepsTheFilters(t *testing.T) {
	e := New(Config{Sources: []fs.FS{assets.Views(), fstest.MapFS{"pages/p.html": {Data: []byte(`<x-pagination :current="5" :total="900000" :base='print "/u?q=" (urlquery .q)' />`)}}}})
	w := httptest.NewRecorder()
	if err := e.Render(w, httptest.NewRequest("GET", "/", nil), "p", map[string]any{"q": `a&b"`}); err != nil {
		t.Fatal(err)
	}
	html := w.Body.String()
	for _, want := range []string{`href="/u?q=a%26b%22&amp;page=6"`, `page=900000"`, "…", `aria-current="page">5<`} {
		if !strings.Contains(html, want) {
			t.Errorf("without %s:\n%s", want, html)
		}
	}
}
