package cli

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// AppendDirToPathList appends dir to an OS PATH string if an equivalent directory
// entry is not already present, normalizing trailing path separators.
func AppendDirToPathList(existingPath, dir string, sep rune, caseInsensitive bool) (string, bool) {
	cleanTarget := trimPathTrailingSep(strings.TrimSpace(dir))
	if cleanTarget == "" {
		return existingPath, false
	}
	for _, seg := range strings.FieldsFunc(existingPath, func(r rune) bool { return r == sep }) {
		cleanSeg := trimPathTrailingSep(strings.TrimSpace(seg))
		if cleanSeg == "" {
			continue
		}
		if caseInsensitive {
			if strings.EqualFold(cleanSeg, cleanTarget) {
				return existingPath, false
			}
		} else if cleanSeg == cleanTarget {
			return existingPath, false
		}
	}
	trimmedExisting := strings.TrimRight(strings.TrimSpace(existingPath), string(sep))
	if trimmedExisting == "" {
		return cleanTarget, true
	}
	return trimmedExisting + string(sep) + cleanTarget, true
}

func trimPathTrailingSep(p string) string {
	for len(p) > 1 && (p[len(p)-1] == '/' || p[len(p)-1] == '\\') {
		if len(p) == 3 && p[1] == ':' {
			break
		}
		p = p[:len(p)-1]
	}
	return p
}

// ShouldAutoRegisterBinaryDir returns the cleaned install directory when exePath
// points to a permanent user/system Nektar binary installation and automatic PATH
// registration is permitted by environment flags.
func ShouldAutoRegisterBinaryDir(exePath string, getenv func(string) string) (string, bool) {
	if getenv == nil {
		getenv = os.Getenv
	}
	cleanExe := strings.TrimSpace(exePath)
	if cleanExe == "" {
		return "", false
	}
	if getenv("NEKTAR_NO_PATH_MODIFY") == "1" ||
		getenv("NEKTAR_EPHEMERAL") == "1" ||
		getenv("NEKTAR_ISOLATED_DAEMON") == "1" ||
		strings.TrimSpace(getenv("CI")) != "" {
		return "", false
	}
	base := strings.ToLower(filepath.Base(cleanExe))
	if base != "nektar" && base != "nektar.exe" {
		return "", false
	}
	dir := trimPathTrailingSep(filepath.Clean(filepath.Dir(cleanExe)))
	if dir == "" || dir == "." || isLikelyTempPath(dir, getenv) {
		return "", false
	}
	for _, candidate := range standardInstallDirs(getenv) {
		if candidate == "" {
			continue
		}
		if runtime.GOOS == "windows" {
			if strings.EqualFold(dir, candidate) {
				return dir, true
			}
		} else if dir == candidate {
			return dir, true
		}
	}
	return "", false
}

func isLikelyTempPath(dir string, getenv func(string) string) bool {
	low := strings.ToLower(filepath.ToSlash(dir))
	if strings.Contains(low, "/temp/") || strings.HasSuffix(low, "/temp") ||
		strings.Contains(low, "/tmp/") || strings.HasSuffix(low, "/tmp") ||
		strings.Contains(low, "/go-build") {
		return true
	}
	for _, k := range []string{"TEMP", "TMP", "TMPDIR"} {
		if raw := strings.TrimSpace(getenv(k)); raw != "" {
			cleanTmp := strings.ToLower(filepath.ToSlash(trimPathTrailingSep(filepath.Clean(raw))))
			if cleanTmp != "" && (low == cleanTmp || strings.HasPrefix(low, cleanTmp+"/")) {
				return true
			}
		}
	}
	return false
}

func standardInstallDirs(getenv func(string) string) []string {
	var dirs []string
	add := func(p string) {
		p = strings.TrimSpace(p)
		if p != "" {
			dirs = append(dirs, trimPathTrailingSep(filepath.Clean(p)))
		}
	}
	if custom := strings.TrimSpace(getenv("NEKTAR_BIN_DIR")); custom != "" && !isLikelyTempPath(custom, getenv) {
		add(custom)
	}
	home := strings.TrimSpace(getenv("USERPROFILE"))
	if home == "" {
		home = strings.TrimSpace(getenv("HOME"))
	}
	if home == "" {
		if h, err := os.UserHomeDir(); err == nil {
			home = h
		}
	}
	if localApp := strings.TrimSpace(getenv("LOCALAPPDATA")); localApp != "" {
		add(filepath.Join(localApp, "nektar"))
		add(filepath.Join(localApp, "Programs", "nektar"))
	}
	if progData := strings.TrimSpace(getenv("ProgramData")); progData != "" {
		add(filepath.Join(progData, "nektar", "bin"))
		add(filepath.Join(progData, "nektar"))
	}
	if progFiles := strings.TrimSpace(getenv("ProgramFiles")); progFiles != "" {
		add(filepath.Join(progFiles, "Nektar"))
		add(filepath.Join(progFiles, "nektar"))
	}
	if home != "" {
		add(filepath.Join(home, "AppData", "Local", "nektar"))
		add(filepath.Join(home, ".local", "bin"))
		add(filepath.Join(home, "bin"))
		add(filepath.Join(home, ".nektar", "bin"))
		add(filepath.Join(home, "go", "bin"))
	}
	add("/usr/local/bin")
	return dirs
}

// EnsureUserPathForBinary idempotently registers a standard Nektar binary directory
// on the user's persistent PATH (and Windows App Paths + WM_SETTINGCHANGE broadcast)
// so current and newly installed users can invoke bare `nektar` from any new shell.
func EnsureUserPathForBinary(exePath string) bool {
	if testing.Testing() {
		return false
	}
	dir, ok := ShouldAutoRegisterBinaryDir(exePath, os.Getenv)
	if !ok {
		return false
	}
	sep := rune(os.PathListSeparator)
	updatedProcPath, missingFromProc := AppendDirToPathList(os.Getenv("PATH"), dir, sep, runtime.GOOS == "windows")
	if missingFromProc {
		_ = os.Setenv("PATH", updatedProcPath)
	}
	return ensurePersistentUserPath(exePath, dir, missingFromProc)
}
