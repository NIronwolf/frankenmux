// SPDX-License-Identifier: GPL-3.0-or-later

package cleanup

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// renameNew renames a file and never writes over another one: without its flags
// MoveFileEx neither replaces nor copies.
func renameNew(from, to string) error {
	a, err := windows.UTF16PtrFromString(from)
	if err != nil {
		return err
	}
	b, err := windows.UTF16PtrFromString(to)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(a, b, 0)
}

const errOtherDisk = windows.ERROR_NOT_SAME_DEVICE

func otherDisk(err error) bool { return errors.Is(err, errOtherDisk) }

func inUse(err error) bool { return errors.Is(err, windows.ERROR_SHARING_VIOLATION) }

func forget(*os.File) {}
