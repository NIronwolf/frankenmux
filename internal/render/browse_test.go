// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/titles"
)

func testLibrary(t *testing.T, folder string, names ...string) *titles.Library {
	t.Helper()
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(folder, n), []byte(n), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	state := t.TempDir()
	l := titles.Open(titles.Options{Config: state, Data: state, Cache: filepath.Join(state, "cache"),
		Probe: func(context.Context, string) (media.Source, error) { return media.Source{}, nil },
		Look:  func(_ context.Context, p string) (string, error) { return p, nil }})
	t.Cleanup(l.Close)
	l.Start()
	return l
}

func TestBrowserKeys(t *testing.T) {
	dir := t.TempDir()
	l := testLibrary(t, dir, "big_buck_bunny_crf18.mkv", "big_buck_bunny_crf23.mkv", "Big Buck Bunny 4000k.mp4",
		"Amber Road (1999) 720p.mkv", "Amber Road (1999) 1080p.mkv", "Cold River (2001) 720p.mkv", "Cold River (2001) 1080p.mkv")
	b := newBrowser(l)
	press := func(keys ...int) (open *titles.Title) {
		for _, k := range keys {
			open = b.key(k, 10, "")
			b.refresh()
		}
		return
	}
	b.words(time.Now())
	if !strings.HasPrefix(b.middle, "No folders yet") {
		t.Errorf("without folders: %q", b.middle)
	}
	// check is what the loop does when the form is to be added.
	check := func(f titles.Folder) {
		t.Helper()
		if !b.enter(f) || b.enter(f) {
			t.Fatalf("not taken once: %+v", b.form)
		}
		path, err := titles.CheckFolder(b.form.Path)
		b.checked(b.form.id, path, err)
		b.refresh()
	}
	press(keyAddFolder)
	if b.form.id == 0 || b.form.Kind != titles.Movies || b.enter(titles.Folder{Path: " "}) || b.form.problem == "" {
		t.Errorf("an empty form: %+v", b.form)
	}
	check(titles.Folder{Path: filepath.Join(dir, "nothing"), Kind: titles.Movies})
	if b.form.id == 0 || b.form.busy || b.form.problem == "" || len(b.folders) != 0 {
		t.Errorf("a folder that is not there: %+v", b.form)
	}
	press(keyFormCancel)
	b.checked(b.forms, dir, nil)
	if b.form.id != 0 || len(b.folders) != 0 {
		t.Errorf("cancelled: %+v", b.form)
	}
	other := t.TempDir()
	b.dropFolders(dir, other)
	if b.form.Path != dir {
		t.Errorf("dropped: %+v", b.form)
	}
	check(titles.Folder{Path: ` "` + dir + `" `, Kind: titles.Movies})
	if b.form.Path != other || len(b.folders) != 1 || b.folders[0].Path != dir {
		t.Fatalf("the first of two dropped: %+v, then %+v", b.folders, b.form)
	}
	press(keyFormCancel)
	list := func() string {
		var out []string
		for i, f := range b.titles {
			s := f.Name
			if i == b.at {
				s += "*"
			}
			out = append(out, s)
		}
		return strings.Join(out, ", ")
	}
	expect := func(what, want string) {
		t.Helper()
		if got := list(); got != want {
			t.Errorf("%s: %q, want %q", what, got, want)
		}
	}
	for end := time.Now().Add(10 * time.Second); len(b.titles) < 3 || len(b.titles[1].Versions) < 3 || b.view.Reading > 0; time.Sleep(5 * time.Millisecond) {
		if b.refresh(); time.Now().After(end) {
			t.Fatalf("not found: %q", list())
		}
	}
	const a, c = "Amber Road", "Cold River"
	bunny := b.titles[1].Name
	expect("found", a+"*, "+bunny+", "+c)
	// The first one stays the first until the person has chosen: easy ones may come in above.
	early := l.View()
	b.view = &titles.View{Titles: early.Titles[1:], Folders: early.Folders}
	b.regroup()
	b.pick()
	expect("before", bunny+"*, "+c)
	b.refresh()
	expect("one more above", a+"*, "+bunny+", "+c)
	press(keyNextRelease, keyNextRelease, keyNextRelease)
	expect("down stops at the end", a+", "+bunny+", "+c+"*")
	sortBy := func(c titles.Column) int { return keySortBy + slices.Index(titles.Columns, c) }
	press(sortBy(titles.ByVersions))
	expect("the fewest versions first", a+"*, "+c+", "+bunny)
	press(sortBy(titles.ByVersions))
	expect("the most", bunny+"*, "+a+", "+c)
	press(sortBy(titles.ByTitle))
	expect("another column starts anew", a+"*, "+bunny+", "+c)
	if b.how.By != titles.ByTitle || b.how.Down || b.easy != -1 {
		t.Errorf("sorted by title: %+v, %d easy", b.how, b.easy)
	}
	press(sortBy(titles.ByTitle), sortBy(titles.ByTitle))
	if b.how.By != titles.Unsorted || b.easy != 0 {
		t.Errorf("the third click: %+v, %d easy", b.how, b.easy)
	}
	b.find("cold")
	expect("a search", c+"*")
	open := press(keyEnter)
	if open == nil || open.Name != c || len(versionPaths(open)) != 2 {
		t.Fatalf("opened %+v", open)
	}
	expect("still there", c+"*")
	press(keyEscape)
	expect("all again", a+", "+bunny+", "+c+"*")
	if b.counts != [titles.Shows]int{3, 2, 0} {
		t.Errorf("counted %v", b.counts)
	}
	press(keyShowOnly + int(titles.NotSeen))
	expect("not looked at", a+"*, "+bunny)
	press(keyDone)
	expect("done stays for now", a+"*, "+bunny)
	press(keyShowOnly + int(titles.Done))
	expect("done", a+"*")
	press(sortBy(titles.BySize), keyGotIt)
	if again := newBrowser(l); again.how.By != titles.BySize || again.how.Show != titles.Done || !again.how.Explained || len(again.titles) != 1 {
		t.Errorf("the next time: %+v, %d titles", again.how, len(again.titles))
	}
	press(sortBy(titles.BySize), sortBy(titles.BySize))
	press(keyDone, keyShowOnly)
	expect("all", a+"*, "+bunny+", "+c)
	if open := b.key(keySelectTitle, 10, b.titles[2].Key); open != nil || b.at != 2 {
		t.Errorf("a click opened %+v, at %d", open, b.at)
	}
	if open := b.key(keyOpenTitle, 10, b.titles[1].Key); open == nil || open.Name != bunny || b.at != 1 {
		t.Errorf("a double click opened %+v", open)
	}
	if open := b.key(keyOpenTitle, 10, "gone"); open != nil {
		t.Errorf("a click on nothing opened %+v", open)
	}
	// The page with the files is for one title, whatever is selected.
	b.key(keyViewTitle, 10, b.titles[2].Key)
	if b.files.id == 0 || b.files.title.Name != c || !b.dialog() {
		t.Fatalf("the files: %+v", b.files)
	}
	press(keyNextRelease, keyDone)
	if b.at != 2 || b.titles[2].Done {
		t.Error("a key went to the list below the files")
	}
	press(keyView)
	if b.files.id != 0 {
		t.Error("V does not close the files")
	}
	press(keyView)
	if open := b.key(keyFileRight, 10, "x"); open == nil || open.Name != c || b.right != "x" || b.files.id != 0 {
		t.Errorf("Show right: %+v, %q", open, b.right)
	}

	edit := func(path string) { t.Helper(); b.key(keyFolderEdit, 10, path) }
	edit(dir)
	movies := b.groups[0].ID
	if b.form.was != dir || b.form.Path != dir || b.form.Group != movies || len(b.form.groups) != 1 {
		t.Errorf("the form of a folder: %+v", b.form)
	}
	check(titles.Folder{Path: dir, Kind: titles.Movies, Main: true, Group: movies})
	if f := b.folders[0]; len(b.folders) != 1 || !f.Main || !b.inMain(filepath.Join(dir, "x.mkv")) || b.inMain(dir+"x.mkv") {
		t.Errorf("the folder: %+v", f)
	}
	// While a file is on its way the form says why not, and Remove too.
	done := l.Placing()
	edit(dir)
	check(titles.Folder{Path: dir, Kind: titles.Movies, Group: movies})
	if b.form.id == 0 || !strings.HasPrefix(b.form.problem, "A file is being moved") {
		t.Errorf("the form: %+v", b.form)
	}
	press(keyFormRemove)
	if len(b.folders) != 1 || !strings.HasPrefix(b.form.problem, "A file is being moved") {
		t.Errorf("removed meanwhile: %+v", b.form)
	}
	done()
	press(keyFormRemove)
	if len(b.folders) != 0 || len(b.titles) != 0 || b.selected().Key != "" || b.form.id != 0 {
		t.Errorf("the folder is still there: %+v", b.folders)
	}
	if b.words(time.Now()); !strings.Contains(b.line, "Its files stay where they are") {
		t.Errorf("removed: %q", b.line)
	}
	press(keyEnter, keyDone, keyNextRelease, keyEnd)
}

func TestBrowserGroups(t *testing.T) {
	films, tests := t.TempDir(), t.TempDir()
	l := testLibrary(t, films, "Amber Road (1999) 720p.mkv", "Amber Road (1999) 1080p.mkv", "Cold River (2001) 720p.mkv", "Cold River (2001) 1080p.mkv")
	for _, n := range []string{"holiday crf18.mkv", "holiday crf23.mkv"} {
		if err := os.WriteFile(filepath.Join(tests, n), []byte(n), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	b := newBrowser(l)
	press := func(k int, clicked string) { b.key(k, 10, clicked); b.refresh() }
	save := func(name string, kind titles.Kind) { b.saveGroup(titles.Group{Name: name, Kind: kind}); b.refresh() }
	add := func(path string, main bool) {
		t.Helper()
		b.dropFolders(path)
		f := b.form.Folder
		f.Main = main
		if !b.enter(f) {
			t.Fatalf("not taken: %+v", b.form)
		}
		full, err := titles.CheckFolder(b.form.Path)
		if err == nil {
			err = l.CheckPut(b.form.was, b.form.Folder)
		}
		b.checked(b.form.id, full, err)
		b.refresh()
	}

	press(keyAddGroup, "")
	if b.group.id == 0 || b.group.Kind != titles.Movies {
		t.Fatalf("a new group: %+v", b.group)
	}
	save("  ", titles.Movies)
	if b.group.problem == "" || len(b.groups) != 0 {
		t.Errorf("without a name: %+v", b.group)
	}
	save("Films", titles.Movies)
	press(keyAddGroup, "")
	save("films", titles.Movies)
	if !strings.Contains(b.group.problem, "Films already") {
		t.Errorf("the same name: %+v", b.group)
	}
	save("Encodes", titles.Generic)
	if len(b.groups) != 2 || b.group.id != 0 || b.how.Group != b.groups[1].ID || b.last.Name != "Encodes" {
		t.Fatalf("the groups: %+v, shown %q", b.groups, b.how.Group)
	}
	if b.words(time.Now()); !strings.HasPrefix(b.middle, "This group has no titles yet") {
		t.Errorf("an empty group: %q", b.middle)
	}
	one, two := b.groups[0].ID, b.groups[1].ID

	add(tests, true) // Into the group that is shown.
	press(keyGroupShow, one)
	add(films, true)
	add(films, true)
	if b.form.id == 0 || b.form.problem == "" {
		t.Errorf("a folder twice: %+v", b.form)
	}
	press(keyFormCancel, "")
	if len(b.folders) != 2 || b.folders[0].Group != two || b.folders[1].Group != one || !b.folders[0].Main || !b.folders[1].Main {
		t.Fatalf("the folders: %+v", b.folders)
	}
	for end := time.Now().Add(10 * time.Second); b.several != 3 || b.view.Reading > 0; time.Sleep(5 * time.Millisecond) {
		if b.refresh(); time.Now().After(end) {
			t.Fatalf("not found: %d", b.several)
		}
	}
	shown := func() (n, all int) { return len(b.titles), b.counts[titles.All] }
	if n, all := shown(); n != 2 || all != 2 || b.groups[0].titles != 2 || b.groups[1].titles != 1 {
		t.Errorf("%d of %d titles, groups %+v", n, all, b.groups)
	}
	press(keyGroupShow, "")
	if n, all := shown(); n != 3 || all != 3 || b.last.ID != one {
		t.Errorf("all groups: %d of %d, last %+v", n, all, b.last)
	}
	press(keyGroupShow, two)
	press(keyGroupFold, two)
	if n, _ := shown(); n != 1 || !b.groups[1].folded || b.groups[0].folded {
		t.Errorf("%d titles, groups %+v", n, b.groups)
	}
	if again := newBrowser(l); again.how.Group != two || !again.groups[1].folded {
		t.Errorf("the next time: %+v", again.how)
	}

	press(keyGroupEdit, two)
	if b.group.Name != "Encodes" || b.group.folders != 1 {
		t.Errorf("the form of a group: %+v", b.group)
	}
	save("Test encodes", titles.Generic)
	if b.groups[1].Name != "Test encodes" || b.groups[1].ID != two {
		t.Errorf("renamed: %+v", b.groups)
	}
	press(keyGroupEdit, two)
	press(keyGroupRemove, "")
	if len(b.groups) != 1 || len(b.folders) != 1 || b.how.Group != "" {
		t.Errorf("removed: %+v, %+v, shown %q", b.groups, b.folders, b.how.Group)
	}
	if _, err := os.Stat(filepath.Join(tests, "holiday crf18.mkv")); err != nil {
		t.Error(err)
	}
}

func TestSizes(t *testing.T) {
	for size, want := range map[int64][2]string{
		0: {"under 1 MB", "under 1 MB"}, 40_000: {"under 1 MB", "under 1 MB"}, 999_999: {"under 1 MB", "under 1 MB"},
		1_000_000: {"1 MB", "about 1 MB"}, 28_000_000: {"28 MB", "about 28 MB"}, 12_400_000_000: {"12.4 GB", "about 12.4 GB"},
	} {
		if got := [2]string{spaceText(size), aboutText(sizeText(float64(size)))}; got != want {
			t.Errorf("%d: %q, not %q", size, got, want)
		}
	}
}
