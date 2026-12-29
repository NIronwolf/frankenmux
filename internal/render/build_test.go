// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/building"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cleanup"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/merge"
	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/titles"
)

func TestChosenParts(t *testing.T) {
	a0, a1, b0, c0 := trackID{0, 0}, trackID{0, 1}, trackID{1, 0}, trackID{2, 0}
	board, subs := soundBoardOf(a0, a1, b0, c0), newSubtitleBoard()
	for _, id := range []trackID{b0, a1, c0, a0} { // The first one is the default.
		board.keep(id)
	}
	board.nudge[b0] = -30
	board.changeCommentary(a1)
	releases := []string{"a.mkv", "b.mkv", "c.mkv"}
	rows := make([]panelRow, 3)
	for i := range rows {
		rows[i] = panelRow{number: i + 1, facts: "1920x1080\nmore"}
	}
	lines := map[int]lineup{1: {known: true, m: timeline.TimeMap{Scale: 1, Segments: []timeline.Segment{{Shift: 3}}}}}
	percent := -1
	line := func(r int) (lineup, int) { return lines[r], percent }
	out := map[partID]bool{}
	parts := func() buildChoice { return chosenParts(releases, rows, 0, &board, &subs, out, line) }
	kinds := func(c buildChoice) (s string) {
		for _, p := range c.parts {
			s += string(p.kind[0]) + string(rune('0'+p.number))
			if p.first {
				s += "*"
			}
		}
		return
	}

	// Nothing is planned while a version is not lined up.
	percent = 40
	c := parts()
	if kinds(c) != "P1S2*S1S3C1" || c.need != 2 || !strings.HasPrefix(c.wait, "Version 3 is being lined up") || !strings.Contains(c.parts[3].note, "40%") {
		t.Errorf("%s, %+v", kinds(c), c)
	}
	if want := (merge.Track{File: "b.mkv", Sync: lines[1].m, Nudge: -30, Default: true}); !reflect.DeepEqual(c.job.Sound[0], want) {
		t.Errorf("%+v, want %+v", c.job.Sound[0], want)
	}
	if want := map[string]titles.Keep{"a.mkv": keepOf(0, 0, &board, &subs), "b.mkv": {Sounds: []titles.Sound{{Nudge: -30, Default: true}}}, "c.mkv": {Sounds: []titles.Sound{{}}}}; !reflect.DeepEqual(c.kept, want) {
		t.Errorf("kept: %+v, want %+v", c.kept, want)
	}

	// It could not be: that is said on the track, and it can be left out.
	lines[2] = lineup{failed: "No match."}
	if c = parts(); c.wait != "" || c.need != -1 || c.parts[3].no != "No match." || len(c.job.Sound) != 2 {
		t.Errorf("%+v", c)
	}
	out[partID{false, c0}] = true
	if c = parts(); c.parts[3].no != "" || !c.parts[3].out || len(c.job.Sound) != 2 || len(c.kept) != 3 {
		t.Errorf("%+v", c)
	}
	// Without the default the next one is it.
	out[partID{false, b0}] = true
	if c = parts(); len(c.job.Sound) != 1 || !c.job.Sound[0].Default || c.job.Sound[0].File != "a.mkv" || c.job.Commentary[0].Default {
		t.Errorf("%+v", c.job)
	}
	rows[1].marked = true
	if c = parts(); !strings.Contains(c.wait, "marked for deletion") {
		t.Errorf("%q", c.wait)
	}
}

// Sound must be in the file if a version has some, and the form offers the one that is heard.
func TestMissingParts(t *testing.T) {
	a0, a1, b0 := trackID{0, 0}, trackID{0, 1}, trackID{1, 0}
	board, subs := soundBoardOf(a0, a1, b0), newSubtitleBoard()
	board.changeCommentary(a1)
	rows := []panelRow{{number: 1, facts: "x"}, {number: 2, facts: "x"}}
	out := map[partID]bool{}
	parts := func() buildChoice {
		return chosenParts([]string{"a.mkv", "b.mkv"}, rows, 0, &board, &subs, out, func(int) (lineup, int) { return sameFile, -1 })
	}
	check := func(what string, noSound bool, playing trackID) {
		t.Helper()
		if c := parts(); (c.noSound != "") != noSound || c.playing != playing || (c.playingName != "") != (playing != noTrack) {
			t.Errorf("%s: %+v", what, c)
		}
	}
	check("nothing is heard", true, noTrack)
	board.choose(b0)
	check("nothing is kept", true, b0)
	board.keep(a1)
	if c := parts(); !strings.Contains(c.noSound, "besides the commentary") {
		t.Errorf("%q", c.noSound)
	}
	board.choose(a1)
	check("the commentary is heard", true, noTrack)
	board.keep(a0)
	check("kept", false, noTrack)
	out[partID{false, a0}] = true
	board.choose(a0)
	check("left out", true, noTrack)

	if parts().noSubtitles != "" {
		t.Error("no version has subtitles")
	}
	subs.add([]soundTrack{{id: b0}})
	if parts().noSubtitles == "" {
		t.Error("a version has subtitles")
	}
	subs.keep(b0)
	if parts().noSubtitles != "" {
		t.Error("there are subtitles in it")
	}

	// Without any sound track there is nothing to say, once all files are read.
	board = newSoundBoard()
	if c := parts(); c.noSound != "" || c.wait != "" {
		t.Errorf("silent: %+v", c)
	}
	rows[1].facts = ""
	if c := parts(); c.wait == "" {
		t.Error("the other version may have sound")
	}
}

// Sound without subtitles in its language is said, if a version has them.
func TestLanguageGap(t *testing.T) {
	board, subs := newSoundBoard(), newSubtitleBoard()
	board.add([]soundTrack{{id: trackID{0, 0}, code: "EN"}, {id: trackID{0, 1}, code: "DE", commentary: true}, {id: trackID{1, 0}, code: "FR"}})
	subs.add([]soundTrack{{id: trackID{0, 0}, code: "EN"}, {id: trackID{0, 1}, code: "DE"}, {id: trackID{0, 2}, code: "FR"}, {id: trackID{1, 0}, code: "FR"}, {id: trackID{2, 0}, code: "FR"}})
	rows := []panelRow{{number: 3, facts: "x"}, {number: 1, facts: "x"}, {number: 2, facts: "x"}}
	out := map[partID]bool{}
	check := func(what, want string) {
		t.Helper()
		if c := chosenParts([]string{"a", "b", "c"}, rows, 0, &board, &subs, out, func(int) (lineup, int) { return sameFile, -1 }); c.noSubtitles != want {
			t.Errorf("%s: %q, want %q", what, c.noSubtitles, want)
		}
	}
	for _, id := range []trackID{{0, 0}, {0, 1}, {1, 0}} {
		board.keep(id)
	}
	check("none", "No subtitles are kept, but there are some.")
	subs.keep(trackID{0, 0})
	check("no French ones", "French sound, but no French subtitles. Versions 1, 2 and 3 have them.")
	subs.keep(trackID{2, 0})
	check("a commentary needs none", "")
	out[partID{true, trackID{0, 0}}] = true
	check("left out", "English sound, but no English subtitles. Version 3 has them.")
	out[partID{false, trackID{0, 0}}] = true
	check("the sound too", "")
}

// The name does not wait for the sync.
func TestNaming(t *testing.T) {
	a0, b0, c0 := trackID{0, 0}, trackID{1, 0}, trackID{2, 0}
	board, subs := soundBoardOf(a0, b0, c0), newSubtitleBoard()
	for _, id := range []trackID{a0, b0, c0} {
		board.keep(id)
	}
	rows := []panelRow{{number: 1, facts: "x"}, {number: 2, facts: "x"}, {number: 3, facts: "x"}}
	c := chosenParts([]string{"a", "b", "c"}, rows, 0, &board, &subs, nil, func(r int) (lineup, int) {
		if r == 2 {
			return lineup{failed: "No match."}, -1
		}
		return lineup{}, 10
	})
	if c.wait == "" || len(c.job.Sound) != 1 || len(c.naming.Sound) != 2 || c.naming.Sound[1].File != "b" {
		t.Errorf("%q, %+v, %+v", c.wait, c.job, c.naming)
	}
}

// The most important thing is said, with what helps against it, and the others are counted.
func TestSays(t *testing.T) {
	f := buildForm{}
	check := func(what string, kind sayKind, text string, key, more int) {
		t.Helper()
		if s := f.says(); s.kind != kind || s.text != text || s.button.key != key || len(s.more) != more {
			t.Errorf("%s: %+v", what, s)
		}
	}
	check("all is well", sayFine, nothingMissing, 0, 0)
	f.warnings, f.space = []string{"A warning."}, []string{"Little room."}
	check("warnings", sayNote, "Little room.", 0, 1)
	f.noSubtitles = "No subtitles."
	check("no subtitles", sayNote, "No subtitles.", keyBuildSubs, 2)
	f.state = "It waits."
	check("waiting", sayWait, "It waits.", 0, 3)
	f.nameNo = "No name."
	check("no name", sayStop, "No name.", 0, 3)
	f.noSound = "No sound."
	check("no sound", sayStop, "No sound.", 0, 4)
	f.playing = "English"
	check("no sound, but one is heard", sayStop, "No sound.", keyBuildPlaying, 4)
	f.stagingNo = "No folder."
	check("no staging folder", sayStop, "No folder.", keyBuildStaging, 5)
}

func TestLeftText(t *testing.T) {
	for _, c := range []struct {
		done float64
		left time.Duration
		want string
	}{{.1, 0, "Working out the time left"}, {.5, 25 * time.Second, "About 25 s left"}, {.5, 3 * time.Minute, "About 3 min left"}, {.1, 125 * time.Minute, "About 2 h 5 min left"}, {.99, 0, "Almost done"}} {
		if got := leftText(c.done, c.left); got != c.want {
			t.Errorf("%v at %v: %q, want %q", c.left, c.done, got, c.want)
		}
	}
}

func TestShownFirst(t *testing.T) {
	b := func(states ...building.State) (out []building.Build) {
		for i, s := range states {
			out = append(out, building.Build{ID: i + 1, State: s})
		}
		return out
	}
	for want, builds := range [][]building.Build{nil, b(building.Building, building.Waiting), b(building.Done, building.Failed), b(building.Done, building.Failed, building.Checking, building.Waiting)} {
		if got := shownFirst(builds); got != want {
			t.Errorf("%+v: %d", builds, got)
		}
	}
}

func TestSignOf(t *testing.T) {
	b := func(id int, s building.State, percent int) building.Build {
		return building.Build{ID: id, Title: "T" + string(rune('0'+id)), State: s, Percent: percent}
	}
	for _, c := range []struct {
		builds []building.Build
		want   buildSign
	}{
		{nil, buildSign{percent: -1}},
		{[]building.Build{b(1, building.Building, 5)}, buildSign{text: "Building 5%", title: "T1", percent: 5}},
		{[]building.Build{b(1, building.Failed, 0), b(2, building.Placing, 7), b(3, building.Waiting, 0)}, buildSign{text: "Moving 7% (1 more waiting)", title: "T2", percent: 7}},
		{[]building.Build{b(1, building.Done, 0), b(2, building.Failed, 0)}, buildSign{text: "Not built", title: "T2", percent: -1, bad: true}},
	} {
		if got := signOf(c.builds, &titles.View{}); got != c.want {
			t.Errorf("%+v, want %+v", got, c.want)
		}
	}
	// Built: a click leads to the clean-up as long as there is something to clean up.
	done := []building.Build{{ID: 1, Title: "T", Folder: "d", Name: "t.mkv", State: building.Done}}
	if got, want := signOf(done, &titles.View{}), (buildSign{text: "Built", title: "T", percent: -1}); got != want {
		t.Errorf("%+v, want %+v", got, want)
	}
	v := &titles.View{Titles: []titles.Title{{Versions: []titles.File{{Path: filepath.Join("d", "t.mkv")}, {Path: "a"}}}}}
	if got, want := signOf(done, v), (buildSign{text: "Built. Click to clean up", title: "T", percent: -1, clean: true}); got != want {
		t.Errorf("%+v, want %+v", got, want)
	}
}

// Clicks on the buttons that mark: twice, and with a file that cannot be marked.
func TestMarkRun(t *testing.T) {
	f := func(p string) toMark { return toMark{File: titles.File{Path: p}, final: "new"} }
	there := map[string]bool{"a": true, "b": true, "c": true, "d": true}
	is := func(p string) bool { return there[p] }
	var m markRun
	next := func(want string) {
		t.Helper()
		if got, ok := m.next(is); got.Path != want || ok != (want != "") {
			t.Fatalf("next is %q, want %q", got.Path, want)
		}
	}
	next("")
	m.add(f("a"), f("b"), f("c"))
	next("a")
	next("") // One at a time.
	m.add(f("a"), f("b"), f("c"))
	m.ended("a", errors.New("No"))
	if !reflect.DeepEqual(m.not, []string{"Not marked: a. No."}) || !m.busy() {
		t.Errorf("%+v", m)
	}
	next("b")
	delete(there, "b")
	there["b"+cleanup.Suffix] = true
	m.ended("b", nil)
	m.add(f("b")) // The list did not show the mark yet.
	next("c")
	m.ended("c", nil)
	next("")
	if m.busy() || len(m.not) != 1 {
		t.Errorf("at the end: %+v", m)
	}
	if m.add(f("d")); len(m.not) != 0 {
		t.Errorf("another click: %q", m.not)
	}

	// The number of the button is another one as soon as its files are.
	b := building.Build{ID: 1}
	one := []original{{File: titles.File{Path: "a", Size: 5}}, {File: titles.File{Path: "b", Size: 7}, marked: true}}
	if n, size := countOriginals(one, false); n != 1 || size != 5 {
		t.Errorf("not marked: %d, %d", n, size)
	}
	was := allOf(b, one)
	if allOf(b, append(one, original{File: titles.File{Path: "c"}})) == was || allOf(building.Build{ID: 2}, one) == was {
		t.Error("the same button for other files")
	}
	one[0].Size++
	if allOf(b, one) == was {
		t.Error("the same button for a file that has changed")
	}
}

// The main library is in the list twice, by its path and by a link: the new file is not one of
// its own other versions, and cannot be marked by its other path.
func TestMarkBesideItself(t *testing.T) {
	library, other := t.TempDir(), t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(library, link); err != nil {
		t.Skip("no links here: ", err)
	}
	const name = "Amber Road (1999) new.mkv"
	l := testLibrary(t, other, "Amber Road (1999) 720p.mkv", "Amber Road (1999) 1080p.mkv")
	if err := os.WriteFile(filepath.Join(library, name), []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, f := range []titles.Folder{{Path: library, Kind: titles.Movies, Main: true}, {Path: link, Kind: titles.Movies}, {Path: other, Kind: titles.Movies}} {
		if err := l.Put("", f); err != nil {
			t.Fatal(err)
		}
	}
	for end := time.Now().Add(10 * time.Second); len(l.View().Titles) != 1 || len(l.View().Titles[0].Versions) != 4; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("the new file is not there twice: %+v", l.View().Titles)
		}
	}
	b := building.Build{ID: 1, State: building.Done, Folder: library, Name: name}
	places := l.Places([]string{filepath.Join(link, name)})
	if _, err := markBeside(l, toMark{File: places[0].File, final: b.Path()}); err == nil || !strings.Contains(err.Error(), "the new file itself") {
		t.Errorf("the new file by its other path: %v", err)
	}
	list, listed := originalsOf(l, b, func(string) int { return 0 })
	if len(list) != 2 || !listed {
		t.Fatalf("the others: %+v", list)
	}
	for _, f := range list {
		if _, err := markBeside(l, toMark{File: f.File, final: b.Path()}); err != nil {
			t.Errorf("%s: %v", f.Path, err)
		}
		if _, err := os.Lstat(f.Path + cleanup.Suffix); err != nil {
			t.Error(err)
		}
	}
	if _, err := os.Lstat(b.Path()); err != nil {
		t.Errorf("the new file: %v", err)
	}
}

// Nothing is marked in favor of a new file that is gone.
func TestMarkBeside(t *testing.T) {
	dir := t.TempDir()
	l := testLibrary(t, dir, "Amber Road (1999) 720p.mkv", "Amber Road (1999) 1080p.mkv", "Amber Road (1999) new.mkv")
	if err := l.Put("", titles.Folder{Path: dir, Kind: titles.Movies}); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(10 * time.Second); len(l.View().Titles) != 1 || len(l.View().Titles[0].Versions) != 3; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("no title")
		}
	}
	final, other := filepath.Join(dir, "Amber Road (1999) new.mkv"), filepath.Join(dir, "Amber Road (1999) 720p.mkv")
	places := l.Places([]string{other})
	if err := os.Rename(final, final+".away"); err != nil {
		t.Fatal(err)
	}
	if _, err := markBeside(l, toMark{File: places[0].File, final: final}); err == nil {
		t.Error("marked without the new file")
	}
	if err := os.Rename(final+".away", final); err != nil {
		t.Fatal(err)
	}
	if _, err := markBeside(l, toMark{File: places[0].File, final: final}); err != nil {
		t.Error(err)
	}
}

// What the form says about a plan, without a disk.
func TestBuildDeskShows(t *testing.T) {
	var jobs sync.WaitGroup
	d := newBuildDesk(context.Background(), &jobs, nil, nil, nil)
	d.open("T")
	d.plan = &merge.Plan{Name: "T.mkv", Size: 5e9, Warnings: []string{"A warning"}, Tracks: []merge.Planned{{Format: "x265"}, {Format: "DTS", Refused: "No."}}}
	d.form.name = "T.mkv"
	d.places = placeAnswer{folder: "/f", stagingFree: 1e9, folderFree: 9e9, knowStaging: true, knowFree: true}
	parts := func() buildChoice {
		return buildChoice{parts: []buildPart{{}, {out: true, id: partID{true, trackID{1, 1}}}, {id: partID{false, trackID{1, 0}}}}}
	}
	d.show(parts())
	f := d.form
	if f.ready || f.parts[2].no != "No." || f.parts[2].format != "DTS" || f.parts[1].no != "" || f.problem == "" || len(f.space) != 1 || len(f.warnings) != 1 {
		t.Errorf("refused: %+v", f)
	}
	d.plan.Tracks[1].Refused = ""
	if d.show(parts()); !d.form.ready { // Too little room is only said: the build itself looks again.
		t.Errorf("ready: %+v", d.form)
	}
	d.places.taken, d.places.name = true, "T.mkv"
	if d.show(parts()); d.form.ready || !strings.Contains(d.form.nameNo, "already") {
		t.Errorf("taken: %+v", d.form)
	}
	d.editName("U.mkv")
	if d.form.ready {
		t.Error("ready with a name that was not looked at yet")
	}
	if d.show(parts()); d.form.nameNo != "" || !d.form.ready {
		t.Errorf("another name: %+v", d.form)
	}
	c := parts()
	c.noSound, c.noSubtitles = "No sound.", "No subtitles."
	if d.show(c); d.form.ready || d.form.noSound == "" {
		t.Errorf("without sound: %+v", d.form)
	}
	c.noSound = ""
	if d.show(c); !d.form.ready || d.form.noSubtitles == "" {
		t.Errorf("without subtitles: %+v", d.form)
	}
	c.wait = "It waits."
	if d.show(c); d.form.ready || d.form.state != "It waits." {
		t.Errorf("waiting: %+v", d.form)
	}
}

// A click on Leave out means its track, also if the list has another order by then.
func TestLeaveOut(t *testing.T) {
	var jobs sync.WaitGroup
	d := newBuildDesk(context.Background(), &jobs, nil, nil, nil)
	d.open("T")
	a, b := partID{false, trackID{0, 0}}, partID{true, trackID{0, 0}}
	d.show(buildChoice{parts: []buildPart{{id: partID{trackID: noTrack}}, {id: a}, {id: b}}})
	picture, key := d.form.parts[0].key, d.form.parts[1].key
	d.show(buildChoice{parts: []buildPart{{id: partID{trackID: noTrack}}, {id: b}, {id: a}}})
	d.leaveOut(picture)
	d.leaveOut(key)
	if want := (map[partID]bool{a: true}); !reflect.DeepEqual(d.out, want) || d.form.parts[2].key != key {
		t.Errorf("left out: %v, want %v", d.out, want)
	}
	d.leaveOut(key)
	if d.out[a] {
		t.Error("it was not put back")
	}
}

// A sync at zero is one like any other, on both sides.
func TestSyncAtZero(t *testing.T) {
	if (syncRelation{}).synced() || !(syncRelation{set: true}).synced() || !(syncRelation{alignment: &timeline.FrameAlignment{}}).synced() {
		t.Error("synced")
	}
	if (syncRelation{}).swapped(0).synced() || !(syncRelation{set: true}).swapped(0).synced() || !(syncRelation{offsetB: 1, set: true}).swapped(0).synced() {
		t.Error("swapped")
	}
}

func TestCanWrite(t *testing.T) {
	dir := t.TempDir()
	if err := canWrite(dir); err != nil {
		t.Error(err)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".*")); len(left) != 0 {
		t.Errorf("left behind: %q", left)
	}
	if err := canWrite(filepath.Join(dir, "no")); err == nil {
		t.Error("a folder that is not there")
	}
	if baseName("/x/a.mkv"+cleanup.Suffix) != "a.mkv" {
		t.Error("the mark is in the name")
	}
}
