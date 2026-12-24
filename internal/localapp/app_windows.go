//go:build windows

package localapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/jchv/go-webview2"
	"golang.org/x/sys/windows"
)

var (
	modKernel32                  = windows.NewLazySystemDLL("kernel32.dll")
	modUser32                    = windows.NewLazySystemDLL("user32.dll")
	modShcore                    = windows.NewLazySystemDLL("shcore.dll")
	modDwmapi                    = windows.NewLazySystemDLL("dwmapi.dll")
	procGetConsoleProcList       = modKernel32.NewProc("GetConsoleProcessList")
	procGetConsoleWindow         = modKernel32.NewProc("GetConsoleWindow")
	procShowWindow               = modUser32.NewProc("ShowWindow")
	procSetForegroundWindow      = modUser32.NewProc("SetForegroundWindow")
	procIsIconic                 = modUser32.NewProc("IsIconic")
	procRedrawWindow             = modUser32.NewProc("RedrawWindow")
	procSetWindowPos             = modUser32.NewProc("SetWindowPos")
	procSetProcessDpiAwareCtx    = modUser32.NewProc("SetProcessDpiAwarenessContext")
	procGetDpiForSystem          = modUser32.NewProc("GetDpiForSystem")
	procSetProcessDpiAwareness   = modShcore.NewProc("SetProcessDpiAwareness")
	procDwmSetWindowAttribute    = modDwmapi.NewProc("DwmSetWindowAttribute")
)

func applyImmersiveDarkTitlebar(hwnd uintptr) {
	if hwnd == 0 || procDwmSetWindowAttribute.Find() != nil {
		return
	}
	const (
		dwmwaUseImmersiveDarkMode = 20
		dwmwaCaptionColor         = 35
		dwmwaTextColor            = 36
	)
	dark := uint32(1)
	captionBGR := uint32(0x00121316) // #161312 Espresso
	textBGR := uint32(0x00E7F1F6)    // #f6f1e7 Cream Ink
	_, _, _ = procDwmSetWindowAttribute.Call(hwnd, dwmwaUseImmersiveDarkMode, uintptr(unsafe.Pointer(&dark)), unsafe.Sizeof(dark))
	_, _, _ = procDwmSetWindowAttribute.Call(hwnd, dwmwaCaptionColor, uintptr(unsafe.Pointer(&captionBGR)), unsafe.Sizeof(captionBGR))
	_, _, _ = procDwmSetWindowAttribute.Call(hwnd, dwmwaTextColor, uintptr(unsafe.Pointer(&textBGR)), unsafe.Sizeof(textBGR))
}

// enablePerMonitorDPIAwarenessV2 prevents Windows from bitmap-upscaling the WebView2 window
// on 125%/150%/200% displays so text, borders, and icons render at native physical resolution.
func enablePerMonitorDPIAwarenessV2() uint {
	// DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 = (DPI_AWARENESS_CONTEXT)-4
	const dpiContextPerMonitorAwareV2 = ^uintptr(3)
	if procSetProcessDpiAwareCtx.Find() == nil {
		if r, _, _ := procSetProcessDpiAwareCtx.Call(dpiContextPerMonitorAwareV2); r != 0 {
			return currentSystemDPI()
		}
	}
	if procSetProcessDpiAwareness.Find() == nil {
		// PROCESS_PER_MONITOR_DPI_AWARE = 2
		_, _, _ = procSetProcessDpiAwareness.Call(2)
	}
	return currentSystemDPI()
}

func currentSystemDPI() uint {
	if procGetDpiForSystem.Find() == nil {
		if dpi, _, _ := procGetDpiForSystem.Call(); dpi >= 96 && dpi <= 480 {
			return uint(dpi)
		}
	}
	return 96
}

const (
	swHide    = 0
	swRestore = 9
	swShow    = 5
)

// hideExplorerConsoleIfSolo hides the transient black console window when nektar.exe
// was double-clicked directly in Windows Explorer (process list count == 1), while leaving
// interactive PowerShell / CMD / Windows Terminal sessions completely untouched.
func hideExplorerConsoleIfSolo() {
	var pids [4]uint32
	n, _, _ := procGetConsoleProcList.Call(uintptr(unsafe.Pointer(&pids[0])), uintptr(len(pids)))
	if n != 1 {
		return
	}
	hwnd, _, _ := procGetConsoleWindow.Call()
	if hwnd != 0 {
		_, _, _ = procShowWindow.Call(hwnd, swHide)
	}
}

// Run launches the native Windows WebView2 Control Panel + System Tray icon (100% CGO_ENABLED=0).
func Run(ctx context.Context, cfg Config) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if strings.TrimSpace(os.Getenv("CI")) != "" ||
		strings.TrimSpace(os.Getenv("NEKTAR_NO_GUI")) == "1" ||
		strings.TrimSpace(os.Getenv("NEKTAR_NO_TTY")) == "1" {
		return ErrDesktopWindowUnavailable
	}
	if strings.TrimSpace(cfg.CWD) == "" {
		if wd, err := os.Getwd(); err == nil {
			cfg.CWD = wd
		}
	}
	if cfg.StartMinimized {
		if IsInstanceAlive(cfg.DataDir) {
			return nil
		}
	} else if tryFocusExistingInstance(cfg.DataDir) {
		return nil
	}

	dpi := enablePerMonitorDPIAwarenessV2()
	winW := uint(1040) * dpi / 96
	winH := uint(720) * dpi / 96

	hideExplorerConsoleIfSolo()

	bridge, err := newBridgeServer(cfg)
	if err != nil {
		return err
	}
	defer bridge.close()

	if cfg.AutoStartEngines && cfg.StartEngines != nil {
		bridge.mu.Lock()
		bridge.booting = true
		bridge.mu.Unlock()
		go func() {
			sCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
			defer cancel()
			_, sErr := cfg.StartEngines(sCtx)
			bridge.mu.Lock()
			bridge.booting = false
			if sErr != nil {
				bridge.bootErr = sErr.Error()
			}
			bridge.mu.Unlock()
		}()
	}

	wvDataDir := ""
	if strings.TrimSpace(cfg.DataDir) != "" {
		wvDataDir = filepath.Join(cfg.DataDir, "webview2")
		_ = os.MkdirAll(wvDataDir, 0o700)
	}

	w := webview2.NewWithOptions(webview2.WebViewOptions{
		Debug:     os.Getenv("NEKTAR_APP_DEBUG") == "1",
		DataPath:  wvDataDir,
		AutoFocus: true,
		WindowOptions: webview2.WindowOptions{
			Title:  "Nektar — Memory & Rules",
			Width:  winW,
			Height: winH,
			Center: true,
		},
	})
	if w == nil {
		return errors.New("WebView2 runtime unavailable on this Windows machine")
	}
	defer w.Destroy()

	hwnd := uintptr(w.Window())
	applyImmersiveDarkTitlebar(hwnd)
	tray := attachTrayAndCloseHide(hwnd, w, bridge)
	defer tray.cleanup()

	wireBridgeLifecycle(ctx, bridge, tray, w, hwnd)

	bootPayload, _ := json.Marshal(map[string]string{
		"session":      bridge.sessionTok,
		"initialSheet": cfg.InitialSheet,
	})
	w.Init(fmt.Sprintf("window.__NEKTAR_BOOT__ = %s;", string(bootPayload)))
	w.Navigate(bridge.baseURL + "/")
	if cfg.StartMinimized {
		// Defer hiding until after the first message-loop ticks so WebView2 initializes its compositor cleanly.
		go func() {
			time.Sleep(600 * time.Millisecond)
			w.Dispatch(func() {
				_, _, _ = procShowWindow.Call(hwnd, swHide)
				tray.showBackgroundNoticeOnce()
			})
		}()
	} else {
		restoreAndFocusWindow(hwnd)
	}
	w.Run()
	return nil
}

func wireBridgeLifecycle(ctx context.Context, bridge *bridgeServer, tray *trayController, w webview2.WebView, hwnd uintptr) {
	bridge.mu.Lock()
	bridge.onFocusFn = func() {
		w.Dispatch(func() {
			restoreAndFocusWindow(hwnd)
		})
	}
	bridge.onQuitFn = func() {
		tray.beginQuit()
		w.Terminate()
	}
	bridge.onModeSync = func(mode RuleMode) {
		tray.setActiveMode(mode)
	}
	bridge.mu.Unlock()
	go func() {
		<-ctx.Done()
		tray.beginQuit()
		w.Terminate()
	}()
}

// EnsureBackgroundTray spawns a detached System Tray resident (`nektar.exe --tray`) on interactive
// Windows desktops whenever `nektar up` starts the background Memory & Rules daemons.
func EnsureBackgroundTray(exePath, dataDir, netName string) {
	if strings.TrimSpace(exePath) == "" ||
		strings.TrimSpace(os.Getenv("CI")) != "" ||
		strings.TrimSpace(os.Getenv("NEKTAR_NO_GUI")) == "1" ||
		strings.TrimSpace(os.Getenv("NEKTAR_NO_TTY")) == "1" ||
		strings.TrimSpace(os.Getenv("NEKTAR_ISOLATED_DAEMON")) == "1" ||
		strings.EqualFold(strings.TrimSpace(netName), "memory") {
		return
	}
	if IsInstanceAlive(dataDir) {
		return
	}
	args := []string{"--tray"}
	if strings.TrimSpace(dataDir) != "" {
		args = append(args, "--data-dir", dataDir)
	}
	if strings.TrimSpace(netName) != "" {
		args = append(args, "--network", netName)
	}
	cmd := exec.Command(exePath, args...) //nolint:gosec,noctx // detached background tray companion
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: 0x08000000, // CREATE_NO_WINDOW only (keep interactive desktop station for WebView2)
		HideWindow:    true,
	}
	_ = cmd.Start()
}

func restoreAndFocusWindow(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	iconic, _, _ := procIsIconic.Call(hwnd)
	if iconic != 0 {
		_, _, _ = procShowWindow.Call(hwnd, swRestore)
	} else {
		_, _, _ = procShowWindow.Call(hwnd, swShow)
	}
	// SWP_NOMOVE | SWP_NOSIZE | SWP_SHOWWINDOW | SWP_FRAMECHANGED forces WebView2 to re-sync bounds & repaint.
	_, _, _ = procSetWindowPos.Call(hwnd, 0, 0, 0, 0, 0, 0x0002|0x0001|0x0040|0x0020)
	_, _, _ = procRedrawWindow.Call(hwnd, 0, 0, 0x0001|0x0004|0x0080|0x0100)
	_, _, _ = procSetForegroundWindow.Call(hwnd)
}
