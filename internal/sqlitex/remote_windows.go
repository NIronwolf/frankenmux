// SPDX-License-Identifier: GPL-3.0-or-later

package sqlitex

import (
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

const driveRemote = 4 // GetDriveType: DRIVE_REMOTE

var procGetDriveType = syscall.NewLazyDLL("kernel32.dll").NewProc("GetDriveTypeW")

// remoteReason says why dir looks remote, or returns "" for a local disk or
// when it cannot tell. Best effort.
func remoteReason(dir string) string {
	if strings.HasPrefix(dir, `\\`) || strings.HasPrefix(dir, "//") {
		// \\?\ and \\.\ are local device paths unless they name UNC.
		norm := strings.ToUpper(strings.ReplaceAll(dir, "/", `\`))
		device := strings.HasPrefix(norm, `\\?\`) || strings.HasPrefix(norm, `\\.\`)
		if !device || strings.HasPrefix(norm[4:], `UNC\`) {
			return "a UNC network path"
		}
	}
	vol := filepath.VolumeName(dir)
	if vol == "" {
		return ""
	}
	root, err := syscall.UTF16PtrFromString(vol + `\`)
	if err != nil {
		return ""
	}
	t, _, _ := procGetDriveType.Call(uintptr(unsafe.Pointer(root)))
	if t == driveRemote {
		return "a mapped network drive"
	}
	return ""
}
