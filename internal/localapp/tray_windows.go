//go:build windows

package localapp

import (
	"bytes"
	"context"
	"image/png"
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
	procShellNotifyIconW       = modShell32.NewProc("Shell_NotifyIconW")
	procRegisterWindowMessageW = modUser32.NewProc("RegisterWindowMessageW")
	procSetWindowLongPtrW      = modUser32.NewProc("SetWindowLongPtrW")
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

	cmdTrayOpen   = 1001
	cmdTrayStatus = 1002
	cmdTrayHide   = 1004
	cmdTrayQuit   = 1005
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

var (
	activeTrayInstance *trayController
	trayWndProcPtr     = syscall.NewCallback(traySubclassWndProc)
	wmTaskbarCreated   uint32
)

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
	if wmTaskbarCreated == 0 {
		if u16, err := windows.UTF16PtrFromString("TaskbarCreated"); err == nil {
			msgID, _, _ := procRegisterWindowMessageW.Call(uintptr(unsafe.Pointer(u16)))
			wmTaskbarCreated = uint32(msgID) //nolint:gosec // G115: Win32 message ID fits uint32
		}
	}
	tc.icon = createAmberNektarIcon()
	if tc.icon != 0 {
		_, _, _ = procSendMessageW.Call(hwnd, wmSetIcon, 0, tc.icon)
		_, _, _ = procSendMessageW.Call(hwnd, wmSetIcon, 1, tc.icon)
	}

	activeTrayInstance = tc
	gwlpWndProc := ^uintptr(3) // -4 (GWLP_WNDPROC)
	orig, _, _ := procSetWindowLongPtrW.Call(hwnd, gwlpWndProc, trayWndProcPtr)
	tc.origWndProc = orig
	tc.registerNotifyIcon()
	return tc
}

func (tc *trayController) registerNotifyIcon() {
	if tc == nil || tc.hwnd == 0 {
		return
	}
	var nid notifyIconDataW
	nid.CbSize = uint32(unsafe.Sizeof(nid))
	nid.HWnd = tc.hwnd
	nid.UID = 1
	nid.UFlags = nifMessage | nifIcon | nifTip
	nid.UCallbackMessage = wmAppTray
	nid.HIcon = tc.icon
	copyUTF16(nid.SzTip[:], "Nektar — Memory & Rules (active)")
	_, _, _ = procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&nid)))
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
	copyUTF16(nid.SzTip[:], "Nektar — Protected")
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
	copyUTF16(nid.SzInfo[:], "Memory & Rules keep running in the background. Click the Nektar tray icon anytime to reopen or stop.")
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
	if wmTaskbarCreated != 0 && msg == wmTaskbarCreated {
		tc.registerNotifyIcon()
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

	appendMenuItem(menu, mfString, cmdTrayOpen, "Open Nektar")
	appendMenuItem(menu, mfSeparator, 0, "")
	appendMenuItem(menu, mfChecked, cmdTrayStatus, "Status: Protected")
	appendMenuItem(menu, mfSeparator, 0, "")
	appendMenuItem(menu, mfString, cmdTrayHide, "Hide Window")
	appendMenuItem(menu, mfString, cmdTrayQuit, "Stop Nektar")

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
	case cmdTrayOpen, cmdTrayStatus:
		restoreAndFocusWindow(tc.hwnd)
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

// createAmberNektarIcon builds a crisp 32x32 ARGB Win32 HICON from the official embedded
// assets/icon-192.png (smiling honey droplet mascot) using area-averaged downsampling and rounded corners.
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
	if !renderOfficialIconPixels(pixels, sz) {
		return 0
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

func renderOfficialIconPixels(dst []uint32, sz int) bool {
	raw, err := embeddedAssets.ReadFile("assets/icon-192.png")
	if err != nil {
		return false
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return false
	}
	b := img.Bounds()
	srcW, srcH := b.Dx(), b.Dy()
	if srcW <= 0 || srcH <= 0 {
		return false
	}
	// Area-average each destination pixel across its source block with anti-aliased rounded square mask.
	const cornerR = 6.5
	for y := range sz {
		y0 := b.Min.Y + y*srcH/sz
		y1 := max(y0+1, b.Min.Y+(y+1)*srcH/sz)
		for x := range sz {
			x0 := b.Min.X + x*srcW/sz
			x1 := max(x0+1, b.Min.X+(x+1)*srcW/sz)
			var sr, sg, sb, sa, n uint64
			for sy := y0; sy < y1; sy++ {
				for sx := x0; sx < x1; sx++ {
					cr, cg, cb, ca := img.At(sx, sy).RGBA()
					sr += uint64(cr >> 8)
					sg += uint64(cg >> 8)
					sb += uint64(cb >> 8)
					sa += uint64(ca >> 8)
					n++
				}
			}
			alpha := float64(sa/n) * roundedRectCoverage(float64(x)+0.5, float64(y)+0.5, float64(sz), cornerR)
			a := uint32(alpha + 0.5)
			if a == 0 {
				dst[y*sz+x] = 0
				continue
			}
			r := uint32(float64(sr/n)*alpha/255.0 + 0.5)
			g := uint32(float64(sg/n)*alpha/255.0 + 0.5)
			bl := uint32(float64(sb/n)*alpha/255.0 + 0.5)
			dst[y*sz+x] = (a << 24) | (r << 16) | (g << 8) | bl
		}
	}
	return true
}

func roundedRectCoverage(px, py, size, r float64) float64 {
	dx := max(max(r-px, px-(size-r)), 0)
	dy := max(max(r-py, py-(size-r)), 0)
	dist := sqrtApprox(dx*dx + dy*dy)
	cov := r + 0.5 - dist
	if cov <= 0 {
		return 0
	}
	if cov >= 1 {
		return 1
	}
	return cov
}

func sqrtApprox(v float64) float64 {
	if v <= 0 {
		return 0
	}
	x := v
	for range 8 {
		x = 0.5 * (x + v/x)
	}
	return x
}
