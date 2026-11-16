// SPDX-License-Identifier: GPL-3.0-or-later

package cache

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

// EnvDir names the environment variable that overrides the cache directory.
const EnvDir = "FRANKENMUX_CACHE_DIR"

// appDir is the directory name every store location ends in (ADR 0003).
const appDir = "frankenmux"

// DefaultDir returns the per-user cache directory of this OS:
//
//	Linux    $XDG_CACHE_HOME/frankenmux, else ~/.cache/frankenmux
//	Windows  %LOCALAPPDATA%\frankenmux\cache
//	macOS    ~/Library/Caches/frankenmux
func DefaultDir() (string, error) {
	home, _ := os.UserHomeDir()
	return defaultDir(runtime.GOOS, os.Getenv, home)
}

// defaultDir is DefaultDir with its inputs passed in, so each OS's answer can
// be tested on any machine.
func defaultDir(goos string, getenv func(string) string, home string) (string, error) {
	switch goos {
	case "windows":
		base := getenv("LOCALAPPDATA")
		if base == "" {
			return "", errors.New("%LOCALAPPDATA% is not set")
		}
		return filepath.Join(base, appDir, "cache"), nil
	case "darwin":
		if home == "" {
			return "", errors.New("cannot find the home directory")
		}
		return filepath.Join(home, "Library", "Caches", appDir), nil
	default:
		// The XDG specification says a relative $XDG_CACHE_HOME is invalid.
		if x := getenv("XDG_CACHE_HOME"); filepath.IsAbs(x) {
			return filepath.Join(x, appDir), nil
		}
		if home == "" {
			return "", errors.New("cannot find the home directory")
		}
		return filepath.Join(home, ".cache", appDir), nil
	}
}

// ResolveDir picks the cache directory: the flag value if set, else the
// FRANKENMUX_CACHE_DIR environment variable, else the OS default. The result
// is absolute.
func ResolveDir(flagValue string) (string, error) {
	dir := flagValue
	if dir == "" {
		dir = os.Getenv(EnvDir)
	}
	if dir == "" {
		return DefaultDir()
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("cache directory %q: %w", dir, err)
	}
	return abs, nil
}
