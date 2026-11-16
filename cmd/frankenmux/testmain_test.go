// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"fmt"
	"os"
	"testing"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cache"
)

// TestMain points the cache at a throwaway directory, so no test can read or
// write the real per-user cache. Tests that care set their own.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "frankenmux-cmd-cache-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	os.Setenv(cache.EnvDir, dir)
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}
