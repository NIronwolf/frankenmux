// SPDX-License-Identifier: GPL-3.0-or-later

package sqlitex

import (
	"errors"
	"fmt"

	"golang.org/x/sys/windows"
)

// syncDir flushes a directory so a newly created entry in it (a backup file, or a
// newly created subdirectory) survives a crash. os.File.Sync cannot do this on
// Windows, because os.Open cannot open a directory for writing, so the handle is
// opened with CreateFile and FILE_FLAG_BACKUP_SEMANTICS (the only way to get a
// directory handle) and flushed with FlushFileBuffers.
//
// Failures are returned, so a migration never commits without a durable backup.
// The one exception is a file system that has no directory flush at all (it
// answers ERROR_INVALID_FUNCTION or ERROR_NOT_SUPPORTED, e.g. FAT or some virtual
// volumes): there is no stronger operation to fall back to, so the backup file's
// own FlushFileBuffers is the most the platform offers and the call succeeds.
func syncDir(path string) error {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return fmt.Errorf("flush directory %s: %w", path, err)
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return fmt.Errorf("open directory %s to flush it: %w", path, err)
	}
	defer windows.CloseHandle(h)
	if err := windows.FlushFileBuffers(h); err != nil {
		if unsupportedFlush(err) {
			return nil
		}
		return fmt.Errorf("flush directory %s: %w", path, err)
	}
	return nil
}

func unsupportedFlush(err error) bool {
	return errors.Is(err, windows.ERROR_INVALID_FUNCTION) || errors.Is(err, windows.ERROR_NOT_SUPPORTED)
}
