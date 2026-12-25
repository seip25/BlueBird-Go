package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/seip25/bluebird-go/db"
)

// runDeployScript runs the remote script in a folder with a fake systemctl,
// sudo, chown, curl and app binary.
func runDeployScript(t *testing.T, migrate, health string) (dir, log string, err error) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("needs bash")
	}
	dir = t.TempDir()
	write := func(name, content string) {
		file := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	const sh = "#!/bin/bash\n"
	write("bin/systemctl", sh+"echo systemctl $@ >> "+dir+"/log\n")
	write("bin/sudo", sh+"shift 2; exec \"$@\"\n")
	write("bin/chown", sh)
	write("bin/sleep", sh)
	write("bin/journalctl", sh)
	write("bin/curl", sh+health+"\n")
	write("releases/v1/app", sh)
	write("releases/v2/app", sh+"echo app $1 with $(cat database/app.db) >> "+dir+"/log\n"+migrate+"\n")
	write("shared/database/app.db", "old")
	write("shared/database/app.db-wal", "old-wal")
	write("shared/database/app.db.new", "new")
	if err := os.Symlink(filepath.Join(dir, "releases", "v1"), filepath.Join(dir, "current")); err != nil {
		t.Fatal(err)
	}
	script, err := renderDeployTpl("remote-deploy", remoteDeployTpl, struct {
		deployConfig
		Release     string
		FirstDeploy bool
		WithDB      bool
	}{deployConfig{Name: "app", Path: dir, User: "u", Port: "1", Proxy: "nginx", Systemd: true, Migrate: true, KeepReleases: 3}, "v2", false, true})
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", "-s")
	cmd.Env = append(os.Environ(), "PATH="+dir+"/bin:"+os.Getenv("PATH"))
	cmd.Stdin = strings.NewReader(script)
	out, err := cmd.CombinedOutput()
	b, _ := os.ReadFile(filepath.Join(dir, "log"))
	return dir, string(b) + string(out), err
}

func read(t *testing.T, parts ...string) string {
	t.Helper()
	b, _ := os.ReadFile(filepath.Join(parts...))
	return string(b)
}

func TestDeployReplacesTheDatabaseWithTheServiceStopped(t *testing.T) {
	dir, log, err := runDeployScript(t, "", "true")
	if err != nil {
		t.Fatal(err, log)
	}
	if !strings.HasPrefix(log, "systemctl stop app\napp migrate with new\nsystemctl restart app\n") {
		t.Fatalf("order:\n%s", log)
	}
	if read(t, dir, "shared/database/app.db") != "new" || read(t, dir, "shared/database/app.db-wal") != "" {
		t.Error("the database was not replaced, or the old -wal is still there")
	}
	backups, _ := filepath.Glob(filepath.Join(dir, "shared/storage/backups/pre-v2-*.db*"))
	if len(backups) != 2 || read(t, backups[0]) != "old" || read(t, backups[1]) != "old-wal" {
		t.Errorf("backups: %v", backups)
	}
}

func TestDeployPutsTheDatabaseBackWhenItFails(t *testing.T) {
	for name, c := range map[string][2]string{"migration": {"exit 1", "true"}, "health check": {"", "exit 1"}} {
		t.Run(name, func(t *testing.T) {
			dir, log, err := runDeployScript(t, c[0], c[1])
			if err == nil {
				t.Fatal("the script did not fail")
			}
			if read(t, dir, "shared/database/app.db") != "old" || read(t, dir, "shared/database/app.db-wal") != "old-wal" {
				t.Errorf("the database was not put back:\n%s", log)
			}
			if cur, _ := os.Readlink(filepath.Join(dir, "current")); filepath.Base(cur) != "v1" {
				t.Errorf("current = %s", cur)
			}
			if i, j := strings.LastIndex(log, "systemctl stop"), max(strings.LastIndex(log, "systemctl start"), strings.LastIndex(log, "systemctl restart")); j < i {
				t.Errorf("the service was left stopped:\n%s", log)
			}
		})
	}
}

func TestSnapshotDBIncludesTheWAL(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	src := filepath.Join(dir, "app.db")
	d, err := db.Open(db.Config{Type: db.SQLite, File: src})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	_, _ = d.Exec(ctx, "CREATE TABLE t (v INTEGER)")
	_, _ = d.Exec(ctx, "INSERT INTO t VALUES (1)")
	dst := filepath.Join(dir, "copy.db")
	if err := snapshotDB(src, dst); err != nil {
		t.Fatal(err)
	}
	c, err := db.Open(db.Config{Type: db.SQLite, File: dst})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if rows, err := c.Query(ctx, "SELECT v FROM t"); err != nil || len(rows) != 1 {
		t.Fatalf("%v %v", rows, err)
	}
}

func TestDownloadVerified(t *testing.T) {
	sum := sha256.Sum256([]byte("binary"))
	body := "binary"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/sha256sums.txt" {
			_, _ = w.Write([]byte(hex.EncodeToString(sum[:]) + "  ./tw\n"))
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	dst := filepath.Join(t.TempDir(), "tw")
	if err := downloadVerified(srv.URL+"/", "tw", dst); err != nil || read(t, dst) != "binary" {
		t.Fatal(err)
	}
	body = "altered"
	_ = os.Remove(dst)
	if err := downloadVerified(srv.URL+"/", "tw", dst); err == nil || read(t, dst) != "" {
		t.Fatal("an altered binary was accepted")
	}
	if err := downloadVerified(srv.URL+"/", "other", dst); err == nil {
		t.Fatal("a file without checksum was accepted")
	}
}
