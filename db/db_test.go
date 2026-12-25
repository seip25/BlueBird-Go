package db

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestBackupToWALAtomic(t *testing.T) {
	dir := t.TempDir()
	mainPath := filepath.Join(dir, "main.db")
	d, err := Open(Config{Type: SQLite, File: mainPath, JournalMode: "WAL"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })

	ctx := context.Background()
	if _, err := d.Exec(ctx, `CREATE TABLE notes (id INTEGER PRIMARY KEY, body TEXT)`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(ctx, `INSERT INTO notes (body) VALUES (?)`, "uncheckpointed-wal-row"); err != nil {
		t.Fatal(err)
	}

	// Refuse BackupTo inside an active transaction.
	err = d.Tx(ctx, func(txCtx context.Context) error {
		return d.BackupTo(txCtx, filepath.Join(dir, "inside-tx.db"))
	})
	if err == nil || !strings.Contains(err.Error(), "transaction") {
		t.Fatalf("expected active-tx error, got %v", err)
	}

	// Refuse empty destination path.
	if err := d.BackupTo(ctx, "   "); err == nil {
		t.Fatal("expected error for empty backup path")
	}

	// Run BackupTo while d remains open in WAL mode.
	dest := filepath.Join(dir, "backups", "snap.db")
	if err := d.BackupTo(ctx, dest); err != nil {
		t.Fatalf("BackupTo failed: %v", err)
	}

	// Add a second row and verify BackupTo overwrites existing dest atomically.
	if _, err := d.Exec(ctx, `INSERT INTO notes (body) VALUES (?)`, "second-row"); err != nil {
		t.Fatal(err)
	}
	if err := Backup(WithDB(ctx, d), dest); err != nil {
		t.Fatalf("Backup overwrite via WithDB failed: %v", err)
	}

	// Open backup independently and verify both rows exist with no -wal sidecar needed.
	bak, err := Open(Config{Type: SQLite, File: dest})
	if err != nil {
		t.Fatal(err)
	}
	defer bak.Close()

	var count int
	if err := bak.Value(ctx, &count, `SELECT COUNT(*) FROM notes`); err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Fatalf("backup row count = %d, want 2", count)
	}
}

func TestClassifiesDriverErrors(t *testing.T) {
	for msg, want := range map[string][2]bool{ // invalid value, foreign key
		`ERROR: value too long for type character varying(100) (SQLSTATE 22001)`:                   {true, false},
		`ERROR: invalid byte sequence for encoding "UTF8": 0x00 (SQLSTATE 22021)`:                  {true, false},
		`Error 1406 (22001): Data too long for column 'name' at row 1`:                             {true, false},
		`Error 1366 (22007): Incorrect string value: '\xFF' for column`:                            {true, false},
		`ERROR: division by zero (SQLSTATE 22012)`:                                                 {false, false},
		`ERROR: insert on table "a" violates foreign key constraint "b" (SQLSTATE 23503)`:          {false, true},
		`Error 1452 (23000): Cannot add or update a child row: a foreign key constraint fails (…)`: {false, true},
		`constraint failed: FOREIGN KEY constraint failed (787)`:                                   {false, true},
	} {
		err := errors.New(msg)
		if got := [2]bool{IsInvalidValue(err), IsForeignKeyViolation(err)}; got != want {
			t.Errorf("%s: %v", msg, got)
		}
	}
}
