// Package model is a lightweight ORM built on generics and struct tags.
//
//	type User struct {
//	    model.Base                 // id, created_at, updated_at
//	    model.SoftDeletes          // deleted_at (optional)
//	    Name     string `db:"name,size:150" json:"name" validate:"required,min=2"`
//	    Email    string `db:"email,unique" json:"email" validate:"required,email"`
//	    Password string `db:"password,hidden,hash" json:"-" validate:"required,password"`
//	    Role     string `db:"role,default:user" json:"role" bind:"-"`
//	}
//
//	func init() { model.Register(&User{}) } // used by make:migration
//
//	err := model.Create(ctx, &u)
//	u, err := model.Find[User](ctx, 1)
//	admins, err := model.Query[User](ctx).Where("role = ?", "admin").Order("name").All()
//
// The same struct defines validation (validate tags), the schema used by
// migrations (db tags) and the fields accepted by Bind (json/form tags).
package model

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/seip25/bluebird-go/db"
	"github.com/seip25/bluebird-go/hash"
)

// Base adds an auto-increment id and timestamps.
type Base struct {
	ID        int64     `db:"id,pk,auto" json:"id" bind:"-"`
	CreatedAt time.Time `db:"created_at" json:"created_at" bind:"-"`
	UpdatedAt time.Time `db:"updated_at" json:"updated_at" bind:"-"`
}

// GetID returns the id (used by relations helpers).
func (b Base) GetID() int64 { return b.ID }

// UUIDBase adds a UUID v4 primary key and timestamps.
type UUIDBase struct {
	ID        string    `db:"id,pk,uuid,size:36" json:"id" bind:"-"`
	CreatedAt time.Time `db:"created_at" json:"created_at" bind:"-"`
	UpdatedAt time.Time `db:"updated_at" json:"updated_at" bind:"-"`
}

// SoftDeletes adds deleted_at: Delete marks the row instead of removing it.
type SoftDeletes struct {
	DeletedAt *time.Time `db:"deleted_at,index" json:"deleted_at,omitempty" bind:"-"`
}

// Trashed reports whether the row is soft deleted.
func (s SoftDeletes) Trashed() bool { return s.DeletedAt != nil }

// Hooks: implement any of these on the model (pointer receiver).
type (
	BeforeCreater interface {
		BeforeCreate(ctx context.Context) error
	}
	AfterCreater interface {
		AfterCreate(ctx context.Context) error
	}
	BeforeUpdater interface {
		BeforeUpdate(ctx context.Context) error
	}
	AfterUpdater interface {
		AfterUpdate(ctx context.Context) error
	}
	BeforeDeleter interface {
		BeforeDelete(ctx context.Context) error
	}
	AfterDeleter interface {
		AfterDelete(ctx context.Context) error
	}
)

// Databaser lets a model use a connection other than db.Default().
type Databaser interface{ Database() *db.DB }

var (
	// ErrNotFound is returned by First/Find when no row matches.
	ErrNotFound = db.ErrNotFound
	// ErrNoConditions protects against UPDATE/DELETE without WHERE.
	ErrNoConditions = errors.New("model: refusing to update/delete without conditions")
)

// ─── Registry ────────────────────────────────────────────────────────────────

var (
	regMu    sync.Mutex
	registry []*Meta
)

// Register adds models to the registry used by make:migration.
func Register(models ...any) {
	regMu.Lock()
	defer regMu.Unlock()
	for _, m := range models {
		meta := MustMeta(m)
		dup := false
		for _, r := range registry {
			if r.Type == meta.Type {
				dup = true
				break
			}
		}
		if !dup {
			registry = append(registry, meta)
		}
	}
}

// Registered returns the registered models.
func Registered() []*Meta {
	regMu.Lock()
	defer regMu.Unlock()
	return append([]*Meta(nil), registry...)
}

// ─── Helpers ─────────────────────────────────────────────────────────────────

func dbFor(ctx context.Context, meta *Meta) *db.DB {
	if d, ok := reflect.New(meta.Type).Interface().(Databaser); ok {
		if conn := d.Database(); conn != nil {
			return conn
		}
	}
	if conn := db.ContextDB(ctx); conn != nil {
		return conn
	}
	return db.Default()
}

func elem[T any](v *T) (reflect.Value, *Meta, error) {
	if v == nil {
		return reflect.Value{}, nil, errors.New("model: nil value")
	}
	meta, err := MetaOf(v)
	if err != nil {
		return reflect.Value{}, nil, err
	}
	return reflect.ValueOf(v).Elem(), meta, nil
}

func now() time.Time { return time.Now().UTC().Truncate(time.Microsecond) }

// NewUUID returns a random UUID v4.
func NewUUID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func hashField(f *Field, fv reflect.Value) error {
	if !f.Hash {
		return nil
	}
	if fv.Kind() == reflect.Pointer {
		if fv.IsNil() {
			return nil
		}
		fv = fv.Elem()
	}
	if fv.Kind() != reflect.String {
		return nil
	}
	s := fv.String()
	if s == "" || hash.IsHashed(s) {
		return nil
	}
	h, err := hash.Make(s)
	if err != nil {
		return err
	}
	fv.SetString(h)
	return nil
}

func setTime(f *Field, rv reflect.Value, t time.Time) {
	if f == nil {
		return
	}
	fv := rv.FieldByIndex(f.Index)
	if fv.Kind() == reflect.Pointer {
		fv.Set(reflect.ValueOf(&t))
	} else {
		fv.Set(reflect.ValueOf(t))
	}
}

// ─── CRUD ────────────────────────────────────────────────────────────────────

// Create inserts v: applies defaults, timestamps, UUID and hash fields, runs
// hooks and sets the generated id.
//
// A field with a zero value gets its default (db:"…,default:x"). keep lists the
// columns whose zero value is intentional, such as an unchecked checkbox of a
// field with default:true.
func Create[T any](ctx context.Context, v *T, keep ...string) error {
	rv, meta, err := elem(v)
	if err != nil {
		return err
	}
	return create(ctx, v, rv, meta, dbFor(ctx, meta), keep)
}

// CreateAny is Create for a pointer whose type is only known at run time, such
// as reflect.New(meta.Type).Interface() (tools that work with any model).
func CreateAny(ctx context.Context, v any, keep ...string) error {
	rv := reflect.ValueOf(v)
	if rv.Kind() != reflect.Pointer || rv.IsNil() {
		return fmt.Errorf("model: expected a pointer to a struct, got %T", v)
	}
	meta, err := MetaOf(v)
	if err != nil {
		return err
	}
	return create(ctx, v, rv.Elem(), meta, dbFor(ctx, meta), keep)
}

func create(ctx context.Context, v any, rv reflect.Value, meta *Meta, d *db.DB, keep []string) error {
	for _, f := range meta.Fields {
		if !slices.Contains(keep, f.Column) {
			if err := f.setDefault(rv); err != nil {
				return err
			}
		}
		if err := hashField(f, rv.FieldByIndex(f.Index)); err != nil {
			return err
		}
	}
	t := now()
	for _, f := range []*Field{meta.CreatedAt, meta.UpdatedAt} {
		if f != nil && rv.FieldByIndex(f.Index).IsZero() {
			setTime(f, rv, t)
		}
	}
	pk := rv.FieldByIndex(meta.PK.Index)
	if meta.PK.UUID && pk.Kind() == reflect.String && pk.String() == "" {
		pk.SetString(NewUUID())
	}
	if h, ok := v.(BeforeCreater); ok {
		if err := h.BeforeCreate(ctx); err != nil {
			return err
		}
	}
	var cols, marks []string
	var args []any
	for _, f := range meta.Fields {
		if f.PK && f.Auto && rv.FieldByIndex(f.Index).IsZero() {
			continue
		}
		val, err := f.value(rv)
		if err != nil {
			return err
		}
		cols = append(cols, d.Quote(f.Column))
		marks = append(marks, "?")
		args = append(args, val)
	}
	q := fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)", d.Quote(meta.Table), strings.Join(cols, ", "), strings.Join(marks, ", "))
	if meta.PK.Auto && d.Dialect() == db.Postgres {
		q += " RETURNING " + d.Quote(meta.PK.Column)
	}
	id, err := d.Insert(ctx, q, args...)
	if err != nil {
		return err
	}
	if meta.PK.Auto && pk.IsZero() {
		switch pk.Kind() {
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
			pk.SetInt(id)
		case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
			pk.SetUint(uint64(id))
		}
	}
	if h, ok := v.(AfterCreater); ok {
		return h.AfterCreate(ctx)
	}
	return nil
}

// Save updates every column of v by primary key. Hidden fields with an empty
// value (e.g. a password that was not loaded) are not overwritten.
func Save[T any](ctx context.Context, v *T) error {
	return Update(ctx, v)
}

// Update updates v by primary key. With columns, only those columns are
// written (plus updated_at). Returns ErrNotFound if no row was updated.
func Update[T any](ctx context.Context, v *T, columns ...string) error {
	rv, meta, err := elem(v)
	if err != nil {
		return err
	}
	d := dbFor(ctx, meta)
	only := map[string]bool{}
	for _, c := range columns {
		if meta.Field(c) == nil {
			return fmt.Errorf("model: %s has no column %q", meta.Name, c)
		}
		only[c] = true
	}
	if h, ok := any(v).(BeforeUpdater); ok {
		if err := h.BeforeUpdate(ctx); err != nil {
			return err
		}
	}
	setTime(meta.UpdatedAt, rv, now())
	var sets []string
	var args []any
	for _, f := range meta.Fields {
		if f.PK || f == meta.CreatedAt || f == meta.DeletedAt {
			continue
		}
		if len(only) > 0 && !only[f.Column] && f != meta.UpdatedAt {
			continue
		}
		fv := rv.FieldByIndex(f.Index)
		if f.Hidden && fv.IsZero() && !only[f.Column] {
			continue
		}
		if err := hashField(f, fv); err != nil {
			return err
		}
		val, err := f.value(rv)
		if err != nil {
			return err
		}
		sets = append(sets, d.Quote(f.Column)+" = ?")
		args = append(args, val)
	}
	pkVal, _ := meta.PK.value(rv)
	args = append(args, pkVal)
	q := fmt.Sprintf("UPDATE %s SET %s WHERE %s = ?", d.Quote(meta.Table), strings.Join(sets, ", "), d.Quote(meta.PK.Column))
	res, err := d.Exec(ctx, q, args...)
	if err != nil {
		return err
	}
	if res.RowsAffected == 0 && d.Dialect() != db.MySQL { // MySQL reports 0 when nothing changed
		return ErrNotFound
	}
	if h, ok := any(v).(AfterUpdater); ok {
		return h.AfterUpdate(ctx)
	}
	return nil
}

// Delete removes v (soft delete when the model has SoftDeletes).
func Delete[T any](ctx context.Context, v *T) error { return remove(ctx, v, false) }

// ForceDelete removes v permanently, even with SoftDeletes.
func ForceDelete[T any](ctx context.Context, v *T) error { return remove(ctx, v, true) }

func remove[T any](ctx context.Context, v *T, force bool) error {
	rv, meta, err := elem(v)
	if err != nil {
		return err
	}
	if h, ok := any(v).(BeforeDeleter); ok {
		if err := h.BeforeDelete(ctx); err != nil {
			return err
		}
	}
	pkVal, _ := meta.PK.value(rv)
	q := Query[T](ctx).WithDeleted().Where(dbFor(ctx, meta).Quote(meta.PK.Column)+" = ?", pkVal)
	var n int64
	if force || !meta.SoftDeletes() {
		n, err = q.ForceDelete()
	} else {
		t := now()
		n, err = q.Update(map[string]any{meta.DeletedAt.Column: t})
		if err == nil {
			setTime(meta.DeletedAt, rv, t)
		}
	}
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	if h, ok := any(v).(AfterDeleter); ok {
		return h.AfterDelete(ctx)
	}
	return nil
}

// Restore undoes a soft delete.
func Restore[T any](ctx context.Context, v *T) error {
	rv, meta, err := elem(v)
	if err != nil {
		return err
	}
	if !meta.SoftDeletes() {
		return fmt.Errorf("model: %s does not use SoftDeletes", meta.Name)
	}
	pkVal, _ := meta.PK.value(rv)
	_, err = Query[T](ctx).OnlyDeleted().Where(dbFor(ctx, meta).Quote(meta.PK.Column)+" = ?", pkVal).Restore()
	if err == nil {
		rv.FieldByIndex(meta.DeletedAt.Index).SetZero()
	}
	return err
}

// Find returns the row with the given primary key or ErrNotFound.
func Find[T any](ctx context.Context, id any) (T, error) { return Query[T](ctx).Find(id) }

// All returns every row.
func All[T any](ctx context.Context) ([]T, error) { return Query[T](ctx).All() }

// First returns the first row matching a column → value map.
func First[T any](ctx context.Context, where map[string]any) (T, error) {
	return Query[T](ctx).WhereMap(where).First()
}

// Exists reports whether a row matches the column → value map.
func Exists[T any](ctx context.Context, where map[string]any) (bool, error) {
	return Query[T](ctx).WhereMap(where).Exists()
}

// Count counts rows matching the column → value map (nil = all).
func Count[T any](ctx context.Context, where map[string]any) (int64, error) {
	return Query[T](ctx).WhereMap(where).Count()
}

// FirstOrCreate loads the row matching where into v, or creates v.
func FirstOrCreate[T any](ctx context.Context, where map[string]any, v *T) error {
	found, err := Query[T](ctx).WhereMap(where).First()
	if err == nil {
		*v = found
		return nil
	}
	if !errors.Is(err, ErrNotFound) {
		return err
	}
	return Create(ctx, v)
}

// UpdateOrCreate updates the row matching where with v's values, or creates v.
func UpdateOrCreate[T any](ctx context.Context, where map[string]any, v *T) error {
	found, err := Query[T](ctx).WithHidden().WhereMap(where).First()
	if errors.Is(err, ErrNotFound) {
		return Create(ctx, v)
	}
	if err != nil {
		return err
	}
	rv, meta, _ := elem(v)
	fv := reflect.ValueOf(&found).Elem()
	rv.FieldByIndex(meta.PK.Index).Set(fv.FieldByIndex(meta.PK.Index))
	if meta.CreatedAt != nil {
		rv.FieldByIndex(meta.CreatedAt.Index).Set(fv.FieldByIndex(meta.CreatedAt.Index))
	}
	return Update(ctx, v)
}

// Table returns the table name of a model.
func Table[T any]() string { return MustMeta(new(T)).Table }
