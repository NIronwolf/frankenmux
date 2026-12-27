// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cleanup"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/titles"
)

func TestReadFiles(t *testing.T) {
	dir := t.TempDir()
	l := testLibrary(t, dir, "Amber Road (1999) 1080p BluRay-LANTERN.mkv", "Amber Road (1999) 720p WEB-DL-HOLLOW.mkv")
	if err := l.Put("", titles.Folder{Path: dir, Kind: titles.Movies}); err != nil {
		t.Fatal(err)
	}
	title := func(marked int) (f titles.Title) {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
			if v := l.View(); len(v.Titles) == 1 && len(v.Titles[0].Marked) == marked && v.Reading == 0 {
				return v.Titles[0]
			}
			if time.Now().After(end) {
				t.Fatal("not found")
			}
		}
	}
	known, reads := &sync.Map{}, 0
	f := title(0)
	rows := readFiles(context.Background(), l, f, known, nil)
	if len(rows) != 2 || rows[0].read || rows[0].markOff() != "" || rows[0].date != time.Now().Format(time.DateOnly) || rows[0].folder != dir {
		t.Fatalf("before they are read: %+v", rows)
	}
	if off := rows[0].moveOff(); off != "This group has no main folder." {
		t.Errorf("moving it: %q", off)
	}
	read := func(f titles.File) (media.Source, error) {
		if reads++; strings.Contains(f.Path, "HOLLOW") {
			return media.Source{}, errors.New("no")
		}
		return media.Source{}, nil
	}
	rows = readFiles(context.Background(), l, f, known, read)
	for _, r := range rows {
		if hollow := strings.Contains(r.Path, "HOLLOW"); r.read == hollow || r.broken != hollow {
			t.Errorf("read: %+v", r)
		}
	}
	if _, err := l.Mark(f.Versions[1]); err != nil {
		t.Fatal(err)
	}
	f = title(1)
	reads = 0
	rows = readFiles(context.Background(), l, f, known, read)
	for _, r := range rows {
		switch {
		case r.marked && r.markOff() != "":
			t.Errorf("the mark cannot be taken away: %q", r.markOff())
		case !r.marked && (!r.last || r.markOff() == ""):
			t.Errorf("the last version can be marked: %+v", r)
		}
	}
	if reads != 1 { // A mark changes nothing in a file.
		t.Errorf("read %d files again", reads)
	}
	if err := l.Put(dir, titles.Folder{Path: dir, Kind: titles.Movies, Main: true}); err != nil {
		t.Fatal(err)
	}
	if off := readFiles(context.Background(), l, title(1), known, nil)[0].moveOff(); !strings.Contains(off, "already") {
		t.Errorf("moving it to where it is: %q", off)
	}
}

func TestSidesFor(t *testing.T) {
	marked := "b" + cleanup.Suffix
	for _, c := range []struct {
		paths []string
		right string
		want  [2]int
		ok    bool
	}{
		{[]string{"a", marked, "c"}, "a", [2]int{2, 0}, true},
		{[]string{"a", marked, "c"}, marked, [2]int{0, 1}, true},
		{[]string{"a", marked}, "a", [2]int{1, 0}, true},
		{[]string{"a", marked}, "gone", [2]int{}, false},
		{[]string{"a"}, "a", [2]int{}, false},
	} {
		if got, ok := sidesFor(c.paths, c.right); got != c.want || ok != c.ok {
			t.Errorf("%v, %s: %v %v", c.paths, c.right, got, ok)
		}
	}
}

func TestAsideOf(t *testing.T) {
	facts := func(rate int64, tracks ...titles.Track) *titles.Facts {
		return &titles.Facts{VideoRate: rate, Seconds: 1000, Tracks: tracks}
	}
	sound := func(language string, channels int, rate int64) titles.Track {
		return titles.Track{Sound: true, Language: language, Channels: channels, Rate: rate}
	}
	files := []titles.File{
		{Path: "a", Number: 1, Size: 3e9, Facts: facts(8e6, sound("eng", 6, 8e5), titles.Track{Language: "eng"})},
		{Path: "b", Number: 2, Size: 2e9, Facts: facts(0, sound("fre", 2, 8e5), titles.Track{Language: "ger"})},
	}
	none := asideOf("k", files, make([]titles.Keep, 2), nil)
	if none.any() || none.text() != "Nothing chosen yet" {
		t.Errorf("nothing: %+v, %q", none, none.text())
	}
	kept := []titles.Keep{
		{Picture: true},
		{Sounds: []titles.Sound{{Index: 0}}, Subtitles: []titles.Subtitle{{Index: 0}, {File: "b.srt"}}},
	}
	got := asideOf("k", files, kept, func(i int, _ titles.Subtitle) string { return fmt.Sprint("e", "n") })
	want := filmFrame{picture: 1, sounds: []filmTrack{{2, "FR", 2}}, subtitles: []filmTrack{{number: 2, code: "DE"}, {number: 2, code: "EN"}}}
	if !reflect.DeepEqual(got.frame, want) {
		t.Errorf("%+v, want %+v", got.frame, want)
	}
	// The picture is 1 GB and the sound 100 MB.
	if got.text() != "Chosen so far, about 1.1 GB" {
		t.Errorf("%q", got.text())
	}
	files[1].Facts.Tracks[0].Rate = 0
	if s := asideOf("k", files, kept, func(int, titles.Subtitle) string { return "" }).text(); s != "Chosen so far" {
		t.Errorf("with a size that is not known: %q", s)
	}
}

func TestSourcesText(t *testing.T) {
	uhd := &titles.Facts{Width: 3840, Height: 1600, Range: "hdr10"}
	files := []titles.File{{Path: "Amber Road (1999) BluRay.mkv", Facts: uhd}, {Path: "Amber Road (1999) WEB-DL.mkv"}, {Path: "Amber Road (1999) 720p WEB-DL.mkv"}}
	if got := sourcesText(files); got != "UHD Blu-ray, WEB-DL" {
		t.Errorf("%q", got)
	}
	if got := versionFacts(files[0]); got != "Blu-ray, 3840x1600, HDR10" {
		t.Errorf("%q", got)
	}
}
