package desktop

import (
	"io"
	"log"
	"os"
	"path/filepath"
	"sync"

	"github.com/seip25/bluebird-go/config"
)

const maxLogFileBytes = 5 << 20 // 5 MB single rotation

type ignoreErrWriter struct {
	w io.Writer
}

func (iw ignoreErrWriter) Write(p []byte) (int, error) {
	_, _ = iw.w.Write(p)
	return len(p), nil
}

type syncLogWriter struct {
	mu   sync.Mutex
	w    io.Writer
	file *os.File
	path string
}

func (s *syncLogWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	w := s.w
	if w == nil {
		w = os.Stdout
	}
	n, err := w.Write(p)
	s.mu.Unlock()
	return n, err
}

func (s *syncLogWriter) setTarget(w io.Writer, f *os.File, path string) {
	s.mu.Lock()
	prev := s.file
	s.file = f
	s.path = path
	s.w = w
	s.mu.Unlock()
	if prev != nil && prev != f {
		_ = prev.Close()
	}
}

func (s *syncLogWriter) currentPath() string {
	s.mu.Lock()
	p := s.path
	s.mu.Unlock()
	return p
}

var logSink = &syncLogWriter{w: os.Stdout}

// LogOutput returns the shared writer used by the framework logger so logs
// emitted before and after desktop.Prepare seamlessly write to the desktop log file.
func LogOutput() io.Writer { return logSink }

// LogPath returns the default log file path inside DataDir(name).
func LogPath(name string) string {
	return filepath.Join(DataDir(name), "logs", "app.log")
}

// ActiveLogPath returns the file path currently receiving desktop logs ("" if unset).
func ActiveLogPath() string { return logSink.currentPath() }

// SetupLogging redirects framework logs to <dataDir>/logs/app.log (teeing to
// stdout when a console is attached, and operating purely file-backed under -H windowsgui).
func SetupLogging(dataDir string) (string, error) {
	if dataDir == "" {
		dataDir = config.DataDir()
	}
	logPath := filepath.Join(dataDir, "logs", "app.log")
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		return "", err
	}
	if st, err := os.Stat(logPath); err == nil && st.Size() >= maxLogFileBytes {
		bak := logPath + ".1"
		_ = os.Remove(bak)
		_ = os.Rename(logPath, bak)
	}
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return "", err
	}
	var out io.Writer = f
	if stdoutAttached() {
		out = io.MultiWriter(ignoreErrWriter{w: os.Stdout}, f)
	}
	logSink.setTarget(out, f, logPath)
	log.SetOutput(logSink)
	if config.Get("LOG_FILE") == "" {
		config.Set("LOG_FILE", logPath)
	}
	return logPath, nil
}

// CloseLog restores stdout logging and closes the desktop log file if open.
func CloseLog() {
	logSink.setTarget(os.Stdout, nil, "")
	log.SetOutput(os.Stdout)
}

func stdoutAttached() bool {
	if os.Stdout == nil {
		return false
	}
	_, err := os.Stdout.Stat()
	return err == nil
}
