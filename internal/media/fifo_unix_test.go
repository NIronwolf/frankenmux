// SPDX-License-Identifier: GPL-3.0-or-later

//go:build unix

package media

import (
	"path/filepath"
	"syscall"
	"testing"
)

// makeFIFO creates a named pipe in dir. Windows has no equivalent on disk.
func makeFIFO(t *testing.T, dir string) (string, bool) {
	t.Helper()
	fifo := filepath.Join(dir, "fifo")
	if err := syscall.Mkfifo(fifo, 0600); err != nil {
		t.Fatal(err)
	}
	return fifo, true
}
