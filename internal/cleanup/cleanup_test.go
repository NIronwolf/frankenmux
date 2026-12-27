// SPDX-License-Identifier: GPL-3.0-or-later

package cleanup

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// These tests only ever touch files that they make in t.TempDir(): the package reads no
// settings and no environment, so it knows of no other folder.

// place is a set of folders like a person's: a main library and a recycling folder.
type place struct {
	t             *testing.T
	c             *Cleaner
	main, recycle string
}

func newPlace(t *testing.T) *place {
	root := t.TempDir()
	p := &place{t, &Cleaner{Dir: filepath.Join(root, "data"), Warn: func(m string) { t.Error(m) }}, filepath.Join(root, "main"), filepath.Join(root, "recycle")}
	for _, d := range []string{p.main, p.recycle} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return p
}

func (p *place) put(path, content string) File {
	p.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		p.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		p.t.Fatal(err)
	}
	return p.now(path)
}

func (p *place) now(path string) File {
	p.t.Helper()
	s, err := os.Stat(path)
	if err != nil {
		p.t.Fatal(err)
	}
	return File{path, s.Size(), s.ModTime().UnixNano()}
}

func (p *place) title(versions ...File) Title {
	t := Title{Folders: []string{p.recycle, p.main}, Main: p.main}
	for _, v := range versions {
		if IsMarked(v.Path) {
			t.Marked = append(t.Marked, v.Path)
		} else {
			t.Versions = append(t.Versions, v)
		}
	}
	return t
}

// tree is every file in the two folders with its content, to see that nothing changed.
func (p *place) tree() string {
	var out []string
	for _, root := range []string{p.main, p.recycle} {
		filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				p.t.Fatal(err)
			}
			content := ""
			if d.Type().IsRegular() {
				b, _ := os.ReadFile(path)
				content = string(b)
			}
			out = append(out, path+"="+content)
			return nil
		})
	}
	return strings.Join(out, "\n")
}

// refused checks that a call failed for the reason and changed nothing.
func (p *place) refused(what string, want string, do func() error) {
	p.t.Helper()
	before := p.tree()
	err := do()
	if err == nil || !strings.Contains(err.Error(), want) {
		p.t.Errorf("%s: %v, want %q", what, err, want)
	}
	if after := p.tree(); after != before {
		p.t.Errorf("%s: it changed\n%s\nto\n%s", what, before, after)
	}
}

func second[T any](_ T, err error) error { return err }

func (p *place) read(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		p.t.Error(err)
	}
	return string(b)
}

func TestMarkAndUnmark(t *testing.T) {
	p := newPlace(t)
	// Every sign here is allowed on Windows too.
	a := p.put(filepath.Join(p.recycle, "Émile & Co. (1999)", "Émile & Co. (1999) {tt0000001} [1080p] 100%.mkv"), "one")
	b := p.put(filepath.Join(p.recycle, "b.mkv"), "two")
	m, err := p.c.Mark(p.title(a, b), a)
	if err != nil || m.Path != a.Path+".deleteme" || m != p.now(m.Path) || p.read(m.Path) != "one" {
		t.Fatalf("%+v, %v", m, err)
	}
	if _, err := os.Lstat(a.Path); !errors.Is(err, fs.ErrNotExist) {
		t.Error("the old name is still there")
	}
	p.refused("marked twice", "marked already", func() error { return second(p.c.Mark(p.title(b, m), m)) })
	p.refused("the last one", ErrLast.Error(), func() error { return second(p.c.Mark(p.title(b, m), b)) })
	p.refused("not marked", "not marked", func() error { return second(p.c.Unmark(b)) })
	// The old name was taken meanwhile.
	p.put(a.Path, "new")
	p.refused("unmark over a file", ErrTaken.Error(), func() error { return second(p.c.Unmark(m)) })
	os.Remove(a.Path)
	if u, err := p.c.Unmark(m); err != nil || u != a || p.read(a.Path) != "one" {
		t.Errorf("%+v, %v", u, err)
	}
	log := p.read(filepath.Join(p.c.Dir, "cleanup.log"))
	if lines := strings.Split(strings.TrimSpace(log), "\n"); len(lines) != 2 || !strings.HasSuffix(lines[0], "\tmarked\t3 bytes\t"+m.Path) || !strings.HasSuffix(lines[1], "\tunmarked\t3 bytes\t"+a.Path) {
		t.Errorf("the log: %q", log)
	}
}

func TestMarkRefused(t *testing.T) {
	p := newPlace(t)
	a := p.put(filepath.Join(p.recycle, "a.mkv"), "one")
	b := p.put(filepath.Join(p.recycle, "b.mkv"), "two")
	inMain := p.put(filepath.Join(p.main, "Film", "m.mkv"), "three")
	mark := func(title Title, f File) func() error {
		return func() error { return second(p.c.Mark(title, f)) }
	}

	p.refused("alone", ErrLast.Error(), mark(p.title(a), a))
	p.refused("alone, in the main library", ErrLast.Error(), mark(p.title(inMain), inMain))
	p.refused("no replacement", ErrMain.Error(), mark(p.title(inMain, a, b), inMain))
	p.refused("not a full path", "not a full path", mark(p.title(b), File{Path: "a.mkv"}))
	p.refused("no file", ErrGone.Error(), mark(p.title(b), File{Path: filepath.Join(p.recycle, "none.mkv")}))
	p.refused("a folder", "not an ordinary file", mark(p.title(b), p.now(filepath.Join(p.main, "Film"))))
	p.refused("another size", ErrChanged.Error(), mark(p.title(a, b), File{a.Path, a.Size + 1, a.Time}))
	p.refused("another time", ErrChanged.Error(), mark(p.title(a, b), File{a.Path, a.Size, a.Time - 1}))

	empty := p.put(filepath.Join(p.recycle, "empty.mkv"), "")
	marked := p.put(filepath.Join(p.recycle, "c.mkv.deleteme"), "x")
	title := p.title(a, empty)
	title.Versions = append(title.Versions, File{Path: filepath.Join(p.recycle, "gone.mkv")}, p.now(filepath.Join(p.main, "Film")), marked)
	p.refused("no other good one", ErrLast.Error(), mark(title, a))
	written := p.put(filepath.Join(p.recycle, "w.mkv"), "half")
	p.put(written.Path, "half and more")
	p.refused("the other one changed", ErrOther.Error(), mark(p.title(a, written), a))
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		secret := p.put(filepath.Join(p.recycle, "secret.mkv"), "x")
		os.Chmod(secret.Path, 0)
		if err := second(p.c.Mark(p.title(a, secret), a)); !errors.Is(err, ErrLast) {
			t.Errorf("the other cannot be read: %v", err)
		}
		os.Chmod(secret.Path, 0o600)
	}

	p.put(a.Path+Suffix, "taken")
	p.refused("the name is taken", ErrTaken.Error(), mark(p.title(a, b), a))

	away := p.title(a, b)
	away.Main = filepath.Join(p.main, "away")
	p.refused("no main library to look at", "main library folder cannot be read", mark(away, b))
	p.refused("no data folder", "no data folder", func() error { return second((&Cleaner{}).Mark(p.title(a, b), b)) })

	// An empty file can go, and one in the main library once there is another.
	if _, err := p.c.Mark(p.title(empty, b), empty); err != nil {
		t.Error(err)
	}
	other := p.put(filepath.Join(p.main, "Film", "n.mkv"), "four")
	if _, err := p.c.Mark(p.title(inMain, other), inMain); err != nil {
		t.Error(err)
	}
}

// One of the person's folders inside the main library is not a part of it.
func TestInnermostFolder(t *testing.T) {
	p := newPlace(t)
	inner := filepath.Join(p.main, "old")
	a := p.put(filepath.Join(inner, "a.mkv"), "one")
	m := p.put(filepath.Join(p.main, "m.mkv"), "two")
	title := p.title(a, m)
	title.Folders = append(title.Folders, inner)
	p.refused("the replacement is not in the main library", ErrMain.Error(), func() error { return second(p.c.Mark(title, m)) })
	if _, err := p.c.Mark(title, a); err != nil {
		t.Error(err)
	}
}

func TestSameFileTwice(t *testing.T) {
	p := newPlace(t)
	a := p.put(filepath.Join(p.recycle, "a.mkv"), "one")
	link := filepath.Join(p.recycle, "b.mkv")
	if err := os.Link(a.Path, link); err != nil {
		t.Skip(err)
	}
	p.refused("a hard link", ErrSame.Error(), func() error { return second(p.c.Mark(p.title(a, p.now(link)), a)) })
	marked := p.put(filepath.Join(p.recycle, "c.mkv.deleteme"), "x")
	twin := filepath.Join(p.recycle, "c.mkv")
	if err := os.Link(marked.Path, twin); err != nil {
		t.Fatal(err)
	}
	p.refused("delete beside a hard link", ErrSame.Error(), func() error { return p.c.Delete(p.title(p.now(twin)), marked) })
}

func TestLinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symbolic links need rights there")
	}
	p := newPlace(t)
	a := p.put(filepath.Join(p.recycle, "a.mkv"), "one")
	b := p.put(filepath.Join(p.main, "b.mkv"), "two")
	second2 := filepath.Join(t.TempDir(), "again")
	link := filepath.Join(p.recycle, "link.mkv")
	markedLink := filepath.Join(p.recycle, "l.mkv.deleteme")
	for name, to := range map[string]string{second2: p.main, link: b.Path, markedLink: b.Path} {
		if err := os.Symlink(to, name); err != nil {
			t.Fatal(err)
		}
	}
	p.refused("mark a link", "not an ordinary file", func() error { return second(p.c.Mark(p.title(a, b), p.now(link))) })
	p.refused("delete a link", "not an ordinary file", func() error { return p.c.Delete(p.title(a, b), p.now(markedLink)) })
	p.refused("only a link is left", ErrLast.Error(), func() error { return second(p.c.Mark(p.title(a, p.now(link)), a)) })
	// The main library, by another way.
	same := p.now(filepath.Join(second2, "b.mkv"))
	p.refused("the same folder twice", ErrSame.Error(), func() error { return second(p.c.Mark(p.title(b, same), b)) })
	p.refused("in the main library by another way", ErrMain.Error(), func() error { return second(p.c.Mark(p.title(same, a), same)) })
	p.refused("moved to where it is", ErrInMain.Error(), func() error { return second(p.c.Move(context.Background(), p.title(same, a), same, nil)) })
}

// The new name appears, or the other version goes, right when the file is renamed.
func TestRaces(t *testing.T) {
	p := newPlace(t)
	a := p.put(filepath.Join(p.recycle, "a.mkv"), "one")
	b := p.put(filepath.Join(p.recycle, "b.mkv"), "two")
	p.c.Rename = func(from, to string) error {
		p.put(to, "someone else's")
		return renameNew(from, to)
	}
	if _, err := p.c.Mark(p.title(a, b), a); !errors.Is(err, ErrTaken) {
		t.Errorf("mark: %v", err)
	}
	times := 0
	p.c.Rename = func(from, to string) error {
		if times++; times == 1 {
			p.put(to, "someone else's")
		}
		return renameNew(from, to)
	}
	m, err := p.c.Move(context.Background(), p.title(a, b), a, nil)
	if err != nil || filepath.Base(m.File.Path) != "a (2).mkv" || p.read(m.File.Path) != "one" {
		t.Errorf("move: %+v, %v", m, err)
	}
	if p.read(a.Path+Suffix) != "someone else's" || p.read(filepath.Join(p.main, "a", "a.mkv")) != "someone else's" {
		t.Error("something was written over")
	}
	os.Remove(a.Path + Suffix)
	a = p.put(a.Path, "one")

	p.c.Rename = func(from, to string) error {
		os.Remove(b.Path)
		return renameNew(from, to)
	}
	if _, err := p.c.Mark(p.title(a, b), a); !errors.Is(err, ErrLast) || p.read(a.Path) != "one" {
		t.Errorf("the other one went: %v", err)
	}
	b = p.put(b.Path, "two")
	p.c.Rename = func(from, to string) error {
		p.put(from, "changed")
		return renameNew(from, to)
	}
	if _, err := p.c.Mark(p.title(a, b), a); !errors.Is(err, ErrChanged) || p.read(a.Path) != "changed" {
		t.Errorf("it changed: %v", err)
	}
}

// A share can lose the answer to a rename that was done, and then says it could not be.
func TestLostAnswer(t *testing.T) {
	p := newPlace(t)
	a := p.put(filepath.Join(p.recycle, "a.mkv"), "one")
	b := p.put(filepath.Join(p.recycle, "b.mkv"), "two")
	for _, said := range []error{fs.ErrNotExist, fs.ErrExist} {
		p.c.Rename = func(from, to string) error { return errors.Join(renameNew(from, to), said) }
		m, err := p.c.Mark(p.title(a, b), a)
		if err != nil || p.read(m.Path) != "one" {
			t.Fatalf("%v: %+v, %v", said, m, err)
		}
		if _, err := p.c.Unmark(m); err != nil {
			t.Fatal(err)
		}
	}
	// Not if the new name is another file's.
	p.c.Rename = func(from, to string) error {
		os.Remove(from)
		p.put(to, "one")
		return fs.ErrNotExist
	}
	if _, err := p.c.Mark(p.title(a, b), a); err == nil {
		t.Error("another file was taken for it")
	}
}

func TestRename(t *testing.T) {
	for what, rename := range map[string]func(from, to string) error{"by the system": renameNew, "checked": renameChecked} {
		p := newPlace(t)
		a := p.put(filepath.Join(p.recycle, "a.mkv"), "one")
		b := p.put(filepath.Join(p.recycle, "b.mkv"), "two")
		if err := rename(a.Path, b.Path); !errors.Is(err, fs.ErrExist) || p.read(a.Path) != "one" || p.read(b.Path) != "two" {
			t.Errorf("%s, onto a file: %v", what, err)
		}
		free := filepath.Join(p.recycle, "c.mkv")
		if err := rename(a.Path, free); err != nil || p.read(free) != "one" {
			t.Errorf("%s: %v", what, err)
		}
	}
}

func TestDelete(t *testing.T) {
	p := newPlace(t)
	good := p.put(filepath.Join(p.recycle, "a.mkv"), "good")
	x := p.put(filepath.Join(p.recycle, "Film", "x.mkv.deleteme"), "leftover")
	title := p.title(good, x)
	del := func(title Title, f File) func() error { return func() error { return p.c.Delete(title, f) } }

	p.refused("not marked", "not marked", del(title, good))
	p.refused("a folder", "not an ordinary file", func() error {
		dir := filepath.Join(p.recycle, "dir.mkv.deleteme")
		os.Mkdir(dir, 0o700)
		defer os.Remove(dir)
		return p.c.Delete(title, p.now(dir))
	})
	p.refused("no good one left", ErrLast.Error(), del(p.title(x), x))
	p.refused("only marked ones left", ErrLast.Error(), del(p.title(x, p.put(filepath.Join(p.recycle, "y.mkv.deleteme"), "y")), x))
	p.refused("gone", ErrGone.Error(), del(title, File{Path: filepath.Join(p.recycle, "z.mkv.deleteme")}))
	// It changed after it was shown: by size, and by time alone.
	p.put(x.Path, "leftover, longer")
	p.refused("another size", ErrChanged.Error(), del(title, x))
	x = p.put(x.Path, "leftover")
	os.Chtimes(x.Path, time.Time{}, time.Unix(0, x.Time).Add(-time.Hour))
	p.refused("another time", ErrChanged.Error(), del(title, x))

	if err := p.c.Delete(title, p.now(x.Path)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(x.Path); !errors.Is(err, fs.ErrNotExist) {
		t.Error("it is still there")
	}
	if s, err := os.Stat(filepath.Dir(x.Path)); err != nil || !s.IsDir() || p.read(good.Path) != "good" {
		t.Error("something else went with it")
	}
}

func TestMoveByRename(t *testing.T) {
	p := newPlace(t)
	ctx := context.Background()
	move := func(f File, others ...File) string {
		t.Helper()
		m, err := p.c.Move(ctx, p.title(append(others, f)...), f, nil)
		if err != nil || m.Original.Path != "" || m.File != p.now(m.File.Path) {
			t.Errorf("%+v, %v", m, err)
			return ""
		}
		if _, err := os.Lstat(f.Path); !errors.Is(err, fs.ErrNotExist) {
			t.Error("the old place still has it")
		}
		rel, _ := filepath.Rel(p.main, m.File.Path)
		return filepath.ToSlash(rel)
	}
	old := p.put(filepath.Join(p.main, "Amber Road (1999)", "old.mkv"), "old")
	if got := move(p.put(filepath.Join(p.recycle, "x", "new.mkv"), "new"), old); got != "Amber Road (1999)/new.mkv" {
		t.Error(got)
	}
	marked := p.put(filepath.Join(p.main, "Cold River (2001)", "old.mkv.deleteme"), "old")
	if got := move(p.put(filepath.Join(p.recycle, "x", "cold.mkv"), "new"), marked); got != "Cold River (2001)/cold.mkv" {
		t.Error("beside a marked one:", got)
	}
	if got := move(p.put(filepath.Join(p.recycle, "Blue (2002)", "b.mkv"), "new")); got != "Blue (2002)/b.mkv" {
		t.Error("a new folder:", got)
	}
	if got := move(p.put(filepath.Join(p.recycle, "Green (2003)..mkv"), "new")); got != "Green (2003)/Green (2003)..mkv" {
		t.Error("from no folder of its own:", got)
	}
	// The same name is there already, and then the second one too.
	for _, want := range []string{"Amber Road (1999)/old (2).mkv", "Amber Road (1999)/old (3).mkv"} {
		if got := move(p.put(filepath.Join(p.recycle, "x", "old.mkv"), "new"), old); got != want || p.read(old.Path) != "old" {
			t.Errorf("%s, want %s", got, want)
		}
	}
	// Then the old one in the main library can be marked.
	if _, err := p.c.Mark(p.title(old, p.now(filepath.Join(p.main, "Amber Road (1999)", "new.mkv"))), old); err != nil {
		t.Error(err)
	}
}

func TestFolder(t *testing.T) {
	p := newPlace(t)
	a := p.put(filepath.Join(p.recycle, "Blue (2002) 1080p", "a.mkv"), "one")
	for _, c := range []struct {
		what   string
		title  Title
		path   string
		create bool
		want   string
	}{
		{"a new one, not made yet", p.title(a), a.Path, false, "Blue (2002) 1080p"},
		{"and made", p.title(a), a.Path, true, "Blue (2002) 1080p"},
		{"that of the version there", p.title(a, p.put(filepath.Join(p.main, "Blue", "b.mkv"), "two")), a.Path, true, "Blue"},
		{"of a version there itself", p.title(p.now(filepath.Join(p.main, "Blue", "b.mkv"))), filepath.Join(p.main, "Blue", "b.mkv"), true, "Blue"},
	} {
		want := filepath.Join(p.main, c.want)
		_, before := os.Stat(want)
		dir, made, err := Folder(c.title, c.path, c.create)
		_, after := os.Stat(want)
		if dir != want || err != nil || made != (before != nil && c.create) || (after == nil) != (before == nil || c.create) {
			t.Errorf("%s: %s, %v, %v", c.what, dir, made, err)
		}
	}
	none := p.title(a)
	none.Main = ""
	if _, _, err := Folder(none, a.Path, false); err == nil {
		t.Error("no main library")
	}
}

func TestMoveRefused(t *testing.T) {
	p := newPlace(t)
	a := p.put(filepath.Join(p.recycle, "Film", "a.mkv"), "one")
	move := func(title Title, f File) func() error {
		return func() error { return second(p.c.Move(context.Background(), title, f, nil)) }
	}
	used := p.title(a)
	used.MainUsed = true
	p.refused("a share that is not connected", "connected", move(used, a))
	noMain := p.title(a)
	noMain.Main = ""
	p.refused("no main library", "Choose a main library", move(noMain, a))
	p.refused("the one there is gone", "cannot be read now", move(p.title(a, File{Path: filepath.Join(p.main, "Old", "o.mkv")}), a))
	p.refused("changed", ErrChanged.Error(), move(p.title(a), File{a.Path, a.Size, 1}))
	p.refused("marked", "marked for deletion", move(p.title(a), p.put(filepath.Join(p.recycle, "m.mkv.deleteme"), "x")))
	inMain := p.put(filepath.Join(p.main, "Film", "b.mkv"), "two")
	p.refused("in it already", ErrInMain.Error(), move(p.title(a, inMain), inMain))
	// The folder that would be used is another of the person's.
	c := p.put(filepath.Join(p.recycle, "Inner", "c.mkv"), "x")
	p.put(filepath.Join(p.main, "Inner", "d.mkv"), "x")
	title := p.title(c)
	title.Folders = append(title.Folders, filepath.Join(p.main, "Inner"))
	p.refused("not a part of it", "not a part of the main library", move(title, c))
	stop, cancel := context.WithCancel(context.Background())
	cancel()
	p.c.Rename = Apart
	p.refused("stopped", context.Canceled.Error(), func() error { return second(p.c.Move(stop, p.title(c), c, nil)) })
}

func TestMoveByCopy(t *testing.T) {
	p := newPlace(t)
	p.c.Rename = Apart
	content := string(bytes.Repeat([]byte("0123456789abcdef"), (2*piece+100)/16))
	a := p.put(filepath.Join(p.recycle, "Film", "a.mkv"), content)
	other := p.put(filepath.Join(p.main, "Other", "o.mkv"), "x")
	ctx := context.Background()

	stopAt := func(comparing bool) {
		stop, cancel := context.WithCancel(ctx)
		defer cancel()
		p.refused("cancelled", context.Canceled.Error(), func() error {
			return second(p.c.Move(stop, p.title(a), a, func(at Progress) {
				if at.Comparing == comparing && at.Done > 0 {
					cancel()
				}
			}))
		})
	}
	stopAt(false)
	stopAt(true)

	part := func() string {
		found, _ := filepath.Glob(filepath.Join(p.main, "Film", ".frankenmux-*.part"))
		if len(found) != 1 {
			t.Fatal("parts:", found)
		}
		return found[0]
	}
	during := func(do func()) func(Progress) {
		done := false
		return func(at Progress) {
			if at.Comparing && !done {
				done = true
				do()
			}
		}
	}
	p.refused("a copy that differs", "not the same", func() error {
		return second(p.c.Move(ctx, p.title(a), a, during(func() {
			f, err := os.OpenFile(part(), os.O_WRONLY, 0)
			if err == nil {
				_, err = f.WriteAt([]byte("X"), int64(len(content)-1))
				f.Close()
			}
			if err != nil {
				t.Fatal(err)
			}
		})))
	})
	p.refused("a copy that is too short", "not the same", func() error {
		return second(p.c.Move(ctx, p.title(a), a, during(func() { os.Truncate(part(), a.Size-1) })))
	})
	p.refused("the original changed meanwhile", ErrChanged.Error(), func() error {
		return second(p.c.Move(ctx, p.title(a), a, during(func() { os.Chtimes(a.Path, time.Time{}, time.Unix(1, 0)) })))
	})
	os.Chtimes(a.Path, time.Time{}, time.Unix(0, a.Time))
	a = p.now(a.Path)

	// The name is taken while it copies. Stopped after the last byte was compared, nothing
	// arrives either.
	taken := filepath.Join(p.main, "Film", "a.mkv")
	m, err := p.c.Move(ctx, p.title(a), a, during(func() { p.put(taken, "someone else's") }))
	if err != nil || filepath.Base(m.File.Path) != "a (2).mkv" || p.read(m.File.Path) != content || p.read(taken) != "someone else's" {
		t.Errorf("%+v, %v", m.File, err)
	}
	if a, err = p.c.Unmark(m.Original); err != nil {
		t.Fatal(err)
	}
	os.RemoveAll(filepath.Dir(taken))
	stop, cancel := context.WithCancel(ctx)
	p.c.Rename = func(from, to string) error { // The first try, before the copy.
		cancel()
		return Apart(from, to)
	}
	p.refused("stopped at the end", context.Canceled.Error(), func() error { return second(p.c.Move(stop, p.title(a), a, nil)) })
	p.c.Rename = Apart

	var steps []Progress
	m, err = p.c.Move(ctx, p.title(a), a, func(at Progress) { steps = append(steps, at) })
	if err != nil || m.File.Path != taken || m.File != p.now(taken) || p.read(taken) != content || m.Original.Path != a.Path+Suffix || p.read(m.Original.Path) != content {
		t.Fatalf("%+v, %v", m, err)
	}
	if left, _ := os.ReadDir(filepath.Dir(taken)); len(left) != 1 {
		t.Error("left behind:", left)
	}
	if n := len(steps); steps[0].Comparing || !steps[n-1].Comparing || !slices.ContainsFunc(steps, func(s Progress) bool { return !s.Comparing && s.Done == 2*piece }) {
		t.Errorf("progress: %+v", steps)
	}

	// The copy is in place, but the original cannot be marked: both are there, and it says so.
	b := p.put(filepath.Join(p.recycle, "Film", "b.mkv"), "two")
	p.put(b.Path+Suffix, "taken")
	m, err = p.c.Move(ctx, p.title(b, other), b, nil)
	if !errors.Is(err, ErrTaken) || p.read(m.File.Path) != "two" || p.read(b.Path) != "two" || m.Original.Path != "" {
		t.Errorf("%+v, %v", m, err)
	}
}

// What is still needed is refused before anything is done, and also if that is only so by
// the time of the second look. A move does not ask: it takes the choice along.
func TestKept(t *testing.T) {
	p := newPlace(t)
	a, b := p.put(filepath.Join(p.recycle, "a.mkv"), "aaa"), p.put(filepath.Join(p.recycle, "b.mkv"), "bb")
	needed := errors.New("needed")
	title := p.title(a, b)
	var asked []File
	title.Kept = func(f File) error { asked = append(asked, f); return needed }
	p.refused("a kept one", "needed", func() error { return second(p.c.Mark(title, a)) })
	if len(asked) != 1 || asked[0] != a {
		t.Errorf("asked about %+v, want %+v", asked, a)
	}
	n := 0
	title.Kept = func(File) error {
		if n++; n == 2 {
			return needed
		}
		return nil
	}
	p.refused("one kept meanwhile", "needed", func() error { return second(p.c.Mark(title, a)) })

	title.Kept = nil
	m, err := p.c.Mark(title, a)
	if err != nil {
		t.Fatal(err)
	}
	title.Kept = func(File) error { return needed }
	p.refused("deleting a kept one", "needed", func() error { return p.c.Delete(title, m) })

	p.c.Rename = Apart
	title = p.title(b, p.put(filepath.Join(p.recycle, "c.mkv"), "c"))
	title.Kept = func(File) error { return needed }
	if moved, err := p.c.Move(context.Background(), title, b, nil); err != nil || moved.File.Path == "" || !IsMarked(moved.Original.Path) {
		t.Errorf("%+v, %v", moved, err)
	}
}

// A folder of one group can lead to the main library of another, by a link. What is there
// stays as protected as in its own group.
func TestMainOfAnotherGroup(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symbolic links need rights there")
	}
	p := newPlace(t)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(p.main, link); err != nil {
		t.Fatal(err)
	}
	p.put(filepath.Join(p.main, "Film", "a.mkv"), "one")
	p.put(filepath.Join(p.main, "Film", "c.mkv"), "three")
	a, c := p.now(filepath.Join(link, "Film", "a.mkv")), p.now(filepath.Join(link, "Film", "c.mkv"))
	b := p.put(filepath.Join(p.recycle, "b.mkv"), "two")
	own := t.TempDir()
	title := func(main string, v ...File) Title {
		return Title{Versions: v, Folders: []string{link, p.recycle, p.main, own}, Main: main, Mains: []string{filepath.Join(own, "away"), p.main}}
	}
	for _, main := range []string{"", own} {
		p.refused("no other is there", ErrMain.Error(), func() error { return second(p.c.Mark(title(main, a, b), a)) })
	}
	p.refused("moved out", "of another group", func() error { return second(p.c.Move(context.Background(), title(own, a, b), a, nil)) })
	if _, err := p.c.Mark(title("", a, b), b); err != nil {
		t.Errorf("one that is not there: %v", err)
	}
	if _, err := p.c.Mark(title("", a, c), a); err != nil {
		t.Errorf("beside another that is there: %v", err)
	}
}

// A folder that is there already is not used if it is another one of the person's, neither when
// it is only asked for nor when it is to be made.
func TestFolderOfAnother(t *testing.T) {
	p := newPlace(t)
	a := p.put(filepath.Join(p.recycle, "Blue (2002)", "a.mkv"), "one")
	title := p.title(a)
	theirs := filepath.Join(p.main, "Blue (2002)")
	p.put(filepath.Join(theirs, "b.mkv"), "two")
	title.Folders = append(title.Folders, theirs)
	for _, create := range []bool{false, true} {
		p.refused("the folder of another group", "not a part of the main library", func() error { _, _, err := Folder(title, a.Path, create); return err })
	}
}
