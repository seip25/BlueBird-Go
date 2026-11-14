//go:build darwin

package desktop

import (
	"bytes"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

func pickFolder(o DialogOptions) (string, error) {
	script := `POSIX path of (choose folder`
	if o.Title != "" {
		script += ` with prompt "` + escapeAppleScript(o.Title) + `"`
	}
	if o.Directory != "" {
		script += ` default location POSIX file "` + escapeAppleScript(o.Directory) + `"`
	}
	script += `)`
	return runOsaDialog(script)
}

func pickFile(o DialogOptions) (string, error) {
	script := `POSIX path of (choose file`
	if o.Title != "" {
		script += ` with prompt "` + escapeAppleScript(o.Title) + `"`
	}
	if o.Directory != "" {
		script += ` default location POSIX file "` + escapeAppleScript(o.Directory) + `"`
	}
	var types []string
	for _, f := range o.Filters {
		for _, ext := range f.Extensions {
			ext = strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(ext), "*"), ".")
			if ext != "" && ext != "*" {
				types = append(types, `"`+escapeAppleScript(ext)+`"`)
			}
		}
	}
	if len(types) > 0 {
		script += ` of type {` + strings.Join(types, ", ") + `}`
	}
	script += `)`
	return runOsaDialog(script)
}

func runOsaDialog(script string) (string, error) {
	var stdout, stderr bytes.Buffer
	cmd := exec.Command("osascript", "-e", script)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		if strings.Contains(stderr.String(), "-128") || strings.Contains(strings.ToLower(stderr.String()), "cancel") {
			return "", ErrCancelled
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 && stderr.Len() == 0 {
			return "", ErrCancelled
		}
		return "", fmt.Errorf("desktop: dialog failed: %w (%s)", err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimRight(stdout.String(), "\r\n"), nil
}

func escapeAppleScript(s string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s)
}
