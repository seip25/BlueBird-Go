package model

import (
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/seip25/bluebird-go/validate"
)

// Field describes a mapped struct field (column).
type Field struct {
	Name       string // Go field name
	Column     string
	Index      []int
	Type       reflect.Type
	PK         bool
	Auto       bool // auto increment
	UUID       bool // generate a UUID v4 on create
	Unique     bool
	Indexed    bool
	Nullable   bool
	Hidden     bool // excluded from SELECT unless WithHidden()
	Hash       bool // hashed with argon2id on create/update
	Size       int
	Default    string
	HasDefault bool
	SQLType    string // explicit type:...
	References string // "users" or "users.id"
	OnDelete   string
	OnUpdate   string
	JSON       bool // stored as JSON text
}

// Meta describes a model.
type Meta struct {
	Type      reflect.Type
	Name      string
	Table     string
	Fields    []*Field
	PK        *Field
	CreatedAt *Field
	UpdatedAt *Field
	DeletedAt *Field
	columns   map[string]*Field
}

// Field returns the field mapped to column (nil if none).
func (m *Meta) Field(column string) *Field { return m.columns[column] }

// Columns returns the column names, optionally including hidden ones.
func (m *Meta) Columns(withHidden bool) []string {
	out := make([]string, 0, len(m.Fields))
	for _, f := range m.Fields {
		if f.Hidden && !withHidden {
			continue
		}
		out = append(out, f.Column)
	}
	return out
}

// SoftDeletes reports whether the model has a deleted_at column.
func (m *Meta) SoftDeletes() bool { return m.DeletedAt != nil }

var (
	metaCache sync.Map
	timeType  = reflect.TypeOf(time.Time{})
	scanner   = reflect.TypeOf((*sql.Scanner)(nil)).Elem()
	valuer    = reflect.TypeOf((*driver.Valuer)(nil)).Elem()
	baseType  = reflect.TypeOf(Base{})
	uuidBase  = reflect.TypeOf(UUIDBase{})
)

// MetaOf returns (and caches) the metadata of a model value or type.
func MetaOf(v any) (*Meta, error) {
	var t reflect.Type
	switch x := v.(type) {
	case reflect.Type:
		t = x
	default:
		t = reflect.TypeOf(v)
	}
	for t != nil && (t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice) {
		t = t.Elem()
	}
	if t == nil || t.Kind() != reflect.Struct {
		return nil, fmt.Errorf("model: %v is not a struct", t)
	}
	if m, ok := metaCache.Load(t); ok {
		return m.(*Meta), nil
	}
	m := &Meta{Type: t, Name: t.Name(), columns: map[string]*Field{}}
	if tn, ok := reflect.New(t).Interface().(interface{ TableName() string }); ok {
		m.Table = tn.TableName()
	} else {
		m.Table = Plural(validate.Snake(t.Name()))
	}
	if err := collect(m, t, nil); err != nil {
		return nil, err
	}
	if m.PK == nil {
		if f := m.columns["id"]; f != nil {
			f.PK = true
			m.PK = f
		}
	}
	if m.PK == nil {
		return nil, fmt.Errorf("model: %s has no primary key (embed model.Base or tag a field db:\"id,pk\")", t.Name())
	}
	for col, ptr := range map[string]**Field{"created_at": &m.CreatedAt, "updated_at": &m.UpdatedAt, "deleted_at": &m.DeletedAt} {
		if f := m.columns[col]; f != nil && baseKind(f.Type) == timeType {
			*ptr = f
		}
	}
	actual, _ := metaCache.LoadOrStore(t, m)
	return actual.(*Meta), nil
}

// MustMeta is MetaOf that panics.
func MustMeta(v any) *Meta {
	m, err := MetaOf(v)
	if err != nil {
		panic(err)
	}
	return m
}

func baseKind(t reflect.Type) reflect.Type {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return t
}

func collect(m *Meta, t reflect.Type, index []int) error {
	for i := 0; i < t.NumField(); i++ {
		sf := t.Field(i)
		tag := sf.Tag.Get("db")
		if tag == "-" || (!sf.IsExported() && !sf.Anonymous) {
			continue
		}
		idx := append(append([]int{}, index...), i)
		ft := sf.Type
		// Embedded structs without a db tag are flattened (model.Base, mixins).
		if sf.Anonymous && tag == "" && ft.Kind() == reflect.Struct && !ft.Implements(scanner) && !reflect.PointerTo(ft).Implements(scanner) {
			if err := collect(m, ft, idx); err != nil {
				return err
			}
			continue
		}
		if !sf.IsExported() || isRelation(ft) {
			continue
		}
		f := &Field{Name: sf.Name, Index: idx, Type: ft}
		parts := strings.Split(tag, ",")
		f.Column = strings.TrimSpace(parts[0])
		if f.Column == "" {
			f.Column = validate.Snake(sf.Name)
		}
		for _, opt := range parts[1:] {
			key, val, _ := strings.Cut(strings.TrimSpace(opt), ":")
			switch strings.ToLower(key) {
			case "pk", "primary":
				f.PK = true
			case "auto", "autoincrement":
				f.Auto = true
			case "uuid":
				f.UUID = true
			case "unique":
				f.Unique = true
			case "index":
				f.Indexed = true
			case "nullable", "null":
				f.Nullable = true
			case "hidden":
				f.Hidden = true
			case "hash":
				f.Hash = true
			case "json":
				f.JSON = true
			case "size", "length":
				f.Size, _ = strconv.Atoi(val)
			case "default":
				f.Default, f.HasDefault = val, true
			case "type":
				f.SQLType = val
			case "references", "ref", "fk":
				f.References = val
			case "ondelete":
				f.OnDelete = strings.ToUpper(strings.ReplaceAll(val, "_", " "))
			case "onupdate":
				f.OnUpdate = strings.ToUpper(strings.ReplaceAll(val, "_", " "))
			case "":
			default:
				return fmt.Errorf("model: %s.%s: unknown db option %q", t.Name(), sf.Name, key)
			}
		}
		if ft.Kind() == reflect.Pointer {
			f.Nullable = true
		}
		bt := baseKind(ft)
		if !f.JSON && !bt.Implements(scanner) && !reflect.PointerTo(bt).Implements(scanner) && !bt.Implements(valuer) {
			switch bt.Kind() {
			case reflect.Map, reflect.Struct:
				f.JSON = bt != timeType
			case reflect.Slice:
				f.JSON = bt.Elem().Kind() != reflect.Uint8
			}
		}
		if _, dup := m.columns[f.Column]; dup {
			return fmt.Errorf("model: %s: duplicated column %q", t.Name(), f.Column)
		}
		if f.PK && m.PK == nil {
			m.PK = f
		}
		m.Fields = append(m.Fields, f)
		m.columns[f.Column] = f
	}
	return nil
}

// isRelation reports whether t is (a slice/pointer of) a struct that embeds
// model.Base or model.UUIDBase: such fields are relations, not columns.
func isRelation(t reflect.Type) bool {
	for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct {
		return false
	}
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if f.Anonymous && (f.Type == baseType || f.Type == uuidBase) {
			return true
		}
	}
	return false
}

// value returns the driver value of the field in struct value rv.
func (f *Field) value(rv reflect.Value) (any, error) {
	fv := rv.FieldByIndex(f.Index)
	if fv.Kind() == reflect.Pointer && fv.IsNil() {
		return nil, nil
	}
	if f.JSON {
		if (fv.Kind() == reflect.Map || fv.Kind() == reflect.Slice) && fv.IsNil() {
			if f.Nullable {
				return nil, nil
			}
		}
		b, err := json.Marshal(fv.Interface())
		if err != nil {
			return nil, fmt.Errorf("model: marshal %s: %w", f.Column, err)
		}
		return string(b), nil
	}
	v := fv.Interface()
	if fv.Kind() == reflect.Pointer && !fv.Type().Implements(valuer) {
		v = fv.Elem().Interface()
	}
	if t, ok := v.(time.Time); ok {
		if t.IsZero() && f.Nullable {
			return nil, nil
		}
		return t.UTC(), nil
	}
	return v, nil
}

// dest returns a scan destination for the field of rv.
func (f *Field) dest(rv reflect.Value) any {
	ptr := rv.FieldByIndex(f.Index).Addr().Interface()
	if f.JSON {
		return &jsonScanner{target: ptr}
	}
	if f.References != "" {
		// A reference added to a table with rows is NULL in the old ones (see
		// migrate.AddColumn): read it as the zero value.
		switch p := ptr.(type) {
		case *int64:
			return &nullable[int64]{p}
		case *int:
			return &nullable[int]{p}
		case *int32:
			return &nullable[int32]{p}
		case *uint64:
			return &nullable[uint64]{p}
		case *uint:
			return &nullable[uint]{p}
		case *string:
			return &nullable[string]{p}
		}
	}
	return ptr
}

type nullable[T any] struct{ target *T }

func (n *nullable[T]) Scan(src any) error {
	var v sql.Null[T]
	if err := v.Scan(src); err != nil {
		return err
	}
	*n.target = v.V
	return nil
}

type jsonScanner struct{ target any }

func (j *jsonScanner) Scan(src any) error {
	var data []byte
	switch v := src.(type) {
	case nil:
		return nil
	case string:
		data = []byte(v)
	case []byte:
		data = v
	default:
		return fmt.Errorf("model: cannot scan %T into JSON field", src)
	}
	if len(data) == 0 {
		return nil
	}
	return json.Unmarshal(data, j.target)
}

// setDefault parses Default into the field when it holds its zero value.
func (f *Field) setDefault(rv reflect.Value) error {
	if !f.HasDefault || strings.EqualFold(f.Default, "null") || strings.EqualFold(f.Default, "current_timestamp") {
		return nil
	}
	fv := rv.FieldByIndex(f.Index)
	if !fv.IsZero() {
		return nil
	}
	target := fv
	if fv.Kind() == reflect.Pointer {
		target = reflect.New(fv.Type().Elem()).Elem()
	}
	d := strings.Trim(f.Default, "'\"")
	switch target.Kind() {
	case reflect.String:
		target.SetString(d)
	case reflect.Bool:
		b, err := strconv.ParseBool(d)
		if err != nil {
			return fmt.Errorf("model: default of %s: %w", f.Column, err)
		}
		target.SetBool(b)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n, err := strconv.ParseInt(d, 10, 64)
		if err != nil {
			return fmt.Errorf("model: default of %s: %w", f.Column, err)
		}
		target.SetInt(n)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		n, err := strconv.ParseUint(d, 10, 64)
		if err != nil {
			return fmt.Errorf("model: default of %s: %w", f.Column, err)
		}
		target.SetUint(n)
	case reflect.Float32, reflect.Float64:
		n, err := strconv.ParseFloat(d, 64)
		if err != nil {
			return fmt.Errorf("model: default of %s: %w", f.Column, err)
		}
		target.SetFloat(n)
	default:
		return nil
	}
	if fv.Kind() == reflect.Pointer {
		fv.Set(target.Addr())
	}
	return nil
}

// Plural returns a naive English plural (user → users, category → categories).
func Plural(s string) string {
	if s == "" {
		return s
	}
	lower := strings.ToLower(s)
	switch {
	case strings.HasSuffix(lower, "y") && len(s) > 1 && !strings.ContainsRune("aeiou", rune(lower[len(lower)-2])):
		return s[:len(s)-1] + "ies"
	case strings.HasSuffix(lower, "s"), strings.HasSuffix(lower, "x"), strings.HasSuffix(lower, "z"),
		strings.HasSuffix(lower, "ch"), strings.HasSuffix(lower, "sh"):
		return s + "es"
	}
	return s + "s"
}

// Singular returns a naive singular (users → user, categories → category).
func Singular(s string) string {
	lower := strings.ToLower(s)
	switch {
	case strings.HasSuffix(lower, "ies"):
		return s[:len(s)-3] + "y"
	case strings.HasSuffix(lower, "ses"), strings.HasSuffix(lower, "xes"), strings.HasSuffix(lower, "ches"), strings.HasSuffix(lower, "shes"):
		return s[:len(s)-2]
	case strings.HasSuffix(lower, "s") && !strings.HasSuffix(lower, "ss"):
		return s[:len(s)-1]
	}
	return s
}

// Pascal converts snake_case to PascalCase.
func Pascal(s string) string {
	var b strings.Builder
	up := true
	for _, r := range s {
		if r == '_' || r == '-' || r == ' ' {
			up = true
			continue
		}
		if up {
			b.WriteRune(unicode.ToUpper(r))
			up = false
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}
