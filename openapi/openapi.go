// Package openapi generates an OpenAPI 3.1 specification from Go structs and
// BlueBird routes, serving /openapi.json and a zero-dependency interactive
// API documentation UI at /docs.
package openapi

import (
	"encoding/json"
	"html/template"
	"net/http"
	"reflect"
	"regexp"
	"strings"
	"time"
)

// Info describes API metadata for the OpenAPI document.
type Info struct {
	Title       string `json:"title"`
	Version     string `json:"version"`
	Description string `json:"description,omitempty"`
}

// Operation documents a single endpoint.
type Operation struct {
	Method      string
	Path        string
	Summary     string
	Description string
	Tags        []string
	Request     any // Optional Go struct sample for requestBody JSON schema
	Response    any // Optional Go struct sample for 200 JSON schema
	StatusCode  int // Default 200
	AuthBearer  bool
	APIKey      bool
}

// Spec builds and serves an OpenAPI 3.1 document.
type Spec struct {
	info    Info
	servers []string
	ops     []Operation
}

// New creates a new OpenAPI 3.1 Spec builder.
func New(info Info) *Spec {
	if info.Title == "" {
		info.Title = "BlueBird API"
	}
	if info.Version == "" {
		info.Version = "1.0.0"
	}
	return &Spec{info: info}
}

// Server adds a base server URL to the spec.
func (s *Spec) Server(url string) *Spec {
	if url != "" {
		s.servers = append(s.servers, url)
	}
	return s
}

// Add registers a documented API operation.
func (s *Spec) Add(op Operation) *Spec {
	if op.Method == "" {
		op.Method = http.MethodGet
	}
	op.Method = strings.ToUpper(op.Method)
	if op.StatusCode == 0 {
		op.StatusCode = http.StatusOK
	}
	s.ops = append(s.ops, op)
	return s
}

var pathParamRE = regexp.MustCompile(`\{([a-zA-Z0-9_]+)(?:\.\.\.)?\}`)

// Build generates the OpenAPI 3.1 document as a JSON-serializable map.
func (s *Spec) Build() map[string]any {
	paths := map[string]map[string]any{}
	schemas := map[string]any{}

	for _, op := range s.ops {
		p := pathParamRE.ReplaceAllString(op.Path, `{$1}`)
		if paths[p] == nil {
			paths[p] = map[string]any{}
		}
		method := strings.ToLower(op.Method)
		entry := map[string]any{
			"summary":     op.Summary,
			"description": op.Description,
		}
		if len(op.Tags) > 0 {
			entry["tags"] = op.Tags
		}

		// Extract {param} path parameters.
		var params []map[string]any
		for _, m := range pathParamRE.FindAllStringSubmatch(op.Path, -1) {
			params = append(params, map[string]any{
				"name":     m[1],
				"in":       "path",
				"required": true,
				"schema":   map[string]any{"type": "string"},
			})
		}
		if len(params) > 0 {
			entry["parameters"] = params
		}

		if op.Request != nil {
			entry["requestBody"] = map[string]any{
				"required": true,
				"content": map[string]any{
					"application/json": map[string]any{
						"schema": schemaFor(reflect.TypeOf(op.Request), schemas),
					},
				},
			}
		}

		respSchema := map[string]any{"type": "object"}
		if op.Response != nil {
			respSchema = schemaFor(reflect.TypeOf(op.Response), schemas)
		}
		statusKey := http.StatusText(op.StatusCode)
		if statusKey == "" {
			statusKey = "OK"
		}
		entry["responses"] = map[string]any{
			itoa(op.StatusCode): map[string]any{
				"description": statusKey,
				"content": map[string]any{
					"application/json": map[string]any{
						"schema": respSchema,
					},
				},
			},
		}

		var sec []map[string]any
		if op.AuthBearer {
			sec = append(sec, map[string]any{"bearerAuth": []string{}})
		}
		if op.APIKey {
			sec = append(sec, map[string]any{"apiKeyAuth": []string{}})
		}
		if len(sec) > 0 {
			entry["security"] = sec
		}
		paths[p][method] = entry
	}

	doc := map[string]any{
		"openapi": "3.1.0",
		"info":    s.info,
		"paths":   paths,
		"components": map[string]any{
			"schemas": schemas,
			"securitySchemes": map[string]any{
				"bearerAuth": map[string]any{
					"type":         "http",
					"scheme":       "bearer",
					"bearerFormat": "JWT",
				},
				"apiKeyAuth": map[string]any{
					"type": "apiKey",
					"in":   "header",
					"name": "X-API-Key",
				},
			},
		},
	}
	if len(s.servers) > 0 {
		var svrs []map[string]string
		for _, u := range s.servers {
			svrs = append(svrs, map[string]string{"url": u})
		}
		doc["servers"] = svrs
	}
	return doc
}

// JSON encodes the OpenAPI 3.1 specification as indented JSON.
func (s *Spec) JSON() ([]byte, error) {
	return json.MarshalIndent(s.Build(), "", "  ")
}

// SpecHandler serves /openapi.json.
func (s *Spec) SpecHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		b, err := s.JSON()
		if err != nil {
			http.Error(w, "openapi build error", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write(b)
	}
}

// DocsHandler serves a self-contained interactive API explorer HTML page that
// loads specURL (default "/openapi.json") with zero external CDN dependencies.
func (s *Spec) DocsHandler(specURL string) http.HandlerFunc {
	if specURL == "" {
		specURL = "/openapi.json"
	}
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = docsTmpl.Execute(w, map[string]string{
			"Title":   s.info.Title,
			"Version": s.info.Version,
			"SpecURL": specURL,
		})
	}
}

func schemaFor(t reflect.Type, schemas map[string]any) map[string]any {
	if t == nil {
		return map[string]any{"type": "object"}
	}
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == reflect.TypeOf(time.Time{}) {
		return map[string]any{"type": "string", "format": "date-time"}
	}
	switch t.Kind() {
	case reflect.String:
		return map[string]any{"type": "string"}
	case reflect.Bool:
		return map[string]any{"type": "boolean"}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return map[string]any{"type": "integer"}
	case reflect.Float32, reflect.Float64:
		return map[string]any{"type": "number"}
	case reflect.Slice, reflect.Array:
		if t.Elem().Kind() == reflect.Uint8 { // encoding/json writes []byte as base64
			return map[string]any{"type": "string", "contentEncoding": "base64"}
		}
		return map[string]any{
			"type":  "array",
			"items": schemaFor(t.Elem(), schemas),
		}
	case reflect.Map:
		return map[string]any{
			"type":                 "object",
			"additionalProperties": schemaFor(t.Elem(), schemas),
		}
	case reflect.Struct:
		name := schemaName(t)
		if name != "" {
			if _, exists := schemas[name]; !exists {
				// Reserve to break recursive cycles.
				schemas[name] = map[string]any{"type": "object"}
				schemas[name] = buildStructSchema(t, schemas)
			}
			return map[string]any{"$ref": "#/components/schemas/" + name}
		}
		return buildStructSchema(t, schemas)
	default:
		return map[string]any{}
	}
}

var (
	pkgPathRe = regexp.MustCompile(`[A-Za-z0-9._~/-]*/`)
	refCharRe = regexp.MustCompile(`[^A-Za-z0-9._-]+`)
)

// schemaName is the type name with only the characters a $ref admits:
// Result[app/models.Product] → Result_models.Product.
func schemaName(t reflect.Type) string {
	return strings.Trim(refCharRe.ReplaceAllString(pkgPathRe.ReplaceAllString(t.Name(), ""), "_"), "_")
}

func buildStructSchema(t reflect.Type, schemas map[string]any) map[string]any {
	props := map[string]any{}
	var required []string

	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		tag := f.Tag.Get("json")
		if tag == "-" {
			continue
		}
		// Embedded structs (model.Base) are part of the same JSON object.
		if et := f.Type; f.Anonymous && tag == "" {
			for et.Kind() == reflect.Pointer {
				et = et.Elem()
			}
			if et.Kind() == reflect.Struct && et != reflect.TypeOf(time.Time{}) && et != t {
				inner := buildStructSchema(et, schemas)
				for name, p := range inner["properties"].(map[string]any) {
					if _, ok := props[name]; !ok {
						props[name] = p
					}
				}
				if req, ok := inner["required"].([]string); ok && f.Type.Kind() != reflect.Pointer {
					required = append(required, req...)
				}
				continue
			}
		}
		if !f.IsExported() {
			continue
		}
		parts := strings.Split(tag, ",")
		fieldName := parts[0]
		if fieldName == "" {
			fieldName = f.Name
		}
		omitempty := false
		for _, opt := range parts[1:] {
			if opt == "omitempty" {
				omitempty = true
			}
		}
		props[fieldName] = schemaFor(f.Type, schemas)
		if !omitempty && f.Type.Kind() != reflect.Pointer {
			required = append(required, fieldName)
		}
	}
	out := map[string]any{
		"type":       "object",
		"properties": props,
	}
	if len(required) > 0 {
		out["required"] = required
	}
	return out
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var digits [20]byte
	i := len(digits)
	for n > 0 {
		i--
		digits[i] = byte('0' + n%10)
		n /= 10
	}
	return string(digits[i:])
}

var docsTmpl = template.Must(template.New("bb-openapi-docs").Parse(`<!DOCTYPE html>
<html lang="en" class="dark">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{ .Title }} — OpenAPI Docs</title>
<style>
:root{color-scheme:dark;--bg:#09090b;--card:#111114;--border:#27272a;--text:#fafafa;--muted:#a1a1aa;--get:#22c55e;--post:#3b82f6;--put:#f59e0b;--patch:#a855f7;--delete:#ef4444;}
*{box-sizing:border-box}
body{margin:0;background:var(--bg);color:var(--text);font:14px/1.5 ui-sans-serif,system-ui,-apple-system,sans-serif}
header{border-bottom:1px solid var(--border);padding:16px 24px;display:flex;align-items:center;justify-content:space-between}
h1{margin:0;font-size:18px;display:flex;align-items:center;gap:10px}
.pill{font:11px ui-monospace,monospace;padding:2px 8px;border:1px solid var(--border);border-radius:999px;color:var(--muted)}
main{max-width:1040px;margin:0 auto;padding:24px;display:grid;gap:12px}
.op{background:var(--card);border:1px solid var(--border);border-radius:12px;overflow:hidden}
.op-head{padding:12px 16px;display:flex;align-items:center;gap:12px;cursor:pointer}
.op-head:hover{background:#18181b}
.m{font:700 11px ui-monospace,monospace;padding:3px 8px;border-radius:6px;text-transform:uppercase;min-width:64px;text-align:center}
.m-get{background:rgba(34,197,94,.15);color:var(--get)}
.m-post{background:rgba(59,130,246,.15);color:var(--post)}
.m-put{background:rgba(245,158,11,.15);color:var(--put)}
.m-patch{background:rgba(168,85,247,.15);color:var(--patch)}
.m-delete{background:rgba(239,68,68,.15);color:var(--delete)}
.path{font:600 13px ui-monospace,monospace}
.sum{color:var(--muted);font-size:13px;margin-left:auto}
.body{display:none;border-top:1px solid var(--border);padding:16px;background:#0c0c0f}
.op.open .body{display:block}
pre{background:#09090b;border:1px solid var(--border);border-radius:8px;padding:12px;overflow:auto;font:12px ui-monospace,monospace}
a{color:#60a5fa;text-decoration:none}
</style>
</head>
<body>
<header>
  <h1>{{ .Title }} <span class="pill">v{{ .Version }}</span> <span class="pill">OpenAPI 3.1</span></h1>
  <a href="{{ .SpecURL }}" target="_blank">openapi.json ↗</a>
</header>
<main id="ops">Cargando especificación…</main>
<script>
fetch({{ .SpecURL }}).then(r=>r.json()).then(spec=>{
  const root=document.getElementById("ops");
  root.innerHTML="";
  const entries=[];
  for(const [path,methods] of Object.entries(spec.paths||{})){
    for(const [m,op] of Object.entries(methods)){
      entries.push({path,m,op});
    }
  }
  if(!entries.length){root.textContent="No documented endpoints yet.";return;}
  for(const {path,m,op} of entries){
    const card=document.createElement("div");
    card.className="op";
    const head=document.createElement("div");
    head.className="op-head";
    head.innerHTML='<span class="m m-'+m+'">'+m+'</span><span class="path"></span><span class="sum"></span>';
    head.querySelector(".path").textContent=path;
    head.querySelector(".sum").textContent=op.summary||"";
    const body=document.createElement("div");
    body.className="body";
    const pre=document.createElement("pre");
    pre.textContent=JSON.stringify(op,null,2);
    body.appendChild(pre);
    head.addEventListener("click",()=>card.classList.toggle("open"));
    card.appendChild(head);
    card.appendChild(body);
    root.appendChild(card);
  }
});
</script>
</body>
</html>`))
