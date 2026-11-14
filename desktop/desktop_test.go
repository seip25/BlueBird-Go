package desktop

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/seip25/bluebird-go/auth"
	"github.com/seip25/bluebird-go/config"
)

func TestPrepareCreatesLogFile(t *testing.T) {
	prev := config.Snapshot()
	defer config.Restore(prev)
	config.Reset()

	dir := t.TempDir()
	defer CloseLog()
	opts := Options{Name: "TestApp", DataDir: dir}
	if err := Prepare(&opts); err != nil {
		t.Fatal(err)
	}
	if got := ActiveLogPath(); got != filepath.Join(dir, "logs", "app.log") {
		t.Fatalf("ActiveLogPath = %q, want %q", got, filepath.Join(dir, "logs", "app.log"))
	}
	_, _ = LogOutput().Write([]byte("hello desktop log\n"))
	data, err := os.ReadFile(filepath.Join(dir, "logs", "app.log"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "hello desktop log") {
		t.Fatalf("expected log line in app.log, got %q", string(data))
	}
}

func TestTrackerKeepAliveAndIdleExit(t *testing.T) {
	SetKeepAlive(false)
	t.Cleanup(func() { SetKeepAlive(false) })

	var exited atomic.Bool
	var dyn atomic.Bool
	dyn.Store(true)

	tr := newTracker(40*time.Millisecond, func() { exited.Store(true) }, func() bool {
		return dyn.Load() || runtimeKeepAlive.Load()
	})
	activeMu.Lock()
	activeTracker = tr
	activeMu.Unlock()
	t.Cleanup(func() {
		activeMu.Lock()
		activeTracker = nil
		activeMu.Unlock()
	})

	// Simulate window open then immediate close while dyn=true.
	reqCtx, cancelReq := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodGet, "/_bb/desktop/alive", nil).WithContext(reqCtx)
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		tr.ServeHTTP(rec, req)
		close(done)
	}()
	time.Sleep(15 * time.Millisecond)
	cancelReq()
	<-done

	time.Sleep(80 * time.Millisecond)
	if exited.Load() {
		t.Fatal("tracker exited despite KeepAlive returning true")
	}

	// Turn off keepAlive and notify via SetKeepAlive(false) -> exits after idle.
	dyn.Store(false)
	SetKeepAlive(false)
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) && !exited.Load() {
		time.Sleep(15 * time.Millisecond)
	}
	if !exited.Load() {
		t.Fatal("expected tracker to exit after keep-alive turned off")
	}
}

func TestLocalBaseURLAndIdleEnv(t *testing.T) {
	prev := config.Snapshot()
	defer config.Restore(prev)
	config.Reset()

	cases := map[string]string{
		"0.0.0.0:8080":   "http://127.0.0.1:8080/",
		"[::]:9090":      "http://127.0.0.1:9090/",
		"127.0.0.1:3000": "http://127.0.0.1:3000/",
	}
	for in, want := range cases {
		if got := localBaseURL(in); got != want {
			t.Errorf("localBaseURL(%q) = %q, want %q", in, got, want)
		}
	}

	for _, v := range []string{"0", "off", "never", "false"} {
		config.Set("DESKTOP_IDLE_EXIT", v)
		if !isIdleExitDisabledEnv() {
			t.Errorf("expected DESKTOP_IDLE_EXIT=%q to disable idle exit", v)
		}
	}
	config.Set("DESKTOP_IDLE_EXIT", "4s")
	if isIdleExitDisabledEnv() {
		t.Error("expected DESKTOP_IDLE_EXIT=4s not to disable idle exit")
	}
}

func TestAutoAuthMiddleware(t *testing.T) {
	prev := config.Snapshot()
	defer config.Restore(prev)
	config.Reset()
	config.Set("DESKTOP_MODE", "true")
	config.Set("APP_KEY", strings.Repeat("k", 40))

	mw := AutoAuth(func(r *http.Request) (*auth.Identity, error) {
		return &auth.Identity{ID: 1, Role: "owner"}, nil
	})

	var got *auth.Identity
	h := auth.Middleware(mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = auth.Current(r)
		w.WriteHeader(http.StatusOK)
	})))

	reqLocal := httptest.NewRequest(http.MethodGet, "/", nil)
	reqLocal.RemoteAddr = "127.0.0.1:12345"
	h.ServeHTTP(httptest.NewRecorder(), reqLocal)
	if got == nil || got.ID != 1 {
		t.Fatalf("desktop loopback should auto-auth, got %+v", got)
	}

	got = nil
	reqLAN := httptest.NewRequest(http.MethodGet, "/", nil)
	reqLAN.RemoteAddr = "192.168.1.50:12345"
	h.ServeHTTP(httptest.NewRecorder(), reqLAN)
	if got != nil {
		t.Fatalf("LAN mobile client must not auto-auth, got %+v", got)
	}
}
