// SPDX-License-Identifier: GPL-3.0-or-later

//go:build !windows

package settings

import "os"

// replaceFile moves src over dst in one step. On Unix, rename(2) replaces an
// existing dst atomically.
func replaceFile(src, dst string) error { return os.Rename(src, dst) }

// syncDir flushes the directory entry of a just-renamed file to disk. It is
// best effort: some filesystems refuse to sync a directory, and the file's own
// contents were already synced.
func syncDir(dir string) {
	d, err := os.Open(dir)
	if err != nil {
		return
	}
	d.Sync()
	d.Close()
}
