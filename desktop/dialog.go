package desktop

import (
	"errors"
	"strings"
)

// ErrCancelled is returned when the user dismisses a native picker dialog without selecting.
var ErrCancelled = errors.New("desktop: dialog cancelled")

// FileFilter limits selectable files in PickFile.
type FileFilter struct {
	Name       string   // e.g. "Comprobantes XML"
	Extensions []string // e.g. []string{"xml"} or []string{"xlsx", "csv"}
}

// DialogOptions configure PickFolder and PickFile.
type DialogOptions struct {
	Title     string       // dialog window title
	Directory string       // initial directory
	Filters   []FileFilter // file extension filters (PickFile only)
}

func firstDialogOpts(opts []DialogOptions) DialogOptions {
	if len(opts) > 0 {
		return opts[0]
	}
	return DialogOptions{}
}

func normalizeFilterPatterns(exts []string) []string {
	out := make([]string, 0, len(exts))
	for _, e := range exts {
		e = strings.TrimSpace(e)
		if e == "" {
			continue
		}
		if strings.HasPrefix(e, "*.") {
			out = append(out, e)
		} else {
			out = append(out, "*."+strings.TrimPrefix(e, "."))
		}
	}
	return out
}

// PickFolder opens a native OS folder selection dialog and returns the chosen directory path.
// Returns ErrCancelled if the user closes or cancels the dialog.
func PickFolder(opts ...DialogOptions) (string, error) {
	return pickFolder(firstDialogOpts(opts))
}

// PickFile opens a native OS file selection dialog and returns the chosen file path.
// Returns ErrCancelled if the user closes or cancels the dialog.
func PickFile(opts ...DialogOptions) (string, error) {
	return pickFile(firstDialogOpts(opts))
}
