//go:build windows

package cli

import (
	"errors"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	hwndBroadcast   = uintptr(0xffff)
	wmSettingChange = uintptr(0x001A)
	smtoAbortIfHung = uintptr(0x0002)
)

var (
	user32DLL              = windows.NewLazySystemDLL("user32.dll")
	procSendMessageTimeout = user32DLL.NewProc("SendMessageTimeoutW")
)

func ensurePersistentUserPath(exePath, dir string, missingFromProc bool) bool {
	pathChanged := ensureWindowsRegistryUserPath(dir)
	appPathsChanged := ensureWindowsAppPathsEntry(exePath, dir)
	if pathChanged || appPathsChanged || missingFromProc {
		broadcastWindowsEnvironmentChange()
	}
	return pathChanged || appPathsChanged
}

func ensureWindowsRegistryUserPath(dir string) bool {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, `Environment`, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return false
	}
	defer func() { _ = k.Close() }()

	cur, valType, err := k.GetStringValue("Path")
	if err != nil && !errors.Is(err, registry.ErrNotExist) {
		return false
	}
	updated, added := AppendDirToPathList(cur, dir, ';', true)
	if !added {
		return false
	}
	if valType == registry.SZ {
		return k.SetStringValue("Path", updated) == nil
	}
	return k.SetExpandStringValue("Path", updated) == nil
}

func ensureWindowsAppPathsEntry(exePath, dir string) bool {
	cleanExe := strings.TrimSpace(exePath)
	if cleanExe == "" {
		return false
	}
	k, _, err := registry.CreateKey(
		registry.CURRENT_USER,
		`Software\Microsoft\Windows\CurrentVersion\App Paths\nektar.exe`,
		registry.QUERY_VALUE|registry.SET_VALUE,
	)
	if err != nil {
		return false
	}
	defer func() { _ = k.Close() }()

	changed := false
	if curExe, _, gErr := k.GetStringValue(""); gErr != nil || !strings.EqualFold(strings.TrimSpace(curExe), cleanExe) {
		if k.SetStringValue("", cleanExe) == nil {
			changed = true
		}
	}
	if curDir, _, gErr := k.GetStringValue("Path"); gErr != nil || !strings.EqualFold(trimPathTrailingSep(strings.TrimSpace(curDir)), dir) {
		if k.SetStringValue("Path", dir) == nil {
			changed = true
		}
	}
	return changed
}

func broadcastWindowsEnvironmentChange() {
	envPtr, err := windows.UTF16PtrFromString("Environment")
	if err != nil {
		return
	}
	var result uintptr
	_, _, _ = procSendMessageTimeout.Call(
		hwndBroadcast,
		wmSettingChange,
		0,
		uintptr(unsafe.Pointer(envPtr)),
		smtoAbortIfHung,
		1000,
		uintptr(unsafe.Pointer(&result)),
	)
}
