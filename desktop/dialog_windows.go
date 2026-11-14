//go:build windows

package desktop

import (
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unicode/utf16"
	"unsafe"
)

const (
	coinitApartmentThreaded = 0x2
	coinitDisableOLE1DDE    = 0x4
	clsctxAll               = 0x17
	hrCancelled             = 0x800704C7
	hrChangedMode           = 0x80010106

	fosPickFolders     = 0x00000020
	fosForceFileSystem = 0x00000040
	fosNoChangeDir     = 0x00000008
	sigdnFileSysPath   = 0x80058000

	ofnNoChangeDir   = 0x00000008
	ofnPathMustExist = 0x00000800
	ofnFileMustExist = 0x00001000
	ofnExplorer      = 0x00080000
)

var (
	ole32                         = syscall.NewLazyDLL("ole32.dll")
	comdlg32                      = syscall.NewLazyDLL("comdlg32.dll")
	procCoInitializeEx            = ole32.NewProc("CoInitializeEx")
	procCoUninitialize            = ole32.NewProc("CoUninitialize")
	procCoCreateInstance          = ole32.NewProc("CoCreateInstance")
	procCoTaskMemFree             = ole32.NewProc("CoTaskMemFree")
	procSHCreateItemFromParseName = shell32.NewProc("SHCreateItemFromParsingName")
	procGetOpenFileNameW          = comdlg32.NewProc("GetOpenFileNameW")
	procCommDlgExtendedError      = comdlg32.NewProc("CommDlgExtendedError")

	clsidFileOpenDialog = guid{0xDC1C5A9C, 0xE88A, 0x4DDE, [8]byte{0xA5, 0xA1, 0x60, 0xF8, 0x2A, 0x20, 0xAE, 0xF7}}
	iidIFileOpenDialog  = guid{0xD57C7288, 0xD4AD, 0x4768, [8]byte{0xBE, 0x02, 0x9D, 0x96, 0x95, 0x32, 0xD9, 0x60}}
	iidIShellItem       = guid{0x43826D1E, 0xE718, 0x42EE, [8]byte{0xBC, 0x55, 0xA1, 0xE2, 0x61, 0xC3, 0x7B, 0xFE}}
)

type openFileNameW struct {
	lStructSize       uint32
	hwndOwner         uintptr
	hInstance         uintptr
	lpstrFilter       *uint16
	lpstrCustomFilter *uint16
	nMaxCustFilter    uint32
	nFilterIndex      uint32
	lpstrFile         *uint16
	nMaxFile          uint32
	lpstrFileTitle    *uint16
	nMaxFileTitle     uint32
	lpstrInitialDir   *uint16
	lpstrTitle        *uint16
	flags             uint32
	nFileOffset       uint16
	nFileExtension    uint16
	lpstrDefExt       *uint16
	lCustData         uintptr
	lpfnHook          uintptr
	lpTemplateName    *uint16
	pvReserved        uintptr
	dwReserved        uint32
	flagsEx           uint32
}

type dialogResult struct {
	path string
	err  error
}

func runSTAThread(fn func() (string, error)) (string, error) {
	ch := make(chan dialogResult, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		p, err := fn()
		ch <- dialogResult{path: p, err: err}
	}()
	res := <-ch
	return res.path, res.err
}

type comFileOpenDialog struct {
	vtbl *[32]uintptr
}

type comShellItem struct {
	vtbl *[8]uintptr
}

func pickFolder(o DialogOptions) (string, error) {
	return runSTAThread(func() (string, error) {
		hrInit, _, _ := procCoInitializeEx.Call(0, coinitApartmentThreaded|coinitDisableOLE1DDE)
		hrU := uint32(hrInit)
		if hrU != 0 && hrU != 1 && hrU != hrChangedMode {
			return "", fmt.Errorf("desktop: CoInitializeEx failed (0x%08x)", hrU)
		}
		if hrU == 0 || hrU == 1 {
			defer procCoUninitialize.Call()
		}

		var dlg *comFileOpenDialog
		hr, _, _ := procCoCreateInstance.Call(
			uintptr(unsafe.Pointer(&clsidFileOpenDialog)),
			0,
			clsctxAll,
			uintptr(unsafe.Pointer(&iidIFileOpenDialog)),
			uintptr(unsafe.Pointer(&dlg)),
		)
		if int32(hr) < 0 || dlg == nil {
			return "", fmt.Errorf("desktop: FileOpenDialog unavailable (0x%08x)", uint32(hr))
		}
		dlgPtr := uintptr(unsafe.Pointer(dlg))
		defer syscall.SyscallN(dlg.vtbl[2], dlgPtr) // IUnknown.Release

		var fos uint32
		_, _, _ = syscall.SyscallN(dlg.vtbl[10], dlgPtr, uintptr(unsafe.Pointer(&fos))) // GetOptions
		_, _, _ = syscall.SyscallN(dlg.vtbl[9], dlgPtr, uintptr(fos|fosPickFolders|fosForceFileSystem|fosNoChangeDir))

		if o.Title != "" {
			_, _, _ = syscall.SyscallN(dlg.vtbl[17], dlgPtr, uintptr(unsafe.Pointer(utf16Ptr(o.Title)))) // SetTitle
		}
		if o.Directory != "" {
			dir := filepath.Clean(o.Directory)
			var folderItem *comShellItem
			if hrDir, _, _ := procSHCreateItemFromParseName.Call(
				uintptr(unsafe.Pointer(utf16Ptr(dir))),
				0,
				uintptr(unsafe.Pointer(&iidIShellItem)),
				uintptr(unsafe.Pointer(&folderItem)),
			); int32(hrDir) >= 0 && folderItem != nil {
				folderPtr := uintptr(unsafe.Pointer(folderItem))
				_, _, _ = syscall.SyscallN(dlg.vtbl[12], dlgPtr, folderPtr) // SetFolder
				_, _, _ = syscall.SyscallN(folderItem.vtbl[2], folderPtr)   // Release
			}
		}

		hrShow, _, _ := syscall.SyscallN(dlg.vtbl[3], dlgPtr, 0) // Show
		if uint32(hrShow) == hrCancelled {
			return "", ErrCancelled
		}
		if int32(hrShow) < 0 {
			return "", fmt.Errorf("desktop: folder dialog failed (0x%08x)", uint32(hrShow))
		}

		var resItem *comShellItem
		hrRes, _, _ := syscall.SyscallN(dlg.vtbl[20], dlgPtr, uintptr(unsafe.Pointer(&resItem))) // GetResult
		if int32(hrRes) < 0 || resItem == nil {
			return "", fmt.Errorf("desktop: GetResult failed (0x%08x)", uint32(hrRes))
		}
		resPtr := uintptr(unsafe.Pointer(resItem))
		defer syscall.SyscallN(resItem.vtbl[2], resPtr) // Release

		var pszName *uint16
		hrName, _, _ := syscall.SyscallN(resItem.vtbl[5], resPtr, sigdnFileSysPath, uintptr(unsafe.Pointer(&pszName))) // GetDisplayName
		if int32(hrName) < 0 || pszName == nil {
			return "", fmt.Errorf("desktop: GetDisplayName failed (0x%08x)", uint32(hrName))
		}
		defer procCoTaskMemFree.Call(uintptr(unsafe.Pointer(pszName)))

		return utf16PtrToString(pszName), nil
	})
}

func pickFile(o DialogOptions) (string, error) {
	return runSTAThread(func() (string, error) {
		buf := make([]uint16, 32768)
		ofn := openFileNameW{
			lStructSize: uint32(unsafe.Sizeof(openFileNameW{})),
			lpstrFile:   &buf[0],
			nMaxFile:    uint32(len(buf)),
			flags:       ofnExplorer | ofnFileMustExist | ofnPathMustExist | ofnNoChangeDir,
		}
		if o.Title != "" {
			ofn.lpstrTitle = utf16Ptr(o.Title)
		}
		if o.Directory != "" {
			ofn.lpstrInitialDir = utf16Ptr(filepath.Clean(o.Directory))
		}
		if filter := encodeWinFilters(o.Filters); len(filter) > 0 {
			ofn.lpstrFilter = &filter[0]
			ofn.nFilterIndex = 1
		}

		ret, _, _ := procGetOpenFileNameW.Call(uintptr(unsafe.Pointer(&ofn)))
		if ret == 0 {
			extErr, _, _ := procCommDlgExtendedError.Call()
			if extErr == 0 {
				return "", ErrCancelled
			}
			return "", fmt.Errorf("desktop: file dialog failed (0x%x)", extErr)
		}
		return syscall.UTF16ToString(buf), nil
	})
}

func encodeWinFilters(filters []FileFilter) []uint16 {
	if len(filters) == 0 {
		return nil
	}
	var parts []string
	for _, f := range filters {
		pats := normalizeFilterPatterns(f.Extensions)
		if len(pats) == 0 {
			continue
		}
		spec := strings.Join(pats, ";")
		label := f.Name
		if label == "" {
			label = spec
		}
		parts = append(parts, label, spec)
	}
	if len(parts) == 0 {
		return nil
	}
	var out []uint16
	for _, p := range parts {
		out = append(out, utf16.Encode([]rune(p))...)
		out = append(out, 0)
	}
	out = append(out, 0)
	return out
}

func utf16PtrToString(p *uint16) string {
	if p == nil {
		return ""
	}
	base := unsafe.Pointer(p)
	var u []uint16
	for i := uintptr(0); ; i++ {
		ch := *(*uint16)(unsafe.Add(base, i*2))
		if ch == 0 {
			break
		}
		u = append(u, ch)
	}
	return syscall.UTF16ToString(u)
}
