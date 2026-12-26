// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"errors"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/quicksync"
	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/titles"
)

func soundBoardOf(tracks ...trackID) soundBoard {
	b := newSoundBoard()
	for _, id := range tracks {
		b.add([]soundTrack{{id: id, name: "x"}})
	}
	return b
}

// What is kept comes back as it was, before the tracks are read. What was chosen meanwhile stays.
func TestKeepAndRestore(t *testing.T) {
	a0, b0, b1 := trackID{0, 0}, trackID{1, 0}, trackID{1, 1}
	b := soundBoardOf(a0, b0, b1)
	b.keep(b1)
	b.keep(a0)
	b.nudge[b1], b.nudge[b0] = -30, 5
	keeps := []titles.Keep{keepOf(0, 1, &b), keepOf(1, 1, &b)}
	if want := []titles.Keep{
		{Sounds: []titles.Sound{{Index: 0}}},
		{Picture: true, Sounds: []titles.Sound{{Index: 1, Nudge: -30, Default: true}}},
	}; !reflect.DeepEqual(keeps, want) {
		t.Fatalf("%+v, want %+v", keeps, want)
	}
	again := newSoundBoard()
	for i, k := range keeps {
		again.restore(i, k)
	}
	for i, k := range keeps {
		if got := keepOf(i, 1, &again); !reflect.DeepEqual(got, k) {
			t.Errorf("%d: %+v, want %+v", i, got, k)
		}
	}
	own := soundBoardOf(a0, b0, b1)
	own.makeFirst(b0)
	own.nudge[b1] = 7
	own.restore(1, keeps[1])
	if own.defaultTrack() != b0 || own.nudge[b1] != 7 || !slices.Contains(own.kept, b1) {
		t.Errorf("%+v", own)
	}
}

func TestSoundBoard(t *testing.T) {
	a0, a1, b0, c0 := trackID{0, 0}, trackID{0, 1}, trackID{1, 0}, trackID{2, 0}
	b := newSoundBoard()
	b.step(1) // Nothing to choose from yet.
	b.start(0)
	if b.now != noTrack {
		t.Fatal("a track without any")
	}
	b.add([]soundTrack{{id: c0}}) // Files are read in any order.
	b.add([]soundTrack{{id: a0}, {id: a1, flagged: true}})
	b.add([]soundTrack{{id: b0}})
	var order []trackID
	for _, x := range b.tracks {
		order = append(order, x.id)
	}
	if !slices.Equal(order, []trackID{a0, a1, b0, c0}) {
		t.Fatalf("order %v", order)
	}
	if b.start(0); b.now != a1 {
		t.Fatalf("starts with %v, want the default track", b.now)
	}
	if b.start(1); b.now != b0 {
		t.Fatalf("another release on the left starts with %v", b.now)
	}
	b.start(0)
	b.step(1)
	if b.now != b0 || b.last != a1 {
		t.Fatalf("Down: now %v, last %v", b.now, b.last)
	}
	b.start(2) // Chosen by now, so the picture's release does not matter.
	b.choose(b.last)
	b.choose(b.last)
	b.choose(b.now)
	if b.now != b0 || b.last != a1 {
		t.Fatalf("flipped twice: now %v, last %v", b.now, b.last)
	}
	b.step(1)
	b.step(1)
	if b.now != a0 {
		t.Fatalf("past the end: %v", b.now)
	}
	if b.step(-1); b.now != c0 {
		t.Fatalf("before the start: %v", b.now)
	}

	if b.defaultTrack() != noTrack {
		t.Fatal("a default with nothing kept")
	}
	b.keep(b0)
	b.keep(a0)
	if b.defaultTrack() != b0 {
		t.Fatalf("default %v, want the first one kept", b.defaultTrack())
	}
	b.makeFirst(c0)
	if b.defaultTrack() != c0 || !slices.Contains(b.kept, c0) {
		t.Fatalf("default %v, kept %v", b.defaultTrack(), b.kept)
	}
	b.keep(c0)
	if b.defaultTrack() != b0 || slices.Contains(b.kept, c0) {
		t.Fatalf("after letting the default go: %v, kept %v", b.defaultTrack(), b.kept)
	}
	b.keep(b0)
	b.keep(a0)
	if len(b.kept) != 0 || b.defaultTrack() != noTrack {
		t.Fatal("marks left over")
	}
}

// The tracks follow the list of releases, and what is selected and kept stays so.
func TestSoundOrder(t *testing.T) {
	b := soundBoardOf(trackID{0, 0}, trackID{0, 1}, trackID{1, 0})
	b.choose(trackID{0, 1})
	b.keep(trackID{1, 0})
	releases := []panelRow{{name: "one", weight: weight{rate: 1}}, {name: "two", weight: weight{rate: 2}}}
	numberRows(releases)
	b.arrange(releases)
	want := []trackRow{{release: "1  two", name: "x", kept: true, isFirst: true}, {release: "2  one", name: "x"}, {name: "x", now: true}}
	if rows := b.soundRows(releases, func(soundTrack) string { return "" }); !slices.Equal(rows, want) {
		t.Fatalf("got %+v\nwant %+v", rows, want)
	}
}

func TestSoundRows(t *testing.T) {
	b := soundBoardOf(trackID{0, 0}, trackID{0, 1}, trackID{1, 0})
	b.choose(trackID{0, 1})
	b.nudge[trackID{0, 1}] = -20
	b.keep(trackID{1, 0})
	rows := b.soundRows([]panelRow{{number: 1, name: "one"}, {number: 2, name: "two"}}, func(t soundTrack) string { return "note" })
	want := []trackRow{
		{release: "1  one", name: "x", note: "note"},
		{name: "x", note: "note", nudge: "20 ms earlier", now: true},
		{release: "2  two", name: "x", note: "note", kept: true, isFirst: true},
	}
	if !slices.Equal(rows, want) {
		t.Fatalf("got %+v\nwant %+v", rows, want)
	}
}

func TestNudgeStep(t *testing.T) {
	for _, c := range []struct{ key, shift, want int }{
		{keyEarlier, 0, -10}, {keyLater, 0, 10}, {keyEarlier, 1, -100}, {keyLater, 1, 100}, {keyEarlierFine, 0, -1}, {keyLaterFine, 0, 1},
	} {
		if got, ok := nudgeStep(c.key, c.shift); !ok || got != c.want {
			t.Errorf("key %d shift %d: %d", c.key, c.shift, got)
		}
	}
	if _, ok := nudgeStep(keyKeep, 0); ok {
		t.Error("G nudges")
	}
}

func TestLineupPlacing(t *testing.T) {
	m := timeline.TimeMap{Scale: 1, Segments: []timeline.Segment{{Shift: -20.5}, {From: 100, Shift: 3}}}
	for _, c := range []struct {
		name  string
		l     lineup
		at    float64
		nudge int
		delay float64
		heard bool
	}{
		{"same file", sameFile, 50, 0, 0, true},
		{"nudged later", sameFile, 50, 15, .015, true},
		{"the track is earlier in its file", lineup{known: true, m: m}, 99, 0, 20.5, true},
		{"after the change", lineup{known: true, m: m}, 100, -100, -3.1, true},
		{"not known", lineup{}, 50, 0, 0, false},
		{"another speed", lineup{known: true, m: timeline.TimeMap{Scale: 24 / 25., Segments: m.Segments}}, 50, 0, 0, false},
	} {
		if d, heard := c.l.placing(c.at, c.nudge); math.Abs(d-c.delay) > 1e-9 || heard != c.heard {
			t.Errorf("%s: %v %v", c.name, d, heard)
		}
	}
}

func TestTrackNote(t *testing.T) {
	known := sameFile
	fast := lineup{known: true, m: timeline.TimeMap{Scale: 25 / 24., Segments: []timeline.Segment{{}}}}
	for _, c := range []struct {
		name    string
		t       soundTrack
		l       lineup
		percent int
		gap     bool
		want    string
	}{
		{"fine", soundTrack{}, known, -1, false, ""},
		{"broken", soundTrack{broken: "Cannot"}, known, -1, false, "Cannot"},
		{"speed", soundTrack{}, fast, -1, true, "re-encoding"},
		{"gap", soundTrack{}, known, -1, true, "nothing at this moment"},
		{"waiting", soundTrack{}, lineup{}, -1, true, "Not lined up yet"},
		{"searching", soundTrack{}, lineup{failed: "before"}, 40, true, "Not lined up yet: 40%"},
		{"failed", soundTrack{}, lineup{failed: searchFailedText(quicksync.ErrNoMatch)}, -1, true, "do not look like the same video"},
		{"unreadable", soundTrack{}, lineup{failed: searchFailedText(errors.New("x"))}, -1, true, "could not be read"},
	} {
		got := trackNote(c.t, c.l, c.percent, c.gap)
		if c.want == "" && got != "" || !strings.Contains(got, c.want) {
			t.Errorf("%s: %q", c.name, got)
		}
	}
}

func TestSoundTracks(t *testing.T) {
	audio := func(codec, profile, lang, title, layout string, channels int, bits int64, first bool) media.AudioStream {
		a := media.AudioStream{ChannelLayout: media.Some(layout), Channels: media.Some(channels), BitRate: media.Fact[int64]{Value: bits}, Default: media.Fact[bool]{Value: first}}
		a.Codec, a.Profile, a.Language, a.Title = media.Some(codec), media.Some(profile), media.Some(lang), media.Some(title)
		return a
	}
	s := media.Source{Audio: []media.AudioStream{
		audio("dts", "DTS-HD MA", "eng", "", "5.1(side)", 6, 0, true),
		audio("ac3", "", "fre", " Stereo mix ", "stereo", 2, 192000, false),
		audio("pcm_s24le", "", "und", "", "", 8, 0, false),
		{},
	}}
	got := soundTracks(2, s)
	for i, want := range []soundTrack{
		{id: trackID{2, 0}, name: "English", facts: "DTS-HD MA, 5.1", flagged: true},
		{id: trackID{2, 1}, name: "French - Stereo mix", facts: "AC-3, Stereo, 192 kb/s"},
		{id: trackID{2, 2}, name: "Language not given", facts: "PCM, 8 channels"},
		{id: trackID{2, 3}, name: "Language not given", broken: "Cannot be played: its format is not known."},
	} {
		if got[i] != want {
			t.Errorf("got %+v\nwant %+v", got[i], want)
		}
	}
}
