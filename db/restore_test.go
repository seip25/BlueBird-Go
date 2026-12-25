package db

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestRestoreFromKeepsTheConnectionsWorking(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	d, err := Open(Config{Type: SQLite, File: filepath.Join(dir, "app.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	must := func(_ Result, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(d.Exec(ctx, "CREATE TABLE t (v TEXT)"))
	must(d.Exec(ctx, "INSERT INTO t VALUES ('old')"))
	backup := filepath.Join(dir, "copia de #1.db")
	if err := d.BackupTo(ctx, backup); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(backup); fi.Mode().Perm() != 0o600 {
		t.Errorf("backup mode = %v", fi.Mode())
	}
	must(d.Exec(ctx, "UPDATE t SET v = 'new'"))

	bad := filepath.Join(dir, "bad.db")
	_ = os.WriteFile(bad, []byte("this is not a database file, just some text"), 0o600)
	for _, f := range []string{bad, filepath.Join(dir, "missing.db")} {
		if err := d.RestoreFrom(ctx, f); err == nil {
			t.Errorf("%s was accepted", filepath.Base(f))
		}
	}
	if r, _ := d.First(ctx, "SELECT v FROM t"); r["v"] != "new" {
		t.Fatalf("a failed restore changed the data: %v", r)
	}

	if err := d.RestoreFrom(ctx, backup); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ { // readers and writer
		if r, err := d.First(ctx, "SELECT v FROM t"); err != nil || r["v"] != "old" {
			t.Fatalf("%v %v", r, err)
		}
	}
	must(d.Exec(ctx, "INSERT INTO t VALUES ('after')"))
	d2, err := Open(Config{Type: SQLite, File: filepath.Join(dir, "app.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer d2.Close()
	if rows, _ := d2.Query(ctx, "SELECT v FROM t"); len(rows) != 2 {
		t.Fatalf("writes after the restore were lost: %v", rows)
	}
}
