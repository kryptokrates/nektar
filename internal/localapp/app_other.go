//go:build !windows

package localapp

import "context"

// Run returns ErrDesktopWindowUnavailable on non-Windows builds so CLI callers
// automatically fall back to the plain-text Tailscale-style status summary.
func Run(_ context.Context, _ Config) error {
	return ErrDesktopWindowUnavailable
}

// EnsureBackgroundTray is a no-op on non-Windows platforms.
func EnsureBackgroundTray(_, _, _ string) {}
