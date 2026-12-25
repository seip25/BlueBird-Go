package render

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html/template"
	"regexp"
	"strings"
)

var safeID = regexp.MustCompile(`[^A-Za-z0-9_-]`)

func componentID(prefix string, given any) string {
	if s, ok := given.(string); ok && s != "" {
		return safeID.ReplaceAllString(s, "-")
	}
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return prefix + "-" + hex.EncodeToString(b)
}

// sensitive keys never embedded in a datatable.
var sensitive = map[string]bool{"password": true, "token": true, "hash": true, "secret": true, "remember_token": true}

// toRows converts structs/maps to []map[string]any through JSON, so json
// tags apply (json:"-" fields are never sent to the browser).
func toRows(data any) []map[string]any {
	if data == nil {
		return []map[string]any{}
	}
	b, err := json.Marshal(data)
	if err != nil {
		return []map[string]any{}
	}
	var rows []map[string]any
	if json.Unmarshal(b, &rows) != nil {
		var page struct {
			Data []map[string]any `json:"data"`
		}
		if json.Unmarshal(b, &page) == nil {
			rows = page.Data
		}
	}
	for _, r := range rows {
		for k := range r {
			if sensitive[strings.ToLower(k)] {
				delete(r, k)
			}
		}
	}
	if rows == nil {
		rows = []map[string]any{}
	}
	return rows
}

func parseColumns(columns any, rows []map[string]any) []map[string]string {
	var cols []map[string]string
	add := func(key, title string) {
		key = strings.TrimSpace(key)
		format := ""
		if t, f, ok := strings.Cut(title, ":"); ok { // "created_at:Alta:datetime"
			title, format = strings.TrimSpace(t), strings.TrimSpace(f)
		}
		if key == "" || sensitive[strings.ToLower(key)] {
			return
		}
		if title == "" {
			title = titleCase(key)
		}
		col := map[string]string{"key": key, "title": title}
		if format != "" {
			col["format"] = format
		}
		cols = append(cols, col)
	}
	switch c := columns.(type) {
	case string:
		// "id,name:Nombre,email:Correo"
		for _, part := range strings.Split(c, ",") {
			k, t, _ := strings.Cut(part, ":")
			add(k, strings.TrimSpace(t))
		}
	case []string:
		for _, k := range c {
			kk, t, _ := strings.Cut(k, ":")
			add(kk, t)
		}
	case []any:
		for _, item := range c {
			switch v := item.(type) {
			case string:
				kk, t, _ := strings.Cut(v, ":")
				add(kk, t)
			case map[string]any:
				add(fmt.Sprint(v["key"]), fmt.Sprint(v["title"]))
			}
		}
	}
	if len(cols) == 0 && len(rows) > 0 {
		for k := range rows[0] {
			add(k, "")
		}
	}
	return cols
}

// datatable renders a responsive DataTable (initialized by bluebird.js).
//
//	{{ datatable .users "id,name:Nombre,email:Correo,created_at:Alta:datetime,active:Activo:bool" }}
//	{{ datatable .users "name,email" (dict "id" "users" "rowsPerPage" 25 "edit" "editUser" "delete" "deleteUser") }}
//	{{ datatable nil "name,email" (dict "url" "/api/users" "dataKey" "data") }}
//
// edit/delete are names of global JS functions (event, row) => {}.
func datatable(data any, columns any, opts ...map[string]any) template.HTML {
	o := map[string]any{}
	if len(opts) > 0 && opts[0] != nil {
		o = opts[0]
	}
	rows := toRows(data)
	cols := parseColumns(columns, rows)
	id := componentID("bb-dt", o["id"])
	cfg := map[string]any{"columns": cols, "rowsPerPage": 10, "search": true, "pagination": true, "idKey": "id", "breakpoint": 768}
	for k, v := range o {
		if k != "id" && k != "class" {
			cfg[k] = v
		}
	}
	if _, ok := cfg["summaryFields"]; !ok && len(cols) > 0 {
		cfg["summaryFields"] = []string{cols[0]["key"]}
	}
	if _, hasURL := cfg["url"]; !hasURL {
		cfg["data"] = rows
	}
	b, _ := json.Marshal(cfg) // HTML-safe escaping
	class, _ := o["class"].(string)
	return template.HTML(fmt.Sprintf(`<div id="%s" class="%s" data-bb-datatable></div><script type="application/json" id="%s-config">%s</script>`,
		id, template.HTMLEscapeString(class), id, b))
}

// carousel renders a scroll-snap carousel (initialized by bluebird.js).
// slides: []map{"image","alt","title","text","href"} or strings.
//
//	{{ carousel .slides (dict "autoplay" 5000 "itemClass" "basis-full md:basis-1/3") }}
func carousel(slides any, opts ...map[string]any) template.HTML {
	o := map[string]any{}
	if len(opts) > 0 && opts[0] != nil {
		o = opts[0]
	}
	id := componentID("bb-carousel", o["id"])
	itemClass := str(o["itemClass"], "basis-full")
	height := str(o["height"], "h-64 md:h-96")
	esc := template.HTMLEscapeString
	var items []string
	b, _ := json.Marshal(slides)
	var list []any
	_ = json.Unmarshal(b, &list)
	for _, s := range list {
		var inner string
		switch v := s.(type) {
		case map[string]any:
			img := ""
			if src := str(v["image"], ""); src != "" {
				img = fmt.Sprintf(`<img src="%s" alt="%s" loading="lazy" class="absolute inset-0 w-full h-full object-cover">`, esc(src), esc(str(v["alt"], str(v["title"], ""))))
			}
			caption := ""
			if t, x := str(v["title"], ""), str(v["text"], ""); t != "" || x != "" {
				caption = `<div class="absolute inset-x-0 bottom-0 p-6 pb-10 bg-gradient-to-t from-slate-950/80 to-transparent text-white">`
				if t != "" {
					caption += `<h3 class="text-xl font-bold">` + esc(t) + `</h3>`
				}
				if x != "" {
					caption += `<p class="text-sm opacity-90 mt-1">` + esc(x) + `</p>`
				}
				caption += `</div>`
			}
			inner = `<div class="relative w-full h-full bg-slate-200 dark:bg-slate-800">` + img + caption + `</div>`
			if href := safeHref(str(v["href"], "")); href != "" {
				inner = `<a href="` + esc(href) + `" class="block w-full h-full">` + inner + `</a>`
			}
		default:
			inner = `<div class="w-full h-full flex items-center justify-center p-6">` + esc(fmt.Sprint(v)) + `</div>`
		}
		items = append(items, fmt.Sprintf(`<div class="carousel-item shrink-0 %s %s overflow-hidden" data-carousel-slide>%s</div>`, esc(itemClass), esc(height), inner))
	}
	return template.HTML(fmt.Sprintf(`<div id="%s" class="carousel relative overflow-hidden rounded-2xl %s" data-carousel data-carousel-autoplay="%d" data-carousel-loop="%t" data-carousel-arrows="%t" data-carousel-indicators="%t">%s</div>`,
		id, esc(str(o["class"], "")), int(toI(o["autoplay"])), boolOpt(o, "loop", true), boolOpt(o, "arrows", true), boolOpt(o, "indicators", true), strings.Join(items, "")))
}

// safeHref returns "" for links that run code. Browsers drop spaces, tabs and
// newlines, so "java\nscript:" is "javascript:": only known schemes pass.
func safeHref(href string) string {
	clean := strings.Map(func(r rune) rune {
		if r <= 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, href)
	scheme, _, ok := strings.Cut(clean, ":")
	if !ok || strings.ContainsAny(scheme, "/?#") { // a path
		return href
	}
	switch strings.ToLower(scheme) {
	case "http", "https", "mailto", "tel":
		return href
	}
	return ""
}

func str(v any, def string) string {
	if s, ok := v.(string); ok && s != "" {
		return s
	}
	return def
}

func boolOpt(o map[string]any, k string, def bool) bool {
	if v, ok := o[k].(bool); ok {
		return v
	}
	return def
}
