// SPDX-License-Identifier: GPL-3.0-or-later

package sqlitex

// RemoteReason says why dir looks like a network location (a UNC path, a mapped
// network drive, or a network filesystem), or returns "" for a local disk or
// when it cannot tell. Best effort. SQLite files are only supported on local
// disks (ADR 0003).
func RemoteReason(dir string) string { return remoteReason(dir) }
