package connprobe

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// isWorkspaceRelativeHookExe detects hook executables bound to workspace-relative paths or dynamic
// project-dir variables (which allow an untrusted cloned repository to hijack PreToolUse execution).
func isWorkspaceRelativeHookExe(rawCmd, exe string) bool {
	e := strings.TrimSpace(exe)
	if e == "" {
		return false
	}
	if strings.HasPrefix(e, "./") || strings.HasPrefix(e, `.\`) ||
		strings.HasPrefix(e, "../") || strings.HasPrefix(e, `..\`) {
		return true
	}
	lowCmd := strings.ToLower(strings.TrimSpace(rawCmd))
	for _, v := range []string{
		"$claude_project_dir",
		"${claude_project_dir}",
		"%claude_project_dir%",
		"${workspacefolder}",
		"$pwd/",
		"%cd%\\",
	} {
		if strings.Contains(lowCmd, v) {
			return true
		}
	}
	// Relative path containing directory separators (e.g. "scripts/hook.sh" or ".husky/gate") is unsafe.
	if !filepath.IsAbs(e) && !isWindowsDriveAbs(e) && strings.ContainsAny(e, `/\`) {
		return true
	}
	return false
}

func isWindowsDriveAbs(p string) bool {
	return len(p) >= 3 && ((p[0] >= 'A' && p[0] <= 'Z') || (p[0] >= 'a' && p[0] <= 'z')) && p[1] == ':' && (p[2] == '\\' || p[2] == '/')
}

// resolveVerifiedHookExecutable verifies that exe resolves to an actual executable file on disk,
// applying Windows PATHEXT resolution explicitly so missing or extensionless paths never hit
// cmd.exe's exit-1 fail-open ambiguity at hook execution time.
func resolveVerifiedHookExecutable(exe string) (string, error) {
	exe = strings.TrimSpace(exe)
	if exe == "" {
		return "", fmt.Errorf("empty hook executable")
	}
	if filepath.IsAbs(exe) || strings.ContainsAny(exe, `/\`) {
		clean := filepath.Clean(exe)
		if fileExists(clean) {
			return clean, nil
		}
		if runtime.GOOS == "windows" && filepath.Ext(clean) == "" {
			for _, ext := range windowsPathExts() {
				cand := clean + ext
				if fileExists(cand) {
					return cand, nil
				}
			}
		}
		return "", fmt.Errorf("hook binary not found: %s", exe)
	}
	p, err := exec.LookPath(exe)
	if err != nil || strings.TrimSpace(p) == "" || !fileExists(p) {
		return "", fmt.Errorf("hook binary not found on PATH: %s", exe)
	}
	return filepath.Clean(p), nil
}

func windowsPathExts() []string {
	raw := strings.TrimSpace(os.Getenv("PATHEXT"))
	if raw == "" {
		return []string{".exe", ".cmd", ".bat", ".com"}
	}
	var out []string
	for part := range strings.SplitSeq(raw, ";") {
		ext := strings.ToLower(strings.TrimSpace(part))
		if ext != "" && strings.HasPrefix(ext, ".") {
			out = append(out, ext)
		}
	}
	if len(out) == 0 {
		return []string{".exe", ".cmd", ".bat", ".com"}
	}
	return out
}

// computeBinarySHA256Short returns the 16-hex prefix of the SHA-256 digest of the executable at path.
func computeBinarySHA256Short(path string) string {
	clean := filepath.Clean(strings.TrimSpace(path))
	if clean == "" {
		return ""
	}
	f, err := os.Open(clean) //nolint:gosec // G304: verified local hook executable path
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, io.LimitReader(f, 128<<20)); err != nil {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}
