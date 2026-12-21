//go:build !windows

package main

import (
	"os/exec"
	"syscall"
)

func detachCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid: true,
	}
}

func startDetachedExec(newCmd func() *exec.Cmd) (*exec.Cmd, error) {
	cmd := newCmd()
	detachCmd(cmd)
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return cmd, nil
}

func formatConsoleText(s string) string {
	return s
}
