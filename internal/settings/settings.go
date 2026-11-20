// SPDX-License-Identifier: GPL-3.0-or-later

// Package settings is frankenmux's versioned settings.json: the editable
// preference defaults of brief 04, stored per ADR 0003.
//
// The file is JSON with a "schema" and one object per group
// (preservation, comparison, storage, output). Only keys the user has set are
// written; every other key has a built-in default, so a new release can improve
// a default for users who never chose a value. Unknown keys, in known groups or
// as whole groups, are kept when the file is saved.
//
// Rules this package enforces:
//
//   - Reading never changes anything, and no file stops the app. A file that
//     cannot be read (not JSON, not an object, a JSON type that no key can take)
//     runs on the defaults; only a write (Store.Modify: set, reset) moves it
//     aside, as settings.json.broken-<UTC time>, and writes a new one (ADR 0003
//     item 5). A readable file with invalid values (an unknown language, a
//     staging directory inside a media root, a media root that cannot be
//     resolved) is never moved: every valid key is used, only the invalid keys
//     fall back to their defaults, and a write keeps each invalid value exactly
//     as the user typed it until that key is set or reset. A file that cannot be
//     opened is a problem with the machine, not the file: reported, never moved.
//   - A file with a newer schema than this binary knows is read-only:
//     defaults are used, nothing is downgraded or rewritten.
//   - Every save is a read-modify-write under an exclusive lock on
//     settings.lock (see Store.Modify), through a temp file, fsync and an atomic
//     replace, and keeps the previous file as settings.json.bak.
//   - A direct edit of a group struct inside Store.Modify is held to the same
//     rules as Set: every field is validated and normalized, changed fields are
//     written, and the stored hash is the hash of the normalized values.
//   - The preservation group has a revision number and a content hash, which
//     M4 decisions record (see Preservation, Settings.Preferences).
//
// The package has no UI or integration imports.
package settings

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
)

// Schema is the schema this binary reads and writes.
//
// Migration: a file with an older version would be migrated in memory on load
// and rewritten, with a .bak, on the next save. Version 1 is the first, so
// there is nothing to migrate yet.
const Schema = 1

// File and lock names inside the config directory (ADR 0003).
const (
	FileName = "settings.json"
	LockName = "settings.lock"
)

// Settings is every setting, with the defaults filled in. Take the group
// structs (Preservation above all) directly; change values through Set, Reset
// and Store.Modify, which validate them.
type Settings struct {
	Preservation Preservation
	Comparison   Comparison
	Storage      Storage
	Output       Output

	env        pathEnv
	revision   int
	loadedHash string                                // hash of Preservation when loaded or last saved
	explicit   map[string]bool                       // key IDs present in the file
	extraTop   map[string]json.RawMessage            // unknown top-level entries
	extraGroup map[string]map[string]json.RawMessage // unknown keys inside known groups
	// invalid holds the keys whose value in the file was rejected. The key itself
	// is at its default; the raw value is kept so a save writes it back unchanged.
	invalid map[string]invalidValue
}

// invalidValue is a rejected value from the file: what the user typed, and why
// it is not in use.
type invalidValue struct {
	raw     json.RawMessage
	problem Problem
}

// Invalid lists, sorted by key, the keys whose value in the file was rejected.
// Each is at its default in s; the file's text for it is kept as it is until the
// key is set or reset.
func (s *Settings) Invalid() []Problem {
	var out []Problem
	for _, k := range keys {
		if iv, ok := s.invalid[k.ID]; ok {
			out = append(out, iv.problem)
		}
	}
	return out
}

// IsInvalid reports whether the file holds a rejected value for the key.
func (s *Settings) IsInvalid(id string) bool {
	_, ok := s.invalid[id]
	return ok
}

// Comparison has no keys in schema 1: comparison settings are added when a
// feature reads them (issue #46). The group exists so that the schema, and any
// keys a newer release writes into it, are stable.
type Comparison struct{}

// Storage holds the files-and-storage keys. An empty path means "the OS
// default"; use Settings.StagingDir and CacheDir for the effective path.
type Storage struct {
	// StagingDir is where merged files are written. Empty: DefaultStagingDir.
	StagingDir string `json:"staging_dir"`
	// CacheDir is the cache location. Empty: the OS cache directory. Nothing
	// reads this key yet; commands still use --cache-dir, FRANKENMUX_CACHE_DIR
	// or the OS default.
	CacheDir string `json:"cache_dir"`
	// MediaRoots lists directories that hold media inputs. Staging and cache
	// must not overlap them.
	MediaRoots []string `json:"media_roots"`
}

// Output holds the output and provenance keys. Nothing reads them until
// staging (M5).
type Output struct {
	// WriteManifest asks for a machine-readable manifest beside each staged file.
	WriteManifest bool `json:"write_manifest"`
	// WriteContainerTags asks for provenance tags inside the staged container.
	WriteContainerTags bool `json:"write_container_tags"`
}

// PreferencesVersion identifies the preservation preferences a decision was
// made under (ADR 0003 item 7).
type PreferencesVersion struct {
	Revision int    `json:"revision"`
	Hash     string `json:"hash"`
}

// New returns the defaults, as if there were no settings file.
func New() *Settings { return newSettings(realPathEnv()) }

func newSettings(env pathEnv) *Settings {
	s := &Settings{
		Preservation: DefaultPreservation(),
		Storage:      Storage{MediaRoots: []string{}},
		Output:       Output{WriteManifest: true, WriteContainerTags: true},
		env:          env,
		explicit:     map[string]bool{},
	}
	s.loadedHash = s.Preservation.Hash()
	return s
}

// PreferencesRevision is the preservation group's revision: 0 for the
// defaults, and one more after every save that changed the group's content.
// A hand edit of the file is detected through the stored hash and counts as one
// change. Record it, with PreferencesHash, next to every decision.
func (s *Settings) PreferencesRevision() int { return s.revision }

// PreferencesHash is the SHA-256 of the canonical JSON of the preservation
// group (see Preservation.Canonical), as lower-case hex.
func (s *Settings) PreferencesHash() string { return s.Preservation.Hash() }

// Preferences returns the revision and hash together.
func (s *Settings) Preferences() PreferencesVersion {
	return PreferencesVersion{Revision: s.revision, Hash: s.Preservation.Hash()}
}

// StagingDir is the effective staging directory: the configured one, else the
// OS default.
func (s *Settings) StagingDir() (string, error) {
	if s.Storage.StagingDir != "" {
		return s.Storage.StagingDir, nil
	}
	return s.env.stagingDir()
}

// CacheDir is the effective cache directory named by the settings.
func (s *Settings) CacheDir() (string, error) {
	if s.Storage.CacheDir != "" {
		return s.Storage.CacheDir, nil
	}
	return s.env.cacheDir()
}

// clone is a deep copy, used to apply a change and drop it if it fails.
func (s *Settings) clone() *Settings {
	c := *s
	c.Preservation = s.Preservation.clone()
	c.Storage.MediaRoots = slices.Clone(s.Storage.MediaRoots)
	c.explicit = maps.Clone(s.explicit)
	c.extraTop = maps.Clone(s.extraTop)
	c.invalid = maps.Clone(s.invalid)
	if s.extraGroup != nil {
		c.extraGroup = make(map[string]map[string]json.RawMessage, len(s.extraGroup))
		for g, m := range s.extraGroup {
			c.extraGroup[g] = maps.Clone(m)
		}
	}
	return &c
}

// Problem is one thing wrong with the settings. Key is the key ID, such as
// "storage.staging_dir", or "" for the file as a whole.
type Problem struct {
	Key     string `json:"key,omitempty"`
	Message string `json:"message"`
	// Environment marks a problem with the machine, not with the file's
	// content: the file or a configured path could not be read or resolved. A
	// file with only such problems is never moved aside.
	Environment bool `json:"environment,omitempty"`
}

func (p Problem) Error() string {
	if p.Key == "" {
		return p.Message
	}
	return p.Key + ": " + p.Message
}

// crossProblems checks what no single key can: the staging directory and the
// cache must stay clear of the media roots (the staging directory is the only
// place frankenmux writes, and it must never be inside media inputs), and
// staging must not overlap the cache, which is disposable.
//
// A path whose real location cannot be resolved (an error other than "does not
// exist") is reported as a problem with Environment set: overlap safety is not
// certified for it, and nothing is retried or guessed. See resolveExisting.
func (s *Settings) crossProblems() []Problem {
	var out []Problem
	staging, stagingErr := s.StagingDir()
	cacheDir, cacheErr := s.CacheDir()
	resolved := map[string]string{}
	failed := map[string]bool{}
	resolve := func(id, label, p string) (string, bool) {
		if r, ok := resolved[p]; ok {
			return r, true
		}
		if failed[p] {
			return "", false
		}
		r, err := resolveExisting(p)
		if err != nil {
			failed[p] = true
			out = append(out, Problem{Key: id, Environment: true, Message: fmt.Sprintf("cannot resolve the %s %q (%v): it is not known whether it overlaps the other storage paths, so it is not accepted; make the path reachable or choose another", label, p, err)})
			return "", false
		}
		resolved[p] = r
		return r, true
	}
	var roots []string
	for _, root := range s.Storage.MediaRoots {
		if r, ok := resolve("storage.media_roots", "media root", root); ok {
			roots = append(roots, r)
		} else {
			roots = append(roots, "")
		}
	}
	check := func(id, label, dir string) (string, bool) {
		r, ok := resolve(id, label, dir)
		if !ok {
			return "", false
		}
		for i, rr := range roots {
			if rr != "" && overlapsResolved(s.env.goos, r, rr) {
				out = append(out, Problem{Key: id, Message: fmt.Sprintf("the %s %q overlaps the media root %q (storage.media_roots): choose a directory outside every media root", label, dir, s.Storage.MediaRoots[i])})
			}
		}
		return r, true
	}
	var rs, rc string
	var okS, okC bool
	if stagingErr == nil {
		rs, okS = check("storage.staging_dir", "staging directory", staging)
	}
	if cacheErr == nil {
		rc, okC = check("storage.cache_dir", "cache directory", cacheDir)
	}
	if okS && okC && overlapsResolved(s.env.goos, rs, rc) {
		out = append(out, Problem{Key: "storage.staging_dir", Message: fmt.Sprintf("the staging directory %q overlaps the cache directory %q (storage.cache_dir), and the cache may be deleted at any time", staging, cacheDir)})
	}
	return out
}

// canonicalize passes every field through its key's validator and stores the
// normalized value back: languages become sorted, de-duplicated ISO 639-2/B
// codes, paths are cleaned, and so on. It returns the fields that fail. It is
// what makes a direct edit of a group struct equal to the same change through
// Set: stored, hashed and compared values are always canonical.
func (s *Settings) canonicalize() []Problem {
	var out []Problem
	for _, k := range keys {
		nv, err := k.norm(k.get(s))
		if err != nil {
			out = append(out, Problem{Key: k.ID, Message: err.Error()})
			continue
		}
		k.put(s, nv)
	}
	return out
}

// markChanged records as explicit (written to the file) every key whose value
// differs from orig, which a direct edit of a group struct leaves unmarked.
// A key that was explicit in orig and no longer is was reset, and stays reset.
func (s *Settings) markChanged(orig *Settings) {
	for _, k := range keys {
		if equalValue(k.get(orig), k.get(s)) {
			continue
		}
		if orig.explicit[k.ID] && !s.explicit[k.ID] {
			continue
		}
		s.explicit[k.ID] = true
	}
}

// Validate checks the whole of s without changing it: every value against its
// validator, then the cross-key rules. A Settings built through Set, Reset and
// Load always passes. Store.Modify runs the same checks on the result of a
// callback that edited the group structs directly, and saves the normalized
// values.
func (s *Settings) Validate() []Problem {
	c := s.clone()
	if out := c.canonicalize(); len(out) > 0 {
		return out
	}
	return c.crossProblems()
}
