// SPDX-License-Identifier: GPL-3.0-or-later

package sqlitex

import "syscall"

var remoteFS = map[string]bool{
	"nfs": true, "smbfs": true, "afpfs": true, "webdav": true, "cifs": true,
	"macfuse": true, "osxfuse": true, "fuse": true, "ftp": true,
}

// remoteReason says why dir looks remote, or returns "" for a local disk or
// when it cannot tell. Best effort.
func remoteReason(dir string) string {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return ""
	}
	var name []byte
	for _, c := range st.Fstypename {
		if c == 0 {
			break
		}
		name = append(name, byte(c))
	}
	if remoteFS[string(name)] {
		return "a " + string(name) + " filesystem"
	}
	return ""
}
