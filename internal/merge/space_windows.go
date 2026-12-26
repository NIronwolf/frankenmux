// SPDX-License-Identifier: GPL-3.0-or-later

package merge

import "golang.org/x/sys/windows"

// freeBytes is how much this person can still write to the disk of a folder.
func freeBytes(dir string) (int64, error) {
	p, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return 0, err
	}
	var free uint64
	if err := windows.GetDiskFreeSpaceEx(p, &free, nil, nil); err != nil {
		return 0, err
	}
	return int64(free), nil
}
