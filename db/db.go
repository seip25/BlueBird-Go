// Package db is a thin layer over database/sql.
//
// SQLite (modernc.org/sqlite, pure Go, no CGO) is the default: WAL mode,
// busy_timeout, synchronous=NORMAL and foreign keys on. Writes go through a
// pool of a single connection and reads through a separate pool, which is
// what removes SQLITE_BUSY errors under concurrent load.
//
// PostgreSQL and MySQL work with any database/sql driver you import in your
// app (only imported drivers are compiled into the binary):
//
//	import _ "github.com/jackc/pgx/v5/stdlib"   // DB_TYPE=postgres (driver "pgx")
//	import _ "github.com/go-sql-driver/mysql"   // DB_TYPE=mysql
package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/seip25/bluebird-go/config"
	"modernc.org/sqlite" // default driver
)

// Dialect names.
const (
	SQLite   = "sqlite"
	Postgres = "postgres"
	MySQL    = "mysql"
)

// ErrNotFound is returned when a query that must return a row returns none.
var ErrNotFound = errors.New("record not found")

// Row is one result row: column → value.
type Row = map[string]any

// Result of Exec.
type Result struct {
	LastInsertID int64
	RowsAffected int64
}

// Config describes a connection.
type Config struct {
	Type   string // sqlite | postgres | mysql
	Driver string // database/sql driver name (default by Type: sqlite, pgx, mysql)
	DSN    string // full DSN (DATABASE_URL); for sqlite a file path or sqlite:// URL
	File   string // SQLite file (DB_FILE)

	MaxOpen     int           // read pool / main pool size
	MaxIdle     int           // idle connections
	MaxLifetime time.Duration // connection lifetime

	// SQLite pragmas (defaults: 5000, WAL, NORMAL).
	BusyTimeout int
	JournalMode string
	Synchronous string
}

// DB is a connection (two pools for SQLite files).
type DB struct {
	dialect string
	w       *sql.DB
	r       *sql.DB
	cfg     Config
}

// FromEnv builds a Config from DB_TYPE, DATABASE_URL, DB_FILE, DB_HOST,
// DB_PORT, DB_USER, DB_PASSWORD, DB_NAME.
func FromEnv() Config {
	c := Config{
		Type:    normalizeType(config.Get("DB_TYPE")),
		DSN:     config.Get("DATABASE_URL"),
		File:    config.Get("DB_FILE", "database/app.db"),
		MaxOpen: config.Int("DB_MAX_OPEN", 0),
		MaxIdle: config.Int("DB_MAX_IDLE", 0),
	}
	if c.Type == "" {
		switch {
		case strings.HasPrefix(c.DSN, "postgres"):
			c.Type = Postgres
		case strings.HasPrefix(c.DSN, "mysql"):
			c.Type = MySQL
		default:
			c.Type = SQLite
		}
	}
	if c.DSN == "" && c.Type != SQLite {
		host := config.Get("DB_HOST", "127.0.0.1")
		user := url.UserPassword(config.Get("DB_USER"), config.Get("DB_PASSWORD"))
		name := config.Get("DB_NAME", config.AppName())
		if c.Type == Postgres {
			c.DSN = fmt.Sprintf("postgres://%s@%s:%s/%s?sslmode=%s", user.String(), host, config.Get("DB_PORT", "5432"), name, config.Get("DB_SSLMODE", "disable"))
		} else {
			pw, _ := user.Password()
			c.DSN = fmt.Sprintf("%s:%s@tcp(%s:%s)/%s", user.Username(), pw, host, config.Get("DB_PORT", "3306"), name)
		}
	}
	return c
}

func normalizeType(t string) string {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case "", "sqlite", "sqlite3":
		if t == "" {
			return ""
		}
		return SQLite
	case "postgres", "postgresql", "pg", "pgx":
		return Postgres
	case "mysql", "mariadb":
		return MySQL
	}
	return strings.ToLower(t)
}

// Open opens a connection.
func Open(c Config) (*DB, error) {
	c.Type = normalizeType(c.Type)
	if c.Type == "" {
		c.Type = SQLite
	}
	switch c.Type {
	case SQLite:
		return openSQLite(c)
	case Postgres:
		return openPool(c, "pgx", strings.TrimPrefix(c.DSN, "pgx://"))
	case MySQL:
		dsn := strings.TrimPrefix(c.DSN, "mysql://")
		if strings.Contains(c.DSN, "://") {
			dsn = mysqlURLToDSN(c.DSN)
		}
		if !strings.Contains(dsn, "parseTime") {
			sep := "?"
			if strings.Contains(dsn, "?") {
				sep = "&"
			}
			dsn += sep + "parseTime=true&charset=utf8mb4&loc=UTC"
		}
		return openPool(c, "mysql", dsn)
	}
	return nil, fmt.Errorf("db: unsupported DB_TYPE %q", c.Type)
}

func mysqlURLToDSN(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	pw, _ := u.User.Password()
	dsn := fmt.Sprintf("%s:%s@tcp(%s)%s", u.User.Username(), pw, u.Host, u.Path)
	if u.RawQuery != "" {
		dsn += "?" + u.RawQuery
	}
	return dsn
}

func openPool(c Config, defDriver, dsn string) (*DB, error) {
	driver := c.Driver
	if driver == "" {
		driver = defDriver
	}
	pool, err := sql.Open(driver, dsn)
	if err != nil {
		return nil, fmt.Errorf("db: open %s: %w (did you import the driver? see package db docs)", c.Type, err)
	}
	max := c.MaxOpen
	if max <= 0 {
		max = 20
	}
	pool.SetMaxOpenConns(max)
	idle := c.MaxIdle
	if idle <= 0 {
		idle = max / 2
	}
	pool.SetMaxIdleConns(idle)
	lifetime := c.MaxLifetime
	if lifetime <= 0 {
		lifetime = 30 * time.Minute
	}
	pool.SetConnMaxLifetime(lifetime)
	return &DB{dialect: c.Type, w: pool, r: pool, cfg: c}, nil
}

func openSQLite(c Config) (*DB, error) {
	path := c.File
	params := url.Values{}
	if c.DSN != "" {
		raw := strings.TrimPrefix(strings.TrimPrefix(c.DSN, "sqlite://"), "sqlite3://")
		p, q, _ := strings.Cut(raw, "?")
		path = p
		params, _ = url.ParseQuery(q)
	}
	busy := c.BusyTimeout
	if v := params.Get("busy_timeout"); v != "" {
		fmt.Sscan(v, &busy)
	}
	if busy <= 0 {
		busy = 5000
	}
	journal := firstNonEmpty(params.Get("journal_mode"), c.JournalMode, "WAL")
	syncMode := firstNonEmpty(params.Get("synchronous"), c.Synchronous, "NORMAL")

	memory := path == ":memory:" || path == "" || strings.Contains(path, "mode=memory")
	if !memory {
		if !filepath.IsAbs(path) {
			path = config.Path(path)
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, fmt.Errorf("db: create directory for %s: %w", path, err)
		}
	}
	pragmas := []string{
		fmt.Sprintf("busy_timeout(%d)", busy),
		"journal_mode(" + journal + ")",
		"synchronous(" + syncMode + ")",
		"foreign_keys(ON)",
		"temp_store(MEMORY)",
		"cache_size(-16000)",
	}
	build := func(readOnly bool) string {
		q := url.Values{}
		for _, p := range pragmas {
			q.Add("_pragma", p)
		}
		if readOnly {
			q.Add("_pragma", "query_only(1)")
		} else {
			q.Set("_txlock", "immediate")
		}
		if memory {
			return "file::memory:?" + q.Encode()
		}
		return "file:" + filepath.ToSlash(path) + "?" + q.Encode()
	}
	driver := c.Driver
	if driver == "" {
		driver = "sqlite"
	}
	w, err := sql.Open(driver, build(false))
	if err != nil {
		return nil, err
	}
	w.SetMaxOpenConns(1)
	w.SetMaxIdleConns(1)
	w.SetConnMaxLifetime(0)
	d := &DB{dialect: SQLite, w: w, r: w, cfg: c}
	if !memory {
		r, err := sql.Open(driver, build(true))
		if err != nil {
			w.Close()
			return nil, err
		}
		n := c.MaxOpen
		if n <= 0 {
			n = max(4, runtime.NumCPU())
		}
		r.SetMaxOpenConns(n)
		r.SetMaxIdleConns(n)
		r.SetConnMaxIdleTime(5 * time.Minute)
		d.r = r
	}
	// Ensure the file exists and WAL is active before readers connect.
	if err := w.Ping(); err != nil {
		d.Close()
		return nil, fmt.Errorf("db: open sqlite %s: %w", path, err)
	}
	return d, nil
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

// Dialect returns sqlite, postgres or mysql.
func (d *DB) Dialect() string { return d.dialect }

// Writer returns the write pool (*sql.DB).
func (d *DB) Writer() *sql.DB { return d.w }

// Reader returns the read pool (*sql.DB). Same as Writer except for SQLite files.
func (d *DB) Reader() *sql.DB { return d.r }

// Ping checks the connection.
func (d *DB) Ping(ctx context.Context) error { return d.w.PingContext(ctx) }

// Close closes the pools.
func (d *DB) Close() error {
	var err error
	if d.r != nil && d.r != d.w {
		err = d.r.Close()
	}
	if e := d.w.Close(); e != nil {
		err = e
	}
	return err
}

// BackupTo writes a consistent, atomic online backup of a SQLite database
// to destPath (including pending WAL changes) using VACUUM INTO and an atomic rename.
func (d *DB) BackupTo(ctx context.Context, destPath string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if d.dialect != SQLite {
		return errors.New("db: BackupTo supports SQLite only (use pg_dump / mysqldump)")
	}
	if strings.TrimSpace(destPath) == "" {
		return errors.New("db: backup path is required")
	}
	if d.InTx(ctx) {
		return errors.New("db: cannot run BackupTo inside an active transaction")
	}
	dest := config.Path(destPath)
	dir := filepath.Dir(dest)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("db: backup mkdir: %w", err)
	}
	f, err := os.CreateTemp(dir, ".bb-backup-*.tmp")
	if err != nil {
		return fmt.Errorf("db: backup temp: %w", err)
	}
	tmp := f.Name()
	_ = f.Close()
	_ = os.Remove(tmp) // SQLite VACUUM INTO requires the destination file not to exist yet.
	defer os.Remove(tmp)

	if _, err := d.w.ExecContext(ctx, "VACUUM INTO ?", tmp); err != nil {
		return fmt.Errorf("db: vacuum into: %w", err)
	}
	if err := os.Chmod(tmp, 0o600); err != nil { // it has every user and hash
		return fmt.Errorf("db: backup chmod: %w", err)
	}
	if err := os.Rename(tmp, dest); err != nil {
		return fmt.Errorf("db: backup rename: %w", err)
	}
	return nil
}

// RestoreFrom replaces the content of a SQLite database with the one in file
// (an uncompressed .db). The database stays open: connections see the new data
// on their next query, there is no need to restart the app.
func (d *DB) RestoreFrom(ctx context.Context, file string) error {
	if d.dialect != SQLite {
		return errors.New("db: RestoreFrom supports SQLite only (use pg_restore / mysql)")
	}
	if d.InTx(ctx) {
		return errors.New("db: cannot run RestoreFrom inside an active transaction")
	}
	src, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Opaque: (&url.URL{Path: filepath.ToSlash(file)}).EscapedPath(), RawQuery: "mode=ro"}).String())
	if err != nil {
		return err
	}
	var check string
	err = src.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&check)
	_ = src.Close()
	if err == nil && check != "ok" {
		err = errors.New(check)
	}
	if err != nil {
		return fmt.Errorf("db: %s is not a valid database: %w", file, err)
	}
	conn, err := d.w.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	return conn.Raw(func(dc any) error {
		r, ok := dc.(interface {
			NewRestore(string) (*sqlite.Backup, error)
		})
		if !ok {
			return errors.New("db: the SQLite driver cannot restore")
		}
		b, err := r.NewRestore(file)
		if err != nil {
			return fmt.Errorf("db: restore: %w", err)
		}
		_, err = b.Step(-1)
		if ferr := b.Finish(); err == nil {
			err = ferr
		}
		if err != nil {
			return fmt.Errorf("db: restore: %w", err)
		}
		return nil
	})
}

// Backup writes a consistent online SQLite backup of the default (or context) database to destPath.
func Backup(ctx context.Context, destPath string) error {
	d, err := FromContext(ctx)
	if err != nil {
		return err
	}
	return d.BackupTo(ctx, destPath)
}

type ctxDBKey struct{}

// WithDB attaches d to ctx so package-level db and model calls running with ctx
// use d instead of db.Default() (useful for parallel tests and multi-tenant DBs).
func WithDB(ctx context.Context, d *DB) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, ctxDBKey{}, d)
}

// ContextDB returns the *DB attached to ctx via WithDB, or nil if none is set.
func ContextDB(ctx context.Context) *DB {
	if ctx == nil {
		return nil
	}
	d, _ := ctx.Value(ctxDBKey{}).(*DB)
	return d
}

// FromContext returns the *DB attached to ctx via WithDB, falling back to Get().
func FromContext(ctx context.Context) (*DB, error) {
	if d := ContextDB(ctx); d != nil {
		return d, nil
	}
	return Get()
}

// ─── Default connection ──────────────────────────────────────────────────────

var (
	defMu  sync.Mutex
	defDB  *DB
	defErr error
)

// Get returns the default connection, opening it from the environment on
// first use.
func Get() (*DB, error) {
	defMu.Lock()
	defer defMu.Unlock()
	if defDB != nil {
		return defDB, nil
	}
	defDB, defErr = Open(FromEnv())
	if defErr != nil {
		d := defErr
		defDB, defErr = nil, nil
		return nil, d
	}
	return defDB, nil
}

// Default returns the default connection or panics (the framework recovers
// panics in handlers and answers 500).
func Default() *DB {
	d, err := Get()
	if err != nil {
		panic(err)
	}
	return d
}

// SetDefault replaces the default connection (tests, multiple apps).
func SetDefault(d *DB) {
	defMu.Lock()
	defDB = d
	defMu.Unlock()
}

// CloseDefault closes the default connection if it was opened.
func CloseDefault() error {
	defMu.Lock()
	defer defMu.Unlock()
	if defDB == nil {
		return nil
	}
	err := defDB.Close()
	defDB = nil
	return err
}

// IsOpen reports whether the default connection has been opened.
func IsOpen() bool {
	defMu.Lock()
	defer defMu.Unlock()
	return defDB != nil
}
