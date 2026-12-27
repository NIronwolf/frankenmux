// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cleanup"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/titles"
)

func TestCareOf(t *testing.T) {
	here := titles.File{Path: "d/a.mkv"}
	for _, c := range []struct {
		place titles.Place
		want  fileCare
	}{
		{titles.Place{HasOne: true}, fileCare{shown: true, move: true, off: addFolderFirst}},
		{titles.Place{Folder: true}, fileCare{shown: true, off: "It is not in the list of titles yet"}},
		{titles.Place{Folder: true, File: here}, fileCare{shown: true}},
		{titles.Place{Folder: true, File: here, HasOne: true}, fileCare{shown: true, move: true}},
		{titles.Place{Folder: true, File: here, Main: true, HasOne: true}, fileCare{shown: true, main: true}},
		{titles.Place{Folder: true, File: here, Moving: true, HasOne: true}, fileCare{shown: true, move: true, off: "It is being moved to the main folder", moving: "Moving..."}},
		{titles.Place{Folder: true, File: titles.File{Path: "d/b.mkv"}, Moving: true, HasOne: true}, fileCare{shown: true, move: true, off: "It is being moved to the main folder", moving: "Waiting to be moved"}},
	} {
		if got := careOf(c.place, titles.Moving{File: here}); got != c.want {
			t.Errorf("%+v: got %+v, want %+v", c.place, got, c.want)
		}
	}
}

func TestCleanupWords(t *testing.T) {
	file := func(p string, size int64) titles.File { return titles.File{Path: filepath.Join("d", p), Size: size} }
	a, b := file("a.mkv", 2e9), file("b.mkv", 1e9)
	moved := func(to, original string, err error) titles.Move {
		return titles.Move{From: a, Moved: cleanup.Moved{File: cleanup.File{Path: to}, Original: cleanup.File{Path: original}}, Err: err}
	}
	all := deletion{files: []titles.Marked{{File: a}, {File: b}}, size: 3e9,
		out: []titles.Deleted{{Marked: titles.Marked{File: a}}, {Marked: titles.Marked{File: b}, Err: cleanup.ErrLast}}}
	done, not := all.result()
	for _, c := range [][2]string{
		{markedLabel(17, 38e9), "Marked files (17, 38.0 GB)..."},
		{markedLabel(0, 0), "Marked files..."},
		{movingText(titles.Moving{}), ""},
		{movingText(titles.Moving{File: a, Percent: 43, Waiting: 2}), "Moving 43%: a.mkv (2 more waiting)"},
		{moveEnded(moved("m/a.mkv", "", nil)), "Moved to the main folder: a.mkv"},
		{moveEnded(moved("m/a.mkv", "d/a.mkv.x", nil)), "Copied to the main folder, and the original marked for deletion: a.mkv"},
		{moveEnded(moved("m/a (2).mkv", "d/a.mkv.x", nil)), "Moved to the main folder. There was a file with its name already, so it is now a (2).mkv"},
		{moveEnded(moved("", "", context.Canceled)), "The move was cancelled. The file stays where it was: a.mkv"},
		{moveEnded(moved("", "", cleanup.ErrChanged)), "Not moved: a.mkv. The file has changed since it was listed."},
		{all.question(), "Delete 2 files (3.0 GB) for good? This cannot be undone."},
		{fmt.Sprint(deletion{files: []titles.Marked{{File: file("a.mkv"+cleanup.Suffix, 1)}, {File: titles.File{Path: filepath.Join("e", "a.mkv")}}}}.about()), "[[a.mkv d] [a.mkv e]]"},
		{done, "1 file (2.0 GB) deleted. Not deleted: 1 file."},
		{strings.Join(not, "|"), "b.mkv: This is the last version left."},
	} {
		if c[0] != c[1] {
			t.Errorf("got %q, want %q", c[0], c[1])
		}
	}
	// A reason can be read to its end.
	var m message
	now := time.Now()
	m.post(now, "Short.")
	if m.active(now.Add(4900*time.Millisecond)) == "" || m.active(now.Add(5100*time.Millisecond)) != "" {
		t.Error("a short one is not there for five seconds")
	}
	m.post(now, strings.Repeat("word ", 40))
	if m.active(now.Add(12*time.Second)) == "" {
		t.Error("a long one is gone too early")
	}
}

func TestMarkedPage(t *testing.T) {
	dir := t.TempDir()
	names := []string{"Amber Road (1999) 720p.mkv", "Amber Road (1999) 1080p.mkv", "Cold River (2001) 720p.mkv", "Cold River (2001) 1080p.mkv"}
	l := testLibrary(t, dir, names...)
	if err := l.Put("", titles.Folder{Path: dir, Kind: titles.Movies}); err != nil {
		t.Fatal(err)
	}
	b := newBrowser(l)
	until := func(what string, cond func() bool) {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); !cond(); time.Sleep(5 * time.Millisecond) {
			if b.refresh(); time.Now().After(end) {
				t.Fatalf("%s: %+v", what, b.browseState)
			}
		}
	}
	until("the titles", func() bool {
		return len(b.titles) == 2 && len(b.titles[0].Versions) == 2 && len(b.titles[1].Versions) == 2
	})
	if _, err := l.Mark(b.titles[0].Versions[1]); err != nil {
		t.Fatal(err)
	}
	until("the mark", func() bool { return len(b.marks) == 1 })
	if got := versionPaths(&b.titles[0]); len(got) != 2 || cleanup.IsMarked(got[0]) || !cleanup.IsMarked(got[1]) {
		t.Errorf("opened: %q", got)
	}
	if b.key(keyMarkedFiles, 10, ""); !b.cleaning {
		t.Fatal("no page")
	}
	at := b.at
	if open := b.key(keyEnter, 10, ""); open != nil || !b.cleaning {
		t.Error("Enter opened a title that is not in sight")
	}
	if b.key(keyNextRelease, 10, ""); b.at != at {
		t.Error("Down went through a list that is not in sight")
	}
	b.askDelete(b.marks)
	drawn := slices.Clone(b.deletion.files)
	if _, err := l.Mark(b.titles[1].Versions[1]); err != nil {
		t.Fatal(err)
	}
	until("another mark", func() bool { return len(b.marks) == 2 })
	if !reflect.DeepEqual(b.deletion.files, drawn) || b.key(keyEscape, 10, "") != nil || !b.cleaning || b.deletion.id == 0 {
		t.Errorf("the question changed: %+v", b.deletion)
	}
	b.deletion.running = true
	b.deleted(titles.Deleted{Marked: drawn[0], Err: errors.New("no")})
	if b.deletion.running || !b.deletion.ended {
		t.Errorf("not ended: %+v", b.deletion)
	}
	b.deletion = deletion{}

	// Limited to one title, as from a comparison.
	view := l.View()
	amber, ok := view.Of(b.titles[0].Versions[0].Path)
	if b.only = onlyOf(amber); !ok || b.only.name != "Amber Road (1999)" {
		t.Fatalf("the title: %+v", b.only)
	}
	if files, size := b.inPage(); len(files) != 1 || files[0].Key != amber.Key || size != files[0].Size {
		t.Errorf("of one title: %+v, %d", files, size)
	}
	if m := marksOf(view, []string{"elsewhere", amber.Marked[0].Path}); m != (marksHere{b.only, 1, amber.Marked[0].Size}) {
		t.Errorf("the button: %+v", m)
	}
	if b.key(keyMarkedAll, 10, ""); !b.cleaning || b.only.key != "" {
		t.Errorf("all titles: %+v", b.only)
	}
	if files, size := b.inPage(); len(files) != 2 || size != view.MarkedSize {
		t.Errorf("of all titles: %+v, %d", files, size)
	}
	b.only = onlyOf(amber)
	if b.key(keyEscape, 10, ""); b.cleaning || b.only.key != "" {
		t.Error("Escape does not go back")
	}
}

// A comparison that is opened again after its marked files were looked at.
func TestComeBack(t *testing.T) {
	dir := t.TempDir()
	path := func(n string) string { return filepath.Join(dir, n) }
	for _, n := range []string{"a", "b" + cleanup.Suffix, "c", "e"} {
		if err := os.WriteFile(path(n), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	gone, marked := path("d"+cleanup.Suffix), path("b"+cleanup.Suffix)
	for _, c := range []struct {
		was, want []string
		sides, to [2]int
	}{
		{[]string{path("a"), marked, path("c")}, []string{path("a"), marked, path("c")}, [2]int{2, 1}, [2]int{2, 1}},
		// c was unmarked, and d deleted: the first that is not marked takes its place.
		{[]string{gone, marked, path("c" + cleanup.Suffix), path("a")}, []string{marked, path("c"), path("a")}, [2]int{0, 2}, [2]int{2, 1}},
		{[]string{gone, marked, path("a")}, []string{marked, path("a")}, [2]int{0, 2}, [2]int{0, 1}},
		{[]string{gone, path("a")}, []string{path("a")}, [2]int{0, 1}, [2]int{0, 0}},
		{[]string{gone}, nil, [2]int{0, 0}, [2]int{0, 0}},
	} {
		got := comeBack{c.was, c.sides, 7, true}.now()
		if want := (comeBack{c.want, c.to, 7, true}); !reflect.DeepEqual(got, want) {
			t.Errorf("%+v, want %+v", got, want)
		}
	}
}

func TestShortPath(t *testing.T) {
	for _, c := range []struct {
		path string
		most int
		want string
	}{
		{"/films/new", 10, "/films/new"},
		{"/mnt/media/films/new arrivals", 27, "/mnt/.../films/new arrivals"},
		{"/mnt/media/films/new arrivals", 26, "/mnt/.../new arrivals"},
		{"/mnt/media/films/new arrivals", 18, ".../new arrivals"},
		{"/mnt/media/films/new arrivals", 12, ".../new a..."},
		{`\\server\films\new arrivals`, 26, `\\server\...\new arrivals`},
		{`D:\media\films\new`, 16, `D:\...\films\new`},
	} {
		if got := shortPath(c.path, func(s string) bool { return len(s) <= c.most }); got != c.want {
			t.Errorf("%s in %d: %q, want %q", c.path, c.most, got, c.want)
		}
	}
}
