package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// QueryEvent describes an executed SQL statement for debugging and tracing.
type QueryEvent struct {
	Query    string        `json:"query"`
	ArgCount int           `json:"arg_count"`
	Duration time.Duration `json:"duration_ns"`
	Err      string        `json:"error,omitempty"`
}

// QueryObserver receives executed SQL query events.
type QueryObserver func(ctx context.Context, ev QueryEvent)

type queryObserverKey struct{}

var (
	queryObsMu sync.RWMutex
	queryObs   QueryObserver
)

// SetQueryObserver registers a global SQL query observer (nil disables).
func SetQueryObserver(fn QueryObserver) {
	queryObsMu.Lock()
	queryObs = fn
	queryObsMu.Unlock()
}

// WithQueryObserver attaches a request-scoped SQL query observer to ctx.
func WithQueryObserver(ctx context.Context, fn QueryObserver) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, queryObserverKey{}, fn)
}

func observeQuery(ctx context.Context, query string, argCount int, start time.Time, err error) {
	var ctxObs QueryObserver
	if ctx != nil {
		ctxObs, _ = ctx.Value(queryObserverKey{}).(QueryObserver)
	}
	queryObsMu.RLock()
	globObs := queryObs
	queryObsMu.RUnlock()
	if ctxObs == nil && globObs == nil {
		return
	}
	ev := QueryEvent{
		Query:    compact(query),
		ArgCount: argCount,
		Duration: time.Since(start),
	}
	if err != nil {
		ev.Err = err.Error()
	}
	if ctxObs != nil {
		ctxObs(ctx, ev)
	}
	if globObs != nil {
		globObs(ctx, ev)
	}
}

// Executor is implemented by *sql.DB, *sql.Tx and *sql.Conn.
type Executor interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// exec returns the executor to use: the transaction stored in ctx (for this
// DB), the write pool or the read pool.
func (d *DB) exec(ctx context.Context, write bool) Executor {
	if st := txFrom(ctx, d); st != nil {
		return st.tx
	}
	if write {
		return d.w
	}
	return d.r
}

// Executor returns the executor that a query on ctx would use.
func (d *DB) Executor(ctx context.Context, write bool) Executor { return d.exec(ctx, write) }

// Rebind converts "?" placeholders to the dialect syntax ($1, $2 … for
// Postgres). Placeholders inside quotes are left alone.
func (d *DB) Rebind(query string) string {
	if d.dialect != Postgres || !strings.Contains(query, "?") {
		return query
	}
	return rebindDollar(query)
}

func rebindDollar(query string) string {
	var b strings.Builder
	b.Grow(len(query) + 8)
	n := 0
	var quote byte
	for i := 0; i < len(query); i++ {
		c := query[i]
		if quote != 0 {
			b.WriteByte(c)
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '\'', '"', '`':
			quote = c
			b.WriteByte(c)
		case '?':
			n++
			b.WriteByte('$')
			b.WriteString(strconv.Itoa(n))
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// ExpandIn expands slice arguments: "id IN (?)" with []int{1,2,3} becomes
// "id IN (?, ?, ?)". Returns the new query and flattened args.
func ExpandIn(query string, args []any) (string, []any) {
	hasSlice := false
	for _, a := range args {
		if isListArg(a) {
			hasSlice = true
			break
		}
	}
	if !hasSlice {
		return query, args
	}
	var b strings.Builder
	out := make([]any, 0, len(args))
	ai := 0
	var quote byte
	for i := 0; i < len(query); i++ {
		c := query[i]
		if quote != 0 {
			b.WriteByte(c)
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '\'' || c == '"' || c == '`' {
			quote = c
			b.WriteByte(c)
			continue
		}
		if c != '?' || ai >= len(args) {
			b.WriteByte(c)
			continue
		}
		a := args[ai]
		ai++
		if isListArg(a) {
			rv := reflect.ValueOf(a)
			if rv.Len() == 0 {
				b.WriteString("NULL") // IN (NULL) matches nothing
				continue
			}
			for j := 0; j < rv.Len(); j++ {
				if j > 0 {
					b.WriteString(", ")
				}
				b.WriteByte('?')
				out = append(out, rv.Index(j).Interface())
			}
			continue
		}
		b.WriteByte('?')
		out = append(out, a)
	}
	out = append(out, args[ai:]...)
	return b.String(), out
}

func isListArg(a any) bool {
	if a == nil {
		return false
	}
	if _, ok := a.([]byte); ok {
		return false
	}
	k := reflect.TypeOf(a).Kind()
	return k == reflect.Slice || k == reflect.Array
}

func (d *DB) prepare(query string, args []any) (string, []any) {
	query, args = ExpandIn(query, args)
	return d.Rebind(query), d.normalizeArgs(args)
}

func (d *DB) normalizeArgs(in []any) []any {
	if d.dialect == Postgres || len(in) == 0 {
		return in
	}
	args := make([]any, len(in))
	copy(args, in)
	for i, a := range args {
		switch v := a.(type) {
		case bool:
			if d.dialect != Postgres {
				if v {
					args[i] = 1
				} else {
					args[i] = 0
				}
			}
		}
	}
	return args
}

// Exec runs an INSERT/UPDATE/DELETE/DDL statement.
func (d *DB) Exec(ctx context.Context, query string, args ...any) (Result, error) {
	start := time.Now()
	q, a := d.prepare(query, args)
	res, err := d.exec(ctx, true).ExecContext(ctx, q, a...)
	observeQuery(ctx, q, len(a), start, err)
	if err != nil {
		return Result{}, wrap(err, query)
	}
	var r Result
	r.RowsAffected, _ = res.RowsAffected()
	if d.dialect != Postgres {
		r.LastInsertID, _ = res.LastInsertId()
	}
	return r, nil
}

// Insert runs an INSERT and returns the new id. On Postgres add
// "RETURNING id" to the query.
func (d *DB) Insert(ctx context.Context, query string, args ...any) (int64, error) {
	if d.dialect == Postgres && strings.Contains(strings.ToUpper(query), "RETURNING") {
		start := time.Now()
		var id int64
		q, a := d.prepare(query, args)
		err := d.exec(ctx, true).QueryRowContext(ctx, q, a...).Scan(&id)
		observeQuery(ctx, q, len(a), start, err)
		if err != nil {
			return 0, wrap(err, query)
		}
		return id, nil
	}
	r, err := d.Exec(ctx, query, args...)
	return r.LastInsertID, err
}

// Rows runs a query and returns the raw *sql.Rows (remember to Close).
func (d *DB) Rows(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	start := time.Now()
	q, a := d.prepare(query, args)
	rows, err := d.exec(ctx, isWrite(query)).QueryContext(ctx, q, a...)
	observeQuery(ctx, q, len(a), start, err)
	if err != nil {
		return nil, wrap(err, query)
	}
	return rows, nil
}

// QueryRow runs a query that returns at most one row (raw *sql.Row).
func (d *DB) QueryRow(ctx context.Context, query string, args ...any) *sql.Row {
	start := time.Now()
	q, a := d.prepare(query, args)
	row := d.exec(ctx, isWrite(query)).QueryRowContext(ctx, q, a...)
	observeQuery(ctx, q, len(a), start, nil)
	return row
}

// Query returns all rows as maps (TEXT as string, numbers as int64/float64).
func (d *DB) Query(ctx context.Context, query string, args ...any) ([]Row, error) {
	rows, err := d.Rows(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return d.scanMaps(rows)
}

// First returns the first row or ErrNotFound.
func (d *DB) First(ctx context.Context, query string, args ...any) (Row, error) {
	list, err := d.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, ErrNotFound
	}
	return list[0], nil
}

// Value scans a single value: var n int64; db.Value(ctx, &n, "SELECT COUNT(*) FROM users").
func (d *DB) Value(ctx context.Context, dest any, query string, args ...any) error {
	err := d.QueryRow(ctx, query, args...).Scan(dest)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return wrap(err, query)
	}
	return nil
}

func (d *DB) scanMaps(rows *sql.Rows) ([]Row, error) {
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	out := []Row{}
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		row := make(Row, len(cols))
		for i, c := range cols {
			v := vals[i]
			if b, ok := v.([]byte); ok && d.dialect == MySQL {
				v = string(b)
			}
			row[c] = v
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

var (
	quotedRe    = regexp.MustCompile("'[^']*'|\"[^\"]*\"|`[^`]*`")
	writeWordRe = regexp.MustCompile(`\b(INSERT|UPDATE|DELETE|REPLACE|MERGE)\b`)
)

func isWrite(query string) bool {
	q := strings.ToUpper(strings.TrimSpace(query))
	if strings.HasPrefix(q, "WITH") { // WITH … INSERT/UPDATE/DELETE
		return writeWordRe.MatchString(quotedRe.ReplaceAllString(q, "''"))
	}
	return !(strings.HasPrefix(q, "SELECT") || strings.HasPrefix(q, "PRAGMA") || strings.HasPrefix(q, "EXPLAIN"))
}

// QueryError wraps a database error with the query that caused it.
type QueryError struct {
	Query string
	Err   error
}

func (e *QueryError) Error() string {
	return fmt.Sprintf("db: %v [query: %s]", e.Err, compact(e.Query))
}
func (e *QueryError) Unwrap() error { return e.Err }

func wrap(err error, query string) error {
	if err == nil || errors.Is(err, context.Canceled) {
		return err
	}
	return &QueryError{Query: query, Err: err}
}

func compact(q string) string {
	q = strings.Join(strings.Fields(q), " ")
	if len(q) > 300 {
		q = q[:300] + "…"
	}
	return q
}

// IsUniqueViolation reports whether err is a UNIQUE constraint error.
func IsUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "unique constraint") || strings.Contains(s, "duplicate entry") || strings.Contains(s, "duplicate key")
}

// IsForeignKeyViolation reports whether err is a FOREIGN KEY constraint error:
// the related record does not exist, or the deleted one is still in use.
func IsForeignKeyViolation(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "foreign key constraint")
}

// IsInvalidValue reports whether the database refused a value: a text that is
// too long or is not valid UTF-8, a number out of range, or a text where a
// number or a date goes. SQLite accepts them all.
func IsInvalidValue(err error) bool {
	if err == nil {
		return false
	}
	s := err.Error()
	for _, code := range []string{"22001", "22003", "22007", "22008", "22021", "22P02", "22P05"} {
		if strings.Contains(s, "SQLSTATE "+code) || strings.Contains(s, "("+code+")") { // pgx, MySQL
			return true
		}
	}
	return strings.Contains(s, "Error 1366")
}

// ─── Pagination ──────────────────────────────────────────────────────────────

// Page is a page of results.
type Page[T any] struct {
	Data       []T   `json:"data"`
	Total      int64 `json:"total"`
	Page       int   `json:"page"`
	Limit      int   `json:"limit"`
	TotalPages int   `json:"totalPages"`
}

// PageInfo is used by the pagination template helper.
func (p *Page[T]) PageInfo() (int, int) { return p.Page, p.TotalPages }

// HasNext reports whether there is a next page.
func (p *Page[T]) HasNext() bool { return p.Page < p.TotalPages }

// HasPrev reports whether there is a previous page.
func (p *Page[T]) HasPrev() bool { return p.Page > 1 }

// NormalizePage clamps page and limit (defaults: page 1, limit 10, max 100).
func NormalizePage(page, limit, maxLimit int) (int, int) {
	if maxLimit <= 0 {
		maxLimit = 100
	}
	if page < 1 {
		page = 1
	}
	if limit < 1 {
		limit = 10
	}
	if limit > maxLimit {
		limit = maxLimit
	}
	// ?page=9223372036854775807 would overflow the offset to a negative number.
	page = min(page, math.MaxInt32)
	return page, limit
}

// NewPage builds the page metadata.
func NewPage[T any](data []T, total int64, page, limit int) *Page[T] {
	tp := 0
	if limit > 0 {
		tp = int((total + int64(limit) - 1) / int64(limit))
	}
	if data == nil {
		data = []T{}
	}
	return &Page[T]{Data: data, Total: total, Page: page, Limit: limit, TotalPages: tp}
}

// Paginate runs query with LIMIT/OFFSET and a COUNT(*) of the same query.
func (d *DB) Paginate(ctx context.Context, page, limit, maxLimit int, query string, args ...any) (*Page[Row], error) {
	page, limit = NormalizePage(page, limit, maxLimit)
	var total int64
	countQ := "SELECT COUNT(*) FROM (" + stripOrderBy(query) + ") bb_count"
	if err := d.Value(ctx, &total, countQ, args...); err != nil {
		return nil, err
	}
	rows, err := d.Query(ctx, query+fmt.Sprintf(" LIMIT %d OFFSET %d", limit, (page-1)*limit), args...)
	if err != nil {
		return nil, err
	}
	return NewPage(rows, total, page, limit), nil
}

func stripOrderBy(q string) string {
	up := strings.ToUpper(q)
	if i := strings.LastIndex(up, " ORDER BY "); i > 0 && !strings.Contains(up[i:], ")") {
		return q[:i]
	}
	return q
}

// ─── Package-level shortcuts on the default connection ───────────────────────

// Exec runs a statement on the default (or context) connection.
func Exec(ctx context.Context, query string, args ...any) (Result, error) {
	d, err := FromContext(ctx)
	if err != nil {
		return Result{}, err
	}
	return d.Exec(ctx, query, args...)
}

// Query runs a query on the default (or context) connection.
func Query(ctx context.Context, query string, args ...any) ([]Row, error) {
	d, err := FromContext(ctx)
	if err != nil {
		return nil, err
	}
	return d.Query(ctx, query, args...)
}

// First returns the first row on the default (or context) connection.
func First(ctx context.Context, query string, args ...any) (Row, error) {
	d, err := FromContext(ctx)
	if err != nil {
		return nil, err
	}
	return d.First(ctx, query, args...)
}

// Value scans a single value on the default (or context) connection.
func Value(ctx context.Context, dest any, query string, args ...any) error {
	d, err := FromContext(ctx)
	if err != nil {
		return err
	}
	return d.Value(ctx, dest, query, args...)
}

// Tx runs fn in a transaction on the default (or context) connection.
func Tx(ctx context.Context, fn func(ctx context.Context) error) error {
	d, err := FromContext(ctx)
	if err != nil {
		return err
	}
	return d.Tx(ctx, fn)
}
