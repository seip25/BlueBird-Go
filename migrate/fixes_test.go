package migrate

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/seip25/bluebird-go/db"
	"github.com/seip25/bluebird-go/model"
)

type refOwner struct {
	model.Base
	Name string `db:"name"`
}

func (refOwner) TableName() string { return "owners" }

type refItem struct {
	model.Base
	Name    string `db:"name"`
	OwnerID int64  `db:"owner_id,references:owners"`
}

func (refItem) TableName() string { return "items" }

func TestAddARequiredReferenceToATableWithRows(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(db.Config{Type: db.SQLite, File: filepath.Join(t.TempDir(), "x.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	meta := model.MustMeta(&refItem{})
	var owner *model.Field
	for _, f := range meta.Fields {
		if f.Column == "owner_id" {
			owner = f
		}
	}
	stmts := CreateTable(db.SQLite, model.MustMeta(&refOwner{}))
	stmts = append(stmts, `CREATE TABLE items (id INTEGER PRIMARY KEY, name TEXT)`, `INSERT INTO items (name) VALUES ('a')`)
	for _, s := range append(stmts, AddColumn(db.SQLite, meta, owner)...) {
		if _, err := d.Exec(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	rows, err := model.Query[refItem](db.WithDB(ctx, d)).Select("id", "name", "owner_id").All()
	if err != nil || len(rows) != 1 || rows[0].OwnerID != 0 {
		t.Fatalf("the old rows are not readable: %+v %v", rows, err)
	}
}

func TestSplitStatementsDollarQuotes(t *testing.T) {
	src := "CREATE FUNCTION f() RETURNS trigger AS $body$\nBEGIN\n  a := 1; RETURN NEW;\nEND;\n$body$ LANGUAGE plpgsql;\nSELECT '$$;', $1; SELECT 2;"
	if got := SplitStatements(src); len(got) != 3 {
		t.Fatalf("%d statements: %q", len(got), got)
	}
}
