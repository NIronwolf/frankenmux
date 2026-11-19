// SPDX-License-Identifier: GPL-3.0-or-later

package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

// EnvDir names the environment variable that overrides the data directory.
const EnvDir = "FRANKENMUX_DATA_DIR"

// appDir is the directory name every store location ends in (ADR 0003).
const appDir = "frankenmux"

// DefaultDir returns the per-user data directory of this OS:
//
//	Linux    $XDG_DATA_HOME/frankenmux, else ~/.local/share/frankenmux
//	Windows  %LOCALAPPDATA%\frankenmux\data
//	macOS    ~/Library/Application Support/frankenmux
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
		return filepath.Join(base, appDir, "data"), nil
	case "darwin":
		if home == "" {
			return "", errors.New("cannot find the home directory")
		}
		return filepath.Join(home, "Library", "Application Support", appDir), nil
	default:
		// The XDG specification says a relative $XDG_DATA_HOME is invalid.
		if x := getenv("XDG_DATA_HOME"); filepath.IsAbs(x) {
			return filepath.Join(x, appDir), nil
		}
		if home == "" {
			return "", errors.New("cannot find the home directory")
		}
		return filepath.Join(home, ".local", "share", appDir), nil
	}
}

// ResolveDir picks the data directory: the flag value if set, else the
// FRANKENMUX_DATA_DIR environment variable, else the OS default. The result is
// absolute.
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
		return "", fmt.Errorf("data directory \"%s\": %w", dir, err)
	}
	return abs, nil
}
