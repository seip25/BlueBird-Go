package desktop

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"

	"github.com/seip25/bluebird-go/config"
)

// Preferences stores persistent desktop application settings in JSON.
// In development (when dataDir is empty and APP_ENV != production), it writes
// to .bluebird/desktop_preferences.json; in production / packaged desktop mode
// it writes to <DataDir>/desktop_preferences.json.
type Preferences struct {
	mu   sync.RWMutex
	path string
	data map[string]any
}

// OpenPreferences loads (or initializes) persistent preferences.
func OpenPreferences(dataDir string) (*Preferences, error) {
	path := preferencesFilePath(dataDir)
	p := &Preferences{
		path: path,
		data: map[string]any{},
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return p, nil
		}
		return nil, err
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &p.data); err != nil {
			return nil, err
		}
	}
	if p.data == nil {
		p.data = map[string]any{}
	}
	return p, nil
}

func preferencesFilePath(dataDir string) string {
	if dataDir == "" {
		if !config.IsProduction() {
			return filepath.Join(".bluebird", "desktop_preferences.json")
		}
		dataDir = config.Get("APP_DATA_DIR", DataDir(config.AppName()))
	}
	return filepath.Join(dataDir, "desktop_preferences.json")
}

// Path returns the JSON file path backing this Preferences store.
func (p *Preferences) Path() string { return p.path }

// Get returns a preference value.
func (p *Preferences) Get(key string) (any, bool) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	v, ok := p.data[key]
	return v, ok
}

// GetString returns a string preference or def if absent or non-string.
func (p *Preferences) GetString(key, def string) string {
	v, ok := p.Get(key)
	if !ok {
		return def
	}
	if s, ok := v.(string); ok {
		return s
	}
	return def
}

// GetBool returns a boolean preference or def if absent or non-bool.
func (p *Preferences) GetBool(key string, def bool) bool {
	v, ok := p.Get(key)
	if !ok {
		return def
	}
	if b, ok := v.(bool); ok {
		return b
	}
	return def
}

// Set updates a key and persists immediately.
func (p *Preferences) Set(key string, value any) error {
	p.mu.Lock()
	p.data[key] = value
	p.mu.Unlock()
	return p.Save()
}

// SetAll merges multiple keys and persists atomically.
func (p *Preferences) SetAll(values map[string]any) error {
	p.mu.Lock()
	for k, v := range values {
		p.data[k] = v
	}
	p.mu.Unlock()
	return p.Save()
}

// Delete removes a key and persists immediately.
func (p *Preferences) Delete(key string) error {
	p.mu.Lock()
	delete(p.data, key)
	p.mu.Unlock()
	return p.Save()
}

// All returns a shallow copy of all stored preferences.
func (p *Preferences) All() map[string]any {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := make(map[string]any, len(p.data))
	for k, v := range p.data {
		out[k] = v
	}
	return out
}

// Save writes the preferences JSON atomically via a temporary file + rename.
func (p *Preferences) Save() error {
	p.mu.RLock()
	encoded, err := json.MarshalIndent(p.data, "", "  ")
	p.mu.RUnlock()
	if err != nil {
		return err
	}
	dir := filepath.Dir(p.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".prefs-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(append(encoded, '\n')); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, p.path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}
