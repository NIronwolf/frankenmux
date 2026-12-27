// SPDX-License-Identifier: GPL-3.0-or-later

//go:build !windows

package reveal

import (
	"context"
	"net/url"
	"os/exec"
	"path/filepath"
	"time"
)

// File opens the folder of a file in the file manager, with the file selected where the file manager
// can do that.
func File(ctx context.Context, path string) error {
	return file(ctx, path, func(ctx context.Context, name string, args ...string) error {
		return exec.CommandContext(ctx, name, args...).Run()
	})
}

func file(ctx context.Context, path string, run func(ctx context.Context, name string, args ...string) error) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	at := (&url.URL{Scheme: "file", Path: path}).String()
	// A comma would begin the next one of the list.
	if run(ctx, "dbus-send", "--session", "--print-reply", "--dest=org.freedesktop.FileManager1", "/org/freedesktop/FileManager1",
		"org.freedesktop.FileManager1.ShowItems", "array:string:"+escapeCommas(at), "string:") == nil {
		return nil
	}
	if run(ctx, "xdg-open", filepath.Dir(path)) == nil {
		return nil
	}
	return ErrMissing
}

func escapeCommas(s string) string {
	out := make([]byte, 0, len(s))
	for i := range len(s) {
		if s[i] == ',' {
			out = append(out, "%2C"...)
		} else {
			out = append(out, s[i])
		}
	}
	return string(out)
}
