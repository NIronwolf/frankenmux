// SPDX-License-Identifier: GPL-3.0-or-later

package titles

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cleanup"
)

// Marked is a file that is marked for deletion, from this run or an earlier one, or by
// hand, with the title it was matched to. The match goes by names and can be wrong.
type Marked struct {
	File
	Key   string
	Group string
	Name  string
	Year  int
	// Stays is the versions of the title that are not marked, as last seen.
	Stays []File
}

// Deleted is what became of a marked file: it is gone, or Err says why not.
type Deleted struct {
	Marked
	Err error
}

// The calls below change files (package cleanup has the rules). They wait for the disk, so
// they are not for the window thread, and the view has the change when they return. Their
// errors are sentences for the person.

// Mark marks a version for deletion, as it was shown. It returns the file as it is now,
// which Unmark takes.
func (l *Library) Mark(f File) (File, error) {
	if err := l.busy(f.Path); err != nil {
		return File{}, err
	}
	if err := l.unmixed(f.Path); err != nil {
		return File{}, err
	}
	t, _, err := l.title(f.Path)
	if err != nil {
		return File{}, err
	}
	now, err := l.clean.Mark(t, shown(f))
	if err != nil {
		return File{}, err
	}
	first := l.replace(f, now)
	l.tell(t, now.Path)
	return first, nil
}

// Unmark takes the mark off again.
func (l *Library) Unmark(f File) (File, error) {
	now, err := l.clean.Unmark(shown(f))
	if err != nil {
		return File{}, err
	}
	first := l.replace(f, now)
	t, _, _ := l.title(now.Path)
	l.tell(t, now.Path)
	return first, nil
}

// tell has Options.Changed know of a changed file, if that is in the main library.
func (l *Library) tell(t cleanup.Title, path string) {
	if l.o.Changed == nil || t.Main == "" || !within(t.Main, path) {
		return
	}
	others := slices.Clone(t.Marked)
	for _, f := range t.Versions {
		others = append(others, f.Path)
	}
	l.o.Changed(path, others)
}

var (
	errMoving   = errors.New("It is being moved to the main library")
	errBuilding = errors.New("It is needed for a final file that is being built")
)

// move puts a version into the main library; see cleanup.Cleaner.Move. If Moved.File has a
// path it is there, also with an error.
func (l *Library) move(ctx context.Context, f File, progress func(cleanup.Progress)) (cleanup.Moved, error) {
	if err := l.unmixed(f.Path); err != nil {
		return cleanup.Moved{}, err
	}
	t, _, err := l.title(f.Path)
	if err != nil {
		return cleanup.Moved{}, err
	}
	m, err := l.clean.Move(ctx, t, shown(f), progress)
	switch {
	case m.File.Path == "":
	case m.Original.Path != "":
		l.replace(f, m.File, m.Original)
	case err != nil: // The copy is there, and the original has kept its name.
		l.replace(f, m.File, shown(f))
	default:
		l.replace(f, m.File)
	}
	if m.File.Path != "" {
		l.follow(shown(f), m.File)
		l.tell(t, m.File.Path)
	}
	return m, err
}

// Delete deletes for good exactly these files, which the person saw and confirmed. It says
// for each what became of it. When ctx ends the rest is left alone.
func (l *Library) Delete(ctx context.Context, files []Marked) []Deleted {
	out := make([]Deleted, len(files))
	for i, f := range files {
		out[i].Marked = f
		if ctx.Err() != nil {
			out[i].Err = errors.New("Stopped before this one")
			continue
		}
		t, key, err := l.title(f.Path)
		if err == nil && key != f.Key {
			err = errors.New("It belongs to another title now")
		}
		if err == nil {
			err = l.unmixed(f.Path)
		}
		if err == nil {
			err = l.clean.Delete(t, shown(f.File))
		}
		if err == nil {
			l.replace(f.File)
			l.tell(t, f.Path)
		}
		out[i].Err = err
	}
	return out
}

func shown(f File) cleanup.File { return cleanup.File{Path: f.Path, Size: f.Size, Time: f.Time} }

// title is what the list knows of the title that a file belongs to.
func (l *Library) title(path string) (t cleanup.Title, key string, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	t.Kept = l.needed
	group := l.ownerLocked(path).Group
	for _, f := range l.folders {
		t.Folders = append(t.Folders, f.Path)
		switch {
		case !f.Main:
		case f.Group == group:
			t.Main, t.MainUsed = f.Path, len(f.files) > 0
		default:
			t.Mains = append(t.Mains, f.Path)
		}
	}
	for key, files := range l.groupLocked() {
		if !slices.ContainsFunc(files, func(f File) bool { return f.Path == path }) {
			continue
		}
		largestFirst(files)
		for _, f := range files {
			if cleanup.IsMarked(f.Path) {
				t.Marked = append(t.Marked, f.Path)
			} else {
				t.Versions = append(t.Versions, shown(f))
			}
		}
		return t, key, nil
	}
	return t, "", errors.New("The file is not in the list any more")
}

// replace puts files in the place of one, without another look at the folders. It returns
// the first of them.
func (l *Library) replace(old File, with ...cleanup.File) (first File) {
	l.mu.Lock()
	defer l.mu.Unlock()
	// What was read of the content is still true, and the list may know more by now.
	for _, f := range l.folders {
		if known, ok := f.files[old.Path]; ok && known.Size == old.Size && known.Time == old.Time {
			old = known
		}
	}
	as := func(w cleanup.File) File {
		file := old
		file.Path, file.Size, file.Time = w.Path, w.Size, w.Time
		switch was, now := filepath.Base(cleanup.Original(cmp.Or(old.As, old.Path))), filepath.Base(cleanup.Original(w.Path)); {
		case was == now:
			file.As = ""
		case filepath.Dir(w.Path) != filepath.Dir(old.Path): // It arrived as "name (2)".
			file.As = filepath.Join(filepath.Dir(w.Path), was)
		}
		return file
	}
	for _, f := range l.folders {
		if f.changed == nil {
			f.changed = map[string]bool{}
		}
		f.changed[old.Path] = true
		delete(f.files, old.Path)
		for _, w := range with {
			f.changed[w.Path] = true
			if within(f.Path, w.Path) {
				file := as(w)
				file.name = file.identify(f.Folder)
				f.files[w.Path] = file
			}
		}
	}
	l.unsaved = true
	l.buildLocked()
	if len(with) > 0 {
		first = as(with[0])
	}
	return first
}

func within(folder, path string) bool {
	sep := string(filepath.Separator)
	return strings.HasPrefix(path, strings.TrimSuffix(folder, sep)+sep)
}

// split takes the marked files out of those of a title.
func split(files []File) (versions, marked []File) {
	for _, f := range files {
		if cleanup.IsMarked(f.Path) {
			marked = append(marked, f)
		} else {
			versions = append(versions, f)
		}
	}
	slices.SortFunc(marked, func(a, b File) int { return strings.Compare(a.Path, b.Path) })
	return
}

func sortMarked(m []Marked) {
	slices.SortFunc(m, func(a, b Marked) int {
		return cmp.Or(strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), cmp.Compare(a.Year, b.Year), strings.Compare(a.Path, b.Path))
	})
}

// Of is the title that a file belongs to, as the list shows it. Of one that has marked files
// only, just these and its name are there. ok is false if it has one version and nothing else.
func (v *View) Of(path string) (t Title, ok bool) {
	at := func(f File) bool { return f.Path == path }
	for _, t := range v.Titles {
		if slices.ContainsFunc(t.Versions, at) || slices.ContainsFunc(t.Marked, at) {
			return t, true
		}
	}
	i := slices.IndexFunc(v.Marked, func(m Marked) bool { return m.Path == path })
	if i < 0 {
		return Title{}, false
	}
	t = Title{Key: v.Marked[i].Key, Group: v.Marked[i].Group, Name: v.Marked[i].Name, Year: v.Marked[i].Year}
	for _, m := range v.Marked {
		if m.Key == t.Key {
			t.Marked = append(t.Marked, m.File)
		}
	}
	return t, true
}

// Place is what the list knows of a file that is open.
type Place struct {
	File   File // As listed; without a path if it is not.
	Folder bool // It is in one of the person's folders.
	Main   bool // It is in the main library of its group.
	HasOne bool // Its group has a main library. For a file in no folder, any group.
	Moving bool // To there, or waiting for it.
	Held   bool // A final file is being built from it.
}

// Places looks files up in the list.
func (l *Library) Places(paths []string) []Place {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]Place, len(paths))
	mains := map[string]bool{} // By group.
	for _, f := range l.folders {
		mains[f.Group] = mains[f.Group] || f.Main
		for i, p := range paths {
			if file, ok := f.files[p]; ok {
				out[i].File = file
			}
		}
	}
	for i, p := range paths {
		in := l.ownerLocked(p)
		out[i].Folder, out[i].Main, out[i].HasOne = in.Path != "", in.Main, mains[in.Group]
		if in.Path == "" {
			out[i].HasOne = slices.Contains(slices.Collect(maps.Values(mains)), true)
		}
		out[i].Moving, out[i].Held = l.moves.has(p), l.held[p] > 0
	}
	return out
}

// Check looks at files that are opened, so that the list has them as they are now. It waits
// for the disk.
func (l *Library) Check(paths []string) {
	for _, p := range paths {
		if !isVersion(filepath.Base(p)) {
			continue
		}
		s, err := os.Lstat(p)
		if err != nil || !s.Mode().IsRegular() {
			continue
		}
		l.mu.Lock()
		for _, f := range l.folders {
			if within(f.Path, p) && !f.changed[p] {
				if f.checked == nil {
					f.checked = map[string]bool{}
				}
				f.checked[p] = true
				l.foundLocked(f, []File{{Path: p, Size: s.Size(), Time: s.ModTime().UnixNano()}}, map[string]bool{})
			}
		}
		l.mu.Unlock()
	}
	l.build()
}
