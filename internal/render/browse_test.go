// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"context"
	"os"
	"path/filepath"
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
	l := titles.Open(titles.Options{Config: state, Data: state, Cache: state,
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
	b.pick()
	expect("before", bunny+"*, "+c)
	b.refresh()
	expect("one more above", a+"*, "+bunny+", "+c)
	press(keyNextRelease, keyNextRelease, keyNextRelease)
	expect("down stops at the end", a+", "+bunny+", "+c+"*")
	press(keySortBy + int(titles.MostVersions))
	expect("most versions", bunny+"*, "+a+", "+c)
	press(keySortBy)
	b.find("cold")
	expect("a search", c+"*")
	if b.words(time.Now()); !strings.HasPrefix(b.line, "1 shown of 3 titles with more than one version") {
		t.Errorf("the line: %q", b.line)
	}
	open := press(keyEnter)
	if open == nil || open.Name != c || len(versionPaths(open)) != 2 {
		t.Fatalf("opened %+v", open)
	}
	expect("still there", c+"*")
	press(keyEscape)
	expect("all again", a+", "+bunny+", "+c+"*")
	press(keyShowOnly + int(titles.NotSeen))
	expect("not looked at", a+"*, "+bunny)
	press(keyDone)
	expect("done stays for now", a+"*, "+bunny)
	press(keyShowOnly + int(titles.Done))
	expect("done", a+"*")
	press(keySortBy + int(titles.MostSpace))
	if again := newBrowser(l); again.order != titles.MostSpace || again.show != titles.Done || len(again.titles) != 1 {
		t.Errorf("the next time: sorted by %v, %v, %d titles", again.order, again.show, len(again.titles))
	}
	press(keySortBy)
	press(keyDone, keyShowOnly)
	expect("all", a+"*, "+bunny+", "+c)
	if open := b.key(keyOpenTitle, 10, b.titles[1].Key); open == nil || open.Name != bunny || b.at != 1 {
		t.Errorf("a click opened %+v", open)
	}
	if open := b.key(keyOpenTitle, 10, "gone"); open != nil {
		t.Errorf("a click on nothing opened %+v", open)
	}
	press(keyFolderEdit)
	if b.form.was != dir || b.form.Path != dir {
		t.Errorf("the form of a folder: %+v", b.form)
	}
	check(titles.Folder{Path: dir, Kind: titles.Generic, Main: true})
	if f := b.folders[0]; len(b.folders) != 1 || f.Kind != titles.Generic || !f.Main {
		t.Errorf("the folder: %+v", f)
	}
	// While a file is on its way the form says why not, and Remove too.
	done := l.Placing()
	press(keyFolderEdit)
	check(titles.Folder{Path: dir, Kind: titles.Movies})
	if b.form.id == 0 || !strings.HasPrefix(b.form.problem, "A file is being moved") {
		t.Errorf("the form: %+v", b.form)
	}
	press(keyFormCancel, keyFolderDrop+0)
	if b.words(time.Now()); len(b.folders) != 1 || !strings.HasPrefix(b.line, "A file is being moved") {
		t.Errorf("removed meanwhile: %q", b.line)
	}
	done()
	press(keyFolderDrop + 0)
	if len(b.folders) != 0 || len(b.titles) != 0 || b.selected().Key != "" {
		t.Errorf("the folder is still there: %+v", b.folders)
	}
	if b.words(time.Now()); !strings.Contains(b.line, "The files stay where they are") {
		t.Errorf("removed: %q", b.line)
	}
	press(keyEnter, keyDone, keyNextRelease, keyEnd)
}
