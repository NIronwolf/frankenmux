// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"context"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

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
		if got := signOf(c.builds); got != c.want {
			t.Errorf("%+v, want %+v", got, c.want)
		}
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
