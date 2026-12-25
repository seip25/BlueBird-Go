package migrate

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"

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

// Two servers that start at the same time with the same SQLite file.
func TestSimultaneousMigrations(t *testing.T) {
	file := filepath.Join(t.TempDir(), "a.db")
	fsys := fstest.MapFS{}
	for i := range 8 {
		fsys[fmt.Sprintf("database/migrations/%03d_t.sql", i)] = &fstest.MapFile{Data: []byte(fmt.Sprintf("-- up\nCREATE TABLE t%d (id INTEGER PRIMARY KEY);\nINSERT INTO t%d VALUES (1);\n-- down\nDROP TABLE t%d;\n", i, i, i))}
	}
	var wg sync.WaitGroup
	var applied atomic.Int32
	for range 4 {
		d, err := db.Open(db.Config{Type: db.SQLite, File: file})
		if err != nil {
			t.Fatal(err)
		}
		defer d.Close()
		wg.Go(func() {
			names, err := New(d, fsys).Up(context.Background())
			if err != nil {
				t.Error(err)
			}
			applied.Add(int32(len(names)))
		})
	}
	wg.Wait()
	if applied.Load() != 8 {
		t.Errorf("%d migrations applied, want 8", applied.Load())
	}
}
