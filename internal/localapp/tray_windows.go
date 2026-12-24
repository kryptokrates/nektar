//go:build windows

package localapp

import (
	"context"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"github.com/jchv/go-webview2"
	"golang.org/x/sys/windows"
)

var (
	modShell32              = windows.NewLazySystemDLL("shell32.dll")
	modGdi32                = windows.NewLazySystemDLL("gdi32.dll")
	procShellNotifyIconW    = modShell32.NewProc("Shell_NotifyIconW")
	procSetWindowLongPtrW   = modUser32.NewProc("SetWindowLongPtrW")
	procCallWindowProcW     = modUser32.NewProc("CallWindowProcW")
	procSendMessageW        = modUser32.NewProc("SendMessageW")
	procCreatePopupMenu     = modUser32.NewProc("CreatePopupMenu")
	procAppendMenuW         = modUser32.NewProc("AppendMenuW")
	procDestroyMenu         = modUser32.NewProc("DestroyMenu")
	procTrackPopupMenu      = modUser32.NewProc("TrackPopupMenu")
	procGetCursorPos        = modUser32.NewProc("GetCursorPos")
	procCreateIconIndirect  = modUser32.NewProc("CreateIconIndirect")
	procDestroyIcon         = modUser32.NewProc("DestroyIcon")
	procCreateDIBSection    = modGdi32.NewProc("CreateDIBSection")
	procCreateBitmap        = modGdi32.NewProc("CreateBitmap")
	procDeleteObject        = modGdi32.NewProc("DeleteObject")
)

const (
	wmClose         = 0x0010
	wmSetIcon       = 0x0080
	wmAppTray       = 0x8000 + 42
	wmLButtonUp     = 0x0202
	wmLButtonDblClk = 0x0203
	wmRButtonUp     = 0x0205
	wmContextMenu   = 0x007B

	nimAdd    = 0x00000000
	nimModify = 0x00000001
	nimDelete = 0x00000002

	nifMessage = 0x00000001
	nifIcon    = 0x00000002
	nifTip     = 0x00000004
	nifInfo    = 0x00000010

	mfString    = 0x00000000
	mfChecked   = 0x00000008
	mfSeparator = 0x00000800

	tpmRightAlign = 0x0008
	tpmBottomAlign = 0x0020
	tpmReturnCmd  = 0x0100
	tpmRightButton = 0x0002

	cmdTrayOpen      = 1001
	cmdTrayGuardrail = 1002
	cmdTrayStrict    = 1003
	cmdTrayHide      = 1004
	cmdTrayQuit      = 1005
)

type point struct {
	X, Y int32
}

type notifyIconDataW struct {
	CbSize           uint32
	HWnd             uintptr
	UID              uint32
	UFlags           uint32
	UCallbackMessage uint32
	HIcon            uintptr
	SzTip            [128]uint16
	DwState          uint32
	DwStateMask      uint32
	SzInfo           [256]uint16
	UTimeoutVersion  uint32
	SzInfoTitle      [64]uint16
	DwInfoFlags      uint32
	GuidItem         windows.GUID
	HBalloonIcon     uintptr
}

type iconInfo struct {
	FIcon    int32
	XHotspot uint32
	YHotspot uint32
	HbmMask  uintptr
	HbmColor uintptr
}

type bitmapInfoHeader struct {
	BiSize          uint32
	BiWidth         int32
	BiHeight        int32
	BiPlanes        uint16
	BiBitCount      uint16
	BiCompression   uint32
	BiSizeImage     uint32
	BiXPelsPerMeter int32
	BiYPelsPerMeter int32
	BiClrUsed       uint32
	BiClrImportant  uint32
}

type trayController struct {
	hwnd         uintptr
	origWndProc  uintptr
	icon         uintptr
	wv           webview2.WebView
	bridge       *bridgeServer
	quitting     atomic.Bool
	balloonShown atomic.Bool
	modeVal      atomic.Value // RuleMode
}

var activeTrayInstance *trayController

func attachTrayAndCloseHide(hwnd uintptr, wv webview2.WebView, bridge *bridgeServer) *trayController {
	tc := &trayController{
		hwnd:   hwnd,
		wv:     wv,
		bridge: bridge,
	}
	tc.modeVal.Store(bridge.activeMode)
	if hwnd == 0 {
		return tc
	}
	tc.icon = createAmberNektarIcon()
	if tc.icon != 0 {
		_, _, _ = procSendMessageW.Call(hwnd, wmSetIcon, 0, tc.icon)
		_, _, _ = procSendMessageW.Call(hwnd, wmSetIcon, 1, tc.icon)
	}

	activeTrayInstance = tc
	cb := syscall.NewCallback(traySubclassWndProc)
	gwlpWndProc := ^uintptr(3) // -4 (GWLP_WNDPROC)
	orig, _, _ := procSetWindowLongPtrW.Call(hwnd, gwlpWndProc, cb)
	tc.origWndProc = orig

	var nid notifyIconDataW
	nid.CbSize = uint32(unsafe.Sizeof(nid))
	nid.HWnd = hwnd
	nid.UID = 1
	nid.UFlags = nifMessage | nifIcon | nifTip
	nid.UCallbackMessage = wmAppTray
	nid.HIcon = tc.icon
	copyUTF16(nid.SzTip[:], "Nektar — Brain & Rules (running)")
	_, _, _ = procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&nid)))
	return tc
}

func (tc *trayController) setActiveMode(m RuleMode) {
	if tc == nil {
		return
	}
	tc.modeVal.Store(m)
	if tc.hwnd == 0 {
		return
	}
	var nid notifyIconDataW
	nid.CbSize = uint32(unsafe.Sizeof(nid))
	nid.HWnd = tc.hwnd
	nid.UID = 1
	nid.UFlags = nifTip
	copyUTF16(nid.SzTip[:], "Nektar — "+string(m)+" (Brain & Rules active)")
	_, _, _ = procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&nid)))
}

func (tc *trayController) beginQuit() {
	if tc != nil {
		tc.quitting.Store(true)
	}
}

func (tc *trayController) showBackgroundNoticeOnce() {
	if tc == nil || tc.hwnd == 0 || tc.balloonShown.Swap(true) {
		return
	}
	var nid notifyIconDataW
	nid.CbSize = uint32(unsafe.Sizeof(nid))
	nid.HWnd = tc.hwnd
	nid.UID = 1
	nid.UFlags = nifInfo
	copyUTF16(nid.SzInfoTitle[:], "Nektar still protecting your AI agents")
	copyUTF16(nid.SzInfo[:], "Brain & Rules keep running in the background. Click the Nektar tray icon anytime to reopen or stop.")
	nid.DwInfoFlags = 0x00000001 // NIIF_INFO
	_, _, _ = procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&nid)))
}

func (tc *trayController) cleanup() {
	if tc == nil || tc.hwnd == 0 {
		return
	}
	var nid notifyIconDataW
	nid.CbSize = uint32(unsafe.Sizeof(nid))
	nid.HWnd = tc.hwnd
	nid.UID = 1
	_, _, _ = procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
	if tc.origWndProc != 0 {
		gwlpWndProc := ^uintptr(3)
		_, _, _ = procSetWindowLongPtrW.Call(tc.hwnd, gwlpWndProc, tc.origWndProc)
	}
	if tc.icon != 0 {
		_, _, _ = procDestroyIcon.Call(tc.icon)
		tc.icon = 0
	}
}

func traySubclassWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	tc := activeTrayInstance
	if tc == nil || tc.hwnd != hwnd {
		return 0
	}
	switch msg {
	case wmClose:
		if !tc.quitting.Load() {
			_, _, _ = procShowWindow.Call(hwnd, swHide)
			tc.showBackgroundNoticeOnce()
			return 0
		}
	case wmAppTray:
		switch uint32(lParam & 0xffff) {
		case wmLButtonUp, wmLButtonDblClk:
			restoreAndFocusWindow(hwnd)
			return 0
		case wmRButtonUp, wmContextMenu:
			tc.showContextMenu()
			return 0
		}
	}
	ret, _, _ := procCallWindowProcW.Call(tc.origWndProc, hwnd, uintptr(msg), wParam, lParam)
	return ret
}

func (tc *trayController) showContextMenu() {
	menu, _, _ := procCreatePopupMenu.Call()
	if menu == 0 {
		return
	}
	defer func() { _, _, _ = procDestroyMenu.Call(menu) }()

	curMode, _ := tc.modeVal.Load().(RuleMode)
	gFlags := uintptr(mfString)
	sFlags := uintptr(mfString)
	if curMode == ModeStrict {
		sFlags |= mfChecked
	} else {
		gFlags |= mfChecked
	}

	appendMenuItem(menu, mfString, cmdTrayOpen, "Open Nektar Control Panel")
	appendMenuItem(menu, mfSeparator, 0, "")
	appendMenuItem(menu, gFlags, cmdTrayGuardrail, "Protection: Guardrail")
	appendMenuItem(menu, sFlags, cmdTrayStrict, "Protection: Strict")
	appendMenuItem(menu, mfSeparator, 0, "")
	appendMenuItem(menu, mfString, cmdTrayHide, "Hide Window (Keep Protecting)")
	appendMenuItem(menu, mfString, cmdTrayQuit, "Stop Nektar Completely")

	var pt point
	_, _, _ = procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	_, _, _ = procSetForegroundWindow.Call(tc.hwnd)
	cmd, _, _ := procTrackPopupMenu.Call(
		menu,
		tpmRightAlign|tpmBottomAlign|tpmReturnCmd|tpmRightButton,
		uintptr(pt.X), //nolint:gosec // G115: Win32 TrackPopupMenu screen coordinate ABI expects int32 in uintptr
		uintptr(pt.Y), //nolint:gosec // G115: Win32 TrackPopupMenu screen coordinate ABI expects int32 in uintptr
		0,
		tc.hwnd,
		0,
	)

	switch cmd {
	case cmdTrayOpen:
		restoreAndFocusWindow(tc.hwnd)
	case cmdTrayGuardrail:
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, _ = tc.bridge.setModeInternal(ctx, ModeGuardrail, "")
		}()
	case cmdTrayStrict:
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, _ = tc.bridge.setModeInternal(ctx, ModeStrict, "")
		}()
	case cmdTrayHide:
		_, _, _ = procShowWindow.Call(tc.hwnd, swHide)
	case cmdTrayQuit:
		tc.beginQuit()
		go func() {
			if tc.bridge.cfg.StopEngines != nil {
				ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
				_, _ = tc.bridge.cfg.StopEngines(ctx)
				cancel()
			}
			tc.wv.Terminate()
		}()
	}
}

func appendMenuItem(menu, flags, id uintptr, label string) {
	var ptr uintptr
	if label != "" {
		u16, err := windows.UTF16PtrFromString(label)
		if err == nil {
			ptr = uintptr(unsafe.Pointer(u16))
		}
	}
	_, _, _ = procAppendMenuW.Call(menu, flags, id, ptr)
}

func copyUTF16(dst []uint16, s string) {
	u, err := windows.UTF16FromString(s)
	if err != nil {
		return
	}
	copy(dst, u)
}

// createAmberNektarIcon renders a crisp 32x32 ARGB honey-amber rounded badge icon in RAM (zero CGO / .rc needed).
func createAmberNektarIcon() uintptr {
	const sz = 32
	hdr := bitmapInfoHeader{
		BiSize:        uint32(unsafe.Sizeof(bitmapInfoHeader{})),
		BiWidth:       sz,
		BiHeight:      -sz, // top-down DIB
		BiPlanes:      1,
		BiBitCount:    32,
		BiCompression: 0,
	}
	var bits unsafe.Pointer
	hbmColor, _, _ := procCreateDIBSection.Call(0, uintptr(unsafe.Pointer(&hdr)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if hbmColor == 0 || bits == nil {
		return 0
	}
	defer func() { _, _, _ = procDeleteObject.Call(hbmColor) }()

	pixels := unsafe.Slice((*uint32)(bits), sz*sz)
	for y := range sz {
		for x := range sz {
			dx := float64(x) - 15.5
			dy := float64(y) - 15.5
			dist := dx*dx + dy*dy
			switch {
			case dist > 14.5*14.5:
				pixels[y*sz+x] = 0x00000000
			case dist < 5.2*5.2:
				pixels[y*sz+x] = 0xFFFFF8EB // warm ivory core
			case dist < 12.2*12.2:
				pixels[y*sz+x] = 0xFFF59E0B // Nektar honey amber (#F59E0B)
			default:
				pixels[y*sz+x] = 0xFFB45309 // deep amber rim (#B45309)
			}
		}
	}
	maskBytes := make([]byte, (sz*sz)/8)
	hbmMask, _, _ := procCreateBitmap.Call(sz, sz, 1, 1, uintptr(unsafe.Pointer(&maskBytes[0])))
	if hbmMask == 0 {
		return 0
	}
	defer func() { _, _, _ = procDeleteObject.Call(hbmMask) }()

	ii := iconInfo{FIcon: 1, HbmMask: hbmMask, HbmColor: hbmColor}
	hIcon, _, _ := procCreateIconIndirect.Call(uintptr(unsafe.Pointer(&ii)))
	return hIcon
}
