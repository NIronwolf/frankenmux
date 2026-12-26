// SPDX-License-Identifier: GPL-3.0-or-later

package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Kind is the type of a key's value.
type Kind string

const (
	KindBool      Kind = "bool"      // true or false
	KindEnum      Kind = "enum"      // one of Key.Values
	KindLanguages Kind = "languages" // a list of language codes and tokens
	KindPath      Kind = "path"      // one absolute path; empty means the OS default
	KindPaths     Kind = "paths"     // a list of absolute paths
)

// Groups lists the schema's groups in file and display order.
var Groups = []string{"preservation", "comparison", "storage", "output"}

// Key describes one setting: where it lives, its type, its default and a
// one-line explanation. The validator is part of the key: every value, from
// the file, from Set or from the CLI, goes through it.
type Key struct {
	ID     string   // "group.name", the form the CLI takes
	Group  string   // one of Groups
	Name   string   // the key's name inside its group object
	Kind   Kind     //
	Values []string // allowed values of an enum
	Help   string   // one-line explanation

	def  any                    // bool, string or []string
	ptr  func(*Settings) any    // pointer to the field: *bool, *string or *[]string
	norm func(any) (any, error) // validator and normalizer; the argument is bool, string, []string or []any
}

// Default returns the key's default value: a bool, string or []string.
func (k *Key) Default() any { return cloneValue(k.def) }

func (k *Key) get(s *Settings) any {
	switch p := k.ptr(s).(type) {
	case *bool:
		return *p
	case *string:
		return *p
	case *[]string:
		return nonNil(*p)
	}
	panic("settings: key " + k.ID + " has an unsupported field type")
}

func (k *Key) put(s *Settings, v any) {
	switch p := k.ptr(s).(type) {
	case *bool:
		*p = v.(bool)
	case *string:
		*p = v.(string)
	case *[]string:
		*p = nonNil(v.([]string))
	}
}

func cloneValue(v any) any {
	if l, ok := v.([]string); ok {
		return nonNil(l)
	}
	return v
}

func equalValue(a, b any) bool {
	if x, ok := a.([]string); ok {
		y, ok := b.([]string)
		return ok && slices.Equal(x, y)
	}
	return a == b
}

// FormatValue renders a value the way the CLI prints and accepts it: true or
// false, the string itself, or a comma-separated list.
func FormatValue(v any) string {
	switch x := v.(type) {
	case []string:
		return strings.Join(x, ",")
	case bool:
		if x {
			return "true"
		}
		return "false"
	case string:
		return x
	}
	return fmt.Sprint(v)
}

var keys = buildKeys()

// Keys returns every key in file and display order.
func Keys() []*Key { return keys }

// LookupKey finds a key by its ID ("preservation.subtitle_languages").
func LookupKey(id string) (*Key, bool) {
	for _, k := range keys {
		if k.ID == id {
			return k, true
		}
	}
	return nil, false
}

// KeysIn returns the keys of one group.
func KeysIn(group string) []*Key {
	var out []*Key
	for _, k := range keys {
		if k.Group == group {
			out = append(out, k)
		}
	}
	return out
}

// Value returns the current value of a key: a bool, string or []string.
func (s *Settings) Value(id string) (any, error) {
	k, ok := LookupKey(id)
	if !ok {
		return nil, unknownKeyError(id)
	}
	return k.get(s), nil
}

// IsDefault reports whether the key's current value equals its default. A key
// the user set to the default value counts as default here, though it is
// still written in the file (see IsExplicit).
func (s *Settings) IsDefault(id string) bool {
	k, ok := LookupKey(id)
	return ok && equalValue(k.get(s), k.def)
}

// IsExplicit reports whether the key is set in the file, whatever its value.
func (s *Settings) IsExplicit(id string) bool { return s.explicit[id] }

func unknownKeyError(id string) error {
	ids := make([]string, len(keys))
	for i, k := range keys {
		ids[i] = k.ID
	}
	return fmt.Errorf("unknown settings key %q; keys: %s", id, strings.Join(ids, ", "))
}

// SetValue sets a key to a bool, string, []string or []any (of strings),
// validates and normalizes it, and checks the cross-key rules. On any error
// the settings are unchanged and the error names the key.
func (s *Settings) SetValue(id string, v any) error {
	k, ok := LookupKey(id)
	if !ok {
		return unknownKeyError(id)
	}
	nv, err := k.norm(v)
	if err != nil {
		return keyError(id, err)
	}
	c := s.clone()
	k.put(c, nv)
	c.explicit[id] = true
	delete(c.invalid, id) // the new value replaces what the file held
	if ps := c.crossBlocking(s); len(ps) > 0 {
		return ps[0]
	}
	*s = *c
	return nil
}

// Set sets a key from its text form, as the CLI gives it: true or false for a
// bool, the plain text for an enum or path, and for a list either
// comma-separated values ("eng,fre") or a JSON array of strings (for paths that
// contain commas). An empty text is an empty list or, for a path, the OS
// default.
func (s *Settings) Set(id, text string) error {
	k, ok := LookupKey(id)
	if !ok {
		return unknownKeyError(id)
	}
	v, err := parseText(k, text)
	if err != nil {
		return keyError(id, err)
	}
	return s.SetValue(id, v)
}

// CheckText validates the text form of a value for a key on its own, without
// the rules that need the other keys, and without changing anything. A caller
// can use it to reject a typo before taking the lock; Set still runs every rule.
func CheckText(id, text string) error {
	k, ok := LookupKey(id)
	if !ok {
		return unknownKeyError(id)
	}
	v, err := parseText(k, text)
	if err == nil {
		_, err = k.norm(v)
	}
	if err != nil {
		return keyError(id, err)
	}
	return nil
}

// parseText turns CLI text into the loosely typed value norm accepts.
func parseText(k *Key, text string) (any, error) {
	switch k.Kind {
	case KindBool:
		switch strings.ToLower(strings.TrimSpace(text)) {
		case "true":
			return true, nil
		case "false":
			return false, nil
		}
		return nil, fmt.Errorf("want true or false, not %q", text)
	case KindEnum:
		return strings.TrimSpace(text), nil
	case KindPath:
		return text, nil
	default: // list kinds
		t := strings.TrimSpace(text)
		if strings.HasPrefix(t, "[") {
			var items []string
			if err := json.Unmarshal([]byte(t), &items); err != nil {
				return nil, fmt.Errorf("want a JSON array of strings: %v", err)
			}
			return items, nil
		}
		if t == "" {
			return []string{}, nil
		}
		items := strings.Split(text, ",")
		for _, it := range items {
			if strings.TrimSpace(it) == "" {
				return nil, errors.New("empty entry in the comma-separated list")
			}
		}
		return items, nil
	}
}

// Reset returns keys to their defaults and removes them from the file. target
// is "" for everything, a group name, or a key ID. It returns the IDs reset.
func (s *Settings) Reset(target string) ([]string, error) {
	var ks []*Key
	switch {
	case target == "":
		ks = keys
	case slices.Contains(Groups, target):
		ks = KeysIn(target)
	default:
		k, ok := LookupKey(target)
		if !ok {
			return nil, fmt.Errorf("unknown settings group or key %q; groups: %s", target, strings.Join(Groups, ", "))
		}
		ks = []*Key{k}
	}
	c := s.clone()
	var ids []string
	for _, k := range ks {
		k.put(c, k.def)
		delete(c.explicit, k.ID)
		delete(c.invalid, k.ID)
		ids = append(ids, k.ID)
	}
	if ps := c.crossBlocking(s); len(ps) > 0 {
		return nil, ps[0] // reaching defaults cannot conflict with other defaults, but a kept key can
	}
	*s = *c
	return ids, nil
}

func keyError(id string, err error) Problem { return Problem{Key: id, Message: err.Error()} }

// --- validators ---

// A value of the wrong JSON type for its key (a string where a list is wanted)
// is an invalid value like any other: the key alone falls back to its default,
// the file's text is kept, and set or reset KEY fixes it.

func toBool(v any) (bool, error) {
	b, ok := v.(bool)
	if !ok {
		return false, errors.New("want true or false")
	}
	return b, nil
}

func toString(v any) (string, error) {
	s, ok := v.(string)
	if !ok {
		return "", errors.New("want a string")
	}
	return s, nil
}

func toStrings(v any) ([]string, error) {
	switch x := v.(type) {
	case []string:
		return x, nil
	case []any:
		out := make([]string, len(x))
		for i, e := range x {
			s, ok := e.(string)
			if !ok {
				return nil, errors.New("want a list of strings")
			}
			out[i] = s
		}
		return out, nil
	}
	return nil, errors.New("want a list of strings")
}

// --- key constructors ---

func boolKey(group, name string, def bool, help string, ptr func(*Settings) *bool) *Key {
	return &Key{ID: group + "." + name, Group: group, Name: name, Kind: KindBool, Help: help, def: def,
		ptr:  func(s *Settings) any { return ptr(s) },
		norm: func(v any) (any, error) { return toBool(v) }}
}

func enumKey(group, name string, def string, values []string, help string, ptr func(*Settings) *string) *Key {
	return &Key{ID: group + "." + name, Group: group, Name: name, Kind: KindEnum, Values: values, Help: help, def: def,
		ptr: func(s *Settings) any { return ptr(s) },
		norm: func(v any) (any, error) {
			str, err := toString(v)
			if err != nil {
				return nil, err
			}
			if !slices.Contains(values, str) {
				return nil, fmt.Errorf("%q is not one of: %s", str, strings.Join(values, ", "))
			}
			return str, nil
		}}
}

func langKey(group, name string, def []string, min int, help string, ptr func(*Settings) *[]string) *Key {
	return &Key{ID: group + "." + name, Group: group, Name: name, Kind: KindLanguages, Help: help, def: def,
		ptr: func(s *Settings) any { return ptr(s) },
		norm: func(v any) (any, error) {
			items, err := toStrings(v)
			if err != nil {
				return nil, err
			}
			return normalizeLanguageList(items, min)
		}}
}

func pathKey(group, name string, help string, ptr func(*Settings) *string) *Key {
	return &Key{ID: group + "." + name, Group: group, Name: name, Kind: KindPath, Help: help, def: "",
		ptr: func(s *Settings) any { return ptr(s) },
		norm: func(v any) (any, error) {
			str, err := toString(v)
			if err != nil {
				return nil, err
			}
			return normalizePath(str, true)
		}}
}

func pathsKey(group, name string, help string, ptr func(*Settings) *[]string) *Key {
	return &Key{ID: group + "." + name, Group: group, Name: name, Kind: KindPaths, Help: help, def: []string{},
		ptr: func(s *Settings) any { return ptr(s) },
		norm: func(v any) (any, error) {
			items, err := toStrings(v)
			if err != nil {
				return nil, err
			}
			out := make([]string, 0, len(items))
			for _, it := range items {
				p, err := normalizePath(it, false)
				if err != nil {
					return nil, err
				}
				if !slices.Contains(out, p) {
					out = append(out, p)
				}
			}
			return out, nil
		}}
}

const langRuleHelp = ` Values: ISO 639-2 language codes ("eng"; 2-letter codes and English names such as "en" or "English" are accepted and converted), the token "original" (the film's original language) and "any".`

const unknownLangHelp = ` A track whose language is missing or "und" is never matched by a language rule: it is handled by preservation.unknown_language_tracks.`

func buildKeys() []*Key {
	d := DefaultPreservation()
	return []*Key{
		langKey("preservation", "main_audio_languages", d.MainAudioLanguages, 1,
			"Languages of the main audio to keep. Default: English and the film's original language."+langRuleHelp+unknownLangHelp,
			func(s *Settings) *[]string { return &s.Preservation.MainAudioLanguages }),
		langKey("preservation", "lossless_audio_languages", d.LosslessAudioLanguages, 0,
			"Languages in which a lossless audio track is kept when a source has one. Default: English. Empty keeps none."+langRuleHelp,
			func(s *Settings) *[]string { return &s.Preservation.LosslessAudioLanguages }),
		boolKey("preservation", "propose_lossless_merge", d.ProposeLosslessMerge,
			"Propose adding a lossless audio track from one source to another source's video where that is practical. Default: true.",
			func(s *Settings) *bool { return &s.Preservation.ProposeLosslessMerge }),
		langKey("preservation", "commentary_languages", d.CommentaryLanguages, 0,
			`Languages of commentary tracks to keep. Default: "any" (keep commentary in every language). Empty keeps none.`+langRuleHelp+unknownLangHelp,
			func(s *Settings) *[]string { return &s.Preservation.CommentaryLanguages }),
		langKey("preservation", "subtitle_languages", d.SubtitleLanguages, 0,
			"Languages of subtitles to keep. Default: English. Subtitles in other languages are not kept just because they exist. Empty keeps none."+langRuleHelp+unknownLangHelp,
			func(s *Settings) *[]string { return &s.Preservation.SubtitleLanguages }),
		boolKey("preservation", "subtitle_forced", d.SubtitleForced,
			"Also keep forced subtitles in the kept subtitle languages. Default: true.",
			func(s *Settings) *bool { return &s.Preservation.SubtitleForced }),
		boolKey("preservation", "subtitle_sdh", d.SubtitleSDH,
			"Also keep SDH (deaf and hard-of-hearing) subtitles in the kept subtitle languages. Default: true.",
			func(s *Settings) *bool { return &s.Preservation.SubtitleSDH }),
		boolKey("preservation", "preserve_chapters", d.PreserveChapters,
			"Keep chapters from a source that has them. Default: false (chapters are not kept, or preferred, just because they exist).",
			func(s *Settings) *bool { return &s.Preservation.PreserveChapters }),
		enumKey("preservation", "alternate_cuts", d.AlternateCuts, []string{AlternateCutsKeepSeparate, AlternateCutsHold},
			"What to do with an alternate cut. keep-separate (default) keeps it as its own item; hold-for-review stops for a decision. Neither ever merges cuts silently.",
			func(s *Settings) *string { return &s.Preservation.AlternateCuts }),
		enumKey("preservation", "unknown_language_tracks", d.UnknownLanguageTracks, []string{UnknownTracksHold, UnknownTracksKeep},
			`What to do with audio and subtitle tracks whose language is missing or "und", or that only the "original" token could match while the film's original language is unknown. hold-for-review (default) stops for a decision; keep keeps them. Neither discards a track by inference.`,
			func(s *Settings) *string { return &s.Preservation.UnknownLanguageTracks }),

		enumKey("comparison", "vsync", VSyncAuto, []string{VSyncAuto, VSyncOn, VSyncOff, VSyncAdaptive},
			"Window swap interval of the comparison window. auto (default) waits for the vertical blank on Windows, where windowed OpenGL tears, and not elsewhere; on always waits (can park the render thread for a whole refresh per swap); off never waits (may tear); adaptive waits unless a frame is late, where the platform supports it (otherwise it is on). Read at start; the --vsync flag of frankenmux overrides it for one run.",
			func(s *Settings) *string { return &s.Comparison.VSync }),

		pathKey("storage", "staging_dir",
			"Where the final files are built before they go to their folder. Default: empty, the OS per-user data directory (see 'settings show'). Must be an absolute path outside every media root and the cache. The form for the final file asks for another one if it cannot be used.",
			func(s *Settings) *string { return &s.Storage.StagingDir }),
		pathKey("storage", "cache_dir",
			"Where the probe cache lives. Default: empty, the OS per-user cache directory. Must be an absolute path outside every media root. Not read yet: commands still take --cache-dir or FRANKENMUX_CACHE_DIR.",
			func(s *Settings) *string { return &s.Storage.CacheDir }),
		pathsKey("storage", "media_roots",
			"Directories that hold media inputs, used to keep staging and cache away from them. Default: none. Comma-separated absolute paths, or a JSON array if a path contains a comma.",
			func(s *Settings) *[]string { return &s.Storage.MediaRoots }),

		boolKey("output", "write_manifest", true,
			"Write a machine-readable provenance manifest beside each staged file. Default: true. Nothing reads it before staging (M5).",
			func(s *Settings) *bool { return &s.Output.WriteManifest }),
		boolKey("output", "write_container_tags", true,
			"Write provenance tags inside the staged container. Default: true. Nothing reads it before staging (M5).",
			func(s *Settings) *bool { return &s.Output.WriteContainerTags }),
	}
}
