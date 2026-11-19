// SPDX-License-Identifier: GPL-3.0-or-later

//go:build windows

package settings

import (
	"errors"
	"time"

	"golang.org/x/sys/windows"
)

// replaceFile moves src over dst in one step with MoveFileEx, replacing an
// existing dst and returning only after the move is written through to disk
// (ADR 0003). os.Rename also replaces an existing file on Windows (it calls
// MoveFileEx with MOVEFILE_REPLACE_EXISTING, since Go 1.5), but it does not ask
// for write-through, which is why the call is made here.
//
// Another process that has dst open without sharing delete access (an editor, a
// virus scanner, a concurrent unlocked reader) makes the call fail with a
// sharing violation or access denied for a moment, so those two errors are
// retried briefly.
func replaceFile(src, dst string) error {
	from, err := windows.UTF16PtrFromString(src)
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(dst)
	if err != nil {
		return err
	}
	const flags = windows.MOVEFILE_REPLACE_EXISTING | windows.MOVEFILE_WRITE_THROUGH
	for attempt := 0; ; attempt++ {
		err = windows.MoveFileEx(from, to, flags)
		if err == nil {
			return nil
		}
		retryable := errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_ACCESS_DENIED)
		if !retryable || attempt >= 20 {
			return err
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// syncDir does nothing on Windows: MOVEFILE_WRITE_THROUGH already flushed the
// rename.
func syncDir(string) {}
