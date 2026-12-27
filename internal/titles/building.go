// SPDX-License-Identifier: GPL-3.0-or-later

package titles

import (
	"slices"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cleanup"
)

// What the building of a final file (package building) needs of the library.

// Cleaner is what changes files for the library.
func (l *Library) Cleaner() *cleanup.Cleaner { return &l.clean }

// Hold keeps versions under their names while a final file is built from them: until release
// is called they are neither marked nor moved, whatever is kept of them.
func (l *Library) Hold(paths []string) (release func(), err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, p := range paths {
		if l.moves.has(p) {
			return nil, errMoving
		}
	}
	paths = slices.Clone(paths)
	for _, p := range paths {
		l.held[p]++
	}
	return func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		for _, p := range paths {
			if l.held[p]--; l.held[p] == 0 {
				delete(l.held, p)
			}
		}
	}, nil
}

// Folder is where the final file of the title goes that this version is of; see
// cleanup.Folder. It waits for the disk.
func (l *Library) Folder(path string, create bool) (dir string, made bool, err error) {
	if err := l.unmixed(path); err != nil {
		return "", false, err
	}
	t, _, err := l.title(path)
	if err != nil {
		return "", false, err
	}
	return cleanup.Folder(t, path, create)
}

// Placed takes a final file into the list that was just put into its folder.
func (l *Library) Placed(path string) {
	l.Check([]string{path})
	t, _, _ := l.title(path)
	l.tell(t, path)
}

// Beside is the other files of the title that a file belongs to: the versions, and those
// that are marked. listed is false if the file is in none of the person's folders.
func (l *Library) Beside(path string) (versions, marked []File, listed bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, files := range l.groupLocked() {
		at := slices.IndexFunc(files, func(f File) bool { return f.Path == path })
		if at < 0 {
			continue
		}
		versions, marked = split(slices.Delete(files, at, at+1))
		largestFirst(versions)
		return versions, marked, true
	}
	return nil, nil, false
}
