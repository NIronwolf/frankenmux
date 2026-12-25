// SPDX-License-Identifier: GPL-3.0-or-later

package render

import (
	"context"
	"math"
	"reflect"
	"strings"
	"testing"

	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
)

func TestManualSteps(t *testing.T) {
	want := map[int][2]int{'A': {0, 1}, 'D': {0, 0}, 'J': {1, 1}, 'L': {1, 0}}
	for key := range 400 {
		side, back, ok := manualStep(key)
		w, step := want[key]
		if ok != step || step && (side != w[0] || back != (w[1] == 1)) {
			t.Errorf("key %d: side %d back %t ok %t", key, side, back, ok)
		}
	}
	// Each button stands on the side it steps.
	for side, buttons := range barSides {
		for i, b := range buttons {
			if s, back, ok := manualStep(b.key); !ok || s != side || back != (i == 0) {
				t.Errorf("button %q on side %d steps side %d, back %t", b.shortcut, side, s, back)
			}
		}
	}
}

func TestRelationTimeMap(t *testing.T) {
	stepped := timeline.TimeMap{Scale: 1, Segments: []timeline.Segment{{From: 0, Shift: 3}, {From: 60, Shift: 1.5}}}
	for _, c := range []struct {
		name string
		r    syncRelation
		a, b float64
	}{
		{"timestamp", syncRelation{offsetB: -2}, 10, 12.5}, // A's own offset is 0.5.
		{"one cadence", syncRelation{alignment: &timeline.FrameAlignment{FPS: 24, Anchors: [2]float64{4, 7}}}, 10, 13},
		{"two cadences", syncRelation{alignment: &timeline.FrameAlignment{Cadences: [2]float64{24, 25}, Anchors: [2]float64{5, 1}}}, 30, 25},
		{"whole film, before the change", syncRelation{alignment: &timeline.FrameAlignment{Kind: timeline.WholeFilm, Map: &stepped}}, 10, 13},
		{"whole film, after it", syncRelation{alignment: &timeline.FrameAlignment{Kind: timeline.WholeFilm, Map: &stepped}}, 70, 71.5},
	} {
		if got, ok := c.r.timeMap(.5).At(c.a); !ok || math.Abs(got-c.b) > 1e-9 {
			t.Errorf("%s: %g goes to %g (%t), want %g", c.name, c.a, got, ok, c.b)
		}
	}
}

func TestNotBeforeFirst(t *testing.T) {
	late := timeline.Source{Frames: timeline.Timeline{{Start: .042, End: .083}, {Start: .083, End: .125}}}
	for _, c := range []struct {
		s       timeline.Source
		p, want float64
	}{{late, 0, .042}, {late, .042, .042}, {late, .083, .083}, {timeline.Source{}, 0, 0}} {
		if got := notBeforeFirst(c.s, c.p); got != c.want {
			t.Errorf("shown at %g: %g, want %g", c.p, got, c.want)
		}
	}
}

func TestMovedText(t *testing.T) {
	for _, c := range []struct {
		seconds, fps float64
		want         string
	}{
		{0, 24, "Not moved"},
		{.0005, 24, "Not moved"}, // Rounded timestamps.
		{math.NaN(), 24, "Not moved"},
		{1. / 24, 24, "B 1 picture later (0.042 s)"},
		{-.125, 24, "B 3 pictures earlier (0.125 s)"},
		{1, 25, "B 25 pictures later (1.000 s)"},
	} {
		if got := movedText(c.seconds, c.fps); got != c.want {
			t.Errorf("%g s: got %q, want %q", c.seconds, got, c.want)
		}
	}
}

func TestPace(t *testing.T) {
	const ntsc = 24000. / 1001
	rates := [2]float64{ntsc, 25}
	for _, p := range []pace{paceOwn, paceLeft, paceRight} {
		scale, atB := p.relation(rates)
		if got := paceOf(scale, atB, rates); got != p {
			t.Errorf("pace %d reads back as %d", p, got)
		}
		m := timeline.TimeMap{Scale: scale, Segments: []timeline.Segment{{}}}
		r := syncRelation{alignment: &timeline.FrameAlignment{Kind: timeline.WholeFilm, Map: &m}, rateOfB: atB}
		want := [][2]float64{{1, 1}, {1, ntsc / 25}, {25 / ntsc, 1}}[p]
		if got := r.speeds(); math.Abs(got[0]-want[0])+math.Abs(got[1]-want[1]) > 1e-9 {
			t.Errorf("pace %d: speeds %v, want %v", p, got, want)
		}
	}
	for _, c := range []struct {
		b    float64
		want pace
	}{{7200 * ntsc / 25, paceLeft}, {7200, paceOwn}, {7000, paceLeft}, {7190, paceOwn}} {
		if got := likelyPace([2]float64{7200, c.b}, rates); got != c.want {
			t.Errorf("running times 7200 and %g: pace %d, want %d", c.b, got, c.want)
		}
	}
	m := timeline.TimeMap{Scale: 1, Segments: []timeline.Segment{{Shift: 1}, {From: 50, Shift: 2}}}
	if got := atScale(m, ntsc/25); got.Scale != ntsc/25 || m.Scale != 1 || !reflect.DeepEqual(got.Segments, m.Segments) {
		t.Errorf("another speed: %+v from %+v", got, m)
	}
	if got := atScale(m, 1.00001); got.Scale != 1 {
		t.Errorf("a measured speed was replaced: %+v", got)
	}
	for side, want := range []barButton{{label: "23.976 fps", shortcut: "S", key: keyLeftRate}, {label: "25 fps", shortcut: "K", key: keyRightRate}} {
		if b := rateButton(side, rates); b != want {
			t.Errorf("button %+v, want %+v", b, want)
		}
	}
	line := barState{moved: "B 1000 pictures earlier (40.000 s)", rates: rates, pace: paceLeft}.textLine()
	if len(line) > 127 || !strings.Contains(line, "BOTH AT 23.976 FPS") {
		t.Errorf("text over the picture: %q", line)
	}
}

func TestLockedSyncIsStored(t *testing.T) {
	ctx := context.Background()
	one := func(shift float64) timeline.TimeMap {
		return timeline.TimeMap{Scale: 1, Segments: []timeline.Segment{{Shift: shift}}}
	}
	auto, byHand := one(1), one(2)
	check := func(p *pairSync, when string, want *timeline.TimeMap) {
		t.Helper()
		got, ok := LoadPairSync(ctx, p.store, p.paths)
		if ok != (want != nil) || ok && !reflect.DeepEqual(got, *want) {
			t.Errorf("%s: stored %+v (%t), want %+v", when, got, ok, want)
		}
	}
	do := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	p := &pairSync{store: &memStore{}, paths: [2]string{"a", "b"}}
	do(p.found(ctx, auto))
	do(p.lock(ctx, byHand, false))
	check(p, "locked over an automatic one", &byHand)
	do(p.unlock(ctx))
	check(p, "undone", &auto)
	do(p.unlock(ctx))
	check(p, "nothing to undo", &auto)

	p = &pairSync{store: &memStore{}, paths: p.paths}
	do(p.lock(ctx, byHand, false))
	do(p.unlock(ctx))
	check(p, "undone with nothing before", nil)
	do(p.lock(ctx, byHand, false))
	do(p.found(ctx, auto))
	check(p, "an automatic one found after the lock", &byHand)
	do(p.unlock(ctx))
	check(p, "undone after that", &auto)

	do(p.lock(ctx, byHand, true))
	do((&pairSync{store: p.store, paths: p.paths}).lock(ctx, auto, false)) // The next time.
	if r, ok := loadPair(ctx, p.store, p.paths); !ok || r.RateOfB {
		t.Errorf("stored at A's rate: %+v (%t)", r, ok)
	}
	do(p.lock(ctx, byHand, true))
	do(p.lock(ctx, auto, false))
	do(p.unlock(ctx))
	if r, ok := loadPair(ctx, p.store, p.paths); !ok || !r.RateOfB {
		t.Errorf("back to one at B's rate: %+v (%t)", r, ok)
	}

	do((&pairSync{}).lock(ctx, byHand, false)) // No store at all.
}
