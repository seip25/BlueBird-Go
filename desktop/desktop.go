// Package desktop runs a BlueBird app as a desktop application: the server
// listens on 127.0.0.1 on a free port and a Chromium-based browser (Edge,
// Chrome, Chromium, Brave) opens it in "app mode" (a window without tabs or
// address bar). The process exits when the last window closes.
//
// Data (SQLite database, uploads, logs, APP_KEY) lives in the user config
// directory: %AppData%\<App> on Windows, ~/Library/Application Support/<App>
// on macOS, ~/.config/<App> on Linux.
package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/seip25/bluebird-go/config"
)

// Options configure Run.
type Options struct {
	Name     string // app name (folder of the data dir, window class)
	DataDir  string // default os.UserConfigDir()/Name
	Path     string // initial path (default "/")
	Width    int    // window size (default 1280x820)
	Height   int
	Browser  string        // explicit browser executable (DESKTOP_BROWSER)
	IdleExit time.Duration // exit after the last window closed (default 4s)

	// Register mounts the alive endpoint on the app (provided by bluebird).
	Register func(path string, h http.Handler)
	// Serve runs the app on the listener until ctx is cancelled.
	Serve func(ctx context.Context, ln net.Listener) error
}

// DataDir returns the data directory for an app name.
func DataDir(name string) string {
	base, err := os.UserConfigDir()
	if err != nil {
		base = "."
	}
	return filepath.Join(base, name)
}

// Prepare sets APP_DATA_DIR, DESKTOP_MODE and a per-installation APP_KEY.
// Call it before opening the database.
func Prepare(o *Options) error {
	if o.Name == "" {
		o.Name = config.AppName()
	}
	if o.DataDir == "" {
		o.DataDir = config.Get("DESKTOP_DATA_DIR", DataDir(o.Name))
	}
	if err := os.MkdirAll(o.DataDir, 0o755); err != nil {
		return err
	}
	config.Set("APP_DATA_DIR", o.DataDir)
	config.Set("DESKTOP_MODE", "true")
	config.Set("HOST", "127.0.0.1")
	if len(config.Get("APP_KEY")) < 32 {
		keyFile := filepath.Join(o.DataDir, ".app_key")
		key, err := os.ReadFile(keyFile)
		if err != nil || len(strings.TrimSpace(string(key))) < 32 {
			key = []byte(config.GenerateKey())
			if err := os.WriteFile(keyFile, key, 0o600); err != nil {
				return err
			}
		}
		config.Set("APP_KEY", strings.TrimSpace(string(key)))
	}
	return nil
}

type lockInfo struct {
	PID  int    `json:"pid"`
	URL  string `json:"url"`
	Time string `json:"time"`
}

// Run starts the server and opens the window. It returns when the window is
// closed (or ctx is cancelled).
func Run(ctx context.Context, o Options) error {
	if err := Prepare(&o); err != nil {
		return err
	}
	if o.Path == "" {
		o.Path = "/"
	}
	if o.IdleExit <= 0 {
		o.IdleExit = config.Duration("DESKTOP_IDLE_EXIT", 4*time.Second)
	}
	lockFile := filepath.Join(o.DataDir, "instance.json")
	// Single instance: if another one is alive, just open a new window.
	if data, err := os.ReadFile(lockFile); err == nil {
		var li lockInfo
		if json.Unmarshal(data, &li) == nil && li.URL != "" && healthy(li.URL) {
			_, err := Open(li.URL+strings.TrimPrefix(o.Path, "/"), o)
			return err
		}
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	base := "http://" + ln.Addr().String() + "/"
	info, _ := json.Marshal(lockInfo{PID: os.Getpid(), URL: base, Time: time.Now().Format(time.RFC3339)})
	_ = os.WriteFile(lockFile, info, 0o644)
	defer os.Remove(lockFile)

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	tracker := newTracker(o.IdleExit, cancel)
	if o.Register != nil {
		o.Register("/_bb/desktop/alive", tracker)
	}
	errc := make(chan error, 1)
	go func() { errc <- o.Serve(ctx, ln) }()

	deadline := time.Now().Add(15 * time.Second)
	for !healthy(base) {
		if time.Now().After(deadline) {
			cancel()
			return errors.New("desktop: server did not start")
		}
		select {
		case err := <-errc:
			return err
		case <-time.After(50 * time.Millisecond):
		}
	}
	fmt.Printf("%s running at %s (data: %s)\n", o.Name, base, o.DataDir)
	if _, err := Open(base+strings.TrimPrefix(o.Path, "/"), o); err != nil {
		fmt.Println("Open this URL in your browser:", base)
	}
	return <-errc
}

func healthy(base string) bool {
	c := http.Client{Timeout: 700 * time.Millisecond}
	res, err := c.Get(strings.TrimRight(base, "/") + "/healthz")
	if err != nil {
		return false
	}
	res.Body.Close()
	return res.StatusCode == http.StatusOK
}

// tracker counts open windows (SSE connections from bluebird.js) and
// cancels the app when none remains for idle.
type tracker struct {
	mu      sync.Mutex
	active  int
	seen    bool
	idle    time.Duration
	timer   *time.Timer
	onEmpty func()
}

func newTracker(idle time.Duration, onEmpty func()) *tracker {
	return &tracker{idle: idle, onEmpty: onEmpty}
}

func (t *tracker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})
	t.mu.Lock()
	t.active++
	t.seen = true
	if t.timer != nil {
		t.timer.Stop()
		t.timer = nil
	}
	t.mu.Unlock()
	defer func() {
		t.mu.Lock()
		t.active--
		if t.active == 0 && t.seen {
			t.timer = time.AfterFunc(t.idle, func() {
				t.mu.Lock()
				empty := t.active == 0
				t.mu.Unlock()
				if empty {
					t.onEmpty()
				}
			})
		}
		t.mu.Unlock()
	}()
	fmt.Fprint(w, ": alive\n\n")
	_ = rc.Flush()
	ping := time.NewTicker(15 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ping.C:
			fmt.Fprint(w, ": ping\n\n")
			if rc.Flush() != nil {
				return
			}
		}
	}
}

// Open opens url in a browser window in app mode (falls back to the default
// browser). It returns the started process when possible.
func Open(url string, o Options) (*os.Process, error) {
	browser := o.Browser
	if browser == "" {
		browser = config.Get("DESKTOP_BROWSER")
	}
	if browser == "" {
		browser = FindBrowser()
	}
	if browser != "" {
		w, h := o.Width, o.Height
		if w <= 0 {
			w = config.Int("DESKTOP_WIDTH", 1280)
		}
		if h <= 0 {
			h = config.Int("DESKTOP_HEIGHT", 820)
		}
		profile := filepath.Join(o.DataDir, "browser-profile")
		args := []string{
			"--app=" + url,
			"--user-data-dir=" + profile,
			"--no-first-run",
			"--no-default-browser-check",
			"--disable-features=Translate,MediaRouter",
			fmt.Sprintf("--window-size=%d,%d", w, h),
		}
		if runtime.GOOS == "linux" {
			args = append(args, "--class="+o.Name)
		}
		cmd := exec.Command(browser, args...)
		if err := cmd.Start(); err == nil {
			go cmd.Wait()
			return cmd.Process, nil
		}
	}
	return nil, OpenDefault(url)
}

// OpenDefault opens url in the default browser.
func OpenDefault(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	return cmd.Start()
}

// FindBrowser returns the path of an installed Chromium-based browser.
func FindBrowser() string {
	var candidates []string
	switch runtime.GOOS {
	case "windows":
		for _, env := range []string{"ProgramFiles(x86)", "ProgramFiles", "LocalAppData"} {
			base := os.Getenv(env)
			if base == "" {
				continue
			}
			candidates = append(candidates,
				filepath.Join(base, `Microsoft\Edge\Application\msedge.exe`),
				filepath.Join(base, `Google\Chrome\Application\chrome.exe`),
				filepath.Join(base, `BraveSoftware\Brave-Browser\Application\brave.exe`),
				filepath.Join(base, `Chromium\Application\chrome.exe`))
		}
	case "darwin":
		candidates = []string{
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
			"/Applications/Chromium.app/Contents/MacOS/Chromium",
			"/Applications/Brave Browser.app/Contents/MacOS/Brave Browser",
		}
	default:
		for _, name := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "microsoft-edge", "microsoft-edge-stable", "brave-browser"} {
			if p, err := exec.LookPath(name); err == nil {
				return p
			}
		}
	}
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c
		}
	}
	return ""
}
