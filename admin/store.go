package admin

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/seip25/bluebird-go/db"
	"github.com/seip25/bluebird-go/hash"
	"github.com/seip25/bluebird-go/model"
)

func countRows(ctx context.Context, d *db.DB, meta *model.Meta) (int64, error) {
	q := "SELECT COUNT(*) AS c FROM " + d.Quote(meta.Table)
	if meta.SoftDeletes() {
		q += " WHERE " + d.Quote(meta.DeletedAt.Column) + " IS NULL"
	}
	rows, err := d.Query(ctx, q)
	if err != nil {
		return 0, err
	}
	if len(rows) == 0 {
		return 0, nil
	}
	return toInt64(rows[0]["c"]), nil
}

func listRows(ctx context.Context, d *db.DB, meta *model.Meta, search string, page, limit int, sortCol, sortDir string, searchable []string) (*db.Page[db.Row], error) {
	page, limit = db.NormalizePage(page, limit, 100)
	cols := meta.Columns(false)
	quotedCols := make([]string, len(cols))
	for i, c := range cols {
		quotedCols[i] = d.Quote(c)
	}

	var where []string
	var args []any
	if meta.SoftDeletes() {
		where = append(where, d.Quote(meta.DeletedAt.Column)+" IS NULL")
	}
	if search != "" && len(searchable) > 0 {
		pat := "%" + strings.ToLower(db.LikeEscape(search)) + "%"
		var likes []string
		for _, sc := range searchable {
			likes = append(likes, "LOWER("+d.Quote(sc)+") LIKE ?"+d.LikeEscapeClause())
			args = append(args, pat)
		}
		where = append(where, "("+strings.Join(likes, " OR ")+")")
	}

	whereSQL := ""
	if len(where) > 0 {
		whereSQL = " WHERE " + strings.Join(where, " AND ")
	}

	countSQL := "SELECT COUNT(*) AS c FROM " + d.Quote(meta.Table) + whereSQL
	cRows, err := d.Query(ctx, countSQL, args...)
	if err != nil {
		return nil, err
	}
	var total int64
	if len(cRows) > 0 {
		total = toInt64(cRows[0]["c"])
	}

	orderCol := meta.PK.Column
	if f := meta.Field(sortCol); f != nil && !f.Hidden {
		orderCol = f.Column
	}
	dir := "DESC"
	if strings.EqualFold(sortDir, "asc") {
		dir = "ASC"
	}

	offset := (page - 1) * limit
	dataSQL := fmt.Sprintf("SELECT %s FROM %s%s ORDER BY %s %s LIMIT %d OFFSET %d",
		strings.Join(quotedCols, ", "),
		d.Quote(meta.Table),
		whereSQL,
		d.Quote(orderCol),
		dir,
		limit,
		offset,
	)
	rows, err := d.Query(ctx, dataSQL, args...)
	if err != nil {
		return nil, err
	}
	if rows == nil {
		rows = []db.Row{}
	}
	return db.NewPage(rows, total, page, limit), nil
}

func findRowByID(ctx context.Context, d *db.DB, meta *model.Meta, id string) (db.Row, error) {
	cols := meta.Columns(false)
	quotedCols := make([]string, len(cols))
	for i, c := range cols {
		quotedCols[i] = d.Quote(c)
	}
	q := "SELECT " + strings.Join(quotedCols, ", ") + " FROM " + d.Quote(meta.Table) + " WHERE " + d.Quote(meta.PK.Column) + " = ?"
	if meta.SoftDeletes() {
		q += " AND " + d.Quote(meta.DeletedAt.Column) + " IS NULL"
	}
	rows, err := d.Query(ctx, q, id)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	return rows[0], nil
}

func insertRow(ctx context.Context, d *db.DB, meta *model.Meta, values map[string]string) error {
	now := time.Now().UTC()
	var cols []string
	var phs []string
	var args []any

	if meta.PK != nil && meta.PK.UUID {
		cols = append(cols, d.Quote(meta.PK.Column))
		phs = append(phs, "?")
		args = append(args, newUUIDv4())
	}

	for _, f := range meta.Fields {
		if f.Auto || f.Column == "deleted_at" || (f.PK && f.UUID) {
			continue
		}
		if f.Column == "created_at" || f.Column == "updated_at" {
			cols = append(cols, d.Quote(f.Column))
			phs = append(phs, "?")
			args = append(args, now)
			continue
		}
		raw, ok := values[f.Column]
		if !ok {
			if f.Hidden && !f.Nullable && !f.HasDefault {
				if v, err := coerceFieldValue(f, ""); err == nil {
					cols = append(cols, d.Quote(f.Column))
					phs = append(phs, "?")
					args = append(args, v)
				}
			}
			continue
		}
		v, err := coerceFieldValue(f, raw)
		if err != nil {
			return err
		}
		if f.Hash {
			s, _ := v.(string)
			if s == "" {
				if !f.Nullable && !f.HasDefault {
					return &fieldError{f.Column, "Es obligatorio"}
				}
				continue
			}
			hashed, err := hash.Make(s)
			if err != nil {
				return err
			}
			v = hashed
		}
		cols = append(cols, d.Quote(f.Column))
		phs = append(phs, "?")
		args = append(args, v)
	}

	q := fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)",
		d.Quote(meta.Table),
		strings.Join(cols, ", "),
		strings.Join(phs, ", "),
	)
	_, err := d.Exec(ctx, q, args...)
	return err
}

func updateRow(ctx context.Context, d *db.DB, meta *model.Meta, id string, values map[string]string) error {
	now := time.Now().UTC()
	var sets []string
	var args []any

	for _, f := range meta.Fields {
		if f.PK || f.Auto || f.Column == "created_at" || f.Column == "deleted_at" {
			continue
		}
		if f.Column == "updated_at" {
			sets = append(sets, d.Quote(f.Column)+" = ?")
			args = append(args, now)
			continue
		}
		raw, ok := values[f.Column]
		if !ok {
			continue
		}
		if f.Hash && strings.TrimSpace(raw) == "" {
			continue
		}
		v, err := coerceFieldValue(f, raw)
		if err != nil {
			return err
		}
		if f.Hash {
			hashed, err := hash.Make(fmt.Sprint(v))
			if err != nil {
				return err
			}
			v = hashed
		}
		sets = append(sets, d.Quote(f.Column)+" = ?")
		args = append(args, v)
	}
	if len(sets) == 0 {
		return nil
	}
	args = append(args, id)
	q := fmt.Sprintf("UPDATE %s SET %s WHERE %s = ?",
		d.Quote(meta.Table),
		strings.Join(sets, ", "),
		d.Quote(meta.PK.Column),
	)
	if meta.SoftDeletes() {
		q += " AND " + d.Quote(meta.DeletedAt.Column) + " IS NULL"
	}
	_, err := d.Exec(ctx, q, args...)
	return err
}

func deleteRowByID(ctx context.Context, d *db.DB, meta *model.Meta, id string) error {
	var res db.Result
	var err error
	if meta.SoftDeletes() {
		col := d.Quote(meta.DeletedAt.Column)
		q := fmt.Sprintf("UPDATE %s SET %s = ? WHERE %s = ? AND %s IS NULL", d.Quote(meta.Table), col, d.Quote(meta.PK.Column), col)
		res, err = d.Exec(ctx, q, time.Now().UTC(), id)
	} else {
		res, err = d.Exec(ctx, fmt.Sprintf("DELETE FROM %s WHERE %s = ?", d.Quote(meta.Table), d.Quote(meta.PK.Column)), id)
	}
	if err == nil && res.RowsAffected == 0 {
		return db.ErrNotFound
	}
	return err
}

// fieldError is an invalid value: it is shown next to its field.
type fieldError struct{ column, message string }

func (e *fieldError) Error() string { return "admin: " + e.column + ": " + e.message }

// formErrors turns the errors caused by the submitted values into messages for
// the form (nil = another kind of error).
func formErrors(err error, meta *model.Meta) map[string]string {
	var fe *fieldError
	if errors.As(err, &fe) {
		return map[string]string{fe.column: fe.message}
	}
	if db.IsForeignKeyViolation(err) { // no driver says which column it is
		out := map[string]string{}
		for _, f := range meta.Fields {
			if f.References != "" {
				out[f.Column] = "Revisá que el registro relacionado exista"
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	if !db.IsUniqueViolation(err) {
		return nil
	}
	// The driver message names the column (SQLite, Postgres) or the index.
	var qe *db.QueryError
	msg := err.Error()
	if errors.As(err, &qe) {
		msg = qe.Err.Error()
	}
	for _, f := range meta.Fields {
		if f.Unique && strings.Contains(msg, f.Column) {
			return map[string]string{f.Column: "Ya existe un registro con ese valor"}
		}
	}
	return nil
}

func coerceFieldValue(f *model.Field, raw string) (any, error) {
	if raw == "" && f.Nullable {
		return nil, nil
	}
	bt := baseReflectType(f.Type)
	switch {
	case bt.Kind() == reflect.Bool:
		return raw == "1" || strings.EqualFold(raw, "true") || strings.EqualFold(raw, "on"), nil
	case bt == reflect.TypeOf(time.Time{}):
		if raw == "" {
			return time.Time{}, nil
		}
		for _, layout := range []string{time.RFC3339, "2006-01-02T15:04", "2006-01-02 15:04:05", "2006-01-02"} {
			if t, err := time.Parse(layout, raw); err == nil {
				return t.UTC(), nil
			}
		}
		return nil, &fieldError{f.Column, "Fecha inválida"}
	case bt.Kind() == reflect.Int, bt.Kind() == reflect.Int8, bt.Kind() == reflect.Int16, bt.Kind() == reflect.Int32, bt.Kind() == reflect.Int64:
		if raw == "" {
			return int64(0), nil
		}
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return nil, &fieldError{f.Column, "Debe ser un número entero"}
		}
		return n, nil
	case bt.Kind() == reflect.Uint, bt.Kind() == reflect.Uint8, bt.Kind() == reflect.Uint16, bt.Kind() == reflect.Uint32, bt.Kind() == reflect.Uint64:
		if raw == "" {
			return uint64(0), nil
		}
		n, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			return nil, &fieldError{f.Column, "Debe ser un número entero positivo"}
		}
		return n, nil
	case bt.Kind() == reflect.Float32, bt.Kind() == reflect.Float64:
		if raw == "" {
			return float64(0), nil
		}
		n, err := strconv.ParseFloat(raw, 64)
		if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
			return nil, &fieldError{f.Column, "Debe ser un número"}
		}
		return n, nil
	default:
		return raw, nil
	}
}

func toInt64(v any) int64 {
	switch x := v.(type) {
	case int64:
		return x
	case int:
		return int64(x)
	case float64:
		return int64(x)
	case string:
		n, _ := strconv.ParseInt(x, 10, 64)
		return n
	case []byte:
		n, _ := strconv.ParseInt(string(x), 10, 64)
		return n
	}
	return 0
}

func newUUIDv4() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
