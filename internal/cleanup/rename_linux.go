// SPDX-License-Identifier: GPL-3.0-or-later

package cleanup

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// renameNew renames a file and never writes over another one.
func renameNew(from, to string) error {
	err := unix.Renameat2(unix.AT_FDCWD, from, unix.AT_FDCWD, to, unix.RENAME_NOREPLACE)
	if errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EOPNOTSUPP) {
		return renameChecked(from, to) // The file system does not have it.
	}
	return err
}

const errOtherDisk = unix.EXDEV

func otherDisk(err error) bool { return errors.Is(err, errOtherDisk) }

func inUse(error) bool { return false }

// forget has the system read the file from the disk again, not from its memory.
func forget(f *os.File) { _ = unix.Fadvise(int(f.Fd()), 0, 0, unix.FADV_DONTNEED) }
