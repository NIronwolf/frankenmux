// SPDX-License-Identifier: GPL-3.0-or-later

package titles

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cleanup"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/opening"
)

// look walks a folder in the background and takes over what is new, changed or gone. The
// caller has the lock.
func (l *Library) look(f *folder) {
	ctx, stop := context.WithCancel(l.ctx)
	f.stop, f.looking = stop, true
	l.jobs.Go(func() {
		defer stop()
		seen := map[string]bool{}
		whole := l.walk(ctx, f.Path, func(files []File) { l.found(f, files, seen) })
		if ctx.Err() == nil {
			l.walked(f, seen, whole)
		}
	})
}

// found takes over files that a walk came by, and notes them in seen.
func (l *Library) found(f *folder, files []File, seen map[string]bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.foundLocked(f, files, seen)
}

func (l *Library) foundLocked(f *folder, files []File, seen map[string]bool) {
	for _, file := range files {
		seen[file.Path] = true
		if f.changed[file.Path] {
			continue // The list is newer than this walk.
		}
		if old, ok := f.files[file.Path]; !ok || old.Size != file.Size || old.Time != file.Time {
			file.As = old.As
			file.name = file.identify(f.Folder)
			f.files[file.Path] = file
			l.unsaved = true
		}
	}
	l.changed()
}

// walked ends a walk, which saw all there is if it is whole: other files are gone.
func (l *Library) walked(f *folder, seen map[string]bool, whole bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	// A share that is not there looks like an empty folder.
	if len(seen) == 0 && len(f.files) > 0 {
		whole = false
	}
	if whole {
		for p := range f.files {
			if !seen[p] && !f.changed[p] && !f.checked[p] {
				delete(f.files, p)
				l.unsaved = true
			}
		}
	}
	f.looking, f.problem = false, !whole
	l.changed()
}

// walk calls found with the videos of each directory, one call at a time. It reports
// whether all could be read.
func (l *Library) walk(ctx context.Context, root string, found func([]File)) bool {
	var wg sync.WaitGroup
	var mu sync.Mutex
	whole := true
	room := make(chan struct{}, walkers)
	var dir func(path string)
	dir = func(path string) {
		defer wg.Done()
		room <- struct{}{}
		defer func() { <-room }()
		if !l.ready(ctx) {
			return
		}
		entries, err := os.ReadDir(path)
		ok := err == nil
		var files []File
		for _, e := range entries {
			name := e.Name()
			if strings.HasPrefix(name, ".") {
				continue
			}
			at := filepath.Join(path, name)
			if e.IsDir() {
				if !isExtra(name) {
					wg.Add(1)
					go dir(at)
				}
				continue
			}
			if !isVersion(name) {
				continue
			}
			info, err := e.Info()
			if err == nil && info.Mode()&fs.ModeSymlink != 0 {
				info, err = os.Stat(at)
			}
			if err != nil {
				ok = false
			} else if info.Mode().IsRegular() {
				files = append(files, File{Path: at, Size: info.Size(), Time: info.ModTime().UnixNano()})
			}
		}
		mu.Lock()
		defer mu.Unlock()
		whole = whole && ok
		if len(files) > 0 {
			found(files)
		}
	}
	wg.Add(1)
	go dir(root)
	wg.Wait()
	return whole
}

// read reads the files of titles with several versions that are new or have changed, a few
// at a time.
func (l *Library) read() {
	type job struct {
		path        string
		size, time  int64
		facts, look bool
	}
	for l.ready(l.ctx) {
		// The titles that are not done yet first.
		var todo []job
		for _, done := range []bool{false, true} {
			for _, title := range l.View().Titles {
				for i := range title.Versions {
					if facts, look := title.needs(i); title.Done == done && (facts || look) && len(todo) < 16*readers {
						f := title.Versions[i]
						todo = append(todo, job{f.Path, f.Size, f.Time, facts, look})
					}
				}
			}
		}
		if len(todo) == 0 {
			select {
			case <-l.ctx.Done():
			case <-time.After(200 * time.Millisecond):
			}
			continue
		}
		var wg sync.WaitGroup
		next := make(chan job)
		for range readers {
			wg.Go(func() {
				for j := range next {
					if !l.ready(l.ctx) {
						continue
					}
					var facts *Facts
					var look string
					failed := false
					if j.facts {
						if s, err := l.o.Probe(l.ctx, j.path); err == nil {
							facts = newFacts(s)
						} else {
							failed = true
						}
					}
					if j.look {
						var err error
						look, err = l.o.Look(l.ctx, j.path)
						failed = failed || err != nil
					}
					if l.ctx.Err() != nil {
						continue
					}
					l.mu.Lock()
					for _, f := range l.folders {
						file, ok := f.files[j.path]
						if !ok || file.Size != j.size || file.Time != j.time {
							continue
						}
						if facts != nil {
							file.Facts = facts
						}
						if look != "" {
							file.Look = look
						}
						file.failed = failed
						f.files[j.path] = file
						l.unsaved = true
					}
					l.mu.Unlock()
					l.changed()
				}
			})
		}
		for _, j := range todo {
			next <- j
		}
		close(next)
		wg.Wait()
		l.build() // What is read now must not be asked for again.
	}
}

// isVersion reports whether a name is that of a video that counts, marked or not. A marked
// one has its video extension before the mark.
func isVersion(name string) bool {
	name = cleanup.Original(name)
	ext := filepath.Ext(name)
	return !strings.HasPrefix(name, ".") && slices.Contains(opening.Extensions, strings.ToLower(ext)) && !extraFile.MatchString(strings.TrimSuffix(name, ext))
}
