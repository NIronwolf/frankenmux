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
	press := func(keys ...int) (open *titles.Title, add string) {
		for _, k := range keys {
			open, add = b.key(k, 10, "")
			b.refresh()
		}
		return
	}
	b.words(time.Now())
	if !strings.HasPrefix(b.middle, "Drop a folder") {
		t.Errorf("without folders: %q", b.middle)
	}
	press(keyAdd)
	b.text(`"` + dir)
	b.text("x")
	press(keyErase)
	b.text(`"` + "\n")
	_, add := press(keyEnter)
	if add != dir || b.typing != typeNothing {
		t.Fatalf("the path typed: %q", add)
	}
	if err := l.Add(add); err != nil {
		t.Fatal(err)
	}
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
	press(keyOrder)
	expect("most versions", bunny+"*, "+a+", "+c)
	press(keyOrder, keyOrder, keyFind)
	b.text("cold")
	expect("a search", c+"*")
	if b.words(time.Now()); !strings.HasPrefix(b.line, "1 shown of 3 titles with more than one version") {
		t.Errorf("the line: %q", b.line)
	}
	open, _ := press(keyEnter)
	if open == nil || open.Name != c || len(versionPaths(open)) != 2 {
		t.Fatalf("opened %+v", open)
	}
	expect("still there", c+"*")
	press(keyEscape)
	expect("all again", a+", "+bunny+", "+c+"*")
	press(keyShow)
	expect("not looked at", a+"*, "+bunny)
	press(keyDone)
	expect("done stays for now", a+"*, "+bunny)
	press(keyShow)
	expect("done", a+"*")
	press(keyDone, keyShow)
	expect("all", a+"*, "+bunny+", "+c)
	if open, _ := b.key(keyOpenTitle, 10, b.titles[1].Key); open == nil || open.Name != bunny || b.at != 1 {
		t.Errorf("a click opened %+v", open)
	}
	if open, _ := b.key(keyOpenTitle, 10, "gone"); open != nil {
		t.Errorf("a click on nothing opened %+v", open)
	}
	press(keyFolderKind + 0)
	press(keyFolderMain + 0)
	if f := b.folders[0]; f.Kind != titles.Generic || !f.Main {
		t.Errorf("the folder: %+v", f)
	}
	press(keyFolderDrop + 0)
	if len(b.folders) != 0 || len(b.titles) != 0 || b.selected().Key != "" {
		t.Errorf("the folder is still there: %+v", b.folders)
	}
	press(keyEnter, keyDone, keyNextRelease, keyEnd)
}
