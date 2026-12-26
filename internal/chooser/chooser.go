// SPDX-License-Identifier: GPL-3.0-or-later

// Package chooser opens the system's own choosers for a folder and for files: the native
// ones on Windows, and on Linux those of the zenity program. They only give paths;
// nothing is written.
package chooser

import (
	"context"
	"errors"
	"os/exec"

	"github.com/ncruces/zenity"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/opening"
)

// ErrMissing says that this system has no chooser to open.
var ErrMissing = errors.New("the system's chooser needs the program zenity, which is not installed")

// Folder lets the person choose a folder, beginning in from. It returns when they have,
// with "" if they chose none, or when ctx ends, which closes the chooser. window is the
// handle of ours on Windows, else 0.
func Folder(ctx context.Context, window uintptr, from string) (string, error) {
	o := options(ctx, window, "Choose a folder")
	if from != "" {
		o = append(o, zenity.Filename(from))
	}
	path, err := zenity.SelectFile(append(o, zenity.Directory())...)
	return path, reason(err)
}

// Files lets the person choose one or more videos. It returns none if they chose none.
func Files(ctx context.Context, window uintptr) ([]string, error) {
	paths, err := zenity.SelectFileMultiple(append(options(ctx, window, "Open files"), filters())...)
	return paths, reason(err)
}

func filters() zenity.FileFilters {
	videos := zenity.FileFilter{Name: "Videos", CaseFold: true}
	for _, e := range opening.Extensions {
		videos.Patterns = append(videos.Patterns, "*"+e)
	}
	return zenity.FileFilters{videos, {Name: "All files", Patterns: []string{"*"}}}
}

func options(ctx context.Context, window uintptr, title string) []zenity.Option {
	o := []zenity.Option{zenity.Context(ctx), zenity.Title(title)}
	if window != 0 {
		o = append(o, zenity.Attach(window))
	}
	return o
}

func reason(err error) error {
	switch {
	case errors.Is(err, zenity.ErrCanceled):
		return nil
	case errors.Is(err, exec.ErrNotFound):
		return ErrMissing
	}
	if e := (*exec.ExitError)(nil); errors.As(err, &e) {
		return errors.New("the system's chooser failed") // Its own words are a log.
	}
	return err
}
