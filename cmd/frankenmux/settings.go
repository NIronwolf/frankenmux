// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/settings"
)

const settingsUsage = `usage: frankenmux settings path        [--config-dir DIR]
       frankenmux settings show        [--config-dir DIR] [--json]
       frankenmux settings get         [--config-dir DIR] [--json] KEY
       frankenmux settings set         [--config-dir DIR] KEY VALUE
       frankenmux settings reset       [--config-dir DIR] [GROUP|KEY]
       frankenmux settings validate    [--config-dir DIR]

Show and change settings.json. Options go before KEY and VALUE.

The file is in the per-user config directory (Linux: $XDG_CONFIG_HOME or
~/.config; Windows: %LOCALAPPDATA%\frankenmux\config; macOS: ~/Library/
Application Support; each in a frankenmux directory). Override it with
--config-dir or the FRANKENMUX_CONFIG_DIR environment variable. 'path' prints
the file's path.

Keys are GROUP.NAME, for example preservation.subtitle_languages. 'show' lists
every key with its value, whether it is the default, and what it does; groups
are preservation, comparison, storage and output. 'get' prints one value: true
or false, text, or a comma-separated list. With --json, show and get print JSON.

'set' checks the value and names the key if it is wrong. For a list, VALUE is
comma-separated ("eng,fre"), or a JSON array of strings for paths that contain
commas; an empty VALUE is an empty list or, for a path, the OS default. Language
lists take ISO 639-2 codes and also accept 2-letter codes and English names
("en", "English" and "eng" all become eng), plus the words "original" (the
film's original language) and "any". A track whose language is missing or und is
never matched by a language rule; it is held for review.

'reset' with no argument puts every key back to its default. With a group or a
key it resets just those. Reset removes the keys from the file, so a later
release's better default reaches you.

Every change is written under a lock, keeps the previous file as settings.json.bak,
and keeps keys this version does not know. No file stops the program, and
reading (show, get, validate, path) never changes the file.

A file that is readable but has invalid values (an unknown language, text where
a true/false is wanted, a number inside a language list, a staging directory
inside a media root, a media root that cannot be reached) is never moved or
reset. Every valid key is used; only the invalid keys fall back to their
defaults, and each is named. In storage.media_roots only the entries that are
not usable are left out; the others stay in use. A media root that is left out
still keeps staging and the cache away from its location, so fix it first. To
fix a key, run 'set KEY VALUE' or 'reset KEY' (for example 'reset
storage.media_roots' drops a media root that is gone). A 'set' or 'reset' of
some other key writes the invalid value back exactly as it was and warns, so
nothing you typed is lost.

A media root is never given up to make room for a default. If the OS default
staging or cache directory is inside, equal to or around a media root, that
directory is reported as NOT USABLE (show, get, load warnings) until you set
storage.staging_dir or storage.cache_dir to a directory outside every media
root; everything else keeps working, and 'set' or 'reset' of other keys is not
blocked. 'probe', 'recommend', 'pair show', 'pair open' and 'queue probe' also leave their cache
off, with a warning, if the directory they would use (--cache-dir, FRANKENMUX_CACHE_DIR or the default) is inside, equal to
or around a media root.

A file that cannot be decoded at all (not valid JSON, not an object, no usable
schema, or a group that is not an object) runs on the defaults, and 'set' or
'reset' keeps it as settings.json.broken-<time> and writes a new one. A file
that cannot be opened is reported and left where it is. A file written by a
newer frankenmux (schema too high) is read-only: nothing is moved or rewritten.
'validate' exits 1 for any of these.

Preservation preferences carry a revision number and a content hash; both are
shown, and are recorded with decisions.
`

func settingsCommand(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, settingsUsage)
		return 2
	}
	sub, args := args[0], args[1:]
	switch sub {
	case "-h", "-help", "--help", "help":
		fmt.Fprint(stderr, settingsUsage)
		return 0
	case "path", "show", "get", "set", "reset", "validate":
	default:
		fmt.Fprintf(stderr, "frankenmux: settings: unknown command %q\n", sub)
		fmt.Fprint(stderr, settingsUsage)
		return 2
	}
	fs := flag.NewFlagSet("settings "+sub, flag.ContinueOnError)
	fs.SetOutput(stderr)
	var dirFlag string
	var asJSON bool
	fs.StringVar(&dirFlag, "config-dir", "", "config directory (default: the OS per-user config directory; env FRANKENMUX_CONFIG_DIR)")
	if sub == "show" || sub == "get" {
		fs.BoolVar(&asJSON, "json", false, "print JSON")
	}
	fs.Usage = func() { fmt.Fprint(stderr, settingsUsage); fs.PrintDefaults() }
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	want := map[string][2]int{"path": {0, 0}, "show": {0, 0}, "get": {1, 1}, "set": {2, 2}, "reset": {0, 1}, "validate": {0, 0}}[sub]
	if fs.NArg() < want[0] || fs.NArg() > want[1] {
		fs.Usage()
		return 2
	}
	dir, err := settings.ResolveDir(dirFlag)
	if err != nil {
		fmt.Fprintf(stderr, "frankenmux: settings: %v\n", err)
		return 1
	}
	st := settings.NewStore(dir)
	switch sub {
	case "path":
		fmt.Fprintln(stdout, st.Path())
		return 0
	case "show":
		return settingsShow(st, asJSON, stdout, stderr)
	case "get":
		return settingsGet(st, fs.Arg(0), asJSON, stdout, stderr)
	case "set":
		return settingsSet(ctx, st, fs.Arg(0), fs.Arg(1), stdout, stderr)
	case "reset":
		return settingsReset(ctx, st, fs.Arg(0), stdout, stderr)
	default:
		return settingsValidate(st, stdout, stderr)
	}
}

// warnLoad tells the user, on stderr, that the settings in use are not the file's.
func warnLoad(stderr io.Writer, res settings.LoadResult) {
	switch res.State {
	case settings.StatePartial:
		fmt.Fprintf(stderr, "frankenmux: warning: %s has invalid values, or a default directory that overlaps a media root and cannot be used; using the defaults for the invalid keys only (in storage.media_roots, only the entries named are left out), every other key is as in the file. The file is not changed or moved. To fix a key: frankenmux settings set KEY VALUE, or frankenmux settings reset KEY:\n", res.Path)
		for _, p := range res.Problems {
			fmt.Fprintf(stderr, "  %s\n", p.Error())
		}
	case settings.StateInvalid:
		if res.ContentDamaged() {
			fmt.Fprintf(stderr, "frankenmux: warning: %s cannot be read as settings; using the defaults. Reading does not change the file; 'set' or 'reset' keeps it as settings.json.broken-<time> and writes a new one:\n", res.Path)
		} else {
			fmt.Fprintf(stderr, "frankenmux: warning: %s cannot be fully checked; using the defaults. The file is not changed or moved:\n", res.Path)
		}
		for _, p := range res.Problems {
			fmt.Fprintf(stderr, "  %s\n", p.Error())
		}
	case settings.StateNewer:
		fmt.Fprintf(stderr, "frankenmux: warning: %s\n", (&settings.ReadOnlyError{Path: res.Path, FileSchema: res.FileSchema}).Error())
	}
}

// display renders a value for people. Text that came from the file (paths) is
// quoted, so escape sequences in it cannot reach the terminal.
func display(k *settings.Key, v any) string {
	switch k.Kind {
	case settings.KindPath:
		if s := v.(string); s != "" {
			return strconv.Quote(s)
		}
		return "(OS default)"
	case settings.KindPaths:
		l := v.([]string)
		if len(l) == 0 {
			return "(none)"
		}
		q := make([]string, len(l))
		for i, p := range l {
			q[i] = strconv.Quote(p)
		}
		return strings.Join(q, ", ")
	case settings.KindLanguages:
		if l := v.([]string); len(l) == 0 {
			return "(none)"
		}
	}
	return settings.FormatValue(v)
}

// effective is the path a path key really means, for show. ok is false for a
// key that is not a directory; err says why the directory cannot be used (for
// example a default inside a media root).
func effective(s *settings.Settings, k *settings.Key) (p string, ok bool, err error) {
	switch k.ID {
	case "storage.staging_dir":
		p, err = s.StagingDir()
	case "storage.cache_dir":
		p, err = s.CacheDir()
	default:
		return "", false, nil
	}
	return p, true, err
}

type keyJSON struct {
	Key       string   `json:"key"`
	Group     string   `json:"group"`
	Name      string   `json:"name"`
	Kind      string   `json:"kind"`
	Allowed   []string `json:"allowed_values,omitempty"`
	Value     any      `json:"value"`
	Default   any      `json:"default"`
	IsDefault bool     `json:"is_default"`
	Explicit  bool     `json:"in_file"`
	// Invalid is why the file's value for this key is not in use; the default is.
	Invalid   string `json:"invalid_in_file,omitempty"`
	Effective string `json:"effective_path,omitempty"`
	// Unusable is why the effective directory cannot be written to: it is the OS
	// default and overlaps a media root. Set the key to a safe directory.
	Unusable string `json:"unusable,omitempty"`
	Help     string `json:"help"`
}

func describe(s *settings.Settings, k *settings.Key) keyJSON {
	v, _ := s.Value(k.ID)
	e, _, _ := effective(s, k)
	var unusable string
	if _, ok, err := effective(s, k); ok && err != nil {
		unusable = err.Error()
	}
	var invalid string
	for _, p := range s.Invalid() {
		if p.Key == k.ID {
			invalid = p.Message
		}
	}
	return keyJSON{Invalid: invalid, Unusable: unusable, Key: k.ID, Group: k.Group, Name: k.Name, Kind: string(k.Kind), Allowed: k.Values,
		Value: v, Default: k.Default(), IsDefault: s.IsDefault(k.ID), Explicit: s.IsExplicit(k.ID), Effective: e, Help: k.Help}
}

func printJSON(stdout, stderr io.Writer, v any) int {
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		fmt.Fprintf(stderr, "frankenmux: write output: %v\n", err)
		return 1
	}
	return 0
}

func settingsShow(st settings.Store, asJSON bool, stdout, stderr io.Writer) int {
	res := st.Load()
	warnLoad(stderr, res)
	s := res.Settings
	if asJSON {
		out := struct {
			Path        string                      `json:"path"`
			State       settings.State              `json:"state"`
			Schema      int                         `json:"schema"`
			FileSchema  int                         `json:"file_schema,omitempty"`
			Preferences settings.PreferencesVersion `json:"preferences"`
			Problems    []settings.Problem          `json:"problems,omitempty"`
			Notes       []string                    `json:"notes,omitempty"`
			Settings    []keyJSON                   `json:"settings"`
		}{Path: res.Path, State: res.State, Schema: settings.Schema, FileSchema: res.FileSchema,
			Preferences: s.Preferences(), Problems: res.Problems, Notes: res.Notes}
		for _, k := range settings.Keys() {
			out.Settings = append(out.Settings, describe(s, k))
		}
		return printJSON(stdout, stderr, out)
	}
	state := map[settings.State]string{
		settings.StateOK:      "",
		settings.StateMissing: "  (no file yet; the defaults are in use)",
		settings.StateInvalid: "  (NOT VALID; the defaults are in use, the file is untouched)",
		settings.StatePartial: "  (some values are invalid; the defaults are in use for those keys only, the file is untouched)",
		settings.StateNewer:   "  (newer schema; read-only, the defaults are in use)",
	}[res.State]
	fmt.Fprintf(stdout, "file         %s%s\n", strconv.Quote(res.Path), state)
	fmt.Fprintf(stdout, "schema       %d\n", settings.Schema)
	pv := s.Preferences()
	fmt.Fprintf(stdout, "preferences  revision %d, hash %s\n", pv.Revision, pv.Hash)
	for _, n := range res.Notes {
		fmt.Fprintf(stdout, "note         %s\n", n)
	}
	for _, g := range settings.Groups {
		fmt.Fprintf(stdout, "\n[%s]\n", g)
		ks := settings.KeysIn(g)
		if len(ks) == 0 {
			fmt.Fprintln(stdout, "  (no settings yet)")
		}
		for _, k := range ks {
			v, _ := s.Value(k.ID)
			mark := "default"
			if !s.IsDefault(k.ID) {
				mark = "changed; default " + display(k, k.Default())
			}
			if s.IsInvalid(k.ID) {
				mark = "INVALID in the file, default in use"
				if !s.IsDefault(k.ID) {
					mark = "some entries INVALID in the file and left out; the others are in use"
				}
			}
			line := fmt.Sprintf("  %s = %s  (%s)", k.Name, display(k, v), mark)
			if e, ok, err := effective(s, k); ok && k.Kind == settings.KindPath {
				if err != nil {
					line += fmt.Sprintf("\n      NOT USABLE: %s", strconv.Quote(err.Error()))
				} else {
					line += fmt.Sprintf("\n      in use: %s", strconv.Quote(e))
				}
			}
			fmt.Fprintln(stdout, line)
			for _, l := range wrap(k.Help, 74) {
				fmt.Fprintf(stdout, "      %s\n", l)
			}
		}
	}
	return 0
}

// wrap breaks text into lines of at most width characters at spaces.
func wrap(text string, width int) []string {
	var lines []string
	line := ""
	for _, w := range strings.Fields(text) {
		if line != "" && len(line)+1+len(w) > width {
			lines = append(lines, line)
			line = ""
		}
		if line != "" {
			line += " "
		}
		line += w
	}
	if line != "" {
		lines = append(lines, line)
	}
	return lines
}

func settingsGet(st settings.Store, id string, asJSON bool, stdout, stderr io.Writer) int {
	k, ok := settings.LookupKey(id)
	if !ok {
		fmt.Fprintf(stderr, "frankenmux: settings: %v\n", settings.CheckText(id, ""))
		return 1
	}
	res := st.Load()
	warnLoad(stderr, res)
	if asJSON {
		return printJSON(stdout, stderr, describe(res.Settings, k))
	}
	v, _ := res.Settings.Value(id)
	if e, ok, err := effective(res.Settings, k); ok && v.(string) == "" {
		if err != nil {
			fmt.Fprintf(stderr, "frankenmux: settings: %v\n", err)
			return 1
		}
		v = e
	}
	fmt.Fprintln(stdout, settings.FormatValue(v))
	return 0
}

func settingsSet(ctx context.Context, st settings.Store, id, text string, stdout, stderr io.Writer) int {
	// A typo is rejected before anything is created or locked.
	if err := settings.CheckText(id, text); err != nil {
		fmt.Fprintf(stderr, "frankenmux: settings: %v\n", err)
		return 1
	}
	k, _ := settings.LookupKey(id)
	info, err := st.Modify(ctx, func(s *settings.Settings) error { return s.Set(id, text) })
	if err != nil {
		fmt.Fprintf(stderr, "frankenmux: settings: %v\n", err)
		return 1
	}
	v, _ := info.Settings.Value(id)
	reportMoved(stdout, info)
	fmt.Fprintf(stdout, "%s = %s\n", id, display(k, v))
	reportSave(stdout, info)
	reportKept(stderr, st, info)
	return 0
}

// reportKept warns about invalid values a write left in the file as they were.
func reportKept(stderr io.Writer, st settings.Store, info settings.SaveInfo) {
	reportUnusable(stderr, info.Unusable)
	if len(info.Kept) == 0 {
		return
	}
	fmt.Fprintf(stderr, "frankenmux: warning: %s still holds invalid values; they were kept exactly as they were and are not in use (the defaults are; in storage.media_roots only the entries named are left out). To fix a key: frankenmux settings set KEY VALUE, or frankenmux settings reset KEY:\n", st.Path())
	for _, p := range info.Kept {
		fmt.Fprintf(stderr, "  %s\n", p.Error())
	}
}

// reportUnusable warns that a staging or cache directory at the OS default
// cannot be used: it overlaps a media root, which stays protected.
func reportUnusable(stderr io.Writer, ps []settings.Problem) {
	if len(ps) == 0 {
		return
	}
	fmt.Fprintln(stderr, "frankenmux: warning: a default directory overlaps a media root, so it cannot be used (the media root stays protected). Set the key to a directory outside every media root, with frankenmux settings set KEY DIR:")
	for _, p := range ps {
		fmt.Fprintf(stderr, "  %s\n", p.Error())
	}
}

// reportMoved says where a damaged file was kept, when a write had to move it.
func reportMoved(stdout io.Writer, info settings.SaveInfo) {
	if info.MovedTo != "" {
		fmt.Fprintf(stdout, "the damaged settings file was kept as %s and a new settings file was written\n", strconv.Quote(info.MovedTo))
	}
}

func reportSave(stdout io.Writer, info settings.SaveInfo) {
	if !info.Wrote {
		fmt.Fprintln(stdout, "unchanged; the file was not rewritten")
	}
	if info.MovedTo != "" {
		fmt.Fprintf(stdout, "preferences revision %d, hash %s\n", info.After.Revision, info.After.Hash)
	} else if info.After != info.Before {
		fmt.Fprintf(stdout, "preferences revision %d (was %d), hash %s\n", info.After.Revision, info.Before.Revision, info.After.Hash)
	}
}

func settingsReset(ctx context.Context, st settings.Store, target string, stdout, stderr io.Writer) int {
	var was []string
	info, err := st.Modify(ctx, func(s *settings.Settings) error {
		// Note which keys the file set before Reset removes them.
		for _, k := range settings.Keys() {
			if (s.IsExplicit(k.ID) || s.IsInvalid(k.ID)) && (target == "" || target == k.Group || target == k.ID) {
				was = append(was, k.ID)
			}
		}
		_, err := s.Reset(target)
		return err
	})
	if err != nil {
		fmt.Fprintf(stderr, "frankenmux: settings: %v\n", err)
		return 1
	}
	switch {
	case info.MovedTo != "":
		reportMoved(stdout, info)
		fmt.Fprintf(stdout, "%s is at its defaults\n", orAll(target))
	case len(was) == 0:
		fmt.Fprintf(stdout, "nothing to reset: %s is already at its defaults\n", orAll(target))
	default:
		fmt.Fprintf(stdout, "reset to the defaults: %s\n", strings.Join(was, ", "))
	}
	reportSave(stdout, info)
	reportKept(stderr, st, info)
	return 0
}

func orAll(target string) string {
	if target == "" {
		return "settings"
	}
	return target
}

func settingsValidate(st settings.Store, stdout, stderr io.Writer) int {
	res := st.Load()
	switch res.State {
	case settings.StateMissing:
		fmt.Fprintf(stdout, "%s: no settings file; the defaults are in use\n", res.Path)
		return 0
	case settings.StateOK:
		fmt.Fprintf(stdout, "%s: ok (schema %d, preferences revision %d)\n", res.Path, settings.Schema, res.Settings.PreferencesRevision())
		for _, n := range res.Notes {
			fmt.Fprintf(stdout, "note: %s\n", n)
		}
		return 0
	case settings.StateNewer:
		fmt.Fprintln(stderr, (&settings.ReadOnlyError{Path: res.Path, FileSchema: res.FileSchema}).Error())
		return 1
	}
	if res.State == settings.StatePartial {
		fmt.Fprintf(stderr, "%s: some values are invalid; the defaults are in use for those keys only (in storage.media_roots, only the entries named are left out), every other key is as in the file:\n", res.Path)
	} else {
		fmt.Fprintf(stderr, "%s: not valid:\n", res.Path)
	}
	for _, p := range res.Problems {
		fmt.Fprintf(stderr, "  %s\n", p.Error())
	}
	return 1
}
