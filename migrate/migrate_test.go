package migrate

import (
	"context"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"

	"github.com/seip25/bluebird-go/db"
)

func TestPreMigrateHotSQLiteBackupAndRetention(t *testing.T) {
	dir := t.TempDir()
	backupDir := filepath.Join(dir, "pre_migrate")
	d, err := db.Open(db.Config{File: filepath.Join(dir, "app.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	ctx := context.Background()
	fsys := fstest.MapFS{
		"database/migrations/20261205000001_create_items.sql": {Data: []byte(`CREATE TABLE items (id INTEGER PRIMARY KEY, name TEXT);`)},
	}

	m := New(d, fsys)
	m.BackupDir = backupDir
	m.BackupKeep = 2

	// 1. Initial migration on empty DB -> no pre-migrate backup created.
	names, err := m.Up(ctx)
	if err != nil || len(names) != 1 {
		t.Fatalf("first Up: names=%v err=%v", names, err)
	}
	if _, err := d.Exec(ctx, `INSERT INTO items (name) VALUES ('seed')`); err != nil {
		t.Fatal(err)
	}
	if files, _ := filepath.Glob(filepath.Join(backupDir, "pre-migrate-*.db")); len(files) != 0 {
		t.Fatalf("expected 0 backups on initial empty DB migration, got %v", files)
	}

	// 2. Second migration -> creates 1 backup containing 'seed' row.
	fsys["database/migrations/20261205000002_add_notes.sql"] = &fstest.MapFile{Data: []byte(`ALTER TABLE items ADD COLUMN note TEXT;`)}
	names, err = m.Up(ctx)
	if err != nil || len(names) != 1 {
		t.Fatalf("second Up: names=%v err=%v", names, err)
	}
	files, _ := filepath.Glob(filepath.Join(backupDir, "pre-migrate-*.db"))
	if len(files) != 1 {
		t.Fatalf("expected 1 pre-migrate backup, got %v", files)
	}
	bkDB, err := db.Open(db.Config{File: files[0]})
	if err != nil {
		t.Fatal(err)
	}
	rows, err := bkDB.Query(ctx, `SELECT name FROM items`)
	_ = bkDB.Close()
	if err != nil || len(rows) != 1 || rows[0]["name"] != "seed" {
		t.Fatalf("backup DB content unexpected: rows=%v err=%v", rows, err)
	}

	// 3. Migrations 3 and 4 -> retention keeps at most 2 backups.
	time.Sleep(5 * time.Millisecond)
	fsys["database/migrations/20261205000003_add_a.sql"] = &fstest.MapFile{Data: []byte(`ALTER TABLE items ADD COLUMN a TEXT;`)}
	if _, err := m.Up(ctx); err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * time.Millisecond)
	fsys["database/migrations/20261205000004_add_b.sql"] = &fstest.MapFile{Data: []byte(`ALTER TABLE items ADD COLUMN b TEXT;`)}
	if _, err := m.Up(ctx); err != nil {
		t.Fatal(err)
	}

	files, _ = filepath.Glob(filepath.Join(backupDir, "pre-migrate-*.db"))
	if len(files) != 2 {
		t.Fatalf("expected retention to keep 2 backups, got %d: %v", len(files), files)
	}
}
