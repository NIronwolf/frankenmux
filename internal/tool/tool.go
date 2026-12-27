// SPDX-License-Identifier: GPL-3.0-or-later

// Package tool starts ffmpeg and ffprobe.
package tool

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

// Command is exec.CommandContext for a program that Find looks up. On Windows the program gets
// no console window.
func Command(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, Find(name), args...)
	hideConsole(cmd)
	return cmd
}

// Find gives the file called name next to this program, or else name as it is, for the PATH.
func Find(name string) string {
	exe, err := os.Executable()
	if err != nil {
		return name
	}
	return find(filepath.Dir(exe), name)
}

func find(dir, name string) string {
	if filepath.Base(name) != name { // A path already.
		return name
	}
	file := filepath.Join(dir, name)
	if runtime.GOOS == "windows" {
		file += ".exe"
	}
	if st, err := os.Stat(file); err != nil || !st.Mode().IsRegular() {
		return name
	}
	return file
}
