package db

import (
	"context"
	"path/filepath"
	"testing"
)

func TestWithStatementsUseTheRightPool(t *testing.T) {
	for q, want := range map[string]bool{
		"WITH a AS (SELECT 1) SELECT * FROM a":                                    false,
		"WITH a AS (SELECT 'DELETE me' AS x) SELECT x FROM a":                     false,
		"with a as (select 1 as id) insert into t (id) select id from a":          true,
		"WITH a AS (SELECT 1 AS id) DELETE FROM t WHERE id IN (SELECT id FROM a)": true,
		"SELECT 1": false, "UPDATE t SET a = 1": true,
	} {
		if got := isWrite(q); got != want {
			t.Errorf("isWrite(%q) = %v", q, got)
		}
	}
	ctx := context.Background()
	d, err := Open(Config{Type: SQLite, File: filepath.Join(t.TempDir(), "w.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := d.Exec(ctx, "CREATE TABLE t (id INTEGER)"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Query(ctx, "WITH a AS (SELECT 7 AS id) INSERT INTO t (id) SELECT id FROM a RETURNING id"); err != nil {
		t.Fatalf("WITH … INSERT: %v", err)
	}
}

func TestLikeEscapeClause(t *testing.T) {
	if c := (&DB{dialect: MySQL}).LikeEscapeClause(); c != ` ESCAPE '\\'` {
		t.Errorf("mysql: %s", c)
	}
	if c := (&DB{dialect: Postgres}).LikeEscapeClause(); c != ` ESCAPE '\'` {
		t.Errorf("postgres: %s", c)
	}
}
