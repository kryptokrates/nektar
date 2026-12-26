//go:build !windows

package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func ensurePersistentUserPath(_, dir string, missingFromProc bool) bool {
	if !missingFromProc {
		return false
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return false
	}
	exportLine := fmt.Sprintf("export PATH=\"$PATH:%s\"", dir)
	candidates := []string{
		filepath.Join(home, ".zshrc"),
		filepath.Join(home, ".bashrc"),
		filepath.Join(home, ".profile"),
	}
	wrote := false
	for _, rc := range candidates {
		raw, rErr := os.ReadFile(rc) //nolint:gosec // user shell profile in home dir
		if rErr != nil {
			continue
		}
		if strings.Contains(string(raw), dir) {
			return false
		}
		f, oErr := os.OpenFile(rc, os.O_APPEND|os.O_WRONLY, 0o600) //nolint:gosec // user shell profile in home dir
		if oErr != nil {
			continue
		}
		_, wErr := fmt.Fprintf(f, "\n# Added by Nektar\n%s\n", exportLine)
		_ = f.Close()
		if wErr == nil {
			wrote = true
			break
		}
	}
	return wrote
}
