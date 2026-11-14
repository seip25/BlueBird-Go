//go:build linux

package desktop

import (
	"bytes"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
)

func pickFolder(o DialogOptions) (string, error) {
	if p, err := exec.LookPath("zenity"); err == nil {
		args := []string{"--file-selection", "--directory"}
		if o.Title != "" {
			args = append(args, "--title="+o.Title)
		}
		if o.Directory != "" {
			args = append(args, "--filename="+strings.TrimRight(filepath.Clean(o.Directory), "/")+"/")
		}
		return runLinuxDialog(p, args...)
	}
	if p, err := exec.LookPath("kdialog"); err == nil {
		dir := o.Directory
		if dir == "" {
			dir = "."
		}
		args := []string{"--getexistingdirectory", dir}
		if o.Title != "" {
			args = append(args, "--title", o.Title)
		}
		return runLinuxDialog(p, args...)
	}
	return "", errors.New("desktop: folder dialog requires zenity or kdialog installed")
}

func pickFile(o DialogOptions) (string, error) {
	if p, err := exec.LookPath("zenity"); err == nil {
		args := []string{"--file-selection"}
		if o.Title != "" {
			args = append(args, "--title="+o.Title)
		}
		if o.Directory != "" {
			args = append(args, "--filename="+strings.TrimRight(filepath.Clean(o.Directory), "/")+"/")
		}
		for _, f := range o.Filters {
			pats := normalizeFilterPatterns(f.Extensions)
			if len(pats) == 0 {
				continue
			}
			label := f.Name
			if label == "" {
				label = strings.Join(pats, " ")
			}
			args = append(args, "--file-filter="+label+" | "+strings.Join(pats, " "))
		}
		return runLinuxDialog(p, args...)
	}
	if p, err := exec.LookPath("kdialog"); err == nil {
		dir := o.Directory
		if dir == "" {
			dir = "."
		}
		var filterParts []string
		for _, f := range o.Filters {
			pats := normalizeFilterPatterns(f.Extensions)
			if len(pats) > 0 {
				filterParts = append(filterParts, strings.Join(pats, " "))
			}
		}
		args := []string{"--getopenfilename", dir}
		if len(filterParts) > 0 {
			args = append(args, strings.Join(filterParts, " "))
		}
		if o.Title != "" {
			args = append(args, "--title", o.Title)
		}
		return runLinuxDialog(p, args...)
	}
	return "", errors.New("desktop: file dialog requires zenity or kdialog installed")
}

func runLinuxDialog(bin string, args ...string) (string, error) {
	var stdout, stderr bytes.Buffer
	cmd := exec.Command(bin, args...)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && (exitErr.ExitCode() == 1 || exitErr.ExitCode() == 5) {
			return "", ErrCancelled
		}
		return "", fmt.Errorf("desktop: dialog failed: %w (%s)", err, strings.TrimSpace(stderr.String()))
	}
	out := strings.TrimRight(stdout.String(), "\r\n")
	if out == "" {
		return "", ErrCancelled
	}
	return out, nil
}
