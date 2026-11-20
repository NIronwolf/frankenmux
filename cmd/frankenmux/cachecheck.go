// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"fmt"
	"io"
	"os"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cache"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/settings"
)

// cacheDirAllowed is the gate every command passes before it opens the cache:
// the directory (however it was chosen) must not be equal to, inside or around a
// protected media root of settings.json, because the cache writes there. It reads
// the settings and never changes them. Damaged, unreadable or newer settings do
// not stop the command: the roots are unknown, so it only warns and goes on. It
// returns false, after a warning that names what to change, when the directory
// is not clear of a media root; the command then runs without the cache.
//
// Any command that opens the cache must call it with the resolved directory,
// the --cache-dir value it was given and the --config-dir value it was given
// (each empty if none), so the settings read are the ones 'frankenmux settings'
// shows for the same flag.
func cacheDirAllowed(dir, dirFlag, configDirFlag string, stderr io.Writer) bool {
	cfg, err := settings.ResolveDir(configDirFlag)
	if err != nil {
		fmt.Fprintf(stderr, "frankenmux: warning: cannot find the settings (%v), so it is not known whether the cache directory is clear of your media roots; continuing\n", err)
		return true
	}
	warning, err := settings.NewStore(cfg).CheckWritableDir(dir)
	if warning != "" {
		fmt.Fprintf(stderr, "frankenmux: warning: %s; continuing\n", warning)
	}
	if err == nil {
		return true
	}
	var change string
	switch {
	case dirFlag != "":
		change = "change --cache-dir"
	case os.Getenv(cache.EnvDir) != "":
		change = "change " + cache.EnvDir
	default:
		change = "set --cache-dir or " + cache.EnvDir + " to a directory outside every media root"
	}
	fmt.Fprintf(stderr, "frankenmux: warning: the cache is off for this run: %v. To use it, %s, or remove the root with 'frankenmux settings set storage.media_roots ...'\n", err, change)
	return false
}
