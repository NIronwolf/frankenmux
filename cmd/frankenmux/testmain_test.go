// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"fmt"
	"os"
	"testing"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cache"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/settings"
)

// TestMain points the cache and the settings at throwaway directories, so no
// test can read or write the real per-user ones. Tests that care set their own.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "frankenmux-cmd-cache-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	os.Setenv(cache.EnvDir, dir)
	cfg, err := os.MkdirTemp("", "frankenmux-cmd-config-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	os.Setenv(settings.EnvDir, cfg)
	code := m.Run()
	os.RemoveAll(dir)
	os.RemoveAll(cfg)
	os.Exit(code)
}
