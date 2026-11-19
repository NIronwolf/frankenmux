// SPDX-License-Identifier: GPL-3.0-or-later

package sqlitex

import "syscall"

// Filesystem magic numbers (statfs f_type) of network and userspace
// filesystems. A SQLite database on these is unsupported.
var remoteFS = map[uint32]string{
	0x6969:     "NFS",
	0x517B:     "SMB",
	0xFF534D42: "CIFS",
	0xFE534D42: "SMB2",
	0x65735546: "FUSE",
	0x73757245: "Coda",
	0x5346414F: "AFS",
	0x6B414653: "AFS",
	0x564C:     "NCP",
	0x01021997: "9P",
	0x00C36400: "Ceph",
	0x0BD00BD0: "Lustre",
	0x01161970: "GFS2",
	0x7461636F: "OCFS2",
}

// remoteReason says why dir looks remote, or returns "" for a local disk or
// when it cannot tell. Best effort.
func remoteReason(dir string) string {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return ""
	}
	if name, ok := remoteFS[uint32(st.Type)]; ok {
		return "a " + name + " filesystem"
	}
	return ""
}
