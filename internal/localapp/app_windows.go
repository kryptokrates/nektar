//go:build windows

package localapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"github.com/jchv/go-webview2"
	"golang.org/x/sys/windows"
)

var (
	modKernel32             = windows.NewLazySystemDLL("kernel32.dll")
	modUser32               = windows.NewLazySystemDLL("user32.dll")
	procGetConsoleProcList  = modKernel32.NewProc("GetConsoleProcessList")
	procGetConsoleWindow    = modKernel32.NewProc("GetConsoleWindow")
	procShowWindow          = modUser32.NewProc("ShowWindow")
	procSetForegroundWindow = modUser32.NewProc("SetForegroundWindow")
	procIsIconic            = modUser32.NewProc("IsIconic")
)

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
	if tryFocusExistingInstance(cfg.DataDir) {
		return nil
	}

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
			Title:  "Nektar — Brain & Rules",
			Width:  920,
			Height: 680,
			Center: true,
		},
	})
	if w == nil {
		return errors.New("WebView2 runtime unavailable on this Windows machine")
	}
	defer w.Destroy()

	hwnd := uintptr(w.Window())
	tray := attachTrayAndCloseHide(hwnd, w, bridge)
	defer tray.cleanup()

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

	bootPayload, _ := json.Marshal(map[string]string{
		"session":      bridge.sessionTok,
		"initialSheet": cfg.InitialSheet,
	})
	w.Init(fmt.Sprintf("window.__NEKTAR_BOOT__ = %s;", string(bootPayload)))
	w.Navigate(bridge.baseURL + "/")
	w.Run()
	return nil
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
	_, _, _ = procSetForegroundWindow.Call(hwnd)
}
