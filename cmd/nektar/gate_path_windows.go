//go:build windows

package main

import (
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// resolveExistingGatePath resolves symlinks, unprivileged Windows NTFS directory junctions
// (IO_REPARSE_TAG_MOUNT_POINT), subst drives, and 8.3 short names via GetFinalPathNameByHandle.
// Go 1.23+'s filepath.EvalSymlinks intentionally skips Windows mount points, so kernel-level
// final-path resolution is required to block `mklink /J` evasion on Windows.
func resolveExistingGatePath(path string) (string, error) {
	p16, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return filepath.EvalSymlinks(path)
	}
	h, err := windows.CreateFile(
		p16,
		0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS,
		0,
	)
	if err != nil {
		return "", err
	}
	defer func() { _ = windows.CloseHandle(h) }()

	const winFileNameNormalized uint32 = 0x0 // Win32 FILE_NAME_NORMALIZED | VOLUME_NAME_DOS
	buf := make([]uint16, windows.MAX_PATH+16)
	for {
		n, gErr := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), winFileNameNormalized) // #nosec G115 -- bounded path buffer length
		if gErr != nil {
			return filepath.EvalSymlinks(path)
		}
		if int(n) < len(buf) {
			resolved := windows.UTF16ToString(buf[:n])
			if strings.HasPrefix(resolved, `\\?\UNC\`) {
				resolved = `\\` + strings.TrimPrefix(resolved, `\\?\UNC\`)
			} else {
				resolved = strings.TrimPrefix(resolved, `\\?\`)
			}
			return resolved, nil
		}
		buf = make([]uint16, n+1)
	}
}
