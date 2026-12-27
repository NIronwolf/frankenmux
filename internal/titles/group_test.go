// SPDX-License-Identifier: GPL-3.0-or-later

package titles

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

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cleanup"
)

// groupsOf opens a library with a second group for films, Large, next to the usual ones.
func groupsOf(t *testing.T, r *reader, state string, folders ...Folder) (*Library, string) {
	t.Helper()
	l := Open(r.options(state))
	t.Cleanup(l.Close)
	l.Start()
	large, err := l.PutGroup(Group{Name: " Large ", Kind: Movies})
	if err != nil || large.Name != "Large" {
		t.Fatalf("%+v, %v", large, err)
	}
	for _, f := range folders {
		if f.Group == "large" {
			f.Group = large.ID
		}
		if err := l.Put("", f); err != nil {
			t.Fatal(err)
		}
	}
	return l, large.ID
}

func listedAs(t *testing.T, l *Library, path string) File {
	t.Helper()
	f := l.Places([]string{path})[0].File
	if f.Path == "" {
		t.Fatalf("not listed: %s", path)
	}
	return f
}

// The same film in two groups is two titles, each with its own main library.
func TestTwoGroups(t *testing.T) {
	state, films, more, large, rest := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	inFilms := put(t, films, "Amber Road (1999)/Amber Road (1999) 720p.mkv", "small")
	other := put(t, more, "Amber.Road.1999.1080p.mkv", "larger")
	inLarge := put(t, large, "Amber Road (1999) UHD/Amber Road (1999) 2160p.mkv", "the largest one")
	otherLarge := put(t, rest, "Amber.Road.1999.2160p.old.mkv", "a large one")
	alone := put(t, more, "Cold River (2001).mkv", "x")
	put(t, rest, "Cold River (2001) 2160p.mkv", "xx")

	var r reader
	l, id := groupsOf(t, &r, state, Folder{Path: films, Kind: Movies, Main: true}, Folder{Path: more, Kind: Movies},
		Folder{Path: large, Kind: Movies, Main: true, Group: "large"}, Folder{Path: rest, Kind: Movies, Group: "large"})
	v := settled(t, l)
	if len(v.Titles) != 2 || v.Total != 4 || v.Titles[0].Key == v.Titles[1].Key || len(v.Groups) != 2 {
		t.Fatalf("%+v", v)
	}
	if !v.Folders[0].Main || !v.Folders[2].Main {
		t.Errorf("one main library has replaced that of the other group: %+v", v.Folders)
	}
	for group, want := range map[string][]string{string(Movies): {other, inFilms}, id: {inLarge, otherLarge}} {
		in := InGroup(v.Titles, group)
		if len(in) != 1 || in[0].Group != group || len(in[0].Versions) != 2 || !slices.ContainsFunc(in[0].Versions, func(f File) bool { return f.Path == want[0] }) ||
			!slices.ContainsFunc(in[0].Versions, func(f File) bool { return f.Path == want[1] }) {
			t.Errorf("the titles of %s: %+v", group, in)
		}
	}
	if len(InGroup(v.Titles, "")) != 2 || len(InGroup(v.Titles, "none")) != 0 {
		t.Error("the filter")
	}

	// What stays has to be in the same group, and for a main library in that one.
	if _, err := l.Mark(listedAs(t, l, alone)); err != cleanup.ErrLast {
		t.Errorf("the last one of its group: %v", err)
	}
	for _, p := range []string{inFilms, inLarge} {
		if _, err := l.Mark(listedAs(t, l, p)); err != cleanup.ErrMain {
			t.Errorf("without a replacement in its own main library: %v", err)
		}
	}
	// The status is of one of the two.
	l.ToggleDone(InGroup(v.Titles, id)[0].Key)
	if now := l.View().Titles; !InGroup(now, id)[0].Done || InGroup(now, string(Movies))[0].Done {
		t.Errorf("done: %+v", now)
	}
	// The folder for the final file and the move are in the title's group.
	for _, c := range [][2]string{{other, filepath.Dir(inFilms)}, {otherLarge, filepath.Dir(inLarge)}} {
		if dir, _, err := l.Folder(c[0], false); err != nil || dir != c[1] {
			t.Errorf("the folder: %s, %v, want %s", dir, err, c[1])
		}
	}
	l.Move(listedAs(t, l, otherLarge))
	if m := ended(t, l, 1); m.Err != nil || filepath.Dir(m.File.Path) != filepath.Dir(inLarge) {
		t.Errorf("%+v", m)
	}
	if _, err := l.Mark(listedAs(t, l, inLarge)); err != nil {
		t.Error(err)
	}
	if _, err := l.Mark(listedAs(t, l, inFilms)); err != cleanup.ErrMain {
		t.Errorf("because of a move in the other group: %v", err)
	}

	// A folder is in one group only, and changing groups touches no file.
	if err := l.Put("", Folder{Path: more, Kind: Movies, Group: id}); err == nil {
		t.Error("a folder in two groups")
	}
	if err := l.RemoveGroup(id); err == nil {
		t.Error("a group with folders is gone")
	}
	marked := l.View().Marked
	if err := l.Put(rest, Folder{Path: rest, Kind: Movies}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{inFilms, other, alone, inLarge + cleanup.Suffix} {
		if _, err := os.Lstat(p); err != nil {
			t.Error(err)
		}
	}
	if len(marked) != 1 || marked[0].Group != id {
		t.Errorf("%+v", marked)
	}
	folders, groups := l.View().Folders, l.View().Groups
	l.Close()
	l = Open(r.options(state))
	defer l.Close()
	if now := l.View(); !reflect.DeepEqual(now.Groups, groups) || len(now.Folders) != len(folders) || now.Folders[2].Folder != folders[2].Folder || now.Folders[3].Group != string(Movies) {
		t.Errorf("after a new start: %+v", now)
	}
}

// Without a main library in its group a title is as without any: marked freely, moved nowhere.
func TestGroupWithoutMain(t *testing.T) {
	state, films, rest := t.TempDir(), t.TempDir(), t.TempDir()
	put(t, films, "Amber Road (1999).mkv", "x")
	one, two := put(t, rest, "Amber Road (1999) 1.mkv", "one"), put(t, rest, "Amber Road (1999) 2.mkv", "two!")
	var r reader
	l, _ := groupsOf(t, &r, state, Folder{Path: films, Kind: Movies, Main: true}, Folder{Path: rest, Kind: Movies, Group: "large"})
	settled(t, l)
	places := l.Places([]string{one, filepath.Join(films, "Amber Road (1999).mkv"), filepath.Join(state, "x.mkv")})
	if p := places[0]; !p.Folder || p.Main || p.HasOne || !places[1].Main || !places[1].HasOne || places[2].Folder || !places[2].HasOne {
		t.Errorf("%+v", places)
	}
	l.Move(listedAs(t, l, one))
	if m := ended(t, l, 1); m.Err == nil || !strings.Contains(m.Err.Error(), "Choose a main library") {
		t.Errorf("%+v", m)
	}
	if _, _, err := l.Folder(one, true); err == nil {
		t.Error("a folder for the final file")
	}
	if _, err := l.Mark(listedAs(t, l, one)); err != nil {
		t.Error(err)
	}
	if _, err := l.Mark(listedAs(t, l, two)); err != cleanup.ErrLast {
		t.Error(err)
	}
}

// While the main library of a group cannot be reached nothing of that group is marked or
// moved. Another group goes on.
func TestMainNotReachable(t *testing.T) {
	state, films, more, large := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	put(t, films, "Amber Road (1999).mkv", "x")
	one := put(t, more, "Amber Road (1999) 1.mkv", "one")
	put(t, more, "Amber Road (1999) 2.mkv", "two!")
	free := put(t, large, "Cold River (2001) 1.mkv", "one")
	put(t, large, "Cold River (2001) 2.mkv", "two!")
	var r reader
	l, _ := groupsOf(t, &r, state, Folder{Path: films, Kind: Movies, Main: true}, Folder{Path: more, Kind: Movies}, Folder{Path: large, Kind: Movies, Group: "large"})
	settled(t, l)
	if err := os.Rename(films, films+".away"); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Mark(listedAs(t, l, one)); err == nil || !strings.Contains(err.Error(), "cannot be read") {
		t.Error(err)
	}
	l.Move(listedAs(t, l, one))
	if m := ended(t, l, 1); m.Err == nil {
		t.Errorf("%+v", m)
	}
	if _, err := l.Mark(listedAs(t, l, free)); err != nil {
		t.Error(err)
	}
}

// A folder inside one of another group has its files for itself, also before it was walked.
func TestFolderInsideAnotherGroup(t *testing.T) {
	state, films := t.TempDir(), t.TempDir()
	tests := filepath.Join(films, "tests")
	outer := put(t, films, "Amber Road (1999) 1.mkv", "one")
	inner := put(t, films, "tests/Amber Road (1999) 2.mkv", "two!")
	var r reader
	l, id := groupsOf(t, &r, state, Folder{Path: films, Kind: Movies, Main: true})
	if v := settled(t, l); len(v.Titles) != 1 {
		t.Fatalf("%+v", v)
	}
	l.Pause(true)
	if err := l.Put("", Folder{Path: tests, Kind: Movies, Group: id}); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Mark(File{Path: outer}); err == nil || len(l.View().Titles) != 0 {
		t.Errorf("before the walk: %v, %+v", err, l.View())
	}
	l.Pause(false)
	if v := settled(t, l); len(v.Titles) != 0 || v.Total != 2 {
		t.Errorf("%+v", v)
	}
	for _, p := range []string{outer, inner} {
		if _, err := l.Mark(listedAs(t, l, p)); err != cleanup.ErrLast {
			t.Errorf("%s: %v", p, err)
		}
	}
}

// The files of a version without groups, as it wrote them.
func TestFromFolders(t *testing.T) {
	state, films, more, clips := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	inMain := put(t, films, "Amber Road (1999).mkv", "one")
	picked := put(t, more, "Amber Road (1999) 1080p.mkv", "two!")
	put(t, more, "Cold River (2001).mkv.deleteme", "x")
	clip := put(t, clips, "big_buck_bunny_crf18.mkv", "1")
	put(t, clips, "Big Buck Bunny 4000k.mkv", "22")
	s, err := os.Stat(picked)
	if err != nil {
		t.Fatal(err)
	}
	old := fmt.Sprintf(`[{"path":%q,"kind":"generic"},{"path":%q,"kind":"movies","main":true},{"path":%q,"kind":"movies"}]`, clips, films, more)
	list := put(t, state, "config/folders.json", old)
	marks := put(t, state, "data/titles.json", fmt.Sprintf(`{"amberroad|1999":{"seen":true,"done":true,"of":2,"kept":[{"path":%q,"size":%d,"time":%d,"picture":true}]},"name:bigbuckbunny":{"seen":true}}`,
		picked, s.Size(), s.ModTime().UnixNano()))
	before, _ := os.ReadFile(marks)

	var r reader
	l := Open(r.options(state))
	l.Start()
	check := func() {
		t.Helper()
		v := settled(t, l)
		if want := []Group{{"generic", "Generic", Generic}, {"movies", "Movies", Movies}}; !reflect.DeepEqual(v.Groups, want) {
			t.Errorf("the groups: %+v", v.Groups)
		}
		want := []Folder{{clips, Generic, false, "generic"}, {films, Movies, true, "movies"}, {more, Movies, false, "movies"}}
		for i, f := range v.Folders {
			if len(v.Folders) != len(want) || f.Folder != want[i] {
				t.Errorf("the folders: %+v", v.Folders)
			}
		}
		if len(v.Titles) != 2 || !v.Titles[0].Done || !v.Titles[0].Seen || !v.Titles[1].Seen || v.Titles[1].Done || len(v.Marked) != 1 {
			t.Errorf("the titles: %+v", v)
		}
		if k := l.Kept([]string{picked}); !k[0].Picture {
			t.Errorf("the pick: %+v", k)
		}
		if _, err := l.Mark(listedAs(t, l, picked)); err == nil || !strings.HasPrefix(err.Error(), "Its picture is kept") {
			t.Error(err)
		}
		if _, err := l.Mark(listedAs(t, l, inMain)); err != cleanup.ErrMain {
			t.Error(err)
		}
		if p := l.Places([]string{clip})[0]; p.HasOne {
			t.Errorf("clips have the main library of the films: %+v", p)
		}
	}
	check()
	l.Close()
	if now, err := os.ReadFile(list); err != nil || string(now) != old {
		t.Errorf("only looking has changed the old list: %s, %v", now, err)
	}
	if now, _ := os.ReadFile(marks); string(now) != string(before) {
		t.Errorf("what was saved about the titles has changed: %s", now)
	}
	l = Open(r.options(state))
	l.Start()
	check()

	// With the first change the old list goes, so that an older version finds none.
	if _, err := l.PutGroup(Group{ID: "movies", Name: "Movies"}); err != nil {
		t.Fatal(err)
	}
	l.Close()
	if _, err := os.Lstat(list); !errors.Is(err, os.ErrNotExist) {
		t.Error("the old list is still there")
	}
	if now, err := os.ReadFile(filepath.Join(state, "config", "folders.old.json")); err != nil || string(now) != old {
		t.Errorf("no copy of the old list: %s, %v", now, err)
	}
	// And one that it made since is not taken for the groups.
	put(t, state, "config/folders.json", `[]`)
	l = Open(r.options(state))
	defer l.Close()
	l.Start()
	check()

	// The type decides the group, as in the form.
	if err := l.Put(more, Folder{Path: more, Kind: Generic, Group: "movies", Main: true}); err != nil {
		t.Fatal(err)
	}
	if f := l.View().Folders; f[2].Group != "generic" || !f[2].Main || !f[1].Main {
		t.Errorf("%+v", f)
	}
	if k := l.Kept([]string{picked}); !k[0].Picture {
		t.Errorf("the pick is lost with another group: %+v", k)
	}
	if d := l.Delete(context.Background(), []Marked{{File: listedAs(t, l, inMain)}}); d[0].Err == nil {
		t.Error("deleted without a mark")
	}
}

// link makes a second way to a folder.
func link(t *testing.T, to string) string {
	t.Helper()
	at := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(to, at); err != nil {
		t.Skip("no links here: ", err)
	}
	return at
}

// The same folder by another path cannot be in another group. If it is already, nothing is
// done with the files of either group there.
func TestSameFolderTwice(t *testing.T) {
	state, films, main, large := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	one := put(t, films, "sub/Amber Road (1999) 1.mkv", "one")
	put(t, films, "sub/Amber Road (1999) 2.mkv", "two!")
	marked := put(t, films, "sub/Amber Road (1999) 3.mkv.deleteme", "three")
	free := put(t, large, "Cold River (2001) 1.mkv", "one")
	put(t, large, "Cold River (2001) 2.mkv", "two!")
	again, sub := link(t, films), link(t, filepath.Join(films, "sub"))
	var r reader
	l, id := groupsOf(t, &r, state, Folder{Path: films, Kind: Movies}, Folder{Path: main, Kind: Movies, Main: true})
	settled(t, l)
	for _, c := range []struct {
		was  string
		to   Folder
		want string
	}{
		{"", Folder{Path: again, Kind: Movies, Group: id}, "the same folder"},
		{"", Folder{Path: again, Kind: Generic}, "the same folder"},
		{"", Folder{Path: sub, Kind: Movies, Group: id}, "inside the other"},
		{"", Folder{Path: again, Kind: Movies}, ""},
		{films, Folder{Path: again, Kind: Movies, Group: id}, ""},
		{"", Folder{Path: filepath.Join(films, "sub"), Kind: Movies, Group: id}, ""}, // Its path shows it.
		{"", Folder{Path: large, Kind: Movies, Group: id}, ""},
	} {
		if err := l.CheckPut(c.was, c.to); (err == nil) != (c.want == "") || err != nil && !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: %v, want %q", c, err, c.want)
		}
	}
	// As it can be in what is stored.
	for _, f := range []Folder{{Path: sub, Kind: Movies, Group: id}, {Path: large, Kind: Movies}} {
		if err := l.Put("", f); err != nil {
			t.Fatal(err)
		}
	}
	settled(t, l)
	for i, p := range []string{one, filepath.Join(sub, filepath.Base(one))} {
		f := listedAs(t, l, p)
		if _, err := l.Mark(f); err == nil || !strings.Contains(err.Error(), "two groups") {
			t.Errorf("marked: %v", err)
		}
		l.Move(f)
		if m := ended(t, l, i+1); m.Err == nil || !strings.Contains(m.Err.Error(), "two groups") {
			t.Errorf("moved: %+v", m)
		}
		if _, _, err := l.Folder(p, false); err == nil {
			t.Error("a folder for the final file")
		}
	}
	for _, d := range l.Delete(context.Background(), l.View().Marked) {
		if d.Err == nil || !strings.Contains(d.Err.Error(), "two groups") {
			t.Errorf("deleted: %v", d.Err)
		}
	}
	if _, err := os.Lstat(marked); err != nil {
		t.Error(err)
	}
	if _, err := l.Mark(listedAs(t, l, free)); err != nil {
		t.Errorf("a folder that has nothing to do with it: %v", err)
	}
	if err := l.Remove(sub); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Mark(listedAs(t, l, one)); err != nil {
		t.Errorf("after one is gone: %v", err)
	}
}

// Folders and groups stay as they are while a file is on its way.
func TestFixedDuringMove(t *testing.T) {
	state, main, more, extra := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	one := put(t, more, "Amber Road (1999) 1.mkv", "one")
	put(t, more, "Amber Road (1999) 2.mkv", "two!")
	began, goOn := make(chan bool), make(chan bool)
	var r reader
	o := r.options(state)
	o.Rename = func(from, to string) error {
		if from == one {
			began <- true
			<-goOn
		}
		return os.Rename(from, to)
	}
	l := Open(o)
	defer l.Close()
	l.Start()
	for _, f := range []Folder{{Path: main, Kind: Movies, Main: true}, {Path: more, Kind: Movies}} {
		if err := l.Put("", f); err != nil {
			t.Fatal(err)
		}
	}
	large, err := l.PutGroup(Group{Name: "Large", Kind: Movies})
	if err != nil {
		t.Fatal(err)
	}
	settled(t, l)
	change := func(want error) {
		t.Helper()
		_, renamed := l.PutGroup(Group{ID: large.ID, Name: "Larger"})
		for what, err := range map[string]error{"put": l.Put(more, Folder{Path: more, Kind: Movies, Group: large.ID}), "rename": renamed,
			"add": l.Put("", Folder{Path: extra, Kind: Movies}), "remove": l.Remove(extra), "remove a group": l.RemoveGroup("none")} {
			if err != want {
				t.Errorf("%s: %v, want %v", what, err, want)
			}
		}
	}
	l.Move(listedAs(t, l, one))
	<-began
	change(ErrFixed)
	if f := l.View().Folders; len(f) != 2 || f[1].Group != string(Movies) {
		t.Errorf("%+v", f)
	}
	goOn <- true
	if m := ended(t, l, 1); m.Err != nil {
		t.Error(m.Err)
	}
	done := l.Placing()
	change(ErrFixed)
	done()
	change(nil)
}

// Wherever the first saving of groups stops, the folders are still there, and an older version
// never finds a list once there are groups.
func TestSavingStops(t *testing.T) {
	films := t.TempDir()
	old := fmt.Sprintf(`[{"path":%q,"kind":"movies","main":true}]`, films)
	check := func(what, state string) *Library {
		t.Helper()
		var r reader
		o := r.options(state)
		l := Open(o)
		if f := l.View().Folders; len(f) != 1 || f[0].Folder != (Folder{films, Movies, true, "movies"}) {
			t.Errorf("%s: %+v", what, f)
		}
		return l
	}
	exists := func(state, name string) bool {
		_, err := os.Lstat(filepath.Join(state, "config", name))
		return err == nil
	}

	state := t.TempDir()
	put(t, state, "config/folders.json", old)
	l := check("before it", state)
	// The new file cannot be written: its place is taken by a folder, so to say by a full disk.
	part := filepath.Join(state, "config", fmt.Sprintf("groups.json.%d.part", os.Getpid()))
	if err := os.Mkdir(part, 0o700); err != nil {
		t.Fatal(err)
	}
	l.mu.Lock()
	l.foldersChanged()
	l.mu.Unlock()
	l.Close()
	if exists(state, "folders.json") || exists(state, "groups.json") || !exists(state, "folders.old.json") {
		t.Error("not stopped between the two")
	}
	l = check("between the two", state)
	os.RemoveAll(part)
	l.mu.Lock()
	l.foldersChanged()
	l.mu.Unlock()
	l.Close()
	if exists(state, "folders.json") || !exists(state, "groups.json") || !exists(state, "folders.old.json") {
		t.Error("not finished")
	}
	check("after it", state).Close()

	// The old list cannot go, so there are no groups next to it.
	state = t.TempDir()
	put(t, state, "config/folders.json", old)
	put(t, state, "config/folders.old.json/x", "")
	l = check("before the other", state)
	l.mu.Lock()
	l.foldersChanged()
	l.mu.Unlock()
	l.Close()
	if !exists(state, "folders.json") || exists(state, "groups.json") {
		t.Error("groups next to the old list")
	}
	check("still the old list", state).Close()
}

// A title that comes together from two groups can have two picks. Neither counts, and both
// files stay until the person picks again.
func TestPicksMeet(t *testing.T) {
	state, films, more := t.TempDir(), t.TempDir(), t.TempDir()
	a, b := put(t, films, "Amber Road (1999) 1.mkv", "one"), put(t, more, "Amber Road (1999) 2.mkv", "two!")
	c := put(t, more, "Amber Road (1999) 3.mkv", "three")
	var r reader
	l, _ := groupsOf(t, &r, state, Folder{Path: films, Kind: Movies}, Folder{Path: more, Kind: Movies, Group: "large"})
	settled(t, l)
	pick := Keep{Picture: true, Sounds: []Sound{{Index: 1, Default: true}}, Subtitles: []Subtitle{{Default: true}}}
	l.SetKept(map[string]Keep{a: pick})
	l.SetKept(map[string]Keep{b: pick, c: {}})
	for _, p := range []string{a, b} {
		if now := l.Kept([]string{p}); !reflect.DeepEqual(now[0], pick) {
			t.Fatalf("in two groups: %+v", now)
		}
	}
	if err := l.Put(more, Folder{Path: more, Kind: Movies}); err != nil {
		t.Fatal(err)
	}
	both := pick
	both.Unsettled = Unsettled{true, true, true}
	is := func(what string, want ...Keep) {
		t.Helper()
		if now := l.Kept([]string{a, b, c}); !reflect.DeepEqual(now, want) {
			t.Errorf("%s: %+v, want %+v", what, now, want)
		}
	}
	stay := func() {
		t.Helper()
		for _, p := range []string{a, b} {
			if _, err := l.Mark(listedAs(t, l, p)); err == nil || !strings.Contains(err.Error(), "neither pick counts") {
				t.Errorf("%s: %v", p, err)
			}
		}
	}
	is("together", both, both, Keep{})
	stay()
	// Given back they stay, also after a new start, and when another part is chosen.
	l.SetKept(map[string]Keep{a: both, b: both, c: {}})
	l.Close()
	l = Open(r.options(state))
	defer l.Close()
	is("given back", both, both, Keep{})
	stay()
	l.SetKept(map[string]Keep{a: both, c: {}}) // Compared without the other one.
	is("only one given back", both, both, Keep{})
	other := Keep{Picture: true, Sounds: []Sound{{Index: 1}}, Subtitles: []Subtitle{{Default: true}}, Unsettled: Unsettled{Picture: true, Subtitle: true}}
	sound := both
	sound.Unsettled.Sound = false
	l.SetKept(map[string]Keep{a: sound, b: other, c: {}})
	is("a default sound is chosen", sound, other, Keep{})
	stay()
	// Only of one is something said, and the other gives way.
	l.SetKept(map[string]Keep{a: pick})
	is("picked again", pick, Keep{Sounds: []Sound{{Index: 1}}, Subtitles: []Subtitle{{}}}, Keep{})
	l.SetKept(map[string]Keep{a: pick, b: {}})
	if _, err := l.Mark(listedAs(t, l, b)); err != nil {
		t.Error(err)
	}
}

// A pick that went to another group with its folder is not cleared by one in the first group,
// although it is still saved under the title there.
func TestPickInOldGroup(t *testing.T) {
	state, films, more := t.TempDir(), t.TempDir(), t.TempDir()
	put(t, films, "Amber Road (1999) 1.mkv", "one")
	b := put(t, films, "Amber Road (1999) 2.mkv", "two!")
	a := put(t, more, "Amber Road (1999) 3.mkv", "three")
	put(t, more, "Amber Road (1999) 4.mkv", "number 4")
	var r reader
	l, id := groupsOf(t, &r, state, Folder{Path: films, Kind: Movies}, Folder{Path: more, Kind: Movies})
	settled(t, l)
	picture := Keep{Picture: true}
	l.SetKept(map[string]Keep{a: picture})
	if err := l.Put(more, Folder{Path: more, Kind: Movies, Group: id}); err != nil {
		t.Fatal(err)
	}
	l.SetKept(map[string]Keep{b: picture})
	for _, p := range []string{a, b} {
		if k := l.Kept([]string{p}); !reflect.DeepEqual(k[0], picture) {
			t.Errorf("%s: %+v", p, k)
		}
		if _, err := l.Mark(listedAs(t, l, p)); err == nil || !strings.HasPrefix(err.Error(), "Its picture is kept") {
			t.Errorf("%s: %v", p, err)
		}
	}
	// Compared with each other neither counts, and looking changes nothing.
	k := l.Kept([]string{a, b})
	if !k[0].Unsettled.Picture || !k[1].Unsettled.Picture {
		t.Errorf("%+v", k)
	}
	l.SetKept(map[string]Keep{a: k[0], b: k[1]})
	if k := l.Kept([]string{a}); !reflect.DeepEqual(k[0], picture) {
		t.Errorf("%+v", k)
	}
}
