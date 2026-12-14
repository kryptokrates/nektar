//go:build !windows

package main

import "path/filepath"

// resolveExistingGatePath resolves POSIX symlinks on an existing filesystem path.
func resolveExistingGatePath(path string) (string, error) {
	return filepath.EvalSymlinks(path)
}
