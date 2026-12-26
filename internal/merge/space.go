// SPDX-License-Identifier: GPL-3.0-or-later

package merge

// FreeSpace is how many bytes this person can still write to the disk of a folder.
func FreeSpace(dir string) (int64, error) { return freeBytes(dir) }
