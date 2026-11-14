//go:build windows

package desktop

import (
	"testing"
	"unsafe"
)

func TestWindowsStructsLayout(t *testing.T) {
	// Verify Windows x64 ABI sizes so Shell_NotifyIconW and GetOpenFileNameW never reject cbSize/lStructSize.
	if unsafe.Sizeof(uintptr(0)) == 8 {
		if got := unsafe.Sizeof(notifyIconDataW{}); got != 976 {
			t.Errorf("sizeof(notifyIconDataW) = %d, want 976", got)
		}
		if got := unsafe.Sizeof(openFileNameW{}); got != 152 {
			t.Errorf("sizeof(openFileNameW) = %d, want 152", got)
		}
	}
	filters := encodeWinFilters([]FileFilter{
		{Name: "Comprobantes XML", Extensions: []string{"xml", "*.XML"}},
	})
	if len(filters) < 4 || filters[len(filters)-1] != 0 || filters[len(filters)-2] != 0 {
		t.Fatalf("expected double-NUL terminated Win32 filter string, got %v", filters)
	}
}
