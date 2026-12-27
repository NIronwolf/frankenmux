// SPDX-License-Identifier: GPL-3.0-or-later

package titles

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Group is folders whose files are matched with each other, and with no others (issue 203).
// It has at most one main library, which is one of its folders.
type Group struct {
	ID   string `json:"id"` // Never changes and is never used again.
	Name string `json:"name"`
	Kind Kind   `json:"kind"` // Never changes either.
}

// grouped is the groups and folders as they are saved.
type grouped struct {
	Groups  []Group  `json:"groups"`
	Folders []Folder `json:"folders"`
}

func (l *Library) groupsPath() string { return filepath.Join(l.o.Config, "groups.json") }

// foldersPath is where versions of the program without groups had a list of folders.
func (l *Library) foldersPath() string { return filepath.Join(l.o.Config, "folders.json") }

// retiredPath is where that list goes once there are groups.
func (l *Library) retiredPath() string { return filepath.Join(l.o.Config, "folders.old.json") }

// readFolders reads the groups and returns the folders. The list of an older version of the
// program becomes one group for each kind in it. Nothing is written until the person changes
// something, so until then that version still finds its list.
func (l *Library) readFolders() []Folder {
	var g grouped
	missing := func(path string) bool {
		_, err := os.Lstat(path)
		return errors.Is(err, fs.ErrNotExist)
	}
	switch {
	case !missing(l.groupsPath()):
		l.load(l.groupsPath(), &g)
	case !missing(l.foldersPath()):
		l.load(l.foldersPath(), &g.Folders)
	default: // The first saving of groups got no further.
		l.load(l.retiredPath(), &g.Folders)
	}
	l.groups = g.Groups
	for i, f := range g.Folders {
		g.Folders[i] = l.groupedLocked(f)
	}
	return g.Folders
}

// saveGroupsLocked saves the groups and folders. An older version of the program knows one main
// library and would take one of several, so that the files in the others could be marked
// without a replacement. So its list goes first; without one it changes no file.
func (l *Library) saveGroupsLocked() {
	if err := os.Rename(l.foldersPath(), l.retiredPath()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		l.o.Warn(err.Error())
		return
	}
	g := grouped{Groups: l.groups}
	for _, f := range l.folders {
		g.Folders = append(g.Folders, f.Folder)
	}
	l.save(l.groupsPath(), g)
}

// groupedLocked is a folder with its group: the one it names if that is there and of its
// kind, else the usual one of its kind, which is made if it is not there.
func (l *Library) groupedLocked(f Folder) Folder {
	f = l.inGroupLocked(f)
	if !slices.ContainsFunc(l.groups, func(g Group) bool { return g.ID == f.Group }) {
		name := map[Kind]string{Movies: "Movies", Generic: "Generic"}[f.Kind]
		if name == "" {
			name = string(f.Kind)
		}
		l.groups = append(l.groups, Group{f.Group, name, f.Kind})
	}
	return f
}

// inGroupLocked does so without making a group.
func (l *Library) inGroupLocked(f Folder) Folder {
	if f.Kind == "" {
		f.Kind = Generic
	}
	if !slices.ContainsFunc(l.groups, func(g Group) bool { return g.ID == f.Group && g.Kind == f.Kind }) {
		f.Group = string(f.Kind)
	}
	return f
}

// keyPrefix is what the keys of a group's titles begin with. The usual groups have none:
// their keys are those from before there were groups, and what was saved by them still counts.
func keyPrefix(f Folder) string {
	if f.Group == string(f.Kind) {
		return ""
	}
	return f.Group + ":"
}

// PutGroup adds a group, if g has no ID, or gives the one with that ID another name. It
// returns the group.
func (l *Library) PutGroup(g Group) (Group, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.fixedLocked(); err != nil {
		return g, err
	}
	if g.Name = strings.TrimSpace(g.Name); g.Name == "" {
		return g, errors.New("the group has no name")
	}
	if g.ID == "" {
		if g.Kind != Movies && g.Kind != Generic {
			return g, errors.New("the group has no type")
		}
		g.ID = "g" + strconv.FormatInt(time.Now().UnixNano(), 36)
		for slices.ContainsFunc(l.groups, func(h Group) bool { return h.ID == g.ID }) {
			g.ID += "x" // The clock of Windows can stand still for a while.
		}
		l.groups = append(l.groups, g)
	} else {
		i := slices.IndexFunc(l.groups, func(h Group) bool { return h.ID == g.ID })
		if i < 0 {
			return g, errors.New("this group is not there any more")
		}
		l.groups[i].Name = g.Name
		g = l.groups[i]
	}
	l.foldersChanged()
	return g, nil
}

// RemoveGroup forgets a group that has no folders.
func (l *Library) RemoveGroup(id string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.fixedLocked(); err != nil {
		return err
	}
	if slices.ContainsFunc(l.folders, func(f *folder) bool { return f.Group == id }) {
		return errors.New("this group still has folders")
	}
	l.groups = slices.DeleteFunc(l.groups, func(g Group) bool { return g.ID == id })
	l.foldersChanged()
	return nil
}

// ownerLocked is the innermost folder around a file, whose group the file belongs to; one
// without a path if it is in none.
func (l *Library) ownerLocked(path string) (in Folder) {
	for _, f := range l.folders {
		if len(f.Path) > len(in.Path) && within(f.Path, path) {
			in = f.Folder
		}
	}
	return in
}

// InGroup is the titles of a group, or all of them without an ID.
func InGroup(titles []Title, id string) []Title {
	if id == "" {
		return titles
	}
	var out []Title
	for _, t := range titles {
		if t.Group == id {
			out = append(out, t)
		}
	}
	return out
}

// ErrFixed is why folders and groups cannot be changed now.
var ErrFixed = errors.New("A file is being moved into its folder. Folders and groups can be changed when that is done")

func (l *Library) fixedLocked() error {
	if l.moves.now.Path != "" || l.placing > 0 {
		return ErrFixed
	}
	return nil
}

// Placing keeps folders and groups as they are while a final file goes to its folder, until
// done is called.
func (l *Library) Placing() (done func()) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.placing++
	return func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.placing--
	}
}

// located is a folder with where it really is.
type located struct {
	Folder
	real string
	info os.FileInfo // nil if it cannot be read.
}

// locate waits for the disk. Of a folder that cannot be read there is only the path.
func locate(f Folder) located {
	info, _ := os.Stat(f.Path)
	return located{f, realPath(f.Path), info}
}

// realPath is a path without links, for comparing.
func realPath(path string) string {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	if path = filepath.Clean(path); runtime.GOOS == "windows" {
		path = strings.ToLower(path)
	}
	return path
}

// mixes is why two folders cannot be in two groups, or nil: they are the same, or one is in the
// other in a way that their paths do not show. Else a file could count in both groups.
func (a located) mixes(b located) error {
	hidden := func(out, in located) bool { return within(out.real, in.real) && !within(out.Path, in.Path) }
	switch {
	case a.Group == b.Group:
	case a.real == b.real, a.info != nil && b.info != nil && os.SameFile(a.info, b.info):
		return fmt.Errorf("%s and %s are the same folder, and in two groups", a.Path, b.Path)
	case hidden(a, b), hidden(b, a):
		return fmt.Errorf("%s and %s are in two groups, but one is inside the other", a.Path, b.Path)
	}
	return nil
}

func (l *Library) foldersNow() []Folder {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]Folder, len(l.folders))
	for i, f := range l.folders {
		out[i] = f.Folder
	}
	return out
}

// CheckPut is why a folder, whose path is from CheckFolder, cannot be put in the place of the
// one at was. It is to be called before Put, and waits for the disk.
func (l *Library) CheckPut(was string, to Folder) error {
	l.mu.Lock()
	to = l.inGroupLocked(to)
	l.mu.Unlock()
	at := locate(to)
	for _, f := range l.foldersNow() {
		if f.Path != was && f.Group != to.Group {
			if err := at.mixes(locate(f)); err != nil {
				return err
			}
		}
	}
	return nil
}

// unmixed is why nothing may be done with a file: one of its folders, or the main library of
// its group, is in another group too, from before that was refused. It waits for the disk.
func (l *Library) unmixed(path string) error {
	l.mu.Lock()
	group := l.ownerLocked(path).Group
	l.mu.Unlock()
	var own, others []Folder
	for _, f := range l.foldersNow() {
		switch {
		case f.Group != group:
			others = append(others, f)
		case f.Main || within(f.Path, path):
			own = append(own, f)
		}
	}
	if len(own) == 0 || len(others) == 0 {
		return nil
	}
	at := make([]located, len(others))
	for i, f := range others {
		at[i] = locate(f)
	}
	for _, f := range own {
		f := locate(f)
		for _, o := range at {
			if err := f.mixes(o); err != nil {
				return fmt.Errorf("%w. Remove one of them from the list of folders first", err)
			}
		}
	}
	return nil
}

// OfAnother reports whether dir belongs to another group than the version at path. It waits
// for the disk.
func (l *Library) OfAnother(path, dir string) bool {
	l.mu.Lock()
	group := l.ownerLocked(path).Group
	l.mu.Unlock()
	var in located
	file := filepath.Join(realPath(dir), "x")
	for _, f := range l.foldersNow() {
		if f := locate(f); len(f.real) > len(in.real) && within(f.real, file) {
			in = f
		}
	}
	return in.Path != "" && in.Group != group
}
