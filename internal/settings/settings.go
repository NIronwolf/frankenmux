// SPDX-License-Identifier: GPL-3.0-or-later

// Package settings is frankenmux's versioned settings.json: the editable
// preference defaults of brief 04, stored per ADR 0003.
//
// The file is JSON with a "schema_version" and one object per group
// (preservation, comparison, storage, output). Only keys the user has set are
// written; every other key has a built-in default, so a new release can improve
// a default for users who never chose a value. Unknown keys, in known groups or
// as whole groups, are kept when the file is saved.
//
// Rules this package enforces:
//
//   - A damaged file (not JSON, or a value that fails its validator) never
//     stops the app and is never overwritten: Load reports the problems, with
//     the key named, and the caller runs on defaults. The file stays untouched
//     until the user fixes it or runs a full reset, which moves it aside first.
//   - A file with a newer schema_version than this binary knows is read-only:
//     defaults are used, nothing is downgraded or rewritten.
//   - Every save is a read-modify-write under an exclusive lock on
//     settings.lock (see Store.Modify), through a temp file, fsync and an atomic
//     replace, and keeps the previous file as settings.json.bak.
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

// SchemaVersion is the schema_version this binary reads and writes.
//
// Migration: a file with an older version would be migrated in memory on load
// and rewritten, with a .bak, on the next save. Version 1 is the first, so
// there is nothing to migrate yet.
const SchemaVersion = 1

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
func (s *Settings) crossProblems() []Problem {
	var out []Problem
	staging, stagingErr := s.StagingDir()
	cacheDir, cacheErr := s.CacheDir()
	check := func(id, label, dir string) {
		for _, root := range s.Storage.MediaRoots {
			if overlaps(s.env.goos, dir, root) {
				out = append(out, Problem{Key: id, Message: fmt.Sprintf("the %s %q overlaps the media root %q (storage.media_roots): choose a directory outside every media root", label, dir, root)})
			}
		}
	}
	if stagingErr == nil {
		check("storage.staging_dir", "staging directory", staging)
	}
	if cacheErr == nil {
		check("storage.cache_dir", "cache directory", cacheDir)
	}
	if stagingErr == nil && cacheErr == nil && overlaps(s.env.goos, staging, cacheDir) {
		out = append(out, Problem{Key: "storage.staging_dir", Message: fmt.Sprintf("the staging directory %q overlaps the cache directory %q (storage.cache_dir), and the cache may be deleted at any time", staging, cacheDir)})
	}
	return out
}

// Validate checks the whole of s: every value against its validator, then the
// cross-key rules. A Settings built through Set, Reset and Load always passes;
// it exists for code that edits the group structs directly.
func (s *Settings) Validate() []Problem {
	var out []Problem
	for _, k := range Keys() {
		v := k.get(s)
		if _, err := k.norm(v); err != nil {
			out = append(out, Problem{Key: k.ID, Message: err.Error()})
		}
	}
	if len(out) > 0 {
		return out
	}
	return s.crossProblems()
}
