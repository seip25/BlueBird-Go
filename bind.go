package bluebird

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"mime/multipart"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/seip25/bluebird-go/config"
	"github.com/seip25/bluebird-go/validate"
)

var fileHeaderType = reflect.TypeOf((*multipart.FileHeader)(nil))

// Bind decodes the request into a new T and validates it.
//
//	type LoginInput struct {
//	    Email    string `json:"email" validate:"trim,lower,required,email"`
//	    Password string `json:"password" validate:"required"`
//	}
//	in, err := bluebird.Bind[LoginInput](c)
//	if err != nil { return err } // 422 JSON with the errors (or the error page)
//
// JSON, urlencoded and multipart bodies are supported (query string for GET).
// Only fields of T are filled (anti mass-assignment) and fields tagged
// bind:"-" (ids, timestamps of model.Base, roles…) are always reset.
func Bind[T any](c *Ctx) (T, error) {
	var v T
	err := c.Bind(&v)
	return v, err
}

// Bind decodes into v (pointer to struct or map[string]any) and validates structs.
func (c *Ctx) Bind(v any) error {
	if err := c.Decode(v); err != nil {
		return err
	}
	if rv := reflect.ValueOf(v); rv.Kind() == reflect.Pointer && rv.Elem().Kind() == reflect.Struct {
		return validate.Struct(v, c.Lang())
	}
	return nil
}

// BindMap decodes the request body or query parameters into a dynamic map.
func (c *Ctx) BindMap(dst *map[string]any) error {
	if dst == nil {
		return errors.New("bind: nil destination map")
	}
	return c.Decode(dst)
}

var anyType = reflect.TypeOf((*any)(nil)).Elem()

func isBindableMap(t reflect.Type) bool {
	return t.Kind() == reflect.Map && t.Key().Kind() == reflect.String &&
		(t.Elem() == anyType || t.Elem().Kind() == reflect.String)
}

// Decode decodes into v (pointer to struct, *map[string]any, or *map[string]string) without validating.
func (c *Ctx) Decode(v any) error {
	rv := reflect.ValueOf(v)
	if rv.Kind() != reflect.Pointer || rv.IsNil() {
		return fmt.Errorf("bind: expected non-nil pointer to struct or map, got %T", v)
	}
	elem := rv.Elem()
	isStruct := elem.Kind() == reflect.Struct
	isMap := isBindableMap(elem.Type())
	if !isStruct && !isMap {
		return fmt.Errorf("bind: expected pointer to struct or map[string]any, got %T", v)
	}

	r := c.R
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	switch {
	case strings.HasPrefix(ct, "application/json"):
		body, err := c.RawBody()
		if err != nil {
			return err // includes *http.MaxBytesError (413)
		}
		if len(strings.TrimSpace(string(body))) > 0 {
			if isStruct {
				if err := decodeJSON(elem, body); err != nil {
					return err
				}
			} else if err := json.Unmarshal(body, v); err != nil {
				return BadRequest("invalid JSON: " + err.Error())
			}
		} else if isMap && elem.IsNil() {
			elem.Set(reflect.MakeMap(elem.Type()))
		}
	case strings.HasPrefix(ct, "multipart/form-data"):
		if err := c.parseMultipart(); err != nil {
			return BadRequest("invalid form")
		}
		if isStruct {
			if err := decodeValues(elem, r.MultipartForm.Value, r.MultipartForm.File); err != nil {
				return err
			}
		} else {
			decodeValuesToMap(elem, r.MultipartForm.Value)
		}
	case r.Method == http.MethodGet || r.Method == http.MethodHead || (r.Method == http.MethodDelete && r.ContentLength == 0):
		if isStruct {
			if err := decodeValues(elem, r.URL.Query(), nil); err != nil {
				return err
			}
		} else {
			decodeValuesToMap(elem, r.URL.Query())
		}
	default:
		if err := r.ParseForm(); err != nil {
			return BadRequest("invalid form")
		}
		if isStruct {
			if err := decodeValues(elem, r.PostForm, nil); err != nil {
				return err
			}
		} else {
			decodeValuesToMap(elem, r.PostForm)
		}
	}
	return nil
}

func decodeValuesToMap(dst reflect.Value, values url.Values) {
	if dst.IsNil() {
		dst.Set(reflect.MakeMap(dst.Type()))
	}
	isStringVal := dst.Type().Elem().Kind() == reflect.String
	for k, vs := range values {
		if k == "_csrf" || len(vs) == 0 {
			continue
		}
		if isStringVal {
			dst.SetMapIndex(reflect.ValueOf(k), reflect.ValueOf(vs[len(vs)-1]))
			continue
		}
		if len(vs) == 1 {
			dst.SetMapIndex(reflect.ValueOf(k), reflect.ValueOf(vs[0]))
		} else {
			cp := append([]string(nil), vs...)
			dst.SetMapIndex(reflect.ValueOf(k), reflect.ValueOf(cp))
		}
	}
}

// decodeJSON decodes field by field so that form submissions sent as JSON by
// bluebird.js ("active": "1", "age": "30") still fill bool/number fields.
func decodeJSON(rv reflect.Value, body []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		return BadRequest("invalid JSON: " + err.Error())
	}
	return decodeJSONFields(rv, raw)
}

func decodeJSONFields(rv reflect.Value, raw map[string]json.RawMessage) error {
	t := rv.Type()
	var errs validate.Errors
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		fv := rv.Field(i)
		if !f.IsExported() || f.Tag.Get("bind") == "-" {
			continue
		}
		if f.Anonymous && fv.Kind() == reflect.Struct && f.Tag.Get("json") == "" {
			if err := decodeJSONFields(fv, raw); err != nil {
				return err
			}
			continue
		}
		name := validate.FieldName(f)
		if name == "-" {
			continue
		}
		msg, ok := raw[name]
		if !ok {
			continue
		}
		if json.Unmarshal(msg, fv.Addr().Interface()) == nil {
			resetProtected(fv) // encoding/json does not know bind:"-"
			continue
		}
		// Lenient fallback: strings (or lists of strings) coming from forms.
		var vals []string
		var one string
		if json.Unmarshal(msg, &one) == nil {
			vals = []string{one}
		} else if json.Unmarshal(msg, &vals) != nil {
			var anyv any
			_ = json.Unmarshal(msg, &anyv)
			vals = []string{fmt.Sprint(anyv)}
		}
		if err := setField(fv, vals); err != nil {
			label := f.Tag.Get("label")
			if label == "" {
				label = name
			}
			errs = append(errs, validate.FieldError{Field: name, Rule: "type", Message: fmt.Sprintf("%s: %v", label, err)})
		}
	}
	if len(errs) > 0 {
		return errs
	}
	return nil
}

// resetProtected zeroes the fields tagged bind:"-" of a value decoded by
// encoding/json, at any depth: {"items":[{"price":1}]} cannot fill
// Items[].Price when it is protected. Fields of the struct itself are never
// decoded, so they keep the value they had.
func resetProtected(rv reflect.Value) {
	switch rv.Kind() {
	case reflect.Pointer:
		if !rv.IsNil() {
			resetProtected(rv.Elem())
		}
	case reflect.Slice, reflect.Array:
		if !mayHaveFields(rv.Type().Elem()) {
			return
		}
		for i := 0; i < rv.Len(); i++ {
			resetProtected(rv.Index(i))
		}
	case reflect.Map:
		if !mayHaveFields(rv.Type().Elem()) {
			return
		}
		for _, k := range rv.MapKeys() {
			v := reflect.New(rv.Type().Elem()).Elem()
			v.Set(rv.MapIndex(k))
			resetProtected(v)
			rv.SetMapIndex(k, v)
		}
	case reflect.Struct:
		t := rv.Type()
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			if !f.IsExported() && !f.Anonymous {
				continue
			}
			fv := rv.Field(i)
			if f.Tag.Get("bind") == "-" {
				if fv.CanSet() {
					fv.SetZero()
				}
				continue
			}
			if mayHaveFields(f.Type) {
				resetProtected(fv)
			}
		}
	}
}

func mayHaveFields(t reflect.Type) bool {
	switch t.Kind() {
	case reflect.Struct, reflect.Pointer, reflect.Slice, reflect.Array, reflect.Map:
		return true
	}
	return false
}

func formName(f reflect.StructField) string {
	if tag := f.Tag.Get("form"); tag != "" {
		name, _, _ := strings.Cut(tag, ",")
		return name
	}
	return validate.FieldName(f)
}

func decodeValues(rv reflect.Value, values url.Values, files map[string][]*multipart.FileHeader) error {
	t := rv.Type()
	var errs validate.Errors
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		fv := rv.Field(i)
		if !f.IsExported() || f.Tag.Get("bind") == "-" {
			continue
		}
		if f.Anonymous && fv.Kind() == reflect.Struct && f.Tag.Get("json") == "" && f.Tag.Get("form") == "" {
			if err := decodeValues(fv, values, files); err != nil {
				return err
			}
			continue
		}
		name := formName(f)
		if name == "-" {
			continue
		}
		// Files.
		if f.Type == fileHeaderType {
			if fh := files[name]; len(fh) > 0 {
				fv.Set(reflect.ValueOf(fh[0]))
			}
			continue
		}
		if f.Type == reflect.TypeOf([]*multipart.FileHeader{}) {
			if fh := files[name]; len(fh) > 0 {
				fv.Set(reflect.ValueOf(fh))
			}
			continue
		}
		vals, ok := values[name]
		if !ok {
			vals, ok = values[name+"[]"]
		}
		if !ok {
			if fv.Kind() == reflect.Bool {
				fv.SetBool(false) // unchecked checkbox
			}
			continue
		}
		if err := setField(fv, vals); err != nil {
			label := f.Tag.Get("label")
			if label == "" {
				label = name
			}
			errs = append(errs, validate.FieldError{Field: name, Rule: "type", Message: fmt.Sprintf("%s: %v", label, err)})
		}
	}
	if len(errs) > 0 {
		return errs
	}
	return nil
}

func setField(fv reflect.Value, vals []string) error {
	if fv.Kind() == reflect.Pointer {
		if len(vals) == 0 || vals[0] == "" {
			return nil
		}
		p := reflect.New(fv.Type().Elem())
		if err := setField(p.Elem(), vals); err != nil {
			return err
		}
		fv.Set(p)
		return nil
	}
	if fv.Kind() == reflect.Slice && fv.Type().Elem().Kind() != reflect.Uint8 {
		s := reflect.MakeSlice(fv.Type(), 0, len(vals))
		for _, v := range vals {
			if v == "" {
				continue
			}
			e := reflect.New(fv.Type().Elem()).Elem()
			if err := setScalar(e, v); err != nil {
				return err
			}
			s = reflect.Append(s, e)
		}
		fv.Set(s)
		return nil
	}
	v := ""
	if len(vals) > 0 {
		v = vals[len(vals)-1] // last wins (checkbox hidden fallback + checkbox)
	}
	return setScalar(fv, v)
}

func setScalar(fv reflect.Value, s string) error {
	// Strings are kept as sent, like in JSON: a password may start or end with a
	// space. Use validate:"trim" to remove them.
	raw := s
	s = strings.TrimSpace(s)
	if fv.Type() == reflect.TypeOf(time.Time{}) {
		if s == "" {
			return nil
		}
		for _, layout := range []string{time.RFC3339, "2006-01-02T15:04", "2006-01-02 15:04:05", "2006-01-02"} {
			if t, err := time.ParseInLocation(layout, s, config.Location()); err == nil {
				fv.Set(reflect.ValueOf(t))
				return nil
			}
		}
		return errors.New("invalid date")
	}
	switch fv.Kind() {
	case reflect.String:
		fv.SetString(raw)
	case reflect.Bool:
		switch strings.ToLower(s) {
		case "1", "true", "on", "yes", "y":
			fv.SetBool(true)
		default:
			fv.SetBool(false)
		}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		if s == "" {
			return nil
		}
		n, err := strconv.ParseInt(s, 10, fv.Type().Bits())
		if err != nil {
			return errors.New("must be an integer")
		}
		fv.SetInt(n)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		if s == "" {
			return nil
		}
		n, err := strconv.ParseUint(s, 10, fv.Type().Bits())
		if err != nil {
			return errors.New("must be a positive integer")
		}
		fv.SetUint(n)
	case reflect.Float32, reflect.Float64:
		if s == "" {
			return nil
		}
		n, err := strconv.ParseFloat(strings.ReplaceAll(s, ",", "."), fv.Type().Bits())
		if err != nil || math.IsNaN(n) || math.IsInf(n, 0) { // neither can be stored nor sent as JSON
			return errors.New("must be a number")
		}
		fv.SetFloat(n)
	default:
		if fv.CanAddr() {
			if u, ok := fv.Addr().Interface().(interface{ UnmarshalText([]byte) error }); ok {
				return u.UnmarshalText([]byte(s))
			}
		}
		return fmt.Errorf("unsupported field type %s", fv.Type())
	}
	return nil
}
