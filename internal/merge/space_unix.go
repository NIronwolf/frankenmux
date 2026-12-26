// SPDX-License-Identifier: GPL-3.0-or-later

//go:build unix

package merge

import "golang.org/x/sys/unix"

// freeBytes is how much this person can still write to the disk of a folder.
func freeBytes(dir string) (int64, error) {
	var s unix.Statfs_t
	if err := unix.Statfs(dir, &s); err != nil {
		return 0, err
	}
	return int64(s.Bavail) * int64(s.Bsize), nil
}
