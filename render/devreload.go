package render

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// DevReload watches directories on disk (polling, no extra dependencies) and
// tells connected browsers to reload through Server-Sent Events. A restart of
// the server changes the boot id, which also triggers a reload.
type DevReload struct {
	Dirs     []string
	Interval time.Duration
	OnChange func()

	bootID   string
	mu       sync.Mutex
	subs     map[chan struct{}]struct{}
	stopCh   chan struct{}
	stopOnce sync.Once
}

// NewDevReload watches dirs (e.g. "resources", "public").
func NewDevReload(dirs ...string) *DevReload {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return &DevReload{
		Dirs:     dirs,
		Interval: 400 * time.Millisecond,
		bootID:   hex.EncodeToString(b),
		subs:     map[chan struct{}]struct{}{},
		stopCh:   make(chan struct{}),
	}
}

// Start polls until ctx is done.
func (d *DevReload) Start(ctx context.Context) {
	defer d.stopOnce.Do(func() { close(d.stopCh) })
	last := d.snapshot()
	t := time.NewTicker(d.Interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			cur := d.snapshot()
			if cur != last {
				last = cur
				if d.OnChange != nil {
					d.OnChange()
				}
				d.mu.Lock()
				for ch := range d.subs {
					select {
					case ch <- struct{}{}:
					default:
					}
				}
				d.mu.Unlock()
			}
		}
	}
}

func (d *DevReload) snapshot() string {
	var b strings.Builder
	for _, dir := range d.Dirs {
		_ = filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if e.IsDir() {
				name := e.Name()
				if name != "." && (strings.HasPrefix(name, ".") || name == "node_modules" || name == "uploads") {
					return filepath.SkipDir
				}
				return nil
			}
			if info, err := e.Info(); err == nil {
				fmt.Fprintf(&b, "%s:%d:%d;", p, info.ModTime().UnixNano(), info.Size())
			}
			return nil
		})
	}
	return b.String()
}

// ServeHTTP streams reload events.
func (d *DevReload) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	select {
	case <-d.stopCh:
		return
	default:
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})
	ch := make(chan struct{}, 1)
	d.mu.Lock()
	d.subs[ch] = struct{}{}
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		delete(d.subs, ch)
		d.mu.Unlock()
	}()
	fmt.Fprintf(w, "data: {\"type\":\"connected\",\"bootId\":%q}\n\n", d.bootID)
	if rc.Flush() != nil {
		return
	}
	ping := time.NewTicker(20 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-d.stopCh:
			return
		case <-r.Context().Done():
			return
		case <-ch:
			fmt.Fprint(w, "data: {\"type\":\"reload\"}\n\n")
			_ = rc.Flush()
		case <-ping.C:
			fmt.Fprint(w, ": ping\n\n")
			if rc.Flush() != nil {
				return
			}
		}
	}
}

// Exists reports whether a directory exists on disk.
func Exists(dir string) bool {
	st, err := os.Stat(dir)
	return err == nil && st.IsDir()
}
