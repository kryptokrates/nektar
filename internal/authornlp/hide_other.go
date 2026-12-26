//go:build !windows

package authornlp

import "os/exec"

func hideConsoleWindow(_ *exec.Cmd) {}
