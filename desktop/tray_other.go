//go:build !windows

package desktop

import "context"

func startTray(_ context.Context, _ Options, _, _ func()) (bool, func()) {
	return false, func() {}
}
