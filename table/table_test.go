package table

import (
	"net/url"
	"testing"
)

func TestParse(t *testing.T) {
	v, _ := url.ParseQuery("q=ana&page=3&limit=5000&sort=password&dir=DESC&f_role=admin&f_secret=1")
	q := Parse(v, Options{Sortable: []string{"name"}, Filterable: []string{"role"}, DefaultSort: "id"})
	if q.Q != "ana" || q.Page != 3 || q.Limit != 100 || q.Sort != "id" || q.Dir != "desc" || q.Filters["role"] != "admin" || q.Filters["secret"] != "" {
		t.Fatalf("parse: %+v", q)
	}
	if u := q.URL("page", "1"); u != "?dir=desc&f_role=admin&limit=100&page=1&q=ana&sort=id" {
		t.Fatalf("url: %s", u)
	}
}
