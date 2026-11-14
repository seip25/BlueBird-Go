//go:build windows

package desktop

import (
	"bytes"
	"context"
	"encoding/binary"
	"os"
	"runtime"
	"sync"
	"syscall"
	"unicode/utf16"
	"unsafe"
)

const (
	wmDestroy     = 0x0002
	wmClose       = 0x0010
	wmNull        = 0x0000
	wmUser        = 0x0400
	wmTrayIcon    = wmUser + 1
	wmLButtonUp   = 0x0202
	wmLButtonDbl  = 0x0203
	wmRButtonUp   = 0x0205
	wmContextMenu = 0x007B

	nimAdd    = 0x00000000
	nimDelete = 0x00000002

	nifMessage = 0x00000001
	nifIcon    = 0x00000002
	nifTip     = 0x00000004

	mfString      = 0x00000000
	mfSeparator   = 0x00000800
	tpmRightBtn   = 0x0002
	tpmNonotify   = 0x0080
	tpmReturnCmd  = 0x0100
	idiApp        = 32512
	lrDefaultClr  = 0x00000000
	trayMenuOpen  = 1001
	trayMenuExit  = 1002
)

var (
	user32               = syscall.NewLazyDLL("user32.dll")
	shell32              = syscall.NewLazyDLL("shell32.dll")
	kernel32             = syscall.NewLazyDLL("kernel32.dll")
	procGetModuleHandleW = kernel32.NewProc("GetModuleHandleW")
	procRegisterClassExW = user32.NewProc("RegisterClassExW")
	procCreateWindowExW  = user32.NewProc("CreateWindowExW")
	procDefWindowProcW   = user32.NewProc("DefWindowProcW")
	procDestroyWindow    = user32.NewProc("DestroyWindow")
	procGetMessageW      = user32.NewProc("GetMessageW")
	procTranslateMessage = user32.NewProc("TranslateMessage")
	procDispatchMessageW = user32.NewProc("DispatchMessageW")
	procPostMessageW     = user32.NewProc("PostMessageW")
	procPostQuitMessage  = user32.NewProc("PostQuitMessage")
	procCreatePopupMenu  = user32.NewProc("CreatePopupMenu")
	procAppendMenuW      = user32.NewProc("AppendMenuW")
	procDestroyMenu      = user32.NewProc("DestroyMenu")
	procTrackPopupMenu   = user32.NewProc("TrackPopupMenu")
	procSetForegroundWnd = user32.NewProc("SetForegroundWindow")
	procGetCursorPos     = user32.NewProc("GetCursorPos")
	procLoadIconW        = user32.NewProc("LoadIconW")
	procDestroyIcon      = user32.NewProc("DestroyIcon")
	procCreateIconResEx  = user32.NewProc("CreateIconFromResourceEx")
	procRegWinMsgW       = user32.NewProc("RegisterWindowMessageW")
	procShellNotifyIconW = shell32.NewProc("Shell_NotifyIconW")
	procExtractIconExW   = shell32.NewProc("ExtractIconExW")
)

type guid struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

type wndClassExW struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     uintptr
	hIcon         uintptr
	hCursor       uintptr
	hbrBackground uintptr
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       uintptr
}

type point struct {
	X int32
	Y int32
}

type msgW struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      point
}

type notifyIconDataW struct {
	cbSize           uint32
	hWnd             uintptr
	uID              uint32
	uFlags           uint32
	uCallbackMessage uint32
	hIcon            uintptr
	szTip            [128]uint16
	dwState          uint32
	dwStateMask      uint32
	szInfo           [256]uint16
	uTimeoutVersion  uint32
	szInfoTitle      [64]uint16
	dwInfoFlags      uint32
	guidItem         guid
	hBalloonIcon     uintptr
}

type winTray struct {
	hwnd       uintptr
	nid        notifyIconDataW
	customIcon uintptr
	openLabel  string
	exitLabel  string
	onOpen     func()
	onExit     func()
}

var (
	trayMu               sync.Mutex
	trays                = map[uintptr]*winTray{}
	trayOnce             sync.Once
	trayClassName        = utf16Ptr("BlueBirdTrayWindow")
	trayWndProcPtr       = syscall.NewCallback(trayWndProc)
	wmTaskbarCreated     uint32
)

func initTrayWindowClass(hInst uintptr) {
	trayOnce.Do(func() {
		r, _, _ := procRegWinMsgW.Call(uintptr(unsafe.Pointer(utf16Ptr("TaskbarCreated"))))
		wmTaskbarCreated = uint32(r)
		cls := wndClassExW{
			cbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
			lpfnWndProc:   trayWndProcPtr,
			hInstance:     hInst,
			lpszClassName: trayClassName,
		}
		_, _, _ = procRegisterClassExW.Call(uintptr(unsafe.Pointer(&cls)))
	})
}

func startTray(ctx context.Context, o Options, onOpen, onExit func()) (bool, func()) {
	if procShellNotifyIconW.Find() != nil || procCreateWindowExW.Find() != nil {
		return false, func() {}
	}
	ready := make(chan *winTray, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		hInst, _, _ := procGetModuleHandleW.Call(0)
		initTrayWindowClass(hInst)

		title := utf16Ptr(o.Name)
		hwnd, _, _ := procCreateWindowExW.Call(
			0,
			uintptr(unsafe.Pointer(trayClassName)),
			uintptr(unsafe.Pointer(title)),
			0, 0, 0, 0, 0, 0, 0, hInst, 0,
		)
		if hwnd == 0 {
			ready <- nil
			return
		}

		hIcon, owned := loadTrayIcon(o.TrayIcon)
		openLbl := o.TrayOpenLabel
		if openLbl == "" {
			openLbl = "Abrir " + o.Name
		}
		exitLbl := o.TrayExitLabel
		if exitLbl == "" {
			exitLbl = "Salir"
		}
		tr := &winTray{
			hwnd:       hwnd,
			customIcon: owned,
			openLabel:  openLbl,
			exitLabel:  exitLbl,
			onOpen:     onOpen,
			onExit:     onExit,
		}
		tr.nid = notifyIconDataW{
			cbSize:           uint32(unsafe.Sizeof(notifyIconDataW{})),
			hWnd:             hwnd,
			uID:              1,
			uFlags:           nifMessage | nifIcon | nifTip,
			uCallbackMessage: wmTrayIcon,
			hIcon:            hIcon,
		}
		copyUTF16(tr.nid.szTip[:], o.Name)

		trayMu.Lock()
		trays[hwnd] = tr
		trayMu.Unlock()

		_, _, _ = procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&tr.nid)))
		ready <- tr

		var m msgW
		for {
			ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
			if int32(ret) <= 0 {
				break
			}
			_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
			_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
		}

		trayMu.Lock()
		delete(trays, hwnd)
		trayMu.Unlock()
		_, _, _ = procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&tr.nid)))
		if tr.customIcon != 0 {
			_, _, _ = procDestroyIcon.Call(tr.customIcon)
		}
	}()

	tr := <-ready
	if tr == nil {
		return false, func() {}
	}
	stop := func() {
		_, _, _ = procPostMessageW.Call(tr.hwnd, wmClose, 0, 0)
	}
	go func() {
		<-ctx.Done()
		stop()
	}()
	return true, stop
}

func trayWndProc(hwnd, msg, wParam, lParam uintptr) uintptr {
	trayMu.Lock()
	tr := trays[hwnd]
	trayMu.Unlock()

	m := uint32(msg)
	if tr != nil {
		switch {
		case m == wmTrayIcon:
			switch uint32(lParam) {
			case wmLButtonUp, wmLButtonDbl:
				if tr.onOpen != nil {
					go tr.onOpen()
				}
			case wmRButtonUp, wmContextMenu:
				tr.showContextMenu()
			}
			return 0
		case wmTaskbarCreated != 0 && m == wmTaskbarCreated:
			_, _, _ = procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&tr.nid)))
			return 0
		case m == wmClose:
			_, _, _ = procDestroyWindow.Call(hwnd)
			return 0
		case m == wmDestroy:
			_, _, _ = procPostQuitMessage.Call(0)
			return 0
		}
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, msg, wParam, lParam)
	return ret
}

func (tr *winTray) showContextMenu() {
	hMenu, _, _ := procCreatePopupMenu.Call()
	if hMenu == 0 {
		return
	}
	defer procDestroyMenu.Call(hMenu)

	_, _, _ = procAppendMenuW.Call(hMenu, mfString, trayMenuOpen, uintptr(unsafe.Pointer(utf16Ptr(tr.openLabel))))
	_, _, _ = procAppendMenuW.Call(hMenu, mfSeparator, 0, 0)
	_, _, _ = procAppendMenuW.Call(hMenu, mfString, trayMenuExit, uintptr(unsafe.Pointer(utf16Ptr(tr.exitLabel))))

	var pt point
	_, _, _ = procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	_, _, _ = procSetForegroundWnd.Call(tr.hwnd)
	cmd, _, _ := procTrackPopupMenu.Call(
		hMenu,
		tpmRightBtn|tpmNonotify|tpmReturnCmd,
		uintptr(pt.X), uintptr(pt.Y),
		0, tr.hwnd, 0,
	)
	_, _, _ = procPostMessageW.Call(tr.hwnd, wmNull, 0, 0)

	switch cmd {
	case trayMenuOpen:
		if tr.onOpen != nil {
			go tr.onOpen()
		}
	case trayMenuExit:
		if tr.onExit != nil {
			go tr.onExit()
		}
		_, _, _ = procPostMessageW.Call(tr.hwnd, wmClose, 0, 0)
	}
}

func loadTrayIcon(data []byte) (hIcon uintptr, owned uintptr) {
	if len(data) >= 8 {
		// Direct PNG icon bytes (supported natively since Windows Vista).
		if bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")) {
			if h := createIconFromRes(data); h != 0 {
				return h, h
			}
		}
		// Parse ICO container to locate the best/first image entry.
		if bytes.HasPrefix(data, []byte{0, 0, 1, 0}) && len(data) >= 22 {
			count := int(binary.LittleEndian.Uint16(data[4:6]))
			var best []byte
			for i := 0; i < count; i++ {
				off := 6 + i*16
				if off+16 > len(data) {
					break
				}
				size := int(binary.LittleEndian.Uint32(data[off+8 : off+12]))
				imgOff := int(binary.LittleEndian.Uint32(data[off+12 : off+16]))
				if size > 0 && imgOff >= 0 && imgOff+size <= len(data) {
					if len(best) == 0 || size > len(best) {
						best = data[imgOff : imgOff+size]
					}
				}
			}
			if len(best) > 0 {
				if h := createIconFromRes(best); h != 0 {
					return h, h
				}
			}
		}
	}
	if exe, err := os.Executable(); err == nil && exe != "" {
		var hSmall uintptr
		_, _, _ = procExtractIconExW.Call(
			uintptr(unsafe.Pointer(utf16Ptr(exe))),
			0, 0, uintptr(unsafe.Pointer(&hSmall)), 1,
		)
		if hSmall != 0 {
			return hSmall, hSmall
		}
	}
	hDef, _, _ := procLoadIconW.Call(0, idiApp)
	return hDef, 0
}

func createIconFromRes(res []byte) uintptr {
	h, _, _ := procCreateIconResEx.Call(
		uintptr(unsafe.Pointer(&res[0])),
		uintptr(len(res)),
		1, // TRUE = icon
		0x00030000,
		0, 0,
		lrDefaultClr,
	)
	return h
}

func utf16Ptr(s string) *uint16 {
	p, _ := syscall.UTF16PtrFromString(s)
	return p
}

func copyUTF16(dst []uint16, s string) {
	u := utf16.Encode([]rune(s))
	n := len(dst) - 1
	if len(u) < n {
		n = len(u)
	}
	copy(dst, u[:n])
	dst[n] = 0
}
