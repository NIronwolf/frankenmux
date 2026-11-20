// SPDX-License-Identifier: GPL-3.0-or-later

package settings

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/filelock"
)

// maxFileSize bounds what Load reads. A settings file is a few hundred bytes.
const maxFileSize = 1 << 20

// lockTimeout is how long a save waits for another instance's save.
const lockTimeout = 10 * time.Second

// State says what Load found.
type State string

const (
	// StateOK: the file was read and every value is valid.
	StateOK State = "ok"
	// StateMissing: there is no file; the defaults are in use. Not an error.
	StateMissing State = "missing"
	// StateNewer: the file's schema is newer than this binary knows. The
	// defaults are in use and the file is read-only here.
	StateNewer State = "newer-schema"
	// StateInvalid: the file cannot be read: it could not be opened, is not JSON,
	// is not an object, lacks a usable schema, or has a group that is not an
	// object. The defaults are in use. Load leaves the file as it is; a write
	// moves a file whose content cannot be decoded aside (see Store.Modify).
	StateInvalid State = "invalid"
	// StatePartial: the file was read, but some values are invalid (not an
	// allowed value, a JSON type the key cannot take such as text for a true/false
	// key, or against a cross-key rule such as a staging directory inside a media
	// root, or a path that cannot be resolved). Every valid key is in use; each
	// invalid key is at its default and is named in Problems. In
	// storage.media_roots only the entries that are not usable are left out, and
	// the location of each stays protected from staging and cache. The file is
	// never moved for this: a write keeps the invalid values as they are until
	// the key is set or reset.
	StatePartial State = "partial"
)

// LoadResult is what Load found. Settings is never nil; it holds the defaults
// unless State is StateOK or StatePartial.
type LoadResult struct {
	Path     string
	State    State
	Settings *Settings
	// Problems says what is wrong, key by key, when State is StateInvalid or
	// StatePartial.
	Problems []Problem
	// FileSchema is the file's schema when State is StateNewer.
	FileSchema int
	// Notes lists non-fatal facts, such as unknown keys that are kept.
	Notes []string

	raw []byte      // the file as read, for the .bak
	fp  fingerprint // what was read, to recheck before moving a damaged file
}

// fingerprint identifies the content Load saw, so a write can check that the
// file is still the same before it moves it aside. head is the first
// maxFileSize+1 bytes at most, so a huge file is not read whole.
type fingerprint struct {
	head []byte
	size int64
}

func (a fingerprint) equal(b fingerprint) bool {
	return a.size == b.size && bytes.Equal(a.head, b.head)
}

// ContentDamaged reports whether the file cannot be decoded (not JSON, not an
// object, no usable schema, a group that is not an object): a write will keep it as
// settings.json.broken-<time>. It is false when the problem is with the machine
// (the file cannot be opened), and for every other state, StatePartial included:
// a file with invalid values is read, and kept.
func (r LoadResult) ContentDamaged() bool {
	return r.State == StateInvalid && !onlyEnvironment(r.Problems)
}

// ReadOnlyError is returned by a write when the file has a newer schema.
type ReadOnlyError struct {
	Path       string
	FileSchema int
}

func (e *ReadOnlyError) Error() string {
	return fmt.Sprintf("%s has schema %d, newer than the %d this frankenmux understands: it is read-only here (defaults are in use); update frankenmux, or edit the file by hand", e.Path, e.FileSchema, Schema)
}

// InvalidError is returned by a write when the existing file cannot be checked
// because the problem is with the machine, not the file's content (the file
// cannot be opened, or a default path cannot be resolved). Nothing is touched.
// (A file whose content cannot be decoded is moved aside by the write instead,
// and a file with invalid values is written around them; see Store.Modify.)
type InvalidError struct {
	Path     string
	Problems []Problem
}

func (e *InvalidError) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s cannot be checked right now, so nothing was changed (defaults are in use):", e.Path)
	for _, p := range e.Problems {
		fmt.Fprintf(&b, "\n  %s", p.Error())
	}
	b.WriteString("\nthe file's content was not judged damaged and was not moved; fix the problem above and try again")
	return b.String()
}

// Store is the settings file of one config directory.
type Store struct {
	Dir string
	env pathEnv
}

// NewStore returns the store for dir. Use ResolveDir to find it. Nothing is
// read or created until a method is called.
func NewStore(dir string) Store { return Store{Dir: dir, env: realPathEnv()} }

// Path is the settings.json path.
func (st Store) Path() string { return filepath.Join(st.Dir, FileName) }

// LockPath is the settings.lock path.
func (st Store) LockPath() string { return filepath.Join(st.Dir, LockName) }

// BackupPath is the settings.json.bak path.
func (st Store) BackupPath() string { return st.Path() + ".bak" }

// Load reads the settings. It never fails and never writes: whatever is wrong
// is in the result. Replacement of the file is atomic, so Load needs no lock
// and sees either the old or the new file, never a mix.
func (st Store) Load() LoadResult {
	res := LoadResult{Path: st.Path(), Settings: newSettings(st.env)}
	fp, err := readFingerprint(st.Path())
	switch {
	case errors.Is(err, os.ErrNotExist):
		res.State = StateMissing
		return res
	case err != nil:
		res.State = StateInvalid
		res.Problems = []Problem{{Message: fmt.Sprintf("cannot read %s: %v", FileName, err), Environment: true}}
		return res
	}
	res.fp = fp
	if fp.size > maxFileSize {
		res.State = StateInvalid
		res.Problems = []Problem{{Message: fmt.Sprintf("%s is larger than %d bytes", FileName, maxFileSize)}}
		return res
	}
	raw := fp.head
	res.raw = raw
	s, state, problems, notes, schema := decode(raw, st.env)
	res.State, res.Problems, res.Notes, res.FileSchema = state, problems, notes, schema
	if state == StateOK || state == StatePartial {
		res.Settings = s
	}
	return res
}

// CheckWritableDir is the check a command makes before it opens a cache or
// writes staging output at dir, whatever chose the path (a flag, an environment
// variable, the OS default). It loads the settings, reading only, and returns an
// error when dir is equal to, inside or around a protected media root (see
// Settings.CheckWritableDir). It never fails because the settings are damaged:
// when the file cannot be read, is newer than this binary, or cannot be opened,
// the media roots are unknown, so it returns a warning saying the check could not
// be made, and no error.
func (st Store) CheckWritableDir(dir string) (warning string, err error) {
	res := st.Load()
	switch res.State {
	case StateInvalid:
		return fmt.Sprintf("%s cannot be read as settings, so it is not known whether %q is clear of your media roots", res.Path, dir), nil
	case StateNewer:
		return fmt.Sprintf("%s is from a newer frankenmux and was not read, so it is not known whether %q is clear of your media roots", res.Path, dir), nil
	}
	return "", res.Settings.CheckWritableDir(dir)
}

// readFingerprint reads at most maxFileSize+1 bytes of path and reports the
// file's size.
func readFingerprint(path string) (fingerprint, error) {
	f, err := os.Open(path)
	if err != nil {
		return fingerprint{}, err
	}
	defer f.Close()
	head, err := io.ReadAll(io.LimitReader(f, maxFileSize+1))
	if err != nil {
		return fingerprint{}, err
	}
	size := int64(len(head))
	if len(head) > maxFileSize {
		fi, err := f.Stat()
		if err != nil {
			return fingerprint{}, err
		}
		size = fi.Size()
	}
	return fingerprint{head: head, size: size}, nil
}

var hashPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// decode parses a settings file. The "schema" field is authoritative (ADR 0003
// item 5); there is no alias. On a newer schema it stops after reading it, so a
// future format is never judged by today's rules.
func decode(raw []byte, env pathEnv) (s *Settings, state State, problems []Problem, notes []string, schema int) {
	invalid := func(ps ...Problem) (*Settings, State, []Problem, []string, int) {
		return nil, StateInvalid, ps, nil, 0
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		return invalid(Problem{Message: fmt.Sprintf("%s is not a valid JSON object: %v", FileName, err)})
	}
	if top == nil { // the JSON text "null"
		return invalid(Problem{Message: FileName + " is not a JSON object"})
	}

	sv, ok := top["schema"]
	if !ok {
		return invalid(Problem{Key: "schema", Message: "missing; the file must say which schema it uses (expected " + fmt.Sprint(Schema) + ")"})
	}
	ver, err := parseInt(sv)
	if err != nil || ver < 1 {
		return invalid(Problem{Key: "schema", Message: "want a whole number of 1 or more"})
	}
	if ver > Schema {
		return nil, StateNewer, nil, nil, ver
	}

	s = newSettings(env)
	// A fatal problem means the file cannot be decoded (a group that is not an
	// object): the defaults are used for the whole file. Every other problem is
	// about one key: a value the key does not allow, or one of a JSON type it
	// cannot take (text for a true/false key, a number in a language list). That
	// key alone falls back to its default and its text is kept.
	fatal := false
	var recordedHash string
	if rv, ok := top["preferences_revision"]; ok {
		n, err := parseInt(rv)
		if err != nil || n < 0 {
			// Bookkeeping, not a preference: ignored; a write records the revision
			// of the settings in use.
			problems = append(problems, Problem{Key: "preferences_revision", Message: "want a whole number of 0 or more; ignored, the next write records the right one"})
			n = 0
		}
		s.revision = n
	}
	if hv, ok := top["preferences_hash"]; ok {
		var h string
		if json.Unmarshal(hv, &h) != nil || !hashPattern.MatchString(h) {
			problems = append(problems, Problem{Key: "preferences_hash", Message: "want 64 lower-case hex digits; ignored, the next write records the right one"})
			h = ""
		}
		recordedHash = h
	}
	fileRaw := map[string]json.RawMessage{} // known key ID -> the file's value

	for _, g := range Groups {
		gv, ok := top[g]
		if !ok {
			continue
		}
		var members map[string]json.RawMessage
		if err := json.Unmarshal(gv, &members); err != nil || members == nil {
			problems = append(problems, Problem{Key: g, Message: "want an object of settings"})
			fatal = true
			continue
		}
		for name, rv := range members {
			k, known := LookupKey(g + "." + name)
			if !known {
				if s.extraGroup == nil {
					s.extraGroup = map[string]map[string]json.RawMessage{}
				}
				if s.extraGroup[g] == nil {
					s.extraGroup[g] = map[string]json.RawMessage{}
				}
				s.extraGroup[g][name] = rv
				notes = append(notes, fmt.Sprintf("unknown key %s.%s is kept but not used", g, name))
				continue
			}
			fileRaw[k.ID] = rv
			var v any
			if err := json.Unmarshal(rv, &v); err != nil {
				p := Problem{Key: k.ID, Message: "not valid JSON"}
				problems = append(problems, p)
				s.setAside(k, rv, p)
				continue
			}
			nv, err := k.norm(v)
			if err != nil {
				if k.ID == mediaRootsID {
					// Entry by entry: the usable entries stay in use.
					s.useUsableRoots(rv, v)
					continue
				}
				p := Problem{Key: k.ID, Message: err.Error()}
				problems = append(problems, p)
				s.setAside(k, rv, p)
				continue
			}
			k.put(s, nv)
			s.explicit[k.ID] = true
		}
	}
	for name, rv := range top {
		if name == "schema" || name == "preferences_revision" || name == "preferences_hash" || slices.Contains(Groups, name) {
			continue
		}
		if s.extraTop == nil {
			s.extraTop = map[string]json.RawMessage{}
		}
		s.extraTop[name] = rv
		notes = append(notes, fmt.Sprintf("unknown entry %q is kept but not used", name))
	}
	slices.Sort(notes)
	if !fatal {
		var left []Problem
		problems, left = s.setAsideCrossProblems(fileRaw, problems)
		if len(left) > 0 {
			problems = append(problems, left...)
			fatal = true
		}
	}
	if !fatal {
		// A default staging or cache directory that overlaps a media root is not
		// the file's fault and no root gives way for it: the directory is
		// unusable until the owner sets a safe one.
		problems = append(problems, s.UnusableDirs()...)
	}
	// The media roots are named once, whatever happened to their entries.
	problems = slices.DeleteFunc(problems, func(p Problem) bool { return p.Key == mediaRootsID })
	if iv, ok := s.invalid[mediaRootsID]; ok && !fatal {
		problems = append(problems, iv.problem)
	}
	slices.SortStableFunc(problems, func(a, b Problem) int { return strings.Compare(a.Key, b.Key) })
	if fatal {
		return invalid(problems...)
	}

	// The revision counts changes to the preservation group. The recorded hash
	// says which content the recorded revision belongs to; a file without one
	// is taken to hold the defaults. If the content differs, someone edited the
	// file by hand: that is one more change.
	if recordedHash == "" {
		recordedHash = DefaultPreservation().Hash()
	}
	if recordedHash != s.Preservation.Hash() {
		s.revision++
	}
	s.loadedHash = s.Preservation.Hash()
	if len(problems) > 0 {
		return s, StatePartial, problems, notes, ver
	}
	return s, StateOK, nil, notes, ver
}

// setAside takes a key's invalid file value out of use: the key goes back to its
// default and the file's text is kept for the next save.
func (s *Settings) setAside(k *Key, raw json.RawMessage, p Problem) {
	k.put(s, k.def)
	delete(s.explicit, k.ID)
	if s.invalid == nil {
		s.invalid = map[string]invalidValue{}
	}
	s.invalid[k.ID] = invalidValue{raw: raw, problem: p}
}

// useUsableRoots handles a media_roots value that failed as a whole: the entries
// that are valid stay in use; each entry that is not (not text, not an absolute
// path, a filesystem root) is not used, but its location stays protected from
// staging and cache (see crossProblems). A value that is not a list at all (text
// where a list is wanted) uses nothing, and its text, if any, is protected too.
func (s *Settings) useUsableRoots(raw json.RawMessage, v any) {
	k, _ := LookupKey(mediaRootsID)
	var good []string
	switch x := v.(type) {
	case []any:
		for _, it := range x {
			str, ok := it.(string)
			if !ok {
				s.noteRoots(raw, "an entry that is not text is not used", false, "")
				continue
			}
			p, err := normalizePath(str, false)
			if err != nil {
				s.noteRoots(raw, err.Error()+"; not used", false, str)
				continue
			}
			if !slices.Contains(good, p) {
				good = append(good, p)
			}
		}
	case string:
		s.noteRoots(raw, fmt.Sprintf("want a list of paths, not text; %q is not used", x), false, x)
	default:
		s.noteRoots(raw, "want a list of paths", false, "")
	}
	k.put(s, good)
}

// noteRoots records that part of storage.media_roots is not in use: why, and the
// entry (as written; "" for none) whose location stays protected. The file's text
// for the key is kept as typed. The usable entries stay in use.
func (s *Settings) noteRoots(raw json.RawMessage, note string, environment bool, protect string) {
	iv := s.invalid[mediaRootsID]
	iv.raw = raw
	iv.notes = append(slices.Clone(iv.notes), note)
	iv.problem = Problem{Key: mediaRootsID, Environment: iv.problem.Environment || environment,
		Message: "entries not in use (the others are in use): " + strings.Join(iv.notes, "; ")}
	if protect != "" {
		iv.ignored = append(slices.Clone(iv.ignored), protect)
	}
	if s.invalid == nil {
		s.invalid = map[string]invalidValue{}
	}
	s.invalid[mediaRootsID] = iv
	delete(s.explicit, mediaRootsID)
}

// takeRootOutOfUse removes one media root entry (as written) from use and notes
// why. The entry stays protected by its lexical location: a root is never dropped
// from the overlap rules. It reports false if there is no such entry in use.
func (s *Settings) takeRootOutOfUse(entry string, raw json.RawMessage, note string, environment bool) bool {
	i := slices.Index(s.Storage.MediaRoots, entry)
	if i < 0 {
		return false
	}
	s.Storage.MediaRoots = slices.Delete(slices.Clone(s.Storage.MediaRoots), i, i+1)
	keep := ""
	if !slices.Contains(s.invalid[mediaRootsID].ignored, entry) {
		keep = entry
	}
	s.noteRoots(raw, note, environment, keep)
	return true
}

// setAsideCrossProblems applies the cross-key rules to the values that passed
// their own checks. A problem is laid on what from the file causes it:
//
//   - a media root entry that cannot be resolved is taken out of use but stays
//     protected by its lexical location, so staging and cache still cannot be put
//     in or around it;
//   - a staging or cache directory from the file that overlaps a media root is set
//     aside (it is the directory's fault, not the root's). A default directory that
//     overlaps a media root is not an error of the file: the root stays protected,
//     the default directory is unusable (Settings.StagingDir and CacheDir return an
//     error, Settings.UnusableDirs lists it) and Load reports it;
//   - staging that overlaps the cache: the one from the file is set aside, staging
//     first.
//
// It returns problems with the set-aside keys added, and any problem that nothing
// from the file could be blamed for.
func (s *Settings) setAsideCrossProblems(fileRaw map[string]json.RawMessage, problems []Problem) (all, unattributed []Problem) {
	all = problems
	fromFile := func(id string) bool { _, ok := fileRaw[id]; return ok && s.explicit[id] }
	for round := 0; round < 32; round++ {
		ps := s.crossBlocking(nil)
		if len(ps) == 0 {
			return all, nil
		}
		progressed := false
		done := map[string]bool{} // one key can be named by several problems
		aside := func(id string, p Problem) {
			k, _ := LookupKey(id)
			q := Problem{Key: id, Message: p.Message, Environment: p.Environment}
			s.setAside(k, fileRaw[id], q)
			done[id] = true
			all = append(all, q)
			progressed = true
		}
		for _, p := range ps {
			switch {
			case p.root != "" && p.Environment:
				if s.takeRootOutOfUse(p.root, fileRaw[mediaRootsID], p.Message, true) {
					progressed = true
				}
			case p.root != "":
				// A directory from the file overlaps a root: the directory gives way.
				if fromFile(p.Key) && !done[p.Key] {
					aside(p.Key, p)
				}
			default:
				for _, id := range []string{p.Key, "storage.staging_dir", "storage.cache_dir"} {
					if done[id] {
						break
					}
					if fromFile(id) {
						aside(id, p)
						break
					}
				}
			}
		}
		if !progressed {
			return all, ps
		}
	}
	return all, s.crossBlocking(nil)
}

// parseInt reads a JSON integer that fits an int without loss.
func parseInt(raw json.RawMessage) (int, error) {
	// A json.Number also accepts a quoted string such as "1"; a number in the
	// file must be a bare number.
	if t := bytes.TrimSpace(raw); len(t) == 0 || (t[0] != '-' && (t[0] < '0' || t[0] > '9')) {
		return 0, errors.New("not a number")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var n json.Number
	if err := dec.Decode(&n); err != nil {
		return 0, err
	}
	i, err := n.Int64()
	if err != nil || i > 1<<31 {
		return 0, errors.New("not a whole number in range")
	}
	return int(i), nil
}

// kv is one entry of an ordered JSON object.
type kv struct {
	key string
	val json.RawMessage
	// formatted marks a value that is already laid out over several lines.
	formatted bool
}

func marshalValue(v any) json.RawMessage {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		panic("settings: marshal: " + err.Error())
	}
	return bytes.TrimRight(buf.Bytes(), "\n")
}

// marshalObject renders entries as an object, one entry per line at the given
// indent; each value is written on one line (a list stays on its line).
func marshalObject(entries []kv, indent string) json.RawMessage {
	var buf bytes.Buffer
	buf.WriteString("{\n")
	for i, e := range entries {
		buf.WriteString(indent + "  ")
		buf.Write(marshalValue(e.key))
		buf.WriteString(": ")
		if e.formatted {
			buf.Write(e.val)
		} else {
			var compact bytes.Buffer
			if err := json.Compact(&compact, e.val); err != nil {
				panic("settings: compact: " + err.Error())
			}
			buf.Write(compact.Bytes())
		}
		if i < len(entries)-1 {
			buf.WriteByte(',')
		}
		buf.WriteByte('\n')
	}
	buf.WriteString(indent + "}")
	return buf.Bytes()
}

// encode renders s as the file's bytes: schema, the preservation
// revision and hash, each group with only the keys the user set (in table
// order), then unknown groups and entries, sorted. Output has one entry per line,
// two-space indents, lists on one line, and ends with a newline.
func (s *Settings) encode() []byte {
	top := []kv{
		{key: "schema", val: marshalValue(Schema)},
		{key: "preferences_revision", val: marshalValue(s.revision)},
		{key: "preferences_hash", val: marshalValue(s.Preservation.Hash())},
	}
	for _, g := range Groups {
		var members []kv
		for _, k := range KeysIn(g) {
			if s.explicit[k.ID] {
				members = append(members, kv{key: k.Name, val: marshalValue(k.get(s))})
			} else if iv, ok := s.invalid[k.ID]; ok {
				members = append(members, kv{key: k.Name, val: iv.raw}) // what the user typed
			}
		}
		extra := s.extraGroup[g]
		for _, name := range sortedKeys(extra) {
			members = append(members, kv{key: name, val: extra[name]})
		}
		if len(members) > 0 {
			top = append(top, kv{key: g, val: marshalObject(members, "  "), formatted: true})
		}
	}
	for _, name := range sortedKeys(s.extraTop) {
		top = append(top, kv{key: name, val: s.extraTop[name]})
	}
	return append(marshalObject(top, ""), '\n')
}

func sortedKeys(m map[string]json.RawMessage) []string {
	names := make([]string, 0, len(m))
	for k := range m {
		names = append(names, k)
	}
	slices.Sort(names)
	return names
}

// SaveInfo describes what Modify did.
type SaveInfo struct {
	// Settings is the saved state (or the unchanged state, if Wrote is false).
	Settings *Settings
	// Wrote is false when the change left the file as it was, so nothing was
	// rewritten and no .bak was made.
	Wrote bool
	// Before and After are the preferences version around the change. They
	// differ only when the preservation group's content changed, or when a
	// damaged file was replaced (see MovedTo).
	Before, After PreferencesVersion
	// Notes are non-fatal facts from reading the file.
	Notes []string
	// Kept lists the keys whose invalid value is still in the file, written back
	// exactly as it was: not in use, the key at its default, until it is set or
	// reset. Empty when the file had none, or the change fixed them.
	Kept []Problem
	// Unusable lists the staging or cache directories at the OS default that cannot
	// be used because they overlap a media root (see Settings.UnusableDirs). The
	// root stays protected; set the directory to a path outside every media root.
	Unusable []Problem
	// MovedTo is where a damaged file was kept (settings.json.broken-<UTC
	// time>) before the new file was written; empty if nothing was damaged.
	MovedTo string
}

// Modify is the one way to change the file. Under an exclusive lock on
// settings.lock it reads the file as it is now, calls change on that state,
// normalizes and validates the result and writes it: so two instances that
// change different keys at the same time both keep their change, and neither
// overwrites the other with a stale copy (this is the equivalent of ADR 0003's
// "check size and hash, reload, re-apply only the changed keys": the lock is
// taken before the load, so change always runs on the current file). If change
// fails, nothing is written.
//
// change should apply what the user asked for with Set, SetValue or Reset. It
// may also edit the group structs directly: every field is then passed through
// its validator, the normalized values are what is stored and hashed, and each
// field whose value changed is written to the file as an explicit setting, so an
// acknowledged edit is always persisted and round-trips with the same
// revision and hash. Language lists are canonical sets: their order does not
// matter, they are stored sorted, and reordering one is not a change.
//
// It refuses, writing nothing, when the file has a newer schema
// (*ReadOnlyError), and when the file cannot be opened or a default path cannot
// be resolved (*InvalidError): those are problems with the machine, not with the
// file, and the file is not moved.
//
// Only a file that cannot be decoded (not JSON, not an object, no usable schema,
// a group that is not an object) is damaged. Modify then applies change to the defaults, and only if
// that succeeds moves the damaged file to settings.json.broken-<UTC time> (after
// checking, still under the lock, that it still has the content that was judged
// damaged) and writes the new file; the preferences revision continues from the
// old file's when that can be read, plus one. SaveInfo.MovedTo names the kept
// file. The lock is advisory: an editor that does not take it can still change
// the file between the check and the move.
//
// A readable file with invalid values (StatePartial) is never moved and none of
// its valid keys is lost. change runs on the settings in use (defaults for the
// invalid keys); a Set or Reset of an invalid key replaces what the file held,
// and every invalid key change does not touch is written back exactly as the user
// typed it (SaveInfo.Kept names them). The preferences revision and hash are
// those of the settings in use, so an invalid key does not change them.
//
// It creates the directory (mode 0700) if needed, and does not create a file for
// a change that leaves the defaults as the only content.
func (st Store) Modify(ctx context.Context, change func(*Settings) error) (SaveInfo, error) {
	lock, err := st.lock(ctx)
	if err != nil {
		return SaveInfo{}, err
	}
	defer lock.Release()
	return st.modifyLocked(st.Load(), change)
}

func (st Store) lock(ctx context.Context) (*filelock.Lock, error) {
	if err := os.MkdirAll(st.Dir, 0o700); err != nil {
		return nil, fmt.Errorf("create config directory: %w", err)
	}
	lctx, cancel := context.WithTimeout(ctx, lockTimeout)
	defer cancel()
	lock, err := filelock.Acquire(lctx, st.LockPath())
	if err != nil {
		return nil, fmt.Errorf("another frankenmux is saving settings, or %s cannot be locked: %w", st.LockPath(), err)
	}
	return lock, nil
}

// onlyEnvironment reports whether every problem is with the machine.
func onlyEnvironment(ps []Problem) bool {
	for _, p := range ps {
		if !p.Environment {
			return false
		}
	}
	return len(ps) > 0
}

func (st Store) modifyLocked(res LoadResult, change func(*Settings) error) (SaveInfo, error) {
	damaged := false
	switch res.State {
	case StateNewer:
		return SaveInfo{}, &ReadOnlyError{Path: res.Path, FileSchema: res.FileSchema}
	case StateInvalid:
		if onlyEnvironment(res.Problems) {
			return SaveInfo{}, &InvalidError{Path: res.Path, Problems: res.Problems}
		}
		damaged = true
		// Start from the defaults. The revision continues from the old file's
		// when it can be read, plus one, because the content is unknown.
		res.Settings = newSettings(st.env)
		res.Settings.revision = oldRevision(res.fp.head) + 1
		res.raw = nil
	}
	s := res.Settings
	orig := s.clone()
	before := s.Preferences()
	if err := change(s); err != nil {
		return SaveInfo{}, err
	}
	if ps := s.canonicalize(); len(ps) > 0 {
		return SaveInfo{}, ps[0]
	}
	s.markChanged(orig)
	if ps := s.crossBlocking(orig); len(ps) > 0 {
		return SaveInfo{}, ps[0]
	}
	if h := s.Preservation.Hash(); h != s.loadedHash {
		s.revision++
		s.loadedHash = h
	}
	info := SaveInfo{Settings: s, Before: before, After: s.Preferences(), Notes: res.Notes, Kept: s.Invalid(), Unusable: s.UnusableDirs()}

	data := s.encode()
	if !damaged {
		if bytes.Equal(data, res.raw) {
			return info, nil
		}
		if res.State == StateMissing && len(s.explicit) == 0 && s.extraTop == nil && s.extraGroup == nil {
			return info, nil // nothing to record; do not create a file of defaults
		}
		if res.raw != nil {
			// The previous file first, so a crash between the two writes leaves a
			// current file and a .bak that agree.
			if err := writeFileAtomic(st.BackupPath(), res.raw); err != nil {
				return SaveInfo{}, fmt.Errorf("keep %s: %w", filepath.Base(st.BackupPath()), err)
			}
		}
	} else {
		moved, err := st.quarantine(res.fp)
		if err != nil {
			return SaveInfo{}, err
		}
		info.MovedTo = moved
	}
	if err := writeFileAtomic(st.Path(), data); err != nil {
		if info.MovedTo != "" {
			return SaveInfo{}, fmt.Errorf("write a new %s (the damaged one is kept as %s): %w", FileName, info.MovedTo, err)
		}
		return SaveInfo{}, fmt.Errorf("write %s: %w", FileName, err)
	}
	info.Wrote = true
	return info, nil
}

// oldRevision reads preferences_revision from a damaged file, leniently; 0 when
// it is not readable (not JSON, or no valid number).
func oldRevision(raw []byte) int {
	var lenient struct {
		Revision json.RawMessage `json:"preferences_revision"`
	}
	if json.Unmarshal(raw, &lenient) == nil && lenient.Revision != nil {
		if n, err := parseInt(lenient.Revision); err == nil && n >= 0 {
			return n
		}
	}
	return 0
}

// quarantine moves the damaged settings file to settings.json.broken-<UTC time>
// (a numeric suffix keeps earlier ones) and returns the new name. It first
// reads the file again and refuses if it no longer has the content that was
// judged damaged. The caller holds the lock.
func (st Store) quarantine(was fingerprint) (string, error) {
	now, err := readFingerprint(st.Path())
	if err != nil || !now.equal(was) {
		return "", fmt.Errorf("%s changed while it was being saved; nothing was moved or written, try again", FileName)
	}
	stamp := time.Now().UTC().Format("20060102T150405Z")
	movedTo := st.Path() + ".broken-" + stamp
	for i := 2; ; i++ {
		if _, err := os.Lstat(movedTo); errors.Is(err, os.ErrNotExist) {
			break
		}
		movedTo = fmt.Sprintf("%s.broken-%s-%d", st.Path(), stamp, i)
	}
	if err := replaceFile(st.Path(), movedTo); err != nil {
		return "", fmt.Errorf("keep the damaged file as %s: %w", filepath.Base(movedTo), err)
	}
	return movedTo, nil
}

// writeFileAtomic replaces path with data: the data goes to a temporary file in
// the same directory, is flushed to disk, and then replaces path in one step,
// so a reader or a crash sees the old file or the new one, never half of it.
// The new file has mode 0600.
func writeFileAtomic(path string, data []byte) (err error) {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer func() {
		if err != nil {
			f.Close()
			os.Remove(tmp)
		}
	}()
	if _, err = f.Write(data); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = replaceFile(tmp, path); err != nil {
		return err
	}
	syncDir(dir)
	return nil
}
