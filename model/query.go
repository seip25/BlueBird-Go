package model

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"sort"
	"strings"

	"github.com/seip25/bluebird-go/db"
)

type clause struct {
	sql  string
	args []any
	or   bool
}

// Q is a query builder for model T. Column names passed to the helpers
// (WhereEq, Order, …) are validated; raw Where conditions are trusted SQL
// written by you: put user input only in the args.
type Q[T any] struct {
	ctx         context.Context
	db          *db.DB
	meta        *Meta
	clauses     []clause
	orders      []string
	limit       int
	offset      int
	selects     []string
	withDeleted bool
	onlyDeleted bool
	withHidden  bool
	err         error
}

// Query starts a query for T. ctx may be a *bluebird.Ctx, a request context
// or a transaction context from db.Tx.
func Query[T any](ctx context.Context) *Q[T] {
	if ctx == nil {
		ctx = context.Background()
	}
	q := &Q[T]{ctx: ctx}
	q.meta, q.err = MetaOf(new(T))
	if q.err == nil {
		q.db = dbFor(ctx, q.meta)
	}
	return q
}

// On runs the query on another connection.
func (q *Q[T]) On(d *db.DB) *Q[T] { q.db = d; return q }

func (q *Q[T]) fail(err error) *Q[T] {
	if q.err == nil {
		q.err = err
	}
	return q
}

func (q *Q[T]) col(name string) (string, bool) {
	if !db.ValidIdent(name) {
		q.fail(fmt.Errorf("model: invalid column %q", name))
		return "", false
	}
	return q.db.Quote(name), true
}

// Where adds an AND condition: Where("age >= ? AND role = ?", 18, "admin").
// A slice argument expands IN (?): Where("id IN (?)", []int{1, 2}).
func (q *Q[T]) Where(cond string, args ...any) *Q[T] {
	q.clauses = append(q.clauses, clause{sql: cond, args: args})
	return q
}

// OrWhere adds an OR condition.
func (q *Q[T]) OrWhere(cond string, args ...any) *Q[T] {
	q.clauses = append(q.clauses, clause{sql: cond, args: args, or: true})
	return q
}

// WhereEq adds column = value (nil → IS NULL, a slice → IN). Do not pass values
// of type any decoded from the request (BindMap): the client would choose the
// condition. Bind to a struct instead.
func (q *Q[T]) WhereEq(column string, value any) *Q[T] {
	c, ok := q.col(column)
	if !ok {
		return q
	}
	switch {
	case value == nil:
		return q.Where(c + " IS NULL")
	case isList(value):
		return q.Where(c+" IN (?)", value)
	}
	return q.Where(c+" = ?", value)
}

// WhereMap adds one equality per key (sorted). nil → IS NULL, slice → IN.
func (q *Q[T]) WhereMap(m map[string]any) *Q[T] {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		q.WhereEq(k, m[k])
	}
	return q
}

// WhereIn adds column IN (values).
func (q *Q[T]) WhereIn(column string, values any) *Q[T] {
	if c, ok := q.col(column); ok {
		q.Where(c+" IN (?)", values)
	}
	return q
}

// WhereNotIn adds column NOT IN (values).
func (q *Q[T]) WhereNotIn(column string, values any) *Q[T] {
	if c, ok := q.col(column); ok {
		if values == nil || reflect.ValueOf(values).Len() == 0 {
			return q
		}
		q.Where(c+" NOT IN (?)", values)
	}
	return q
}

// WhereNull adds column IS NULL.
func (q *Q[T]) WhereNull(column string) *Q[T] {
	if c, ok := q.col(column); ok {
		q.Where(c + " IS NULL")
	}
	return q
}

// WhereNotNull adds column IS NOT NULL.
func (q *Q[T]) WhereNotNull(column string) *Q[T] {
	if c, ok := q.col(column); ok {
		q.Where(c + " IS NOT NULL")
	}
	return q
}

// WhereBetween adds column BETWEEN a AND b.
func (q *Q[T]) WhereBetween(column string, a, b any) *Q[T] {
	if c, ok := q.col(column); ok {
		q.Where(c+" BETWEEN ? AND ?", a, b)
	}
	return q
}

// WhereContains adds a case-insensitive "contains" LIKE (user % and _ are literal).
func (q *Q[T]) WhereContains(column, text string) *Q[T] {
	if c, ok := q.col(column); ok {
		q.Where(c+" "+q.db.LikeOp()+" ?"+q.db.LikeEscapeClause(), "%"+db.LikeEscape(text)+"%")
	}
	return q
}

// Search adds (col1 LIKE %term% OR col2 LIKE %term% …). Empty term = no-op.
func (q *Q[T]) Search(term string, columns ...string) *Q[T] {
	term = strings.TrimSpace(term)
	if term == "" || len(columns) == 0 {
		return q
	}
	var parts []string
	var args []any
	like := "%" + db.LikeEscape(term) + "%"
	for _, col := range columns {
		c, ok := q.col(col)
		if !ok {
			return q
		}
		expr := c
		if q.db.Dialect() == db.SQLite {
			expr = "LOWER(" + c + ")"
			like = strings.ToLower(like)
		}
		parts = append(parts, expr+" "+q.db.LikeOp()+" ?"+q.db.LikeEscapeClause())
		args = append(args, like)
	}
	return q.Where("("+strings.Join(parts, " OR ")+")", args...)
}

// Order sets ORDER BY: "created_at DESC, name". Columns are validated.
func (q *Q[T]) Order(spec string) *Q[T] {
	for _, part := range strings.Split(spec, ",") {
		fields := strings.Fields(part)
		if len(fields) == 0 {
			continue
		}
		dir := "ASC"
		if len(fields) > 1 {
			dir = strings.ToUpper(fields[1])
		}
		if len(fields) > 2 || (dir != "ASC" && dir != "DESC") {
			return q.fail(fmt.Errorf("model: invalid order %q", part))
		}
		q.OrderBy(fields[0], dir)
	}
	return q
}

// OrderBy adds a validated column and direction (asc/desc).
func (q *Q[T]) OrderBy(column, dir string) *Q[T] {
	c, ok := q.col(column)
	if !ok {
		return q
	}
	d := "ASC"
	if strings.EqualFold(dir, "desc") {
		d = "DESC"
	}
	q.orders = append(q.orders, c+" "+d)
	return q
}

// Latest orders by created_at DESC.
func (q *Q[T]) Latest() *Q[T] { return q.OrderBy("created_at", "desc") }

// Limit sets LIMIT.
func (q *Q[T]) Limit(n int) *Q[T] { q.limit = n; return q }

// Offset sets OFFSET.
func (q *Q[T]) Offset(n int) *Q[T] { q.offset = n; return q }

// Select restricts the loaded columns (others keep their zero value).
func (q *Q[T]) Select(columns ...string) *Q[T] {
	for _, c := range columns {
		if q.meta != nil && q.meta.Field(c) == nil {
			return q.fail(fmt.Errorf("model: %s has no column %q", q.meta.Name, c))
		}
	}
	q.selects = columns
	return q
}

// WithDeleted includes soft-deleted rows.
func (q *Q[T]) WithDeleted() *Q[T] { q.withDeleted = true; return q }

// OnlyDeleted returns only soft-deleted rows.
func (q *Q[T]) OnlyDeleted() *Q[T] { q.onlyDeleted = true; return q }

// WithHidden also loads hidden columns (e.g. password for login).
func (q *Q[T]) WithHidden() *Q[T] { q.withHidden = true; return q }

func (q *Q[T]) where() (string, []any) {
	var parts []string
	var args []any
	if q.meta.SoftDeletes() {
		col := q.db.Quote(q.meta.DeletedAt.Column)
		switch {
		case q.onlyDeleted:
			parts = append(parts, col+" IS NOT NULL")
		case !q.withDeleted:
			parts = append(parts, col+" IS NULL")
		}
	}
	if len(q.clauses) > 0 {
		var b strings.Builder
		for i, c := range q.clauses {
			if i > 0 {
				if c.or {
					b.WriteString(" OR ")
				} else {
					b.WriteString(" AND ")
				}
			}
			b.WriteString("(" + c.sql + ")")
			args = append(args, c.args...)
		}
		parts = append(parts, "("+b.String()+")")
	}
	if len(parts) == 0 {
		return "", nil
	}
	return " WHERE " + strings.Join(parts, " AND "), args
}

func (q *Q[T]) columns() []string {
	if len(q.selects) > 0 {
		return q.selects
	}
	return q.meta.Columns(q.withHidden)
}

func (q *Q[T]) build(selectExpr string, withLimit bool) (string, []any) {
	w, args := q.where()
	s := "SELECT " + selectExpr + " FROM " + q.db.Quote(q.meta.Table) + w
	if withLimit {
		if len(q.orders) > 0 {
			s += " ORDER BY " + strings.Join(q.orders, ", ")
		}
		if q.limit > 0 {
			s += fmt.Sprintf(" LIMIT %d", q.limit)
		}
		if q.offset > 0 {
			if q.limit <= 0 {
				if q.db.Dialect() == db.MySQL {
					s += " LIMIT 18446744073709551615"
				} else if q.db.Dialect() == db.SQLite {
					s += " LIMIT -1"
				}
			}
			s += fmt.Sprintf(" OFFSET %d", q.offset)
		}
	}
	return s, args
}

// SQL returns the SELECT statement and args (debugging).
func (q *Q[T]) SQL() (string, []any) {
	if q.err != nil {
		return "", nil
	}
	cols := q.columns()
	quoted := make([]string, len(cols))
	for i, c := range cols {
		quoted[i] = q.db.Quote(c)
	}
	return q.build(strings.Join(quoted, ", "), true)
}

// All returns the matching rows.
func (q *Q[T]) All() ([]T, error) {
	if q.err != nil {
		return nil, q.err
	}
	cols := q.columns()
	query, args := q.SQL()
	rows, err := q.db.Rows(q.ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []T{}
	fields := make([]*Field, len(cols))
	for i, c := range cols {
		fields[i] = q.meta.Field(c)
	}
	for rows.Next() {
		var item T
		rv := reflect.ValueOf(&item).Elem()
		dests := make([]any, len(fields))
		for i, f := range fields {
			dests[i] = f.dest(rv)
		}
		if err := rows.Scan(dests...); err != nil {
			return nil, fmt.Errorf("model: scan %s: %w", q.meta.Table, err)
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// First returns the first matching row or ErrNotFound.
func (q *Q[T]) First() (T, error) {
	q.limit = 1
	list, err := q.All()
	var zero T
	if err != nil {
		return zero, err
	}
	if len(list) == 0 {
		return zero, ErrNotFound
	}
	return list[0], nil
}

// Find returns the row with the given primary key.
func (q *Q[T]) Find(id any) (T, error) {
	if q.err != nil {
		var zero T
		return zero, q.err
	}
	return q.Where(q.db.Quote(q.meta.PK.Column)+" = ?", id).First()
}

// Count returns the number of matching rows.
func (q *Q[T]) Count() (int64, error) {
	if q.err != nil {
		return 0, q.err
	}
	query, args := q.build("COUNT(*)", false)
	var n int64
	err := q.db.Value(q.ctx, &n, query, args...)
	return n, err
}

// Exists reports whether at least one row matches.
func (q *Q[T]) Exists() (bool, error) {
	if q.err != nil {
		return false, q.err
	}
	query, args := q.build("1", false)
	rows, err := q.db.Rows(q.ctx, query+" LIMIT 1", args...)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	return rows.Next(), rows.Err()
}

// Paginate returns a page (page from 1). limit is clamped to 1..100.
func (q *Q[T]) Paginate(page, limit int) (*db.Page[T], error) {
	return q.PaginateMax(page, limit, 100)
}

// PaginateMax is Paginate with a custom maximum limit.
func (q *Q[T]) PaginateMax(page, limit, maxLimit int) (*db.Page[T], error) {
	page, limit = db.NormalizePage(page, limit, maxLimit)
	total, err := q.Count()
	if err != nil {
		return nil, err
	}
	q.limit, q.offset = limit, (page-1)*limit
	data, err := q.All()
	if err != nil {
		return nil, err
	}
	return db.NewPage(data, total, page, limit), nil
}

// Pluck returns the values of one column.
func (q *Q[T]) Pluck(column string) ([]any, error) {
	if q.err != nil {
		return nil, q.err
	}
	c, ok := q.col(column)
	if !ok {
		return nil, q.err
	}
	query, args := q.build(c, true)
	rows, err := q.db.Query(q.ctx, query, args...)
	if err != nil {
		return nil, err
	}
	out := make([]any, len(rows))
	for i, r := range rows {
		for _, v := range r {
			out[i] = v
		}
	}
	return out, nil
}

// Update sets columns on every matching row (requires conditions). Hash
// fields are hashed and updated_at is refreshed.
func (q *Q[T]) Update(values map[string]any) (int64, error) {
	if q.err != nil {
		return 0, q.err
	}
	if len(q.clauses) == 0 {
		return 0, ErrNoConditions
	}
	if len(values) == 0 {
		return 0, nil
	}
	values = maps.Clone(values) // the map of the caller is not modified
	keys := make([]string, 0, len(values))
	for k := range values {
		if q.meta.Field(k) == nil {
			return 0, fmt.Errorf("model: %s has no column %q", q.meta.Name, k)
		}
		keys = append(keys, k)
	}
	if q.meta.UpdatedAt != nil {
		if _, ok := values[q.meta.UpdatedAt.Column]; !ok {
			keys = append(keys, q.meta.UpdatedAt.Column)
			values[q.meta.UpdatedAt.Column] = now()
		}
	}
	sort.Strings(keys)
	sets := make([]string, len(keys))
	args := make([]any, 0, len(keys))
	for i, k := range keys {
		v := values[k]
		f := q.meta.Field(k)
		if f.Hash {
			if s, ok := v.(string); ok && s != "" {
				fv := reflect.ValueOf(&s).Elem()
				if err := hashField(f, fv); err != nil {
					return 0, err
				}
				v = s
			}
		}
		if f.JSON {
			switch v.(type) {
			case nil, string, []byte, json.RawMessage: // already encoded
			default:
				b, err := json.Marshal(v)
				if err != nil {
					return 0, fmt.Errorf("model: marshal %s: %w", k, err)
				}
				v = string(b)
			}
		}
		sets[i] = q.db.Quote(k) + " = ?"
		args = append(args, v)
	}
	w, wargs := q.where()
	res, err := q.db.Exec(q.ctx, "UPDATE "+q.db.Quote(q.meta.Table)+" SET "+strings.Join(sets, ", ")+w, append(args, wargs...)...)
	return res.RowsAffected, err
}

// Delete deletes the matching rows (soft delete with SoftDeletes). Requires conditions.
func (q *Q[T]) Delete() (int64, error) {
	if q.err != nil {
		return 0, q.err
	}
	if q.meta.SoftDeletes() {
		return q.Update(map[string]any{q.meta.DeletedAt.Column: now()})
	}
	return q.ForceDelete()
}

// ForceDelete permanently deletes the matching rows. Requires conditions.
func (q *Q[T]) ForceDelete() (int64, error) {
	if q.err != nil {
		return 0, q.err
	}
	if len(q.clauses) == 0 {
		return 0, ErrNoConditions
	}
	w, args := q.where()
	res, err := q.db.Exec(q.ctx, "DELETE FROM "+q.db.Quote(q.meta.Table)+w, args...)
	return res.RowsAffected, err
}

// Restore clears deleted_at on the matching rows.
func (q *Q[T]) Restore() (int64, error) {
	if q.err != nil {
		return 0, q.err
	}
	if !q.meta.SoftDeletes() {
		return 0, fmt.Errorf("model: %s does not use SoftDeletes", q.meta.Name)
	}
	q.withDeleted = true
	q.onlyDeleted = false
	return q.Update(map[string]any{q.meta.DeletedAt.Column: nil})
}

func isList(v any) bool {
	if v == nil {
		return false
	}
	if _, ok := v.([]byte); ok {
		return false
	}
	k := reflect.TypeOf(v).Kind()
	return k == reflect.Slice || k == reflect.Array
}
