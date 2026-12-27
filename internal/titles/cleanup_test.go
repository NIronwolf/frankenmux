// SPDX-License-Identifier: GPL-3.0-or-later

package titles

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cleanup"
)

// All folders are temporary ones, those of the program too (reader.options).
func TestCleanup(t *testing.T) {
	state, lib, recycle := t.TempDir(), t.TempDir(), t.TempDir()
	put(t, lib, "Amber Road (1999)/Amber Road (1999) 720p.mkv", "small")
	put(t, recycle, "Amber.Road.1999.1080p.mkv", "the large one")
	put(t, recycle, "Amber.Road.1999.480p.mkv", "tiny")
	put(t, recycle, "Cold River (2001).mkv", "x")
	put(t, recycle, "Cold River (2001) old.mkv.deleteme", "by hand")
	put(t, recycle, "Lost (2002).mkv.deleteme", "alone")
	put(t, recycle, "notes.txt.deleteme", "no video")
	put(t, recycle, "Extras/Amber.Road.1999.mkv.deleteme", "an extra")

	var r reader
	l := Open(r.options(state))
	l.Start()
	for _, p := range []string{lib, recycle} {
		if err := l.Put("", Folder{Path: p, Kind: Movies}); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.Put(lib, Folder{Path: lib, Kind: Movies, Main: true}); err != nil {
		t.Fatal(err)
	}
	v := settled(t, l)
	if len(v.Titles) != 2 || v.Total != 2 || len(v.Titles[1].Versions) != 1 || len(v.Titles[1].Marked) != 1 || v.Titles[1].Size != 1 || v.Folders[1].Files != 3 {
		t.Fatalf("%+v", v)
	}
	if len(v.Marked) != 2 || v.MarkedSize != 12 || v.Marked[0].Name != "Cold River" || v.Marked[0].Year != 2001 || len(v.Marked[0].Stays) != 1 || v.Marked[1].Name != "Lost" || len(v.Marked[1].Stays) != 0 {
		t.Fatalf("%+v", v.Marked)
	}

	version := func(name string) File {
		t.Helper()
		for _, f := range l.View().Titles[0].Versions {
			if filepath.Base(f.Path) == name {
				return f
			}
		}
		t.Fatalf("no %s in %+v", name, l.View().Titles[0])
		return File{}
	}
	if _, err := l.Mark(version("Amber Road (1999) 720p.mkv")); err != cleanup.ErrMain {
		t.Error(err)
	}
	r.take()
	m, err := l.Mark(version("Amber.Road.1999.480p.mkv"))
	if v = l.View(); err != nil || len(v.Titles[0].Versions) != 2 || len(v.Titles[0].Marked) != 1 || len(v.Marked) != 3 {
		t.Errorf("%v, %+v", err, v)
	}
	if m, err = l.Unmark(m); err != nil || len(l.View().Titles[0].Versions) != 3 {
		t.Errorf("%v, %+v", err, l.View())
	}
	if _, err = l.Mark(m); err != nil {
		t.Error(err)
	}
	l.Move(version("Amber.Road.1999.1080p.mkv"))
	moved := ended(t, l, 1)
	if want := filepath.Join(lib, "Amber Road (1999)", "Amber.Road.1999.1080p.mkv"); moved.Err != nil || moved.File.Path != want || version("Amber.Road.1999.1080p.mkv").Path != want {
		t.Errorf("%+v", moved)
	}
	if _, err := l.Mark(version("Amber Road (1999) 720p.mkv")); err != nil {
		t.Error(err)
	}
	if v = l.View(); len(v.Titles) != 2 || len(v.Titles[0].Versions) != 1 || len(v.Titles[0].Marked) != 2 || len(v.Marked) != 4 {
		t.Errorf("%+v", v)
	}
	settled(t, l)
	if probed, _ := r.take(); len(probed) != 0 {
		t.Errorf("read again: %q", probed)
	}

	// All but one are deleted; that one has no good version, and one changed since.
	list := l.View().Marked
	if err := os.WriteFile(list[0].Path, []byte("changed since"), 0o600); err != nil {
		t.Fatal(err)
	}
	wrong := list[1]
	wrong.Key = "another"
	reasons := ""
	for _, d := range l.Delete(context.Background(), append([]Marked{wrong}, list...)) {
		if d.Err != nil {
			reasons += d.Err.Error() + "; "
		} else {
			reasons += "deleted; "
		}
	}
	if want := "It belongs to another title now; " + cleanup.ErrChanged.Error() + "; deleted; deleted; " + cleanup.ErrLast.Error() + "; "; reasons != want {
		t.Errorf("got %q, want %q", reasons, want)
	}
	stopped, cancel := context.WithCancel(context.Background())
	cancel()
	if d := l.Delete(stopped, l.View().Marked); len(d) != 2 || d[0].Err == nil || !strings.HasPrefix(d[1].Err.Error(), "Stopped") {
		t.Errorf("%+v", d)
	}
	before := l.View()
	l.Close()

	// The next start finds the same.
	l = Open(r.options(state))
	defer l.Close()
	l.Start()
	if v = settled(t, l); len(v.Marked) != 2 || len(v.Titles) != len(before.Titles) || v.Total != before.Total {
		t.Errorf("after a new start: %+v, before: %+v", v, before)
	}
}

// A walk that saw a folder before a file in it was marked does not bring the old name back.
func TestMarkDuringWalk(t *testing.T) {
	state, root := t.TempDir(), t.TempDir()
	put(t, root, "Amber Road (1999) 1.mkv", "one")
	put(t, root, "Amber Road (1999) 2.mkv", "two")
	var r reader
	l := Open(r.options(state))
	l.Start()
	if err := l.Put("", Folder{Path: root, Kind: Movies}); err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	files := settled(t, l).Titles[0].Versions
	seen := map[string]bool{}
	l.found(l.folders[0], files[1:], seen)
	if _, err := l.Mark(files[0]); err != nil {
		t.Fatal(err)
	}
	l.found(l.folders[0], files[:1], seen) // As it was before.
	l.walked(l.folders[0], seen, true)
	l.build()
	if v := l.View(); len(v.Titles) != 1 || len(v.Titles[0].Versions) != 1 || len(v.Marked) != 1 {
		t.Errorf("%+v", v)
	}
}

// ended waits for the nth move and returns it.
func ended(t *testing.T, l *Library, n int) Move {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); l.Moving().Ended < n; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("still moving: %+v", l.Moving())
		}
	}
	return l.Moves(n - 1)[0]
}

// Moves go one after the other. One that arrives under another name stays with its title,
// also after a new start.
func TestMoves(t *testing.T) {
	state, lib, recycle := t.TempDir(), t.TempDir(), t.TempDir()
	put(t, lib, "Buck/big_buck_bunny.mkv", "small")
	put(t, recycle, "big_buck_bunny.mkv", "the large one")
	put(t, recycle, "Big Buck Bunny crf20.mkv", "third")
	put(t, recycle, "Big Buck Bunny crf28.mkv", "4th")
	var r reader
	o := r.options(state)
	began, goOn := make(chan string), make(chan bool)
	o.Rename = func(from, to string) error {
		if strings.HasPrefix(from, recycle) && !cleanup.IsMarked(to) {
			began <- filepath.Base(from)
			<-goOn
		}
		return cleanup.Apart(from, to)
	}
	l := Open(o)
	l.Start()
	for _, f := range []Folder{{lib, Generic, true, ""}, {recycle, Generic, false, ""}} {
		if err := l.Put("", f); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]File{}
	for _, f := range settled(t, l).Titles[0].Versions {
		if strings.HasPrefix(f.Path, recycle) {
			files[filepath.Base(f.Path)] = f
		}
	}
	first, second, third := files["big_buck_bunny.mkv"], files["Big Buck Bunny crf20.mkv"], files["Big Buck Bunny crf28.mkv"]
	for _, f := range []File{first, second, first, third} {
		l.Move(f)
	}
	if b := <-began; b != "big_buck_bunny.mkv" {
		t.Error(b)
	}
	if m := l.Moving(); m.File.Path != first.Path || m.Waiting != 2 || m.Ended != 0 {
		t.Errorf("%+v", m)
	}
	for _, f := range []File{first, second} {
		if _, err := l.Mark(f); err != errMoving {
			t.Errorf("marked while it moves: %v", err)
		}
	}
	if at := l.Places([]string{second.Path, filepath.Join(lib, "Buck", "big_buck_bunny.mkv"), filepath.Join(state, "x.mkv")}); !at[0].HasOne || !at[2].HasOne || !at[0].Moving || at[0].Main || at[0].File.Path != second.Path || !at[1].Main || at[1].Moving || at[2].Folder {
		t.Errorf("%+v", at)
	}
	goOn <- true
	<-began
	numbered := filepath.Join(lib, "Buck", "big_buck_bunny (2).mkv")
	if m := ended(t, l, 1); m.Err != nil || m.File.Path != numbered || m.Original.Path != first.Path+cleanup.Suffix {
		t.Errorf("%+v", m)
	}
	l.StopMove(false)
	goOn <- true
	<-began
	if m := ended(t, l, 2); !errors.Is(m.Err, context.Canceled) || m.From.Path != second.Path || m.File.Path != "" {
		t.Errorf("%+v", m)
	}
	check := func(what string) {
		t.Helper()
		if v := settled(t, l); len(v.Titles) != 1 || len(v.Titles[0].Versions) != 4 || len(v.Titles[0].Marked) != 1 {
			t.Errorf("%s: %+v", what, v.Titles)
		}
	}
	check("after the moves")
	go func() { goOn <- true }()
	l.Close() // Ends the third one.
	l.Move(second)
	if m := l.Moving(); m.File.Path != "" || m.Waiting != 0 || m.Ended != 3 {
		t.Errorf("after the end: %+v", m)
	}
	if left, _ := filepath.Glob(filepath.Join(lib, "Buck", ".*")); len(left) != 0 {
		t.Errorf("left behind: %q", left)
	}
	l = Open(o)
	defer l.Close()
	l.Start()
	check("after a new start")
}

// A file that is opened is taken into the list as it is now.
func TestCheck(t *testing.T) {
	state, root := t.TempDir(), t.TempDir()
	a := put(t, root, "Amber Road (1999) 1.mkv", "one")
	put(t, root, "Amber Road (1999) 2.mkv", "two")
	var r reader
	l := Open(r.options(state))
	defer l.Close()
	l.Start()
	if err := l.Put("", Folder{Path: root, Kind: Movies}); err != nil {
		t.Fatal(err)
	}
	settled(t, l)
	put(t, root, "Amber Road (1999) 1.mkv", "changed")
	b := put(t, root, "Amber Road (1999) 3.mkv", "new")
	l.Check([]string{a, b, root, filepath.Join(state, "titles.json")})
	at := l.Places([]string{a, b})
	if at[0].File.Size != 7 || at[1].File.Path != b || len(l.View().Titles[0].Versions) != 3 {
		t.Errorf("%+v, %+v", at, l.View().Titles)
	}
	if _, err := l.Mark(at[0].File); err != nil {
		t.Error(err)
	}
}

// What is told of changed files: only of those in the main library, under their names now.
func TestChanged(t *testing.T) {
	state, lib, recycle := t.TempDir(), t.TempDir(), t.TempDir()
	a := put(t, lib, "Amber Road (1999)/Amber Road (1999) 1.mkv", "one")
	b := put(t, recycle, "Amber Road (1999) 2.mkv", "two")
	c := put(t, recycle, "Amber Road (1999) 3.mkv", "three")
	var r reader
	o := r.options(state)
	var told []string
	var beside int
	o.Changed = func(path string, others []string) { told, beside = append(told, path), len(others) }
	l := Open(o)
	defer l.Close()
	l.Start()
	for _, f := range []Folder{{lib, Movies, true, ""}, {recycle, Movies, false, ""}} {
		if err := l.Put("", f); err != nil {
			t.Fatal(err)
		}
	}
	settled(t, l)
	file := func(path string) File { at := l.Places([]string{path}); return at[0].File }
	check := func(what string, want ...string) {
		t.Helper()
		if !slices.Equal(told, want) || len(want) > 0 && beside < 2 {
			t.Errorf("%s: told %q beside %d, want %q", what, told, beside, want)
		}
		told = nil
	}
	must := func(f File, err error) File {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	must(l.Unmark(must(l.Mark(file(c)))))
	check("outside")
	l.Move(file(b))
	in := filepath.Join(lib, "Amber Road (1999)", filepath.Base(b))
	if m := ended(t, l, 1); m.Err != nil {
		t.Fatal(m.Err)
	}
	check("moved there", in)
	m := must(l.Mark(file(a)))
	check("marked", m.Path)
	must(l.Unmark(m))
	check("unmarked", a)
	m = must(l.Mark(file(a)))
	told = nil
	if d := l.Delete(t.Context(), []Marked{l.View().Marked[0]}); d[0].Err != nil {
		t.Fatal(d[0].Err)
	}
	check("deleted", m.Path)
	l.Placed(put(t, lib, "Amber Road (1999)/Amber Road (1999) final.mkv", "final"))
	check("placed", filepath.Join(lib, "Amber Road (1999)", "Amber Road (1999) final.mkv"))
}

// A final file can come to a folder that the walk has passed already (issue 183).
func TestNewFileDuringWalk(t *testing.T) {
	lib := t.TempDir()
	old := put(t, lib, "Amber Road (1999)/Amber Road (1999) 720p.mkv", "small")
	var r reader
	l := Open(r.options(t.TempDir()))
	f := &folder{Folder: Folder{Path: lib, Kind: Movies, Main: true}, files: map[string]File{}}
	l.folders = append(l.folders, f)

	seen := map[string]bool{}
	whole := l.walk(context.Background(), lib, func(files []File) { l.found(f, files, seen) })
	final := put(t, lib, "Amber Road (1999)/Amber Road (1999)-MERGED.mkv", "the final one")
	l.Check([]string{final})
	if _, err := l.Mark(f.files[old]); err != nil {
		t.Fatal(err)
	}
	l.walked(f, seen, whole)

	l.build()
	marked := l.View().Marked
	if len(marked) != 1 || len(marked[0].Stays) != 1 || marked[0].Stays[0].Path != final {
		t.Fatalf("%+v", marked)
	}
	if out := l.Delete(context.Background(), marked); out[0].Err != nil {
		t.Error(out[0].Err)
	}
	if _, err := os.Stat(final); err != nil {
		t.Error(err)
	}
}
