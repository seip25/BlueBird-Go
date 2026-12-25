package desktop

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/seip25/bluebird-go/db"
)

// BackupEntry describes a stored desktop database backup.
type BackupEntry struct {
	Name      string `json:"name"`
	Path      string `json:"path"`
	Size      int64  `json:"size"`
	CreatedAt string `json:"created_at"`
}

// BackupNow creates a consistent, gzip-compressed SQLite backup in destDir.
func BackupNow(ctx context.Context, d *db.DB, destDir string) (string, error) {
	if d == nil {
		d = db.Default()
	}
	if d == nil {
		return "", errors.New("desktop: database is not initialized")
	}
	if d.Dialect() != db.SQLite {
		return "", errors.New("desktop: one-click backup supports SQLite databases only")
	}
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return "", err
	}
	stamp := time.Now().Format("20060102-150405")
	rawPath := filepath.Join(destDir, ".tmp-backup-"+stamp+".db")
	gzPath := filepath.Join(destDir, "backup-"+stamp+".db.gz")
	if err := d.BackupTo(ctx, rawPath); err != nil {
		return "", err
	}
	defer os.Remove(rawPath)

	if err := compressGzip(rawPath, gzPath); err != nil {
		return "", err
	}
	return gzPath, nil
}

// ListBackups returns all .db and .db.gz backups in destDir ordered newest-first.
func ListBackups(destDir string) ([]BackupEntry, error) {
	entries, err := os.ReadDir(destDir)
	if err != nil {
		if os.IsNotExist(err) {
			return []BackupEntry{}, nil
		}
		return nil, err
	}
	type item struct {
		entry BackupEntry
		mod   time.Time
	}
	var list []item
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		n := e.Name()
		if strings.HasPrefix(n, ".") || (!strings.HasSuffix(n, ".db") && !strings.HasSuffix(n, ".db.gz")) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		list = append(list, item{
			entry: BackupEntry{
				Name:      n,
				Path:      filepath.Join(destDir, n),
				Size:      info.Size(),
				CreatedAt: info.ModTime().UTC().Format(time.RFC3339),
			},
			mod: info.ModTime(),
		})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].mod.After(list[j].mod) })
	out := make([]BackupEntry, len(list))
	for i, it := range list {
		out[i] = it.entry
	}
	return out, nil
}

// RestoreBackup restores a .db or .db.gz backup atomically onto dbFile.
// The database must be closed: use db.DB.RestoreFrom to restore one in use.
// If dbFile already exists, a safety backup copy is created next to it first.
func RestoreBackup(ctx context.Context, backupPath, dbFile string) error {
	if _, err := os.Stat(backupPath); err != nil {
		return fmt.Errorf("desktop: backup file not found: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(dbFile), 0o755); err != nil {
		return err
	}
	if _, err := os.Stat(dbFile); err == nil {
		safety := dbFile + ".pre-restore-" + time.Now().Format("20060102-150405")
		if err := copyRawFile(dbFile, safety); err != nil {
			return fmt.Errorf("desktop: safety copy: %w", err)
		}
		// Changes that are still in the write-ahead log.
		if err := copyRawFile(dbFile+"-wal", safety+"-wal"); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("desktop: safety copy: %w", err)
		}
	}

	in, err := os.Open(backupPath)
	if err != nil {
		return err
	}
	defer in.Close()

	var reader io.Reader = in
	if strings.HasSuffix(strings.ToLower(backupPath), ".gz") {
		gr, err := gzip.NewReader(in)
		if err != nil {
			return fmt.Errorf("desktop: gunzip backup: %w", err)
		}
		defer gr.Close()
		reader = gr
	}

	tmp, err := os.CreateTemp(filepath.Dir(dbFile), ".bb-restore-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := io.Copy(tmp, reader); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, dbFile); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	_ = os.Remove(dbFile + "-wal")
	_ = os.Remove(dbFile + "-shm")
	return nil
}

func compressGzip(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	gw := gzip.NewWriter(out)
	if _, err := io.Copy(gw, in); err != nil {
		_ = gw.Close()
		_ = out.Close()
		return err
	}
	if err := gw.Close(); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func copyRawFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// ManagementOptions configures loopback-only desktop management JSON endpoints.
type ManagementOptions struct {
	LAN       *LANBridge
	Prefs     *Preferences
	Updater   *Updater
	BackupDir string
	OnBackup  func(context.Context) (string, error)
	OnRestore func(context.Context, string) error
}

// RegisterManagementRoutes mounts loopback-only desktop utility endpoints:
//   - GET  /_bb/desktop/lan          (LAN URL, 6-digit OTP, QR SVG)
//   - POST /_bb/desktop/lan          (rotate 6-digit OTP)
//   - GET  /_bb/desktop/preferences  (read JSON preferences)
//   - POST /_bb/desktop/preferences  (merge and persist JSON preferences)
//   - GET  /_bb/desktop/backups      (list backups)
//   - POST /_bb/desktop/backup       (trigger one-click backup)
//   - POST /_bb/desktop/restore      (restore a named backup confined to BackupDir)
//   - GET  /_bb/desktop/update       (check latest.json manifest)
func RegisterManagementRoutes(register func(pattern string, h http.Handler), opts ManagementOptions) {
	if register == nil {
		return
	}
	loopbackOnly := func(h http.HandlerFunc) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !IsLoopbackRequest(r) || !isLocalHost(r) {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "loopback_only"})
				return
			}
			h(w, r)
		})
	}

	register("/_bb/desktop/lan", loopbackOnly(func(w http.ResponseWriter, r *http.Request) {
		if opts.LAN == nil {
			writeJSON(w, http.StatusOK, map[string]any{"enabled": false})
			return
		}
		if r.Method == http.MethodPost {
			opts.LAN.Rotate()
		}
		u := opts.LAN.BaseURL()
		qr, _ := opts.LAN.QRSVG(u)
		writeJSON(w, http.StatusOK, map[string]any{
			"enabled": true,
			"url":     u,
			"code":    opts.LAN.Code(),
			"qr_svg":  qr,
		})
	}))

	register("/_bb/desktop/preferences", loopbackOnly(func(w http.ResponseWriter, r *http.Request) {
		if opts.Prefs == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "preferences_unavailable"})
			return
		}
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, http.StatusOK, opts.Prefs.All())
		case http.MethodPost, http.MethodPut:
			var body map[string]any
			if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_json"})
				return
			}
			if err := opts.Prefs.SetAll(body); err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
				return
			}
			writeJSON(w, http.StatusOK, opts.Prefs.All())
		default:
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method_not_allowed"})
		}
	}))

	register("/_bb/desktop/backups", loopbackOnly(func(w http.ResponseWriter, r *http.Request) {
		if opts.BackupDir == "" {
			writeJSON(w, http.StatusOK, []BackupEntry{})
			return
		}
		list, err := ListBackups(opts.BackupDir)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, list)
	}))

	register("/_bb/desktop/backup", loopbackOnly(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method_not_allowed"})
			return
		}
		var path string
		var err error
		if opts.OnBackup != nil {
			path, err = opts.OnBackup(r.Context())
		} else if opts.BackupDir != "" {
			path, err = BackupNow(r.Context(), nil, opts.BackupDir)
		} else {
			err = errors.New("backup directory not configured")
		}
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":   true,
			"name": filepath.Base(path),
			"path": path,
		})
	}))

	register("/_bb/desktop/restore", loopbackOnly(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method_not_allowed"})
			return
		}
		var body struct {
			Name string `json:"name"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&body); err != nil || strings.TrimSpace(body.Name) == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "backup name required"})
			return
		}
		// Strictly confine restore selection to BackupDir (prevent path traversal).
		safeName := filepath.Base(strings.TrimSpace(body.Name))
		if safeName == "." || safeName == "/" || safeName != strings.TrimSpace(body.Name) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid backup name"})
			return
		}
		if opts.BackupDir == "" {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "backup directory not configured"})
			return
		}
		fullPath := filepath.Join(opts.BackupDir, safeName)
		if opts.OnRestore == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "restore handler not configured"})
			return
		}
		if err := opts.OnRestore(r.Context(), fullPath); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "restored": safeName})
	}))

	register("/_bb/desktop/update", loopbackOnly(func(w http.ResponseWriter, r *http.Request) {
		if opts.Updater == nil || opts.Updater.ManifestURL == "" {
			writeJSON(w, http.StatusOK, map[string]any{"configured": false, "available": false})
			return
		}
		info, err := opts.Updater.Check(r.Context())
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, info)
	}))
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
