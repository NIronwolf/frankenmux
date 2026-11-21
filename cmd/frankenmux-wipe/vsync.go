// SPDX-License-Identifier: GPL-3.0-or-later
package main

import (
	"fmt"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/render"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/settings"
	"io"
)

// vsyncKey is the settings key behind --vsync.
const vsyncKey = "comparison.vsync"

// resolveVSync picks the swap interval mode for this run and says where it came
// from, for the startup "vsync:" line:
//
//   - "flag": --vsync was given (flagSet), even if it names the same mode as the
//     setting. An invalid flag value is an error. The settings file is not read.
//   - "setting": comparison.vsync is set in settings.json.
//   - "default": nothing chose a mode, so auto.
//
// Reading settings never stops the app. A file that cannot be read, is from a
// newer release, or holds an invalid comparison.vsync runs on auto, and one line
// to warn names the problem; nothing is written or moved (settings.Store.Load).
func resolveVSync(flagValue string, flagSet bool, configDirFlag string, warn io.Writer) (mode, source string, err error) {
	if flagSet {
		if err := render.ValidateVSync(flagValue); err != nil {
			return "", "", err
		}
		if flagValue == "" {
			flagValue = settings.VSyncAuto
		}
		return flagValue, "flag", nil
	}
	dir, err := settings.ResolveDir(configDirFlag)
	if err != nil {
		fmt.Fprintf(warn, "settings: %v; vsync uses %s\n", err, settings.VSyncAuto)
		return settings.VSyncAuto, "default", nil
	}
	res := settings.NewStore(dir).Load()
	switch res.State {
	case settings.StateMissing:
		return settings.VSyncAuto, "default", nil
	case settings.StateNewer:
		fmt.Fprintf(warn, "settings: %s is from a newer frankenmux and is not read; vsync uses %s\n", res.Path, settings.VSyncAuto)
		return settings.VSyncAuto, "default", nil
	case settings.StateInvalid:
		why := ""
		for _, p := range res.Problems {
			why += ": " + p.Error()
		}
		fmt.Fprintf(warn, "settings: %s cannot be read%s; vsync uses %s\n", res.Path, why, settings.VSyncAuto)
		return settings.VSyncAuto, "default", nil
	}
	for _, p := range res.Problems {
		if p.Key == vsyncKey {
			fmt.Fprintf(warn, "settings: %s; vsync uses %s (fix it with: frankenmux settings set %s MODE)\n", p, settings.VSyncAuto, vsyncKey)
		}
	}
	s := res.Settings
	if !s.IsExplicit(vsyncKey) {
		return settings.VSyncAuto, "default", nil
	}
	return s.Comparison.VSync, "setting", nil
}
