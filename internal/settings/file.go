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
	// StateNewer: the file's schema_version is newer than this binary knows. The
	// defaults are in use and the file is read-only here.
	StateNewer State = "newer-schema"
	// StateInvalid: the file could not be read or parsed, or a value failed its
	// validator. The defaults are in use and the file is left as it is.
	StateInvalid State = "invalid"
)

// LoadResult is what Load found. Settings is never nil; it holds the defaults
// unless State is StateOK.
type LoadResult struct {
	Path     string
	State    State
	Settings *Settings
	// Problems says what is wrong, key by key, when State is StateInvalid.
	Problems []Problem
	// FileSchema is the file's schema_version when State is StateNewer.
	FileSchema int
	// Notes lists non-fatal facts, such as unknown keys that are kept.
	Notes []string

	raw []byte // the file as read, for the .bak
}

// ReadOnlyError is returned by a write when the file has a newer schema.
type ReadOnlyError struct {
	Path       string
	FileSchema int
}

func (e *ReadOnlyError) Error() string {
	return fmt.Sprintf("%s has schema_version %d, newer than the %d this frankenmux understands: it is read-only here (defaults are in use); update frankenmux, or edit the file by hand", e.Path, e.FileSchema, SchemaVersion)
}

// InvalidError is returned by a write when the existing file is damaged. The
// file is not touched.
type InvalidError struct {
	Path     string
	Problems []Problem
}

func (e *InvalidError) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s is not valid and was left untouched (defaults are in use):", e.Path)
	for _, p := range e.Problems {
		fmt.Fprintf(&b, "\n  %s", p.Error())
	}
	b.WriteString("\nfix the file by hand, or run 'frankenmux settings reset' to move it aside and start from the defaults")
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
	raw, err := readLimited(st.Path())
	switch {
	case errors.Is(err, os.ErrNotExist):
		res.State = StateMissing
		return res
	case err != nil:
		res.State = StateInvalid
		res.Problems = []Problem{{Message: fmt.Sprintf("cannot read %s: %v", FileName, err)}}
		return res
	}
	res.raw = raw
	s, state, problems, notes, schema := decode(raw, st.env)
	res.State, res.Problems, res.Notes, res.FileSchema = state, problems, notes, schema
	if state == StateOK {
		res.Settings = s
	}
	return res
}

func readLimited(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxFileSize+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxFileSize {
		return nil, fmt.Errorf("the file is larger than %d bytes", maxFileSize)
	}
	return raw, nil
}

var hashPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// decode parses a settings file. On a newer schema it stops after reading
// schema_version, so a future format is never judged by today's rules.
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

	sv, ok := top["schema_version"]
	if !ok {
		return invalid(Problem{Key: "schema_version", Message: "missing; the file must say which schema it uses (expected " + fmt.Sprint(SchemaVersion) + ")"})
	}
	ver, err := parseInt(sv)
	if err != nil || ver < 1 {
		return invalid(Problem{Key: "schema_version", Message: "want a whole number of 1 or more"})
	}
	if ver > SchemaVersion {
		return nil, StateNewer, nil, nil, ver
	}

	s = newSettings(env)
	var recordedHash string
	if rv, ok := top["preferences_revision"]; ok {
		n, err := parseInt(rv)
		if err != nil || n < 0 {
			problems = append(problems, Problem{Key: "preferences_revision", Message: "want a whole number of 0 or more"})
		}
		s.revision = n
	}
	if hv, ok := top["preferences_hash"]; ok {
		var h string
		if json.Unmarshal(hv, &h) != nil || !hashPattern.MatchString(h) {
			problems = append(problems, Problem{Key: "preferences_hash", Message: "want 64 lower-case hex digits"})
		}
		recordedHash = h
	}

	for _, g := range Groups {
		gv, ok := top[g]
		if !ok {
			continue
		}
		var members map[string]json.RawMessage
		if err := json.Unmarshal(gv, &members); err != nil || members == nil {
			problems = append(problems, Problem{Key: g, Message: "want an object of settings"})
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
			var v any
			if err := json.Unmarshal(rv, &v); err != nil {
				problems = append(problems, Problem{Key: k.ID, Message: "not valid JSON"})
				continue
			}
			nv, err := k.norm(v)
			if err != nil {
				problems = append(problems, Problem{Key: k.ID, Message: err.Error()})
				continue
			}
			k.put(s, nv)
			s.explicit[k.ID] = true
		}
	}
	for name, rv := range top {
		if name == "schema_version" || name == "preferences_revision" || name == "preferences_hash" || slices.Contains(Groups, name) {
			continue
		}
		if s.extraTop == nil {
			s.extraTop = map[string]json.RawMessage{}
		}
		s.extraTop[name] = rv
		notes = append(notes, fmt.Sprintf("unknown entry %q is kept but not used", name))
	}
	slices.Sort(notes)
	if len(problems) == 0 {
		problems = s.crossProblems()
	}
	if len(problems) > 0 {
		slices.SortStableFunc(problems, func(a, b Problem) int { return strings.Compare(a.Key, b.Key) })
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
	return s, StateOK, nil, notes, ver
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

// encode renders s as the file's bytes: schema_version, the preservation
// revision and hash, each group with only the keys the user set (in table
// order), then unknown groups and entries, sorted. Output has one entry per line,
// two-space indents, lists on one line, and ends with a newline.
func (s *Settings) encode() []byte {
	top := []kv{
		{key: "schema_version", val: marshalValue(SchemaVersion)},
		{key: "preferences_revision", val: marshalValue(s.revision)},
		{key: "preferences_hash", val: marshalValue(s.Preservation.Hash())},
	}
	for _, g := range Groups {
		var members []kv
		for _, k := range KeysIn(g) {
			if s.explicit[k.ID] {
				members = append(members, kv{key: k.Name, val: marshalValue(k.get(s))})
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
	// differ only when the preservation group's content changed.
	Before, After PreferencesVersion
	// Notes are non-fatal facts from reading the file.
	Notes []string
}

// Modify is the one way to change the file. Under an exclusive lock on
// settings.lock it reads the file as it is now, calls change on that state,
// validates the result and writes it: so two instances that change different
// keys at the same time both keep their change, and neither overwrites the
// other with a stale copy. change should apply only what the user asked for
// (Set, SetValue, Reset). If change fails, nothing is written.
//
// It refuses, writing nothing, when the file has a newer schema
// (*ReadOnlyError) or is damaged (*InvalidError). It creates the directory
// (mode 0700) if needed, and does not create a file for a change that leaves
// the defaults as the only content.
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

func (st Store) modifyLocked(res LoadResult, change func(*Settings) error) (SaveInfo, error) {
	switch res.State {
	case StateNewer:
		return SaveInfo{}, &ReadOnlyError{Path: res.Path, FileSchema: res.FileSchema}
	case StateInvalid:
		return SaveInfo{}, &InvalidError{Path: res.Path, Problems: res.Problems}
	}
	s := res.Settings
	before := s.Preferences()
	if err := change(s); err != nil {
		return SaveInfo{}, err
	}
	if ps := s.Validate(); len(ps) > 0 {
		return SaveInfo{}, ps[0]
	}
	if h := s.Preservation.Hash(); h != s.loadedHash {
		s.revision++
		s.loadedHash = h
	}
	info := SaveInfo{Settings: s, Before: before, After: s.Preferences(), Notes: res.Notes}

	data := s.encode()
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
	if err := writeFileAtomic(st.Path(), data); err != nil {
		return SaveInfo{}, fmt.Errorf("write %s: %w", FileName, err)
	}
	info.Wrote = true
	return info, nil
}

// Recover is the full reset of a damaged file. Under the lock it checks the
// file again; if it is still not valid JSON or fails validation (but not if it
// is merely newer: that stays read-only), it renames it to
// settings.json.broken-<UTC time> and writes a fresh file of defaults. It
// returns the name the old file was moved to, or "" when the file was fine and
// nothing was done.
//
// The preferences revision continues from the old file's when that number can
// still be read, and goes up by one, because the content is unknown; if the old
// file is not JSON at all, it restarts at 1.
func (st Store) Recover(ctx context.Context) (movedTo string, err error) {
	lock, err := st.lock(ctx)
	if err != nil {
		return "", err
	}
	defer lock.Release()
	res := st.Load()
	switch res.State {
	case StateNewer:
		return "", &ReadOnlyError{Path: res.Path, FileSchema: res.FileSchema}
	case StateInvalid:
	default:
		return "", nil
	}
	base := 0
	var lenient struct {
		Revision json.RawMessage `json:"preferences_revision"`
	}
	if json.Unmarshal(res.raw, &lenient) == nil && lenient.Revision != nil {
		if n, err := parseInt(lenient.Revision); err == nil && n >= 0 {
			base = n
		}
	}
	stamp := time.Now().UTC().Format("20060102T150405Z")
	movedTo = st.Path() + ".broken-" + stamp
	for i := 2; ; i++ {
		if _, err := os.Lstat(movedTo); errors.Is(err, os.ErrNotExist) {
			break
		}
		movedTo = fmt.Sprintf("%s.broken-%s-%d", st.Path(), stamp, i)
	}
	if _, err := os.Lstat(st.Path()); err == nil {
		if err := replaceFile(st.Path(), movedTo); err != nil {
			return "", fmt.Errorf("move the damaged file aside: %w", err)
		}
	}
	s := newSettings(st.env)
	s.revision = base + 1
	if err := writeFileAtomic(st.Path(), s.encode()); err != nil {
		return movedTo, fmt.Errorf("write a fresh %s (the damaged one is kept as %s): %w", FileName, movedTo, err)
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
