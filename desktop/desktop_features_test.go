package desktop

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/seip25/bluebird-go/config"
	"github.com/seip25/bluebird-go/db"
)

func TestLANBridgeLoopbackAndOTPFlow(t *testing.T) {
	prev := config.Snapshot()
	defer config.Restore(prev)
	config.Reset()
	config.Set("APP_KEY", strings.Repeat("s", 40))

	lan := NewLANBridge()
	lan.SetBaseURL("http://192.168.1.50:8765")

	if len(lan.Code()) != 6 {
		t.Fatalf("expected 6-digit OTP, got %q", lan.Code())
	}
	svg, err := lan.QRSVG("")
	if err != nil || !strings.Contains(svg, "<svg") {
		t.Fatalf("expected inline QR SVG, err=%v", err)
	}

	protected := lan.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("secret-dashboard"))
	}))

	// 1. Loopback passes through without OTP.
	reqLocal := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
	reqLocal.RemoteAddr = "127.0.0.1:43210"
	recLocal := httptest.NewRecorder()
	protected.ServeHTTP(recLocal, reqLocal)
	if recLocal.Code != http.StatusOK {
		t.Fatalf("loopback status = %d, want 200", recLocal.Code)
	}

	// 2. LAN client without OTP is redirected to /_bb/desktop/lan-auth.
	reqLAN := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
	reqLAN.RemoteAddr = "192.168.1.99:55123"
	recLAN := httptest.NewRecorder()
	protected.ServeHTTP(recLAN, reqLAN)
	if recLAN.Code != http.StatusFound || !strings.HasPrefix(recLAN.Header().Get("Location"), lanAuthPath) {
		t.Fatalf("expected LAN redirect to %s, got %d (%s)", lanAuthPath, recLAN.Code, recLAN.Header().Get("Location"))
	}

	// 3. LAN API client gets 401 JSON.
	reqAPI := httptest.NewRequest(http.MethodGet, "/api/items", nil)
	reqAPI.RemoteAddr = "192.168.1.99:55123"
	recAPI := httptest.NewRecorder()
	protected.ServeHTTP(recAPI, reqAPI)
	if recAPI.Code != http.StatusUnauthorized {
		t.Fatalf("LAN API status = %d, want 401", recAPI.Code)
	}

	// 4. LAN client submits valid OTP via form -> receives signed HttpOnly cookie.
	form := url.Values{"code": {lan.Code()}, "next": {"/dashboard"}}
	reqAuth := httptest.NewRequest(http.MethodPost, lanAuthPath, strings.NewReader(form.Encode()))
	reqAuth.RemoteAddr = "192.168.1.99:55123"
	reqAuth.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	recAuth := httptest.NewRecorder()
	protected.ServeHTTP(recAuth, reqAuth)
	if recAuth.Code != http.StatusSeeOther || recAuth.Header().Get("Location") != "/dashboard" {
		t.Fatalf("OTP submit status = %d loc=%q", recAuth.Code, recAuth.Header().Get("Location"))
	}
	cookies := recAuth.Result().Cookies()
	if len(cookies) == 0 || !cookies[0].HttpOnly {
		t.Fatalf("expected HttpOnly LAN session cookie, got %+v", cookies)
	}

	// 5. Subsequent LAN request with cookie succeeds.
	reqAuthed := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
	reqAuthed.RemoteAddr = "192.168.1.99:55123"
	reqAuthed.AddCookie(cookies[0])
	recAuthed := httptest.NewRecorder()
	protected.ServeHTTP(recAuthed, reqAuthed)
	if recAuthed.Code != http.StatusOK {
		t.Fatalf("authenticated LAN status = %d, want 200", recAuthed.Code)
	}

	// 6. Rotating OTP invalidates the previous cookie.
	lan.Rotate()
	recRevoked := httptest.NewRecorder()
	protected.ServeHTTP(recRevoked, reqAuthed)
	if recRevoked.Code != http.StatusFound {
		t.Fatalf("expected rotated OTP to revoke old cookie, got %d", recRevoked.Code)
	}

	// 7. Header X-BB-LAN-OTP works directly.
	reqHdr := httptest.NewRequest(http.MethodGet, "/api/items", nil)
	reqHdr.RemoteAddr = "192.168.1.99:55123"
	reqHdr.Header.Set("X-BB-LAN-OTP", lan.Code())
	recHdr := httptest.NewRecorder()
	protected.ServeHTTP(recHdr, reqHdr)
	if recHdr.Code != http.StatusOK {
		t.Fatalf("header OTP status = %d, want 200", recHdr.Code)
	}
}

func TestPreferencesRoundtrip(t *testing.T) {
	dir := t.TempDir()
	prefs, err := OpenPreferences(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := prefs.Set("theme", "dark"); err != nil {
		t.Fatal(err)
	}
	if err := prefs.Set("lan_enabled", true); err != nil {
		t.Fatal(err)
	}

	reloaded, err := OpenPreferences(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := reloaded.GetString("theme", ""); got != "dark" {
		t.Fatalf("theme = %q, want dark", got)
	}
	if !reloaded.GetBool("lan_enabled", false) {
		t.Fatal("expected lan_enabled=true after reload")
	}
}

func TestUpdaterCheckAndSHA256Verification(t *testing.T) {
	goodBin := []byte("#!/bin/sh\necho bluebird v1.2.0\n")
	goodSum := sha256.Sum256(goodBin)
	goodHex := hex.EncodeToString(goodSum[:])

	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest.json":
			_ = json.NewEncoder(w).Encode(ReleaseManifest{
				Version: "1.2.0",
				URL:     srvURL + "/good.bin",
				SHA256:  goodHex,
				Notes:   "Security update",
			})
		case "/good.bin":
			_, _ = w.Write(goodBin)
		case "/tampered.bin":
			_, _ = w.Write([]byte("corrupted-payload"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	u := &Updater{
		CurrentVersion: "1.1.0",
		ManifestURL:    srv.URL + "/latest.json",
		Client:         srv.Client(),
	}
	info, err := u.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !info.Available || info.LatestVersion != "1.2.0" {
		t.Fatalf("unexpected update info: %+v", info)
	}

	// Valid checksum succeeds and replaces target binary.
	target := filepath.Join(t.TempDir(), "myapp")
	if err := os.WriteFile(target, []byte("old-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := u.Apply(context.Background(), info, target); err != nil {
		t.Fatalf("Apply valid update failed: %v", err)
	}
	got, err := os.ReadFile(target)
	if err != nil || !bytes.Equal(got, goodBin) {
		t.Fatalf("updated binary mismatch: err=%v got=%q", err, string(got))
	}

	// Tampered binary is strictly rejected with ErrChecksumMismatch.
	tamperedInfo := &UpdateInfo{
		LatestVersion: "1.2.1",
		Available:     true,
		URL:           srv.URL + "/tampered.bin",
		SHA256:        goodHex,
	}
	err = u.Apply(context.Background(), tamperedInfo, target)
	if !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("expected ErrChecksumMismatch, got %v", err)
	}
	// Original binary remains intact.
	after, _ := os.ReadFile(target)
	if !bytes.Equal(after, goodBin) {
		t.Fatal("target binary was modified despite checksum mismatch")
	}

	if CompareSemver("v1.10.0", "v1.2.9") <= 0 || CompareSemver("1.0.0", "1.0.0") != 0 {
		t.Fatal("CompareSemver failed")
	}
}

func TestBackupRestoreAndManagementEndpoints(t *testing.T) {
	dir := t.TempDir()
	dbFile := filepath.Join(dir, "app.db")
	d, err := db.Open(db.Config{Type: db.SQLite, File: dbFile})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	ctx := context.Background()
	if _, err := d.Exec(ctx, `CREATE TABLE notes (id INTEGER PRIMARY KEY, body TEXT)`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(ctx, `INSERT INTO notes (body) VALUES ('hello backup')`); err != nil {
		t.Fatal(err)
	}

	backupDir := filepath.Join(dir, "backups")
	gzPath, err := BackupNow(ctx, d, backupDir)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(gzPath, ".db.gz") {
		t.Fatalf("expected .db.gz backup, got %q", gzPath)
	}

	list, err := ListBackups(backupDir)
	if err != nil || len(list) != 1 {
		t.Fatalf("ListBackups = %+v, err=%v", list, err)
	}

	restoredFile := filepath.Join(dir, "restored.db")
	if err := RestoreBackup(ctx, gzPath, restoredFile); err != nil {
		t.Fatal(err)
	}
	d2, err := db.Open(db.Config{Type: db.SQLite, File: restoredFile})
	if err != nil {
		t.Fatal(err)
	}
	defer d2.Close()
	var body string
	if err := d2.Executor(ctx, false).QueryRowContext(ctx, `SELECT body FROM notes LIMIT 1`).Scan(&body); err != nil || body != "hello backup" {
		t.Fatalf("restored row = %q, err=%v", body, err)
	}

	// Verify loopback-only management routes & path traversal rejection on restore.
	mux := http.NewServeMux()
	prefs, _ := OpenPreferences(dir)
	lan := NewLANBridge()
	lan.SetBaseURL("http://192.168.1.50:9000")
	RegisterManagementRoutes(func(pattern string, h http.Handler) {
		mux.Handle(pattern, h)
	}, ManagementOptions{
		LAN:       lan,
		Prefs:     prefs,
		BackupDir: backupDir,
		OnRestore: func(ctx context.Context, path string) error { return nil },
	})

	// Non-loopback caller must be rejected with 403.
	reqRemote := httptest.NewRequest(http.MethodGet, "/_bb/desktop/lan", nil)
	reqRemote.RemoteAddr = "192.168.1.77:5555"
	recRemote := httptest.NewRecorder()
	mux.ServeHTTP(recRemote, reqRemote)
	if recRemote.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-loopback /_bb/desktop/lan, got %d", recRemote.Code)
	}

	// Loopback restore rejects traversal names.
	reqTrav := httptest.NewRequest(http.MethodPost, "/_bb/desktop/restore", strings.NewReader(`{"name":"../../etc/passwd"}`))
	reqTrav.Host = "127.0.0.1:9000"
	reqTrav.RemoteAddr = "127.0.0.1:5555"
	recTrav := httptest.NewRecorder()
	mux.ServeHTTP(recTrav, reqTrav)
	if recTrav.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for path traversal backup name, got %d", recTrav.Code)
	}
}
