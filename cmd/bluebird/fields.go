package main

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"

	"github.com/seip25/bluebird-go/model"
	"github.com/seip25/bluebird-go/validate"
)

// fieldsHelp documents the syntax of --fields.
const fieldsHelp = "name:string,sku:string!,price:float,due:date?,active:bool=true  (! unique, ? nullable, =default; types: string, text, email, url, int, float, bool, date, datetime)"

// modelFieldSpec is a column of a generated model and everything the stubs need
// to write its struct field, form control and table column.
type modelFieldSpec struct {
	Name     string // Go name: DueDate
	Kind     string // string | text | email | url | int | float | bool | date | datetime
	GoType   string
	JSONName string // key in JSON and forms: due_date
	Column   string // database column (almost always JSONName)
	Label    string
	Nullable bool
	Unique   bool
	Default  string
}

func defaultFields() []modelFieldSpec {
	out, _ := parseFieldSpecs("title:string,body:text,active:bool=true")
	out[0].Label, out[1].Label, out[2].Label = "Título", "Descripción", "Activo"
	return out
}

var kindAliases = map[string]string{
	"": "string", "string": "string", "str": "string", "varchar": "string",
	"text": "text", "longtext": "text", "email": "email", "url": "url",
	"int": "int", "integer": "int", "int64": "int", "bigint": "int",
	"float": "float", "float64": "float", "decimal": "float", "number": "float",
	"bool": "bool", "boolean": "bool",
	"date": "date", "datetime": "datetime", "time": "datetime", "timestamp": "datetime",
}

var goTypes = map[string]string{"int": "int64", "float": "float64", "bool": "bool", "date": "time.Time", "datetime": "time.Time"}

// reserved are the columns and embedded structs that every model already has.
var reserved = map[string]bool{"id": true, "created_at": true, "updated_at": true, "deleted_at": true, "base": true, "uuid_base": true, "soft_deletes": true}

var fieldNameRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*$`)

func parseFieldSpecs(raw string) ([]modelFieldSpec, error) {
	var out []modelFieldSpec
	seen := map[string]bool{}
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		spec, def, hasDefault := strings.Cut(part, "=")
		name, typ, _ := strings.Cut(spec, ":")
		name, typ, def = strings.TrimSpace(name), strings.TrimSpace(typ), strings.TrimSpace(def)
		if !fieldNameRe.MatchString(name) {
			return nil, fmt.Errorf("invalid field name %q (syntax: %s)", name, fieldsHelp)
		}
		base := strings.TrimRight(typ, "?!")
		marks := typ[len(base):]
		kind, ok := kindAliases[strings.ToLower(base)]
		if !ok {
			return nil, fmt.Errorf("field %s: unknown type %q (use string, text, email, url, int, float, bool, date or datetime)", name, base)
		}
		f := newField(model.Pascal(name), kind)
		f.Nullable, f.Unique = strings.Contains(marks, "?"), strings.Contains(marks, "!")
		if f.Nullable {
			f.GoType = "*" + f.GoType
		}
		if reserved[f.Column] {
			return nil, fmt.Errorf("field %s: every model already has it", name)
		}
		if seen[f.Column] {
			return nil, fmt.Errorf("field %s is repeated", name)
		}
		seen[f.Column] = true
		if hasDefault {
			if err := checkDefault(kind, def); err != nil || f.Nullable {
				return nil, fmt.Errorf("field %s: invalid default %q for type %s", name, def, strings.TrimSpace(typ))
			}
			f.Default = def
		}
		out = append(out, f)
	}
	return out, nil
}

func newField(goName, kind string) modelFieldSpec {
	snake := validate.Snake(goName)
	f := modelFieldSpec{Name: goName, Kind: kind, GoType: goTypes[kind], JSONName: snake, Column: snake, Label: humanize(snake)}
	if f.GoType == "" {
		f.GoType = "string"
	}
	return f
}

func checkDefault(kind, def string) (err error) {
	switch kind {
	case "int":
		_, err = strconv.ParseInt(def, 10, 64)
	case "float":
		_, err = strconv.ParseFloat(def, 64)
	case "bool":
		if def != "true" && def != "false" {
			err = errors.New("use true or false")
		}
	case "string", "email", "url":
		if !regexp.MustCompile(`^[\p{L}\p{N} ._@/-]+$`).MatchString(def) {
			err = errors.New("unsupported characters")
		}
	default:
		err = errors.New("not supported")
	}
	return err
}

// ─── used by the stubs ───────────────────────────────────────────────────────

func (f modelFieldSpec) IsText() bool {
	return f.Kind == "string" || f.Kind == "text" || f.Kind == "email" || f.Kind == "url"
}
func (f modelFieldSpec) IsTime() bool     { return f.Kind == "date" || f.Kind == "datetime" }
func (f modelFieldSpec) IsNumber() bool   { return f.Kind == "int" || f.Kind == "float" }
func (f modelFieldSpec) IsBool() bool     { return f.Kind == "bool" }
func (f modelFieldSpec) IsTextarea() bool { return f.Kind == "text" }

// Required: an empty text or date is an error. 0 and false are valid values.
func (f modelFieldSpec) Required() bool {
	return !f.Nullable && (f.IsTime() || f.IsText() && f.Kind != "text")
}

// InputType is the type attribute of the HTML input.
func (f modelFieldSpec) InputType() string {
	switch f.Kind {
	case "int", "float":
		return "number"
	case "datetime":
		return "datetime-local"
	case "string":
		return "text"
	}
	return f.Kind
}

// Layout is the format of the value of a date input.
func (f modelFieldSpec) Layout() string {
	if f.Kind == "date" {
		return "2006-01-02"
	}
	return "2006-01-02T15:04"
}

func (f modelFieldSpec) maxLen() int {
	switch f.Kind {
	case "text":
		return 5000
	case "url":
		return 500
	}
	return 200
}

// ModelTag is the struct tag in the model; InputTag, the one in the form input.
func (f modelFieldSpec) ModelTag() string {
	db := f.Column
	switch {
	case f.Kind == "text":
		db += ",type:text"
	case f.IsText():
		db += ",size:" + strconv.Itoa(f.maxLen())
	}
	if f.Unique {
		db += ",unique"
	}
	if f.Default != "" {
		db += ",default:" + f.Default
	}
	return fmt.Sprintf("`db:%q %s`", db, f.InputTag()[1:len(f.InputTag())-1])
}

func (f modelFieldSpec) InputTag() string {
	var rules []string
	if f.IsText() && f.Kind != "text" {
		rules = append(rules, "trim")
	}
	if f.Kind == "email" {
		rules = append(rules, "lower")
	}
	if f.Required() {
		rules = append(rules, "required")
	}
	if f.IsText() {
		rules = append(rules, "max="+strconv.Itoa(f.maxLen()))
	}
	if f.Kind == "email" || f.Kind == "url" {
		rules = append(rules, f.Kind)
	}
	tag := fmt.Sprintf("json:%q", f.JSONName)
	if len(rules) > 0 {
		tag += fmt.Sprintf(" validate:%q", strings.Join(rules, ","))
	}
	return "`" + tag + fmt.Sprintf(" label:%q", f.Label) + "`"
}

// DefaultGo is the default as a Go literal ("" = the zero value).
func (f modelFieldSpec) DefaultGo() string {
	if f.Default == "" || f.Default == "false" || f.IsNumber() && strings.Trim(f.Default, "0.") == "" {
		return ""
	}
	if f.IsText() {
		return strconv.Quote(f.Default)
	}
	return f.Default
}

// HasTime reports whether the model needs the time package.
func (d tplData) HasTime() bool {
	for _, f := range d.Fields {
		if f.IsTime() {
			return true
		}
	}
	return false
}

// NewItem is the literal of an empty record with its defaults.
func (d tplData) NewItem() string {
	var vals []string
	for _, f := range d.Fields {
		if v := f.DefaultGo(); v != "" {
			vals = append(vals, f.Name+": "+v)
		}
	}
	return "models." + d.Type + "{" + strings.Join(vals, ", ") + "}"
}

// Keep are the columns with a default whose empty value comes from the form and
// must be stored as is (model.Create applies the default otherwise).
func (d tplData) Keep() string {
	var out []string
	for _, f := range d.Fields {
		if f.DefaultGo() != "" {
			out = append(out, f.Column)
		}
	}
	return quoted(out)
}

func quoted(vals []string) string {
	for i, v := range vals {
		vals[i] = strconv.Quote(v)
	}
	return strings.Join(vals, ", ")
}

// Sortable, Filterable and Searchable are the column lists of the JSON API.
func (d tplData) Sortable() string {
	out := []string{"id"}
	for _, f := range d.Fields {
		if f.Kind != "text" {
			out = append(out, f.Column)
		}
	}
	return quoted(append(out, "created_at"))
}

func (d tplData) Filterable() string {
	var out []string
	for _, f := range d.Fields {
		if f.IsBool() || f.Unique {
			out = append(out, f.Column)
		}
	}
	return quoted(out)
}

func (d tplData) Searchable() string {
	var out []string
	for _, f := range d.Fields {
		if f.IsText() {
			out = append(out, f.Column)
		}
	}
	return quoted(out)
}

// TableFields are the columns shown in the list: the first five short ones.
func (d tplData) TableFields() []modelFieldSpec {
	var out []modelFieldSpec
	for _, f := range d.Fields {
		if f.Kind != "text" && len(out) < 5 {
			out = append(out, f)
		}
	}
	return out
}

// Columns is the columns attribute of <x-datatable>.
func (d tplData) Columns() string {
	out := "id:ID"
	for _, f := range d.TableFields() {
		out += "," + f.JSONName + ":" + f.Label
	}
	return out + ",created_at:Alta"
}

// ─── existing models ─────────────────────────────────────────────────────────

func modelFile(d tplData) string { return filepath.Join("app", "models", d.Snake+".go") }

// modelFields reads the columns of the struct typ in src, so make:crud works
// with a model that was written by hand. Hidden columns and the types that a
// form cannot edit (relations, JSON, slices) are left out.
func modelFields(src []byte, typ string) (fields []modelFieldSpec, uuid bool, err error) {
	file, err := parser.ParseFile(token.NewFileSet(), "", src, 0)
	if err != nil {
		return nil, false, err
	}
	var st *ast.StructType
	ast.Inspect(file, func(n ast.Node) bool {
		if ts, ok := n.(*ast.TypeSpec); ok && ts.Name.Name == typ {
			st, _ = ts.Type.(*ast.StructType)
		}
		return st == nil
	})
	if st == nil {
		return nil, false, fmt.Errorf("struct %s not found", typ)
	}
	for _, sf := range st.Fields.List {
		goType, nullable := typeName(sf.Type)
		if len(sf.Names) == 0 {
			uuid = uuid || goType == "model.UUIDBase"
			continue
		}
		tag := reflect.StructTag("")
		if sf.Tag != nil {
			raw, _ := strconv.Unquote(sf.Tag.Value)
			tag = reflect.StructTag(raw)
		}
		opts := strings.Split(tag.Get("db"), ",")
		has := func(name string) bool {
			for _, o := range opts[1:] {
				if key, _, _ := strings.Cut(o, ":"); key == name {
					return true
				}
			}
			return false
		}
		kind := map[string]string{"string": "string", "int": "int", "int32": "int", "int64": "int", "float32": "float", "float64": "float", "bool": "bool", "time.Time": "datetime"}[goType]
		if opts[0] == "-" || has("hidden") || has("hash") || has("pk") || kind == "" {
			continue
		}
		rules := "," + tag.Get("validate") + ","
		switch {
		case kind == "string" && has("type"):
			kind = "text"
		case kind == "string" && strings.Contains(rules, ",email,"):
			kind = "email"
		case kind == "string" && strings.Contains(rules, ",url,"):
			kind = "url"
		}
		for _, n := range sf.Names {
			if !n.IsExported() {
				continue
			}
			f := newField(n.Name, kind)
			f.GoType, f.Nullable, f.Unique = goType, nullable, has("unique")
			if nullable {
				f.GoType = "*" + goType
			}
			if opts[0] != "" {
				f.Column = opts[0]
			}
			if j, _, _ := strings.Cut(tag.Get("json"), ","); j == "-" {
				continue
			} else if j != "" {
				f.JSONName = j
			}
			if l := tag.Get("label"); l != "" {
				f.Label = l
			} else {
				f.Label = humanize(f.Column)
			}
			for _, o := range opts[1:] {
				if key, val, _ := strings.Cut(o, ":"); key == "default" && !nullable && checkDefault(kind, val) == nil {
					f.Default = val
				}
			}
			fields = append(fields, f)
		}
	}
	if len(fields) == 0 {
		return nil, false, errors.New("no editable fields found")
	}
	return fields, uuid, nil
}

func typeName(e ast.Expr) (name string, pointer bool) {
	switch t := e.(type) {
	case *ast.Ident:
		return t.Name, false
	case *ast.StarExpr:
		n, _ := typeName(t.X)
		return n, true
	case *ast.SelectorExpr:
		if x, ok := t.X.(*ast.Ident); ok {
			return x.Name + "." + t.Sel.Name, false
		}
	}
	return "", false
}
