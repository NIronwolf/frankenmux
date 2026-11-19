// SPDX-License-Identifier: GPL-3.0-or-later

//go:build !windows

package sqlitex

import "os"

// syncDir flushes a directory's entries to disk. Syncing a file makes its data
// durable but not the directory entry that names it: after a power failure a
// synced file can be missing from its directory. fsync on the directory makes
// the entry (a new file, or a new subdirectory) durable.
func syncDir(path string) error {
	d, err := os.Open(path)
	if err != nil {
		return err
	}
	if err := d.Sync(); err != nil {
		d.Close()
		return err
	}
	return d.Close()
}
