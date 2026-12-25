// Package table turns URL parameters into a safe paginated query:
// ?q=&page=&limit=&sort=&dir=&f_<column>=
//
// Column names always come from your allow-lists, never from the URL, and
// values are bound as parameters, so editing the URL cannot inject SQL.
//
//	tq := table.Parse(c.R.URL.Query(), table.Options{
//	    Sortable: []string{"name", "email", "created_at"}, Filterable: []string{"role"},
//	    DefaultSort: "created_at", DefaultDir: "desc", DefaultLimit: 25,
//	})
//	res, err := table.Paginate[User](c, tq, "name", "email") // searchable columns
package table

import (
	"context"
	"net/url"
	"strconv"
	"strings"

	"github.com/seip25/bluebird-go/db"
	"github.com/seip25/bluebird-go/model"
)

// Options for Parse.
type Options struct {
	Sortable     []string
	Filterable   []string
	DefaultSort  string
	DefaultDir   string // asc (default) | desc
	DefaultLimit int    // default 10
	MaxLimit     int    // default 100
}

// Query is the parsed state (safe to render in templates / JSON).
type Query struct {
	Q       string            `json:"q"`
	Page    int               `json:"page"`
	Limit   int               `json:"limit"`
	Sort    string            `json:"sort"`
	Dir     string            `json:"dir"`
	Filters map[string]string `json:"filters"`
}

// Parse reads the URL values.
func Parse(v url.Values, o Options) Query {
	if o.DefaultLimit <= 0 {
		o.DefaultLimit = 10
	}
	if o.MaxLimit <= 0 {
		o.MaxLimit = 100
	}
	q := Query{Filters: map[string]string{}}
	q.Q = clean(v.Get("q"))
	if len([]rune(q.Q)) > 200 {
		q.Q = string([]rune(q.Q)[:200])
	}
	q.Page, _ = strconv.Atoi(v.Get("page"))
	if q.Page < 1 {
		q.Page = 1
	}
	q.Limit, _ = strconv.Atoi(v.Get("limit"))
	if q.Limit < 1 {
		q.Limit = o.DefaultLimit
	}
	if q.Limit > o.MaxLimit {
		q.Limit = o.MaxLimit
	}
	if s := v.Get("sort"); contains(o.Sortable, s) {
		q.Sort = s
	} else if o.DefaultSort != "" {
		q.Sort = o.DefaultSort
	}
	q.Dir = strings.ToLower(v.Get("dir"))
	if q.Dir != "asc" && q.Dir != "desc" {
		q.Dir = strings.ToLower(o.DefaultDir)
		if q.Dir != "desc" {
			q.Dir = "asc"
		}
	}
	for _, col := range o.Filterable {
		if val := clean(v.Get("f_" + col)); val != "" {
			q.Filters[col] = val
		}
	}
	return q
}

// clean removes what a database does not accept in a text (PostgreSQL answers
// with an error): invalid UTF-8 and NUL.
func clean(s string) string {
	return strings.TrimSpace(strings.ReplaceAll(strings.ToValidUTF8(s, ""), "\x00", ""))
}

// Values returns the query as URL values (for links), with overrides
// ("page", "3", "sort", "name"…).
func (q Query) Values(overrides ...string) url.Values {
	v := url.Values{}
	if q.Q != "" {
		v.Set("q", q.Q)
	}
	if q.Page > 1 {
		v.Set("page", strconv.Itoa(q.Page))
	}
	if q.Limit > 0 {
		v.Set("limit", strconv.Itoa(q.Limit))
	}
	if q.Sort != "" {
		v.Set("sort", q.Sort)
		v.Set("dir", q.Dir)
	}
	for k, val := range q.Filters {
		v.Set("f_"+k, val)
	}
	for i := 0; i+1 < len(overrides); i += 2 {
		if overrides[i+1] == "" {
			v.Del(overrides[i])
		} else {
			v.Set(overrides[i], overrides[i+1])
		}
	}
	return v
}

// URL returns "?..." with overrides: {{ .query.URL "page" "2" }}.
func (q Query) URL(overrides ...string) string {
	enc := q.Values(overrides...).Encode()
	if enc == "" {
		return "?"
	}
	return "?" + enc
}

// SortURL toggles the direction when column is the current sort.
func (q Query) SortURL(column string) string {
	dir := "asc"
	if q.Sort == column && q.Dir == "asc" {
		dir = "desc"
	}
	return q.URL("sort", column, "dir", dir, "page", "")
}

// Apply adds search, filters and order to a model query.
func Apply[T any](mq *model.Q[T], tq Query, searchable ...string) *model.Q[T] {
	mq.Search(tq.Q, searchable...)
	for col, val := range tq.Filters {
		mq.WhereEq(col, val)
	}
	if tq.Sort != "" {
		mq.OrderBy(tq.Sort, tq.Dir)
	}
	return mq
}

// Result is a page plus the query that produced it.
type Result[T any] struct {
	*db.Page[T]
	Query Query `json:"query"`
}

// Paginate runs the query on model T.
func Paginate[T any](ctx context.Context, tq Query, searchable ...string) (*Result[T], error) {
	return PaginateQuery(model.Query[T](ctx), tq, searchable...)
}

// PaginateQuery is Paginate on a prepared query (fixed conditions, tenant…).
func PaginateQuery[T any](mq *model.Q[T], tq Query, searchable ...string) (*Result[T], error) {
	page, err := Apply(mq, tq, searchable...).Paginate(tq.Page, tq.Limit)
	if err != nil {
		return nil, err
	}
	return &Result[T]{Page: page, Query: tq}, nil
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
