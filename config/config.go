// Package config loads .env files and exposes typed accessors for settings.
//
// Priority (highest first): real environment variables, .env.$APP_ENV.local,
// .env.$APP_ENV, .env.local, .env.
package config

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	mu     sync.RWMutex
	values = map[string]string{}
	over   = map[string]string{} // values set with Set (highest priority)
)

// Load reads the .env files found in dir. Missing files are ignored.
// It can be called several times; later calls replace the file values.
func Load(dir string) error {
	fileValues := map[string]string{}
	read := func(name string) error {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		parsed, err := Parse(string(data), func(k string) string {
			if v, ok := os.LookupEnv(k); ok {
				return v
			}
			return fileValues[k]
		})
		if err != nil {
			return fmt.Errorf("config: %s: %w", name, err)
		}
		for k, v := range parsed {
			fileValues[k] = v
		}
		return nil
	}
	if err := read(".env"); err != nil {
		return err
	}
	if err := read(".env.local"); err != nil {
		return err
	}
	env := os.Getenv("APP_ENV")
	if env == "" {
		env = fileValues["APP_ENV"]
	}
	if env != "" {
		if err := read(".env." + env); err != nil {
			return err
		}
		if err := read(".env." + env + ".local"); err != nil {
			return err
		}
	}
	mu.Lock()
	values = fileValues
	mu.Unlock()
	return nil
}

// Lookup returns the value of key and whether it was defined.
func Lookup(key string) (string, bool) {
	mu.RLock()
	defer mu.RUnlock()
	if v, ok := over[key]; ok {
		return v, true
	}
	if v, ok := os.LookupEnv(key); ok {
		return v, true
	}
	v, ok := values[key]
	return v, ok
}

// Get returns the value of key or def when it is empty or undefined.
func Get(key string, def ...string) string {
	if v, ok := Lookup(key); ok && v != "" {
		return v
	}
	if len(def) > 0 {
		return def[0]
	}
	return ""
}

// Set overrides a value at runtime (tests, desktop mode, CLI flags).
func Set(key, value string) {
	mu.Lock()
	over[key] = value
	mu.Unlock()
}

// Unset removes a runtime override.
func Unset(key string) {
	mu.Lock()
	delete(over, key)
	mu.Unlock()
}

// Reset clears all loaded .env values and runtime overrides (useful in tests).
func Reset() {
	mu.Lock()
	values = map[string]string{}
	over = map[string]string{}
	mu.Unlock()
}

// State holds a snapshot of loaded .env values and runtime overrides.
type State struct {
	values map[string]string
	over   map[string]string
}

// Snapshot captures the current config state so it can be restored later.
func Snapshot() State {
	mu.RLock()
	defer mu.RUnlock()
	v := make(map[string]string, len(values))
	for k, val := range values {
		v[k] = val
	}
	o := make(map[string]string, len(over))
	for k, val := range over {
		o[k] = val
	}
	return State{values: v, over: o}
}

// Restore replaces loaded .env values and runtime overrides with a saved snapshot.
func Restore(s State) {
	mu.Lock()
	values = make(map[string]string, len(s.values))
	for k, val := range s.values {
		values[k] = val
	}
	over = make(map[string]string, len(s.over))
	for k, val := range s.over {
		over[k] = val
	}
	mu.Unlock()
}

// Must returns the value of key or panics with a clear message.
func Must(key string) string {
	v := Get(key)
	if v == "" {
		panic(fmt.Sprintf("config: %s is required (define it in .env)", key))
	}
	return v
}

// Int returns key as int or def.
func Int(key string, def int) int {
	if v, err := strconv.Atoi(strings.TrimSpace(Get(key))); err == nil {
		return v
	}
	return def
}

// Int64 returns key as int64 or def.
func Int64(key string, def int64) int64 {
	if v, err := strconv.ParseInt(strings.TrimSpace(Get(key)), 10, 64); err == nil {
		return v
	}
	return def
}

// Float returns key as float64 or def.
func Float(key string, def float64) float64 {
	if v, err := strconv.ParseFloat(strings.TrimSpace(Get(key)), 64); err == nil {
		return v
	}
	return def
}

// Bool returns key as bool (true/1/yes/on) or def.
func Bool(key string, def bool) bool {
	switch strings.ToLower(strings.TrimSpace(Get(key))) {
	case "1", "true", "yes", "on", "y":
		return true
	case "0", "false", "no", "off", "n":
		return false
	}
	return def
}

// Duration returns key as a duration ("15m", "12h", "7d", "2w", "3600") or def.
func Duration(key string, def time.Duration) time.Duration {
	if d, err := ParseDuration(Get(key)); err == nil {
		return d
	}
	return def
}

// List returns a comma separated value as a slice (empty items removed).
func List(key string, def ...string) []string {
	raw := Get(key)
	if raw == "" {
		return def
	}
	var out []string
	for _, p := range strings.Split(raw, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// ParseDuration understands Go durations plus "d" (days), "w" (weeks) and
// plain numbers (seconds).
func ParseDuration(s string) (time.Duration, error) {
	s = strings.TrimSpace(strings.ToLower(s))
	if s == "" {
		return 0, fmt.Errorf("empty duration")
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		return time.Duration(n) * time.Second, nil
	}
	for suffix, unit := range map[string]time.Duration{"d": 24 * time.Hour, "w": 7 * 24 * time.Hour} {
		if strings.HasSuffix(s, suffix) {
			n, err := strconv.ParseFloat(strings.TrimSuffix(s, suffix), 64)
			if err != nil {
				return 0, fmt.Errorf("invalid duration %q", s)
			}
			return time.Duration(n * float64(unit)), nil
		}
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("invalid duration %q", s)
	}
	return d, nil
}

// ─── Common settings ─────────────────────────────────────────────────────────

// Env returns APP_ENV (default "production").
func Env() string { return Get("APP_ENV", "production") }

// IsDebug reports APP_DEBUG.
func IsDebug() bool { return Bool("APP_DEBUG", false) }

// IsProduction reports whether APP_ENV is production and debug is off.
func IsProduction() bool { return Env() == "production" && !IsDebug() }

// IsDesktop reports DESKTOP_MODE.
func IsDesktop() bool { return Bool("DESKTOP_MODE", false) }

// AppName returns APP_NAME (default "bluebird").
func AppName() string { return Get("APP_NAME", "bluebird") }

// AppURL returns APP_URL without trailing slash.
func AppURL() string { return strings.TrimRight(Get("APP_URL"), "/") }

// IsHTTPS reports whether APP_URL uses https.
func IsHTTPS() bool { return strings.HasPrefix(strings.ToLower(AppURL()), "https://") }

// SecureCookies reports whether cookies must have the Secure flag.
func SecureCookies() bool {
	if v, ok := Lookup("COOKIE_SECURE"); ok && v != "" {
		return Bool("COOKIE_SECURE", false)
	}
	return IsHTTPS() && !IsDesktop()
}

// DataDir returns the writable data directory (APP_DATA_DIR or ".").
func DataDir() string { return Get("APP_DATA_DIR", ".") }

// Location is APP_TIMEZONE, or the time zone of the server when it is not set.
// Forms are read and dates are shown in it.
func Location() *time.Location {
	if tz := Get("APP_TIMEZONE"); tz != "" {
		if loc, err := time.LoadLocation(tz); err == nil {
			return loc
		}
	}
	return time.Local
}

// Path joins parts to the data directory unless the first part is absolute.
func Path(parts ...string) string {
	if len(parts) > 0 && filepath.IsAbs(parts[0]) {
		return filepath.Join(parts...)
	}
	return filepath.Join(append([]string{DataDir()}, parts...)...)
}

// GenerateKey returns a random 32-byte hex key suitable for APP_KEY.
func GenerateKey() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}
