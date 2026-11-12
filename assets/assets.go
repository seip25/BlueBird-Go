// Package assets embeds the framework files: bluebird.js, tailwind.js
// (@tailwindcss/browser, MIT) and the default views (layout, error pages,
// UI components). They are served at /_bb/ and used as fallback templates.
package assets

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
	"sync"
)

//go:embed js views
var FS embed.FS

// JS returns the js/ directory.
func JS() fs.FS { sub, _ := fs.Sub(FS, "js"); return sub }

// Views returns the views/ directory.
func Views() fs.FS { sub, _ := fs.Sub(FS, "views"); return sub }

var hashes sync.Map

// Hash returns a short content hash of js/<name> (cache busting).
func Hash(name string) string {
	if v, ok := hashes.Load(name); ok {
		return v.(string)
	}
	data, err := fs.ReadFile(FS, "js/"+name)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	h := hex.EncodeToString(sum[:])[:10]
	hashes.Store(name, h)
	return h
}
