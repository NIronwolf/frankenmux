// SPDX-License-Identifier: GPL-3.0-or-later

package render

import (
	"os"

	"golang.org/x/sys/windows"
)

// sparse has an empty file take only the room of what is written to it, however long it is made. NTFS
// reserves all of it otherwise.
func sparse(f *os.File) error {
	var n uint32
	return windows.DeviceIoControl(windows.Handle(f.Fd()), windows.FSCTL_SET_SPARSE, nil, 0, nil, 0, &n, nil)
}
