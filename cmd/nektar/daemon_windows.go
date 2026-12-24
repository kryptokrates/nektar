//go:build windows

package main

import (
	"os/exec"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
)

func detachCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS,
		HideWindow:    true,
	}
}

func startDetachedExec(newCmd func() *exec.Cmd) (*exec.Cmd, bool, error) {
	// Prefer breaking away from any parent Windows Job Object (e.g. IDE/CI runners) so background
	// daemons survive parent shell exit, falling back cleanly on a fresh *exec.Cmd if the Job Object
	// forbids breakaway (reusing a failed *exec.Cmd would return `exec: already started`).
	cmd := newCmd()
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS | windows.CREATE_BREAKAWAY_FROM_JOB,
		HideWindow:    true,
	}
	if err := cmd.Start(); err == nil {
		return cmd, true, nil
	}
	fallback := newCmd()
	detachCmd(fallback)
	if err := fallback.Start(); err != nil {
		return nil, false, err
	}
	return fallback, false, nil
}

var (
	kernel32DLL         = windows.NewLazySystemDLL("kernel32.dll")
	procGetConsoleOutCP = kernel32DLL.NewProc("GetConsoleOutputCP")
)

// formatConsoleText falls back to clean ASCII on Windows non-UTF8 consoles (e.g. cp1252 / redirected
// PowerShell 5.1 pipes) so startup banners never render mojibake like `â•­â”€`.
func formatConsoleText(s string) string {
	cp, _, _ := procGetConsoleOutCP.Call()
	if cp == 65001 {
		return s
	}
	return strings.NewReplacer("╭─", "+-", "╰─", "+-", "╭", "+", "╰", "+", "│", "|", "─", "-", "·", "*", "—", "--", "…", "...", "✓", "OK", "•", "*").Replace(s)
}
