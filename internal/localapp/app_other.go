//go:build !windows

package localapp

import (
	"context"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// Run launches a chromeless `--app` desktop window on macOS/Linux when `nektar --open` (`cfg.OpenBrowserApp`)
// is explicitly requested on a GUI session; otherwise returns ErrDesktopWindowUnavailable so bare `nektar`
// falls back cleanly to headless `nektar status` on SSH and servers.
func Run(ctx context.Context, cfg Config) error {
	if !cfg.OpenBrowserApp ||
		strings.TrimSpace(os.Getenv("CI")) != "" ||
		strings.TrimSpace(os.Getenv("NEKTAR_NO_GUI")) == "1" ||
		strings.TrimSpace(os.Getenv("NEKTAR_NO_TTY")) == "1" {
		return ErrDesktopWindowUnavailable
	}
	if runtime.GOOS == "linux" && strings.TrimSpace(os.Getenv("DISPLAY")) == "" && strings.TrimSpace(os.Getenv("WAYLAND_DISPLAY")) == "" {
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

	quitCh := make(chan struct{}, 1)
	bridge.mu.Lock()
	bridge.onQuitFn = func() {
		select {
		case quitCh <- struct{}{}:
		default:
		}
	}
	bridge.mu.Unlock()

	frag := url.Values{}
	frag.Set("s", bridge.sessionTok)
	if strings.TrimSpace(cfg.InitialSheet) != "" {
		frag.Set("tab", strings.TrimSpace(cfg.InitialSheet))
	}
	targetURL := bridge.baseURL + "/#" + frag.Encode()
	if !launchChromelessDesktopApp(ctx, targetURL) {
		return ErrDesktopWindowUnavailable
	}

	select {
	case <-ctx.Done():
	case <-quitCh:
	}
	return nil
}

func launchChromelessDesktopApp(ctx context.Context, targetURL string) bool {
	var appBins []string
	if runtime.GOOS == "darwin" {
		appBins = []string{
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Brave Browser.app/Contents/MacOS/Brave Browser",
			"/Applications/Chromium.app/Contents/MacOS/Chromium",
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
		}
	} else {
		appBins = []string{"chromium", "chromium-browser", "google-chrome", "brave-browser", "microsoft-edge"}
	}
	for _, bin := range appBins {
		resolved := bin
		if !strings.HasPrefix(bin, "/") {
			var err error
			resolved, err = exec.LookPath(bin)
			if err != nil {
				continue
			}
		} else if _, err := os.Stat(bin); err != nil {
			continue
		}
		cmd := exec.CommandContext(ctx, resolved, "--app="+targetURL, "--window-size=1040,720") //nolint:gosec // verified local browser binary
		if cmd.Start() == nil {
			return true
		}
	}
	opener := "xdg-open"
	if runtime.GOOS == "darwin" {
		opener = "open"
	}
	if p, err := exec.LookPath(opener); err == nil {
		return exec.CommandContext(ctx, p, targetURL).Start() == nil //nolint:gosec // local loopback app URL
	}
	return false
}

// EnsureBackgroundTray is a no-op on non-Windows platforms.
func EnsureBackgroundTray(_, _, _ string) {}
