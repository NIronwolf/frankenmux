// SPDX-License-Identifier: GPL-3.0-or-later

// Package opening is about the files the player is given: the videos in a folder, files
// that a desktop hands over one process at a time, and the "Open with" menu of Windows.
// The media files themselves are never touched.
package opening

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Extensions are those of the videos that are taken from a folder, and that Windows
// offers the program for. packaging/frankenmux.desktop has the same as MIME types.
var Extensions = []string{".avi", ".m2ts", ".m2v", ".m4v", ".mkv", ".mov", ".mp4", ".mpeg", ".mpg", ".mts", ".ts", ".vob", ".webm", ".wmv"}

// Expand puts in place of each folder the videos in it, by name, without looking into
// folders in it. Everything else stays as it is.
func Expand(paths []string) []string {
	var out []string
	for _, p := range paths {
		if s, err := os.Stat(p); err != nil || !s.IsDir() {
			out = append(out, p)
			continue
		}
		entries, _ := os.ReadDir(p) // Sorted. What could be read of it is used.
		for _, e := range entries {
			name := e.Name()
			if !e.IsDir() && !strings.HasPrefix(name, ".") && slices.Contains(Extensions, strings.ToLower(filepath.Ext(name))) {
				out = append(out, filepath.Join(p, name))
			}
		}
	}
	return out
}
