// Package validate validates structs with `validate` tags.
//
//	type Register struct {
//	    Name     string `json:"name" validate:"trim,required,min=2,max=100" label:"Nombre"`
//	    Email    string `json:"email" validate:"trim,lower,required,email"`
//	    Password string `json:"password" validate:"required,password"`
//	    Confirm  string `json:"confirm" validate:"required,match=Password"`
//	    Role     string `json:"role" validate:"in=user|admin"`
//	}
//	err := validate.Struct(&in, "es") // nil or validate.Errors
//
// Modifiers (trim, lower, upper, xss) change the value before the rules run,
// so pass a pointer. A rule other than required is skipped when the value is
// empty: add "required" to make it mandatory. "pattern=" must be the last rule
// because the regular expression may contain commas.
//
// The structs inside lists are validated too (errors in "items.0.price"), and
// the rules after "dive" apply to each element of a list:
//
//	Tags []string `json:"tags" validate:"max=10,dive,trim,required,max=30"`
package validate

import (
	"fmt"
	"html"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"unicode"
)

// FieldError is one failed rule.
type FieldError struct {
	Field   string `json:"field"`
	Rule    string `json:"rule"`
	Message string `json:"message"`
}

// Errors is the error returned by Struct. It is a list so it serializes as
// [{"field": "...", "rule": "...", "message": "..."}].
type Errors []FieldError

func (e Errors) Error() string {
	msgs := make([]string, len(e))
	for i, f := range e {
		msgs[i] = f.Message
	}
	return strings.Join(msgs, "; ")
}

// Get returns the first message for a field ("" if valid).
func (e Errors) Get(field string) string {
	for _, f := range e {
		if f.Field == field {
			return f.Message
		}
	}
	return ""
}

// Has reports whether field has an error.
func (e Errors) Has(field string) bool { return e.Get(field) != "" }

// Map returns field → first message.
func (e Errors) Map() map[string]string {
	out := map[string]string{}
	for _, f := range e {
		if _, ok := out[f.Field]; !ok {
			out[f.Field] = f.Message
		}
	}
	return out
}

// Messages returns all messages.
func (e Errors) Messages() []string {
	out := make([]string, len(e))
	for i, f := range e {
		out[i] = f.Message
	}
	return out
}

// Add appends a custom error (e.g. "email already registered").
func (e *Errors) Add(field, message string) {
	*e = append(*e, FieldError{Field: field, Rule: "custom", Message: message})
}

// New returns an Errors with a single custom message.
func New(field, message string) Errors {
	return Errors{{Field: field, Rule: "custom", Message: message}}
}

// RuleFunc validates a non-empty value. field is the struct value of the
// field, param the text after "=", parent the struct that contains it.
type RuleFunc func(field reflect.Value, param string, parent reflect.Value) bool

var (
	customMu    sync.RWMutex
	customRules = map[string]RuleFunc{}
)

// Register adds a custom rule. messages maps language → text ("{field}",
// "{param}" are replaced).
//
//	validate.Register("dni", func(v reflect.Value, _ string, _ reflect.Value) bool {
//	    return len(v.String()) == 8
//	}, map[string]string{"es": "{field} debe ser un DNI válido"})
func Register(name string, fn RuleFunc, messages map[string]string) {
	customMu.Lock()
	customRules[name] = fn
	customMu.Unlock()
	for lang, msg := range messages {
		SetMessage(lang, name, msg)
	}
}

type rule struct {
	name  string
	param string
}

type fieldInfo struct {
	index   int
	name    string // name in errors (json/form tag)
	label   string
	message string
	rules   []rule
	dive    []rule // rules after "dive": they apply to each element of a list
	nested  bool
	list    bool // slice, array or map: its elements are validated too
}

var structCache sync.Map // reflect.Type → []fieldInfo

var modifiers = map[string]bool{"trim": true, "lower": true, "upper": true, "xss": true, "omitempty": true}

func parseRules(tag string) []rule {
	var rules []rule
	for tag != "" {
		var part string
		if strings.HasPrefix(tag, "pattern=") || strings.HasPrefix(tag, "regex=") {
			part, tag = tag, ""
		} else if i := strings.IndexByte(tag, ','); i >= 0 {
			part, tag = tag[:i], tag[i+1:]
		} else {
			part, tag = tag, ""
		}
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		name, param, _ := strings.Cut(part, "=")
		rules = append(rules, rule{name: strings.TrimSpace(name), param: param})
	}
	return rules
}

// FieldName returns the name used for a struct field in errors and forms:
// json tag, then form tag, then snake_case.
func FieldName(f reflect.StructField) string {
	for _, key := range []string{"json", "form"} {
		if tag := f.Tag.Get(key); tag != "" && tag != "-" {
			if name, _, _ := strings.Cut(tag, ","); name != "" {
				return name
			}
		}
	}
	return Snake(f.Name)
}

// Snake converts CamelCase to snake_case (UserID → user_id).
func Snake(s string) string {
	var b strings.Builder
	runes := []rune(s)
	for i, r := range runes {
		if unicode.IsUpper(r) {
			if i > 0 && (unicode.IsLower(runes[i-1]) || (i+1 < len(runes) && unicode.IsLower(runes[i+1]) && unicode.IsUpper(runes[i-1]))) {
				b.WriteByte('_')
			}
			b.WriteRune(unicode.ToLower(r))
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func infoFor(t reflect.Type) []fieldInfo {
	if v, ok := structCache.Load(t); ok {
		return v.([]fieldInfo)
	}
	var out []fieldInfo
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		tag := f.Tag.Get("validate")
		ft := f.Type
		for ft.Kind() == reflect.Pointer {
			ft = ft.Elem()
		}
		nested := isPlainStruct(ft) && tag != "-"
		list := ft.Kind() == reflect.Slice || ft.Kind() == reflect.Array || ft.Kind() == reflect.Map
		if tag == "" && !nested && !(list && holdsStructs(ft)) {
			continue
		}
		if tag == "-" {
			continue
		}
		name := FieldName(f)
		if f.Anonymous && f.Tag.Get("json") == "" {
			name = ""
		}
		label := f.Tag.Get("label")
		if label == "" {
			label = name
		}
		fi := fieldInfo{index: i, name: name, label: label, message: f.Tag.Get("message"), rules: parseRules(tag), nested: nested}
		for j, r := range fi.rules {
			if r.name == "dive" {
				if !list {
					panic(fmt.Sprintf("validate: dive on field %s.%s, which is not a list", t.Name(), f.Name))
				}
				fi.rules, fi.dive = fi.rules[:j:j], fi.rules[j+1:]
				break
			}
		}
		fi.list = list && (len(fi.dive) > 0 || holdsStructs(ft))
		out = append(out, fi)
	}
	structCache.Store(t, out)
	return out
}

func isPlainStruct(t reflect.Type) bool {
	return t.Kind() == reflect.Struct && t.PkgPath() != "time"
}

// holdsStructs reports whether the elements of a list are structs.
func holdsStructs(t reflect.Type) bool {
	e := t.Elem()
	for e.Kind() == reflect.Pointer {
		e = e.Elem()
	}
	return isPlainStruct(e)
}

// validateList validates each element: field "items.0.price", "tags.2".
func validateList(list, parent reflect.Value, fi fieldInfo, name, lang string, errs *Errors) {
	each := func(key string, el reflect.Value) {
		elName := name + "." + key
		if len(fi.dive) > 0 {
			applyModifiers(el, fi.dive)
			item := fieldInfo{label: fi.label, message: fi.message, rules: fi.dive}
			if failed := checkField(el, parent, item, elName, lang); failed != nil {
				*errs = append(*errs, *failed)
				return
			}
		}
		if inner := deref(el); inner.Kind() == reflect.Struct && isPlainStruct(inner.Type()) {
			validateStruct(inner, elName, lang, errs)
		}
	}
	switch list.Kind() {
	case reflect.Slice, reflect.Array:
		for i := 0; i < list.Len() && len(*errs) < maxListErrors; i++ {
			each(strconv.Itoa(i), list.Index(i))
		}
	case reflect.Map:
		for _, k := range list.MapKeys() {
			if len(*errs) >= maxListErrors {
				return
			}
			// Elements of a map cannot be changed in place (trim, lower…).
			el := reflect.New(list.Type().Elem()).Elem()
			el.Set(list.MapIndex(k))
			each(fmt.Sprint(k.Interface()), el)
			list.SetMapIndex(k, el)
		}
	}
}

// maxListErrors bounds the answer to a request with a huge invalid list.
const maxListErrors = 100

// Struct validates v (a struct or pointer to struct). It returns nil or Errors.
func Struct(v any, lang ...string) error {
	l := ""
	if len(lang) > 0 {
		l = lang[0]
	}
	rv := reflect.ValueOf(v)
	for rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return nil
		}
		rv = rv.Elem()
	}
	if rv.Kind() != reflect.Struct {
		return fmt.Errorf("validate: expected struct, got %s", rv.Kind())
	}
	var errs Errors
	validateStruct(rv, "", l, &errs)
	if len(errs) == 0 {
		return nil
	}
	return errs
}

func validateStruct(rv reflect.Value, prefix, lang string, errs *Errors) {
	for _, fi := range infoFor(rv.Type()) {
		fv := rv.Field(fi.index)
		name := fi.name
		if prefix != "" && name != "" {
			name = prefix + "." + name
		} else if name == "" {
			name = prefix
		}
		applyModifiers(fv, fi.rules)
		if failed := checkField(fv, rv, fi, name, lang); failed != nil {
			*errs = append(*errs, *failed)
			continue
		}
		if fi.nested {
			inner := fv
			for inner.Kind() == reflect.Pointer {
				if inner.IsNil() {
					break
				}
				inner = inner.Elem()
			}
			if inner.Kind() == reflect.Struct {
				validateStruct(inner, name, lang, errs)
			}
		}
		if fi.list {
			validateList(deref(fv), rv, fi, name, lang, errs)
		}
	}
}

func applyModifiers(fv reflect.Value, rules []rule) {
	target := fv
	for target.Kind() == reflect.Pointer && !target.IsNil() {
		target = target.Elem()
	}
	if target.Kind() != reflect.String || !target.CanSet() {
		return
	}
	for _, r := range rules {
		s := target.String()
		switch r.name {
		case "trim":
			target.SetString(strings.TrimSpace(s))
		case "lower":
			target.SetString(strings.ToLower(s))
		case "upper":
			target.SetString(strings.ToUpper(s))
		case "xss":
			target.SetString(EscapeHTML(s))
		}
	}
}

func checkField(fv, parent reflect.Value, fi fieldInfo, name, lang string) *FieldError {
	empty := isEmpty(fv)
	for _, r := range fi.rules {
		if modifiers[r.name] {
			continue
		}
		var ok bool
		switch r.name {
		case "required":
			ok = !empty
		case "nullable", "optional":
			continue
		default:
			if empty {
				continue
			}
			fn := builtin[r.name]
			if fn == nil {
				customMu.RLock()
				fn = customRules[r.name]
				customMu.RUnlock()
			}
			if fn == nil {
				panic(fmt.Sprintf("validate: unknown rule %q on field %s", r.name, name))
			}
			ok = fn(deref(fv), r.param, parent)
		}
		if !ok {
			msg := fi.message
			if msg == "" {
				msg = message(lang, ruleKey(r.name, fv), fi.label, displayParam(r))
			}
			return &FieldError{Field: name, Rule: r.name, Message: msg}
		}
	}
	return nil
}

func displayParam(r rule) string {
	if r.name == "in" || r.name == "not_in" {
		return strings.ReplaceAll(r.param, "|", ", ")
	}
	return r.param
}

// ruleKey distinguishes min/max messages for strings, numbers and lists.
func ruleKey(name string, fv reflect.Value) string {
	if name != "min" && name != "max" && name != "len" {
		return name
	}
	switch deref(fv).Kind() {
	case reflect.String:
		return name + ".string"
	case reflect.Slice, reflect.Map, reflect.Array:
		return name + ".list"
	default:
		return name + ".number"
	}
}

func deref(v reflect.Value) reflect.Value {
	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.IsNil() {
			return v
		}
		v = v.Elem()
	}
	return v
}

func isEmpty(v reflect.Value) bool {
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if v.IsNil() {
			return true
		}
		return isEmpty(v.Elem())
	case reflect.String:
		return strings.TrimSpace(v.String()) == ""
	case reflect.Slice, reflect.Map, reflect.Array:
		return v.Len() == 0
	case reflect.Bool:
		return !v.Bool()
	case reflect.Struct:
		if t, ok := v.Interface().(interface{ IsZero() bool }); ok {
			return t.IsZero()
		}
		return false
	}
	return v.IsZero()
}

// EscapeHTML escapes <, >, &, ' and ".
func EscapeHTML(s string) string { return html.EscapeString(s) }
