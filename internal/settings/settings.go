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
//     cannot be read (not JSON, not an object, no usable schema, a group that is
//     not an object) runs on the defaults; only a write (Store.Modify: set, reset) moves it
//     aside, as settings.json.broken-<UTC time>, and writes a new one (ADR 0003
//     item 5). A readable file with invalid values (an unknown language, text
//     where a true/false belongs, a staging directory inside a media root, a
//     media root that cannot be resolved) is never moved: every valid key is
//     used, only the invalid keys fall back to their defaults, and a write keeps
//     each invalid value exactly as the user typed it until that key is set or
//     reset. In storage.media_roots only the unusable entries are left out, and
//     their location stays protected from staging and cache. A file that cannot be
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
	"path/filepath"
	"slices"
)

// Schema is the schema this binary reads and writes.
//
// Migration: a file with an older version would be migrated in memory on load
// and rewritten, with a .bak, on the next save. Version 1 is the first, so
// there is nothing to migrate yet. Adding a key with a default (comparison.vsync,
// #76) does not change the version: a file without the key reads as the default,
// and a binary that predates the key keeps it as an unknown key of a known group.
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
	// is at its default (for storage.media_roots: holds only the entries that are
	// usable); the raw value is kept so a save writes it back unchanged.
	invalid map[string]invalidValue
}

// invalidValue is a rejected value from the file: what the user typed, and why
// it is not in use.
type invalidValue struct {
	raw     json.RawMessage
	problem Problem
	// ignored lists the media root entries, as written, that are not in use but
	// still protected: the overlap rules keep staging and cache clear of their
	// location, compared lexically when it cannot be resolved. Only for
	// storage.media_roots.
	ignored []string
	// notes says why each ignored or dropped media root entry is not in use; the
	// problem's message is built from them.
	notes []string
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

// VSync values: the window swap interval of the comparison window. They are the
// values of frankenmux-wipe's --vsync flag (render.ValidateVSync accepts the same
// four; a test in cmd/frankenmux-wipe keeps the two lists equal).
const (
	VSyncAuto     = "auto"     // interval 1 on Windows, 0 elsewhere (the default)
	VSyncOn       = "on"       // interval 1 everywhere
	VSyncOff      = "off"      // interval 0 everywhere
	VSyncAdaptive = "adaptive" // tear only when late, where the platform supports it
)

// Comparison holds the keys of the comparison window. Comparison settings are
// added when a feature reads them (issue #46).
type Comparison struct {
	// VSync is the window swap interval: auto, on, off or adaptive. The
	// comparison window reads it at start; its --vsync flag overrides it for one
	// run (docs/vsync.md).
	VSync string `json:"vsync"`
}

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
		Comparison:   Comparison{VSync: VSyncAuto},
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
// OS default. It returns an error when there is no safe directory to write to:
// the default is inside, equal to or around a media root, so the owner must set
// storage.staging_dir to a directory outside every media root (the media root
// stays protected; see Settings.UnusableDirs). The error is a Problem.
func (s *Settings) StagingDir() (string, error) {
	p, err := s.stagingPath()
	if err != nil {
		return "", err
	}
	if s.Storage.StagingDir == "" {
		if pr, ok := s.defaultConflict("storage.staging_dir"); ok {
			return "", pr
		}
	}
	return p, nil
}

// CacheDir is the effective cache directory named by the settings. Like
// StagingDir it returns an error (a Problem) when the default would be inside,
// equal to or around a media root.
func (s *Settings) CacheDir() (string, error) {
	p, err := s.cachePath()
	if err != nil {
		return "", err
	}
	if s.Storage.CacheDir == "" {
		if pr, ok := s.defaultConflict("storage.cache_dir"); ok {
			return "", pr
		}
	}
	return p, nil
}

// stagingPath and cachePath are the paths the settings name, safe or not.
func (s *Settings) stagingPath() (string, error) {
	if s.Storage.StagingDir != "" {
		return s.Storage.StagingDir, nil
	}
	return s.env.stagingDir()
}

func (s *Settings) cachePath() (string, error) {
	if s.Storage.CacheDir != "" {
		return s.Storage.CacheDir, nil
	}
	return s.env.cacheDir()
}

// defaultConflict returns the problem that makes the OS default directory of
// key id unusable: it overlaps a media root.
func (s *Settings) defaultConflict(id string) (Problem, bool) {
	for _, p := range s.crossProblems() {
		if p.dflt && p.Key == id {
			return p, true
		}
	}
	return Problem{}, false
}

// UnusableDirs lists the staging and cache directories that are at the OS
// default and cannot be used because the default overlaps a media root. The media
// root is never given up for this: the owner has to set the directory (storage.
// staging_dir or storage.cache_dir) outside every media root. Readable
// preferences and unrelated saves are not affected.
func (s *Settings) UnusableDirs() []Problem {
	var out []Problem
	for _, p := range s.crossProblems() {
		if p.dflt && !slices.ContainsFunc(out, func(o Problem) bool { return o.Key == p.Key }) {
			out = append(out, Problem{Key: p.Key, Message: p.Message})
		}
	}
	return out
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

	// root names the media root entry (as written) a cross-key problem is about:
	// one that cannot be resolved, or one that staging or the cache overlaps. It
	// is empty for every other problem.
	root string
	// dflt marks an overlap between a media root and a staging or cache directory
	// that is the OS default (the key is empty): the directory is unusable, the
	// root stays protected, and nothing from the file is to blame.
	dflt bool
}

func (p Problem) Error() string {
	if p.Key == "" {
		return p.Message
	}
	return p.Key + ": " + p.Message
}

// mediaRootsID is the key whose list is checked entry by entry.
const mediaRootsID = "storage.media_roots"

// rootEntry is one media root that the overlap rules protect.
type rootEntry struct {
	label string // as written, for messages
	// resolved is the real location of a root that could be resolved. lexical roots
	// (not resolvable, or not valid and not in use) are protected through forms
	// instead: cleaned absolute paths compared as written, folding case where the
	// volume usually does (Windows, macOS).
	resolved string
	lexical  bool
	forms    []string
}

// crossProblems checks what no single key can: the staging directory and the
// cache must stay clear of the media roots (the staging directory is the only
// place frankenmux writes, and it must never be inside media inputs), and
// staging must not overlap the cache, which is disposable.
//
// A media root that is not valid or cannot be resolved is still protected: its
// location is compared lexically (see lexicalForms), so an invalid entry never
// opens a way into the media inputs.
//
// A path whose real location cannot be resolved (an error other than "does not
// exist") is reported as a problem with Environment set: overlap safety is not
// certified for it, and nothing is retried or guessed. See resolveExisting.
//
// An overlap of a root with a staging or cache directory that is the OS default
// has dflt set: the root is never dropped for it (see crossBlocking).
func (s *Settings) crossProblems() []Problem {
	var out []Problem
	staging, stagingErr := s.stagingPath()
	cacheDir, cacheErr := s.cachePath()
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
			prob := Problem{Key: id, Environment: true, Message: fmt.Sprintf("cannot resolve the %s %q (%v): it is not known whether it overlaps the other storage paths, so it is not accepted; make the path reachable or choose another", label, p, err)}
			if id == mediaRootsID {
				prob.root = p
			}
			out = append(out, prob)
			return "", false
		}
		resolved[p] = r
		return r, true
	}
	roots := s.protectedRoots(resolve)
	check := func(id, label, dir string, defaulted bool) (string, bool) {
		r, ok := resolve(id, label, dir)
		if !ok {
			return "", false
		}
		fix := "choose a directory outside every media root"
		if defaulted {
			label = "default " + label
			fix = "set " + id + " to a directory outside every media root; it cannot be used until then"
		}
		for _, re := range roots {
			if !overlapsRoot(s.env.goos, re, r, dir) {
				continue
			}
			msg := fmt.Sprintf("the %s %q overlaps the media root %q (storage.media_roots): %s", label, dir, re.label, fix)
			if re.lexical {
				msg = fmt.Sprintf("the %s %q overlaps the media root %q (storage.media_roots), which cannot be used as it is (it is not valid, or its location cannot be resolved) but still protects that location: %s, or fix the media root first", label, dir, re.label, fix)
			}
			out = append(out, Problem{Key: id, root: re.label, dflt: defaulted, Message: msg})
		}
		return r, true
	}
	var rs, rc string
	var okS, okC bool
	if stagingErr == nil {
		rs, okS = check("storage.staging_dir", "staging directory", staging, s.Storage.StagingDir == "")
	}
	if cacheErr == nil {
		rc, okC = check("storage.cache_dir", "cache directory", cacheDir, s.Storage.CacheDir == "")
	}
	if okS && okC && overlapsResolved(s.env.goos, rs, rc) {
		out = append(out, Problem{Key: "storage.staging_dir", Message: fmt.Sprintf("the staging directory %q overlaps the cache directory %q (storage.cache_dir), and the cache may be deleted at any time", staging, cacheDir)})
	}
	return out
}

// protectedRoots lists every media root the overlap rules protect: those in use,
// and the entries of storage.media_roots that were left out as invalid, which
// stay protected by their lexical location. resolve resolves a path to its real
// location; a root it cannot resolve is protected lexically too.
func (s *Settings) protectedRoots(resolve func(id, label, p string) (string, bool)) []rootEntry {
	var roots []rootEntry
	for _, root := range s.Storage.MediaRoots {
		if r, ok := resolve(mediaRootsID, "media root", root); ok {
			roots = append(roots, rootEntry{label: root, resolved: r})
		} else {
			roots = append(roots, rootEntry{label: root, lexical: true, forms: lexicalForms(root)})
		}
	}
	for _, ig := range s.invalid[mediaRootsID].ignored {
		forms := lexicalForms(ig)
		if p, err := normalizePath(ig, false); err == nil {
			if r, err := resolveExisting(p); err == nil && !slices.Contains(forms, r) {
				forms = append(forms, r)
			}
		}
		roots = append(roots, rootEntry{label: ig, lexical: true, forms: forms})
	}
	return roots
}

// overlapsRoot reports whether a directory (dir as given, r as resolved) is
// equal to, inside or around the media root.
func overlapsRoot(goos string, re rootEntry, r, dir string) bool {
	if !re.lexical {
		return overlapsResolved(goos, r, re.resolved)
	}
	for _, f := range re.forms {
		if overlapsResolved(goos, r, f) || overlapsResolved(goos, filepath.Clean(dir), f) {
			return true
		}
	}
	return false
}

// crossBlocking is crossProblems without the default-directory overlaps that
// prev already had: a state whose OS default staging or cache directory is
// unusable (it overlaps a media root) can still be loaded and saved, and
// unrelated keys changed; only a change that introduces such an overlap is
// refused. With prev nil, every default-directory overlap is left out (Load,
// which reports them instead).
func (s *Settings) crossBlocking(prev *Settings) []Problem {
	ps := s.crossProblems()
	var old []Problem
	if prev != nil && slices.ContainsFunc(ps, func(p Problem) bool { return p.dflt }) {
		old = prev.crossProblems()
	}
	return slices.DeleteFunc(ps, func(p Problem) bool {
		return p.dflt && (prev == nil || slices.ContainsFunc(old, func(o Problem) bool { return o.dflt && o.Key == p.Key && o.root == p.root }))
	})
}

// CheckWritableDir reports whether dir is clear of every protected media root:
// not equal to, inside or around one. It covers the roots in use and those left
// out as invalid (see UnusableDirs). It is the check every command makes before
// it opens a cache or writes staging output, whatever chose the path (a flag, an
// environment variable, the settings or the OS default). A path whose real
// location cannot be resolved is refused: overlap is not certified.
func (s *Settings) CheckWritableDir(dir string) error {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return fmt.Errorf("directory %q: %w", dir, err)
	}
	r, err := resolveExisting(abs)
	if err != nil {
		return fmt.Errorf("cannot resolve the directory %q (%v): it is not known whether it overlaps a media root, so it is not used", dir, err)
	}
	for _, re := range s.protectedRoots(func(_, _, p string) (string, bool) {
		rr, err := resolveExisting(p)
		return rr, err == nil
	}) {
		if overlapsRoot(s.env.goos, re, r, abs) {
			return fmt.Errorf("the directory %q overlaps the media root %q (storage.media_roots): choose a directory outside every media root", dir, re.label)
		}
	}
	return nil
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

// markChanged reconciles the final field values, after a callback that may have
// edited the group structs directly and called Reset, with the explicit set:
// every key that is not explicit but ends with a value other than its default is
// written (a direct edit, or a Reset followed by an edit), and a key is left out
// of the file only when its final value is the default (a Reset, or an edit
// back to it). The one exception is a key whose invalid file value is still in
// place and whose value did not change: it is not a setting, the file's text is
// kept (see Settings.invalid).
func (s *Settings) markChanged(orig *Settings) {
	for _, k := range keys {
		if s.explicit[k.ID] {
			continue
		}
		v := k.get(s)
		if equalValue(v, k.def) {
			continue
		}
		if _, kept := s.invalid[k.ID]; kept && equalValue(v, k.get(orig)) {
			continue
		}
		s.explicit[k.ID] = true
		delete(s.invalid, k.ID) // the edit replaces what the file held
	}
}

// Validate checks the whole of s without changing it: every value against its
// validator, then the cross-key rules. A Settings built through Set, Reset and
// Load passes, except that it reports a staging or cache directory at the OS
// default that overlaps a media root (see UnusableDirs). Store.Modify runs the same checks on the result of a
// callback that edited the group structs directly, and saves the normalized
// values.
func (s *Settings) Validate() []Problem {
	c := s.clone()
	if out := c.canonicalize(); len(out) > 0 {
		return out
	}
	return c.crossProblems()
}
