//go:build !windows && !darwin && !linux

package desktop

import "errors"

func pickFolder(_ DialogOptions) (string, error) {
	return "", errors.New("desktop: native folder dialog is not supported on this OS")
}

func pickFile(_ DialogOptions) (string, error) {
	return "", errors.New("desktop: native file dialog is not supported on this OS")
}
