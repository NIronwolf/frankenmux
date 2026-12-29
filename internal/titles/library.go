// SPDX-License-Identifier: GPL-3.0-or-later

package titles

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cleanup"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
)

// Folder is one that the person added. The versions of a title can be in any folder of its
// group.
type Folder struct {
	Path  string `json:"path"`
	Kind  Kind   `json:"kind"`            // That of the group.
	Main  bool   `json:"main,omitempty"`  // The main library of the group; one folder at most.
	Group string `json:"group,omitempty"` // The ID of the group.
}

// File is one version, as it was when it was last looked at.
type File struct {
	Path string `json:"p"`
	Size int64  `json:"s"`
	Time int64  `json:"m"` // Of the last change, in nanoseconds.
	// Facts is nil and Look empty until they are read, which is only done where needed.
	Facts *Facts `json:"f,omitempty"`
	Look  string `json:"h,omitempty"` // A hash of a few pieces of the content.
	// As is the path that its name is matched by, if not its own: it got " (2)" on its way
	// into the main library.
	As string `json:"a,omitempty"`

	// Number is that of the version within its title, from 1: by bit rate, marked for deletion or
	// not, as a comparison numbers them.
	Number int `json:"-"`

	name   name
	failed bool // Not to be read again in this run.
}

// Title is a film or anything else that there is more than one version of, or was before
// the others were marked for deletion. Only Marked has the marked ones.
type Title struct {
	Key      string // With the group in it: a film in two groups is two titles.
	Group    string // The ID of the group.
	Name     string
	Year     int // 0 if the names do not say.
	Versions []File
	Marked   []File
	Size     int64  // Of all of them.
	Easy     string // Why it is an easy one, or "".
	Note     string // The same in a few words.
	Seen     bool   // It was opened.
	Done     bool

	match string // What a search looks in.
}

// FolderState is a folder with what is known about it now.
type FolderState struct {
	Folder
	Files   int
	Looking bool
	Problem bool // Not everything in it could be read.
}

// View is what there is to show. It never changes; a new one takes its place.
type View struct {
	Titles     []Title // By name.
	Groups     []Group
	Folders    []FolderState
	Marked     []Marked // All files marked for deletion, by title, and their size.
	MarkedSize int64
	Total      int // Those with one version included.
	Reading    int // Files that are still to be read.
}

// Options say where a library keeps its files and how it reads media.
type Options struct {
	Config string // The directory for the folders.
	Data   string // For what the person said about the titles.
	Cache  string // For what was read; it can be deleted at any time.
	// Probe reads what is in a file, and Look a hash of a few pieces of it.
	Probe func(ctx context.Context, path string) (media.Source, error)
	Look  func(ctx context.Context, path string) (string, error)
	Warn  func(string)
	// Changed is told of each file in the main library that this program has placed, renamed
	// or deleted, under its name now, with the other files of its title. It must not wait.
	Changed func(path string, others []string)
	// Rename is in place of the system's, for tests.
	Rename func(from, to string) error
}

const (
	walkers = 8 // Directories read at the same time,
	readers = 4 // and files.

	saveEvery = 20 * time.Second
	cacheForm = 3 // Raise it when Facts or the reading of names means something else.
)

type mark struct {
	Seen bool   `json:"seen,omitempty"`
	Done bool   `json:"done,omitempty"`
	Of   int    `json:"of,omitempty"` // How many versions there were when it was done.
	Kept []kept `json:"kept,omitempty"`
}

// done reports whether a title with n versions still is: a new one opens it again.
func (m mark) done(n int) bool { return m.Done && n <= m.Of }

type folder struct {
	Folder
	files   map[string]File
	changed map[string]bool // Renamed or deleted by this program: a walk may have seen them before.
	checked map[string]bool // Looked at by Check: there, even if a walk came by before that.
	looking bool
	problem bool
	stop    context.CancelFunc
}

// Library is the titles in the person's folders.
type Library struct {
	o     Options
	clean cleanup.Cleaner
	view  atomic.Pointer[View]

	ctx    context.Context
	cancel context.CancelFunc
	jobs   sync.WaitGroup
	start  sync.Once
	paused atomic.Bool
	wake   chan struct{} // Something changed.

	mu      sync.Mutex // Guards what follows.
	groups  []Group
	folders []*folder
	moves   moves
	placing int            // Final files that are on their way to their folder.
	held    map[string]int // By how many builds.
	marks   map[string]mark
	unsaved bool
}

// Open reads what is known. Nothing is scanned before Start.
func Open(o Options) *Library {
	if o.Warn == nil {
		o.Warn = func(string) {}
	}
	l := &Library{o: o, clean: cleanup.Cleaner{Dir: o.Data, Warn: o.Warn, Rename: o.Rename}, wake: make(chan struct{}, 1), held: map[string]int{}, marks: map[string]mark{}}
	l.ctx, l.cancel = context.WithCancel(context.Background())
	list := l.readFolders()
	l.load(l.marksPath(), &l.marks)
	var c cached
	l.load(l.cachePath(), &c)
	switch c.Form {
	case cacheForm:
	case 2: // It only had fewer facts, so the titles need not be gone until all is read again.
		for _, files := range c.Folders {
			for i := range files {
				files[i].Facts = nil
			}
		}
	default:
		c.Folders = nil
	}
	for _, f := range list {
		k := &folder{Folder: f, files: map[string]File{}}
		for _, file := range c.Folders[f.Path] {
			file.name = file.identify(f)
			k.files[file.Path] = file
		}
		l.folders = append(l.folders, k)
	}
	l.build()
	return l
}

// cached is the list of files as it is kept between runs, by folder.
type cached struct {
	Form    int
	Folders map[string][]File
}

func (l *Library) marksPath() string { return filepath.Join(l.o.Data, "titles.json") }
func (l *Library) cachePath() string { return filepath.Join(l.o.Cache, "titles.json") }

func (l *Library) load(path string, to any) {
	b, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(b, to)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		l.o.Warn(fmt.Sprintf("%s: %v", path, err))
	}
}

func (l *Library) save(path string, v any) {
	b, err := json.Marshal(v)
	if err == nil {
		err = os.MkdirAll(filepath.Dir(path), 0o700)
	}
	if err == nil {
		part := fmt.Sprintf("%s.%d.part", path, os.Getpid())
		if err = os.WriteFile(part, b, 0o600); err == nil {
			err = os.Rename(part, path)
		}
		if err != nil {
			os.Remove(part)
		}
	}
	if err != nil {
		l.o.Warn(fmt.Sprintf("%s: %v", path, err))
	}
}

// Start looks for changes in all folders, in the background. Only the first call counts.
func (l *Library) Start() {
	l.start.Do(func() {
		l.mu.Lock()
		for _, f := range l.folders {
			l.look(f)
		}
		l.buildLocked()
		l.mu.Unlock()
		l.jobs.Go(l.keepView)
		l.jobs.Go(l.read)
	})
}

// Pause has the reading of media and folders wait, or go on. A title that plays from the
// same disk then has it for itself.
func (l *Library) Pause(on bool) { l.paused.Store(on) }

// Close ends the background work and keeps what was read.
func (l *Library) Close() {
	l.mu.Lock()
	l.moves.closed = true // No new one begins after this.
	l.mu.Unlock()
	l.cancel()
	l.jobs.Wait()
	l.saveFiles()
}

// Probe reads what is in a file, as Options has it. It waits for the disk.
func (l *Library) Probe(ctx context.Context, path string) (media.Source, error) {
	return l.o.Probe(ctx, path)
}

// View is what there is to show now.
func (l *Library) View() *View { return l.view.Load() }

func (l *Library) changed() {
	select {
	case l.wake <- struct{}{}:
	default:
	}
}

// ready waits while the library is paused. It reports false when the work is to end.
func (l *Library) ready(ctx context.Context) bool {
	for l.paused.Load() && ctx.Err() == nil {
		select {
		case <-ctx.Done():
		case <-time.After(50 * time.Millisecond):
		}
	}
	return ctx.Err() == nil
}

// CheckFolder is the full path of a folder that can be added. On a share it can take a while.
func CheckFolder(path string) (string, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	s, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !s.IsDir() {
		return "", fmt.Errorf("%s is not a folder", path)
	}
	return path, nil
}

// Put adds a folder that CheckFolder and CheckPut have nothing against, or puts it in the place of the one
// at was. It goes into to.Group, or without one of that kind into the usual one of its kind.
func (l *Library) Put(was string, to Folder) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.fixedLocked(); err != nil {
		return err
	}
	if to.Path != was && l.folder(to.Path) != nil {
		return errors.New("this folder is in the list already")
	}
	to = l.groupedLocked(to)
	if to.Main {
		for _, f := range l.folders {
			f.Main = f.Main && f.Group != to.Group
		}
	}
	old := l.folder(was)
	switch {
	case old != nil && to.Path == was:
		if old.Kind != to.Kind {
			for p, file := range old.files {
				file.name = file.identify(to)
				old.files[p] = file
			}
		}
		old.Kind, old.Main, old.Group = to.Kind, to.Main, to.Group // Not the path: the scan reads it without the lock.
	default:
		f := &folder{Folder: to, files: map[string]File{}}
		if old == nil {
			l.folders = append(l.folders, f)
		} else {
			if old.stop != nil {
				old.stop()
			}
			l.folders[slices.Index(l.folders, old)] = f
			l.unsaved = true
		}
		l.look(f)
	}
	l.foldersChanged()
	return nil
}

// Remove forgets a folder. Its files stay as they are.
func (l *Library) Remove(path string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.fixedLocked(); err != nil {
		return err
	}
	if f := l.folder(path); f != nil {
		if f.stop != nil {
			f.stop()
		}
		l.folders = slices.DeleteFunc(l.folders, func(g *folder) bool { return g == f })
		l.unsaved = true
		l.foldersChanged()
	}
	return nil
}

func (l *Library) folder(path string) *folder {
	for _, f := range l.folders {
		if f.Path == path {
			return f
		}
	}
	return nil
}

func (l *Library) foldersChanged() {
	l.saveGroupsLocked()
	l.buildLocked()
	l.changed()
}

// Seen notes that a title was opened.
func (l *Library) Seen(key string) { l.mark(key, func(m *mark) { m.Seen = true }) }

// ToggleDone marks a title as done, or no longer.
func (l *Library) ToggleDone(key string) {
	n := 0
	for _, t := range l.View().Titles {
		if t.Key == key {
			n = len(t.Versions)
		}
	}
	l.mark(key, func(m *mark) { m.Done, m.Of = !m.done(n), n })
}

// SetDone is that for one that is done or not as was says. It reports false, and changes nothing, for
// others: another window or a new version can have changed it.
func (l *Library) SetDone(key string, was, done bool) (ok bool) {
	i := slices.IndexFunc(l.View().Titles, func(t Title) bool { return t.Key == key })
	if i < 0 {
		return false
	}
	n := len(l.View().Titles[i].Versions)
	l.mark(key, func(m *mark) {
		if ok = m.done(n) == was; ok {
			m.Done, m.Of = done, n
		}
	})
	return ok
}

func (l *Library) mark(key string, change func(*mark)) {
	l.mu.Lock()
	defer l.mu.Unlock()
	// Another window may have marked titles since.
	if err := l.readMarksLocked(); err != nil {
		l.o.Warn(fmt.Sprintf("%s: %v", l.marksPath(), err))
	}
	m := l.marks[key]
	change(&m)
	l.marks[key] = m
	l.save(l.marksPath(), l.marks)
	// Only the one title is new in the view.
	v := *l.view.Load()
	if i := slices.IndexFunc(v.Titles, func(f Title) bool { return f.Key == key }); i >= 0 {
		v.Titles = slices.Clone(v.Titles)
		v.Titles[i].Seen, v.Titles[i].Done = m.Seen, m.done(len(v.Titles[i].Versions))
		l.view.Store(&v)
	}
}

// keepView makes the view anew when something has changed, but not all the time.
func (l *Library) keepView() {
	saved := time.Now()
	for {
		select {
		case <-l.ctx.Done():
			return
		case <-l.wake:
			l.build()
		case <-time.After(saveEvery):
		}
		if time.Since(saved) > saveEvery {
			l.saveFiles()
			saved = time.Now()
		}
		select {
		case <-l.ctx.Done():
			return
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func (l *Library) saveFiles() {
	l.mu.Lock()
	if !l.unsaved {
		l.mu.Unlock()
		return
	}
	l.unsaved = false
	c := cached{Form: cacheForm, Folders: map[string][]File{}}
	for _, f := range l.folders {
		c.Folders[f.Path] = slices.Collect(maps.Values(f.files))
	}
	l.mu.Unlock()
	l.save(l.cachePath(), c)
}

func (l *Library) build() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.buildLocked()
}

// groupLocked puts the files together that belong to one title, by its key. Marked ones
// are among them. Only files of one group come together.
func (l *Library) groupLocked() map[string][]File {
	// A file that is in two of the folders counts once, for the inner one, and so for the
	// group of that.
	inner := slices.Clone(l.folders)
	slices.SortStableFunc(inner, func(a, b *folder) int { return cmp.Compare(len(b.Path), len(a.Path)) })
	nested := false
	for i, f := range inner {
		for _, g := range inner[i+1:] {
			nested = nested || within(g.Path, f.Path)
		}
	}
	groups := map[string][]File{}
	ids := map[string]string{} // The IMDb ID that goes with a title and year; "" if there are several.
	each := func(do func(prefix string, file File)) {
		seen := map[string]bool{}
		for i, f := range inner {
			prefix := keyPrefix(f.Folder)
			for _, file := range f.files {
				if nested {
					if seen[file.Path] {
						continue
					}
					seen[file.Path] = true
					// The inner folder may not have been walked yet.
					if slices.ContainsFunc(inner[:i], func(g *folder) bool { return g.Group != f.Group && within(g.Path, file.Path) }) {
						continue
					}
				}
				do(prefix, file)
			}
		}
	}
	each(func(prefix string, file File) {
		if n := file.name; n.id != "" {
			if id, ok := ids[prefix+n.key]; ok && id != n.id {
				ids[prefix+n.key] = ""
			} else {
				ids[prefix+n.key] = n.id
			}
		}
	})
	each(func(prefix string, file File) {
		key := prefix + cmp.Or(file.name.id, ids[prefix+file.name.key], file.name.key)
		groups[key] = append(groups[key], file)
	})
	return groups
}

// buildLocked makes the view.
func (l *Library) buildLocked() {
	v := &View{Groups: slices.Clone(l.groups)}
	for key, files := range l.groupLocked() {
		largestFirst(files)
		for i := range files {
			files[i].Number = i + 1
		}
		versions, marked := split(files)
		title := Title{Key: key, Group: l.ownerLocked(files[0].Path).Group, Versions: versions, Marked: marked, Seen: l.marks[key].Seen, Done: l.marks[key].done(len(versions))}
		for _, file := range slices.Concat(versions, marked) {
			if n := file.name; title.Name == "" || title.Year == 0 && n.year != 0 {
				title.Name, title.Year = n.title, n.year
			}
		}
		for _, file := range marked {
			v.Marked = append(v.Marked, Marked{file, key, title.Group, title.Name, title.Year, versions})
			v.MarkedSize += file.Size
		}
		if len(versions) == 0 {
			continue
		}
		v.Total++
		if len(files) < 2 {
			continue
		}
		for _, file := range title.Files() {
			title.Size += file.Size
			if facts, look := title.needs(file); facts || look {
				v.Reading++
			}
		}
		title.Easy, title.Note = easy(title.Versions)
		title.match = fold(title.Name)
		if title.Year > 0 {
			title.match += fmt.Sprintf(" %d", title.Year)
		}
		v.Titles = append(v.Titles, title)
	}
	slices.SortFunc(v.Titles, func(a, b Title) int {
		return cmp.Or(strings.Compare(a.match, b.match), strings.Compare(a.Key, b.Key))
	})
	sortMarked(v.Marked)
	for _, f := range l.folders {
		n := 0
		for p := range f.files {
			if !cleanup.IsMarked(p) {
				n++
			}
		}
		v.Folders = append(v.Folders, FolderState{f.Folder, n, f.looking, f.problem})
	}
	l.view.Store(v)
}

// largestFirst sorts the versions of a title by bit rate, as the panel does with an open
// title. Until all of them are read they go by size.
func largestFirst(files []File) {
	read := !slices.ContainsFunc(files, func(f File) bool { return f.Facts == nil && !f.failed })
	rate := func(f File) int64 {
		if !read || f.Facts == nil {
			return 0
		}
		return cmp.Or(f.Facts.VideoRate, f.Facts.Rate)
	}
	slices.SortFunc(files, func(a, b File) int {
		return cmp.Or(cmp.Compare(rate(b), rate(a)), cmp.Compare(b.Size, a.Size), strings.Compare(cleanup.Original(a.Path), cleanup.Original(b.Path)))
	})
}

// needs reports what is still to be read of a version: its facts, and its look if
// another one has the same size.
func (t *Title) needs(f File) (facts, look bool) {
	if f.failed {
		return false, false
	}
	same := !cleanup.IsMarked(f.Path) && slices.ContainsFunc(t.Versions, func(b File) bool { return b.Path != f.Path && b.Size == f.Size })
	return f.Facts == nil, f.Look == "" && same
}

// Files is all versions by their number, those that are marked for deletion too.
func (t *Title) Files() []File {
	all := slices.Concat(t.Versions, t.Marked)
	slices.SortStableFunc(all, func(a, b File) int { return cmp.Compare(a.Number, b.Number) })
	return all
}
