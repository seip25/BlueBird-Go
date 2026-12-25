package table

import (
	"bytes"
	"context"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/seip25/bluebird-go/db"
	"github.com/seip25/bluebird-go/model"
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

func TestCSVExportAndSanitization(t *testing.T) {
	type item struct {
		ID     int64
		Secret string `db:"secret,hidden"`
		Name   string `csv:"Descripción"`
		Amount string
	}
	rows := []item{
		{ID: 1, Secret: "hidden", Name: "Café; con leche", Amount: "-120,50"},
		{ID: 2, Secret: "hidden", Name: "=cmd|'/c calc'!A0", Amount: "+cmd|foo"},
	}

	// Reflection fallback respects tags and hidden fields, adds BOM and ';'.
	raw, err := ToCSV(rows)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(raw, CSVBOM) {
		t.Fatal("missing UTF-8 BOM")
	}
	text := string(bytes.TrimPrefix(raw, CSVBOM))
	if strings.Contains(text, "hidden") || strings.Contains(text, "Secret") {
		t.Fatalf("hidden field leaked in CSV:\n%s", text)
	}
	for _, want := range []string{
		"ID;Descripción;Amount\r\n",
		`1;"Café; con leche";-120,50` + "\r\n",
		`2;'=cmd|'/c calc'!A0;'+cmd|foo` + "\r\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("CSV missing %q:\n%s", want, text)
		}
	}
}

type csvProduct struct {
	ID       int64  `db:"id,pk,auto" json:"id"`
	Name     string `json:"name"`
	Category string `json:"category"`
}

func (csvProduct) TableName() string { return "csv_products" }

func TestExportCSVQuery(t *testing.T) {
	dir := t.TempDir()
	d, err := db.Open(db.Config{Type: db.SQLite, File: filepath.Join(dir, "t.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })

	ctx := db.WithDB(context.Background(), d)
	if _, err := d.Exec(ctx, `CREATE TABLE csv_products (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT, category TEXT)`); err != nil {
		t.Fatal(err)
	}
	for _, p := range []*csvProduct{
		{Name: "Yerba Mate", Category: "almacen"},
		{Name: "Aceite", Category: "almacen"},
		{Name: "Cuaderno", Category: "papeleria"},
	} {
		if err := model.Create(ctx, p); err != nil {
			t.Fatal(err)
		}
	}

	tq := Parse(url.Values{"f_category": {"almacen"}, "sort": {"name"}, "dir": {"asc"}, "limit": {"1"}},
		Options{Sortable: []string{"name"}, Filterable: []string{"category"}})

	raw, err := ExportCSV(ctx, tq, []Column[csvProduct]{
		Col("Producto", func(p csvProduct) string { return p.Name }),
		Col("Rubro", func(p csvProduct) string { return p.Category }),
	}, "name")
	if err != nil {
		t.Fatal(err)
	}
	text := string(bytes.TrimPrefix(raw, CSVBOM))
	// Notice Limit=1 was ignored for CSV export so both almacen rows appear sorted asc.
	want := "Producto;Rubro\r\nAceite;almacen\r\nYerba Mate;almacen\r\n"
	if text != want {
		t.Fatalf("ExportCSV got:\n%q\nwant:\n%q", text, want)
	}
}

func TestParseDropsBytesThatADatabaseRefuses(t *testing.T) {
	q := Parse(url.Values{"q": {"a\x00b\xff "}, "f_x": {"\x00"}}, Options{Filterable: []string{"x"}})
	if q.Q != "ab" || len(q.Filters) != 0 {
		t.Errorf("%+v", q)
	}
}
