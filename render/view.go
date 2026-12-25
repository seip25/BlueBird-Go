package render

import (
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"strings"

	"github.com/seip25/bluebird-go/i18n"
)

// View is the data of a template. Keys are accessed as {{ .users }} and the
// methods below as {{ .T "key" }}. Inside {{ range }} use $ : {{ $.T "key" }}.
type View map[string]any

func (v View) request() *http.Request {
	r, _ := v["Request"].(*http.Request)
	return r
}

func (v View) lang() string {
	if l, ok := v["Lang"].(string); ok && l != "" {
		return l
	}
	return i18n.Default()
}

// T translates a key: {{ .T "welcome" "name" .user.Name }}.
func (v View) T(key string, args ...any) string { return i18n.T(v.lang(), key, args...) }

// CSRF returns the hidden CSRF input for forms.
func (v View) CSRF() template.HTML {
	t, _ := v["CSRFToken"].(string)
	return template.HTML(`<input type="hidden" name="_csrf" value="` + template.HTMLEscapeString(t) + `">`)
}

// Auth reports whether a user is logged in.
func (v View) Auth() bool {
	u := v["User"]
	if u == nil {
		return false
	}
	rv := reflect.ValueOf(u)
	return !(rv.Kind() == reflect.Pointer && rv.IsNil())
}

// Can reports whether the user has a permission.
func (v View) Can(perm string) bool {
	if u, ok := v["User"].(interface{ Can(string) bool }); ok && v.Auth() {
		return u.Can(perm)
	}
	return false
}

// HasRole reports whether the user has one of the roles.
func (v View) HasRole(roles ...string) bool {
	if u, ok := v["User"].(interface{ HasRole(...string) bool }); ok && v.Auth() {
		return u.HasRole(roles...)
	}
	return false
}

// Active reports whether the current path is path (exact) or below it
// (prefix ending with "*"): {{ if .Active "/dashboard*" }}.
func (v View) Active(p string) bool {
	cur, _ := v["Path"].(string)
	if strings.HasSuffix(p, "*") {
		base := strings.TrimSuffix(p, "*")
		return cur == strings.TrimSuffix(base, "/") || strings.HasPrefix(cur, base)
	}
	return cur == p
}

// ActiveClass returns class when Active(path): class="{{ .ActiveClass "/" "font-bold" }}".
func (v View) ActiveClass(p, class string, inactive ...string) string {
	if v.Active(p) {
		return class
	}
	if len(inactive) > 0 {
		return inactive[0]
	}
	return ""
}

// Err returns the validation error of a field (from "Errors").
func (v View) Err(field string) string {
	switch e := v["Errors"].(type) {
	case interface{ Get(string) string }:
		return e.Get(field)
	case map[string]string:
		return e[field]
	}
	return ""
}

// Old returns a previously submitted value (from "Old": map or struct).
func (v View) Old(field string) string {
	switch o := v["Old"].(type) {
	case nil:
		return ""
	case map[string]string:
		return o[field]
	case url.Values:
		return o.Get(field)
	case map[string]any:
		if x, ok := o[field]; ok && x != nil {
			return fmt.Sprint(x)
		}
		return ""
	default:
		rv := reflect.ValueOf(o)
		for rv.Kind() == reflect.Pointer {
			rv = rv.Elem()
		}
		if rv.Kind() == reflect.Struct {
			t := rv.Type()
			for i := 0; i < t.NumField(); i++ {
				f := t.Field(i)
				name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
				if name == field || f.Name == field {
					return fmt.Sprint(rv.Field(i).Interface())
				}
			}
		}
	}
	return ""
}

// Query returns a query string value of the current request.
func (v View) Query(key string) string {
	if r := v.request(); r != nil {
		return r.URL.Query().Get(key)
	}
	return ""
}

// URLWith returns the current URL with query overrides: {{ .URLWith "page" "2" }}.
func (v View) URLWith(pairs ...string) string {
	r := v.request()
	if r == nil {
		return "?"
	}
	q := r.URL.Query()
	for i := 0; i+1 < len(pairs); i += 2 {
		if pairs[i+1] == "" {
			q.Del(pairs[i])
		} else {
			q.Set(pairs[i], pairs[i+1])
		}
	}
	if enc := q.Encode(); enc != "" {
		return r.URL.Path + "?" + enc
	}
	return r.URL.Path
}

// Pagination renders page links for anything with PageInfo() (model pages,
// table results) or with Page/TotalPages fields, keeping the query string.
func (v View) Pagination(p any) template.HTML {
	page, total := pageInfo(p)
	if total <= 1 {
		return ""
	}
	link := func(n int) string { return v.URLWith("page", strconv.Itoa(n)) }
	base := "inline-flex min-w-9 h-9 items-center justify-center rounded-lg border border-slate-200 dark:border-slate-700 px-3 text-sm font-medium text-slate-700 dark:text-slate-200 hover:bg-slate-100 dark:hover:bg-slate-800 transition"
	active := "inline-flex min-w-9 h-9 items-center justify-center rounded-lg bg-blue-600 px-3 text-sm font-semibold text-white"
	disabled := base + " opacity-40 pointer-events-none"
	var b strings.Builder
	b.WriteString(`<nav class="flex flex-wrap items-center justify-center gap-1.5 py-3" aria-label="Pagination">`)
	cls := base
	if page <= 1 {
		cls = disabled
	}
	fmt.Fprintf(&b, `<a class="%s" href="%s" rel="prev" aria-label="Previous">&laquo;</a>`, cls, template.HTMLEscapeString(link(max(1, page-1))))
	for _, n := range pageWindow(page, total) {
		if n == 0 {
			b.WriteString(`<span class="px-1 text-slate-400">…</span>`)
			continue
		}
		if n == page {
			fmt.Fprintf(&b, `<span class="%s" aria-current="page">%d</span>`, active, n)
			continue
		}
		fmt.Fprintf(&b, `<a class="%s" href="%s">%d</a>`, base, template.HTMLEscapeString(link(n)), n)
	}
	cls = base
	if page >= total {
		cls = disabled
	}
	fmt.Fprintf(&b, `<a class="%s" href="%s" rel="next" aria-label="Next">&raquo;</a>`, cls, template.HTMLEscapeString(link(min(total, page+1))))
	b.WriteString(`</nav>`)
	return template.HTML(b.String())
}

func pageWindow(page, total int) []int {
	if total <= 7 {
		out := make([]int, total)
		for i := range out {
			out[i] = i + 1
		}
		return out
	}
	set := []int{1}
	start, end := max(2, page-1), min(total-1, page+1)
	if start > 2 {
		set = append(set, 0)
	}
	for i := start; i <= end; i++ {
		set = append(set, i)
	}
	if end < total-1 {
		set = append(set, 0)
	}
	return append(set, total)
}

func pageInfo(p any) (int, int) {
	if pi, ok := p.(interface{ PageInfo() (int, int) }); ok {
		return pi.PageInfo()
	}
	rv := reflect.ValueOf(p)
	for rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return 0, 0
		}
		rv = rv.Elem()
	}
	if rv.Kind() == reflect.Struct {
		pv := reflect.New(rv.Type()) // rv may not be addressable (struct by value)
		pv.Elem().Set(rv)
		if m := pv.MethodByName("PageInfo"); m.IsValid() && m.Type().NumIn() == 0 && m.Type().NumOut() == 2 &&
			m.Type().Out(0).Kind() == reflect.Int && m.Type().Out(1).Kind() == reflect.Int {
			out := m.Call(nil)
			return int(out[0].Int()), int(out[1].Int())
		}
		pf, tf := rv.FieldByName("Page"), rv.FieldByName("TotalPages")
		if pf.IsValid() && tf.IsValid() && pf.CanInt() && tf.CanInt() {
			return int(pf.Int()), int(tf.Int())
		}
	}
	if m, ok := p.(map[string]any); ok {
		return toInt(m["page"]), toInt(m["totalPages"])
	}
	return 0, 0
}

func toInt(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	}
	return 0
}
