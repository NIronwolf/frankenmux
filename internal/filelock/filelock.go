// SPDX-License-Identifier: GPL-3.0-or-later

// Package filelock is an exclusive, cross-process advisory lock on a file.
//
// It serializes read-check-write sequences between frankenmux instances on one
// machine: recovering a damaged cache.db today, writing settings.json later
// (ADR 0003). The lock is held on a dedicated sibling file that is only ever
// locked, never read or written, and never deleted: deleting it would let two
// processes lock two different files of the same name.
//
// The lock belongs to the open file, not to the process, so two Acquire calls
// on one path exclude each other even inside one process. The operating system
// drops it when the holder exits or crashes, so a stale lock cannot survive its
// owner. It is advisory: it only constrains code that also takes it. It is
// meant for local disks; behavior on network filesystems is unspecified.
package filelock

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"
)

// ErrUnsupported is returned on platforms without a lock implementation.
var ErrUnsupported = errors.New("file locking is not supported on this platform")

// pollInterval is how often a blocked Acquire retries. A blocking OS call
// cannot be cancelled by a context, so Acquire polls a non-blocking one.
const pollInterval = 10 * time.Millisecond

// Lock is a held lock. Release it exactly once, from any goroutine.
type Lock struct {
	f *os.File
}

// Acquire creates path if needed and takes an exclusive lock on it, waiting
// until the lock is free or ctx is done. The error then wraps ctx.Err(). The
// file is created with mode 0600.
func Acquire(ctx context.Context, path string) (*Lock, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open lock file: %w", err)
	}
	for {
		ok, err := tryLock(f)
		if err != nil {
			f.Close()
			return nil, fmt.Errorf("lock %q: %w", path, err)
		}
		if ok {
			return &Lock{f: f}, nil
		}
		select {
		case <-ctx.Done():
			f.Close()
			return nil, fmt.Errorf("waiting for lock %q: %w", path, ctx.Err())
		case <-time.After(pollInterval):
		}
	}
}

// Release drops the lock. It is safe to call on a nil Lock or twice.
func (l *Lock) Release() error {
	if l == nil || l.f == nil {
		return nil
	}
	f := l.f
	l.f = nil
	unlockErr := unlock(f)
	closeErr := f.Close() // closing also drops the lock if unlock failed
	return errors.Join(unlockErr, closeErr)
}
