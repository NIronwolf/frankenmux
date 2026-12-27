// SPDX-License-Identifier: GPL-3.0-or-later

package titles

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cleanup"
)

func TestReason(t *testing.T) {
	sound := []Sound{{Index: 1}}
	for want, k := range map[string]Keep{
		"":                               {},
		"Its picture is kept for":        {Picture: true},
		"Its sound is kept for":          {Sounds: sound},
		"Its picture and sound are kept": {Picture: true, Sounds: sound},
		"Its subtitles are kept":         {Subtitles: []Subtitle{{}}},
		"Its picture, sound and subtitles are kept": {Picture: true, Sounds: sound, Subtitles: []Subtitle{{}}},
	} {
		if got := k.Reason(); !strings.HasPrefix(got, want) || want == "" && got != "" {
			t.Errorf("%+v: %q", k, got)
		}
	}
}

// All folders are temporary ones, those of the program too (reader.options).
func TestKept(t *testing.T) {
	state, lib, recycle := t.TempDir(), t.TempDir(), t.TempDir()
	a := put(t, recycle, "Amber.Road.1999.1080p.mkv", "the large one")
	b := put(t, recycle, "Amber.Road.1999.720p.mkv", "smaller")
	c := put(t, recycle, "Amber.Road.1999.480p.mkv", "tiny")
	outside := put(t, t.TempDir(), "Amber.Road.1999.mkv", "elsewhere")
	var r reader
	l := Open(r.options(state))
	defer func() { l.Close() }()
	l.Start()
	for _, f := range []Folder{{Path: lib, Kind: Movies, Main: true}, {Path: recycle, Kind: Movies}} {
		if err := l.Put("", f); err != nil {
			t.Fatal(err)
		}
	}
	settled(t, l)
	file := func(p string) File {
		t.Helper()
		places := l.Places([]string{p})
		if places[0].File.Path == "" {
			t.Fatalf("%s is not in the list", p)
		}
		return places[0].File
	}
	refused := func(p, why string) {
		t.Helper()
		if _, err := l.Mark(file(p)); err == nil || !strings.HasPrefix(err.Error(), why) {
			t.Errorf("%s: %v, want %q", filepath.Base(p), err, why)
		}
		if _, err := os.Lstat(p); err != nil {
			t.Error(err)
		}
	}
	picture := Keep{Picture: true}
	sound := Keep{Sounds: []Sound{{Index: 0}, {Index: 2, Nudge: -30, Default: true}}}
	is := func(want ...Keep) {
		t.Helper()
		if got := l.Kept([]string{a, b, c, outside}); !reflect.DeepEqual(got, append(want, Keep{})) {
			t.Errorf("kept %+v, want %+v", got, want)
		}
		if got := l.Chosen([]File{file(a), file(b), file(c)}); !reflect.DeepEqual(got, want) {
			t.Errorf("chosen %+v, want %+v", got, want)
		}
	}

	l.SetKept(map[string]Keep{a: picture, b: sound, c: {}, outside: picture})
	is(picture, sound, Keep{})
	refused(a, "Its picture is kept")
	refused(b, "Its sound is kept")

	// What was said about the title otherwise does not touch it, and a new start has it.
	l.Seen(l.View().Titles[0].Key)
	l.Close()
	l = Open(r.options(state))
	l.Start()
	settled(t, l)
	is(picture, sound, Keep{})
	refused(b, "Its sound is kept")

	// Another window: what it saves counts here.
	other := Open(r.options(state))
	other.SetKept(map[string]Keep{c: picture})
	other.Close()
	is(Keep{}, sound, picture)
	refused(c, "Its picture is kept")

	// Taken back, it can be marked. Kept after that by a window that does not know, it is not deleted.
	l.SetKept(map[string]Keep{c: {}})
	marked, err := l.Mark(file(c))
	if err != nil {
		t.Fatal(err)
	}
	l.SetKept(map[string]Keep{marked.Path: picture})
	if d := l.Delete(context.Background(), l.View().Marked); len(d) != 1 || d[0].Err == nil || !strings.HasPrefix(d[0].Err.Error(), "Its picture is kept") {
		t.Errorf("%+v", d)
	}
	l.SetKept(map[string]Keep{marked.Path: {}})
	if _, err := l.Unmark(marked); err != nil {
		t.Fatal(err)
	}

	// The choice goes along with a move, by copying and by renaming.
	l.clean.Rename = cleanup.Apart
	l.Move(file(b))
	m := ended(t, l, 1)
	if m.Err != nil || !cleanup.IsMarked(m.Original.Path) {
		t.Fatalf("%+v", m)
	}
	b = m.File.Path
	is(Keep{}, sound, Keep{})
	refused(b, "Its sound is kept")
	l.clean.Rename = nil
	l.SetKept(map[string]Keep{a: picture})
	l.Move(file(a))
	if m = ended(t, l, 2); m.Err != nil {
		t.Fatal(m.Err)
	}
	a = m.File.Path
	is(picture, sound, Keep{})
	refused(a, "Its picture is kept")
	if d := l.Delete(context.Background(), l.View().Marked); len(d) != 1 || d[0].Err != nil {
		t.Errorf("the original of the copy: %+v", d)
	}

	// Another program gives it another name: still kept, until that is taken back.
	l.Close()
	renamed := filepath.Join(filepath.Dir(b), "Amber Road (1999) [720p].mkv")
	if err := os.Rename(b, renamed); err != nil {
		t.Fatal(err)
	}
	b = renamed
	l = Open(r.options(state))
	l.Start()
	settled(t, l)
	is(picture, sound, Keep{})
	refused(b, "Its sound is kept")
	l.SetKept(map[string]Keep{b: {}})
	is(picture, Keep{}, Keep{})

	// Subtitles, and what was said about a track, which alone keeps nothing. There is one
	// default subtitle track.
	english, said := Subtitle{Index: 1, File: "x.en.srt", Default: true}, Keep{Commentary: map[int]bool{2: true}}
	l.SetKept(map[string]Keep{b: {Subtitles: []Subtitle{english}}, c: said})
	is(picture, Keep{Subtitles: []Subtitle{english}}, said)
	refused(b, "Its subtitles are kept")
	l.SetKept(map[string]Keep{c: {Subtitles: []Subtitle{{Default: true}}}})
	english.Default = false
	is(picture, Keep{Subtitles: []Subtitle{english}}, Keep{Subtitles: []Subtitle{{Default: true}}})
	l.SetKept(map[string]Keep{b: sound, c: {}})

	// Changed or gone: not kept any more.
	if err := os.Chtimes(a, time.Time{}, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	l.Close()
	l = Open(r.options(state))
	l.Start()
	settled(t, l)
	is(Keep{}, sound, Keep{})
	if _, err := l.Mark(file(a)); err != nil {
		t.Error(err)
	}

	// If it cannot be told what is kept, nothing is marked.
	if err := os.WriteFile(l.marksPath(), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	refused(c, "It cannot be read which versions are kept")
}

func TestSame(t *testing.T) {
	k := Keep{Sounds: []Sound{{Index: 1, Default: true}, {Index: 0}}, Subtitles: []Subtitle{{File: "x"}, {Index: 2}}, Commentary: map[int]bool{0: false}}
	o := Keep{Sounds: []Sound{{Index: 0}, {Index: 1, Default: true}}, Subtitles: []Subtitle{{Index: 2}, {File: "x"}}, Commentary: map[int]bool{0: false, 5: true}}
	if !k.Same(o) || !o.Same(k) || !(Keep{}).Same(Keep{Sounds: []Sound{}}) {
		t.Error("the order or a track that is not kept counts")
	}
	for i, change := range []func(*Keep){
		func(k *Keep) { k.Picture = true }, func(k *Keep) { k.Sounds[0].Nudge = 1 }, func(k *Keep) { k.Subtitles = nil },
		func(k *Keep) { k.Commentary[0] = true }, func(k *Keep) { k.Commentary[1] = true },
	} {
		c := o.clone()
		if change(&c); k.Same(c) || c.Same(k) {
			t.Errorf("change %d was not seen", i)
		}
	}
}
