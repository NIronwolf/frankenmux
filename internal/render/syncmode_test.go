// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"errors"
	"math"
	"strings"
	"testing"

	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
)

const ntsc = 24000.0 / 1001

func TestAlignmentMode(t *testing.T) {
	for _, c := range []struct {
		a    *timeline.FrameAlignment
		want syncMode
	}{
		{nil, syncTimestamp},
		{&timeline.FrameAlignment{FPS: ntsc}, syncAnchoredSame},
		{&timeline.FrameAlignment{Cadences: [2]float64{ntsc, ntsc}}, syncAnchoredSame},
		{&timeline.FrameAlignment{Cadences: [2]float64{ntsc, 25}}, syncAnchoredUnequal},
	} {
		if got := alignmentMode(c.a); got != c.want {
			t.Errorf("%+v: got %v, want %v", c.a, got, c.want)
		}
	}
}

func TestModesAfterCycles(t *testing.T) {
	seen := syncTimestamp
	for range 3 {
		after := modesAfter(seen)
		if len(after) != 2 || after[0] == seen || after[1] == seen || after[0] == after[1] {
			t.Fatalf("modesAfter(%v) = %v", seen, after)
		}
		seen = after[0]
	}
	if seen != syncTimestamp {
		t.Fatalf("three presses of M did not return to timestamp: %v", seen)
	}
}

func TestBuildAlignmentMatchesFlags(t *testing.T) {
	anchors := [2]float64{1.001, .04}
	// --aligned-fps N --aligned-frame-a X --aligned-frame-b Y
	same, err := buildAlignment(syncAnchoredSame, [2]float64{ntsc, ntsc}, anchors)
	if err != nil || *same != (timeline.FrameAlignment{Anchors: anchors, FPS: ntsc}) {
		t.Fatalf("same: %+v %v", same, err)
	}
	// --aligned-fps-a N --aligned-fps-b M --aligned-frame-a X --aligned-frame-b Y
	unequal, err := buildAlignment(syncAnchoredUnequal, [2]float64{ntsc, 25}, anchors)
	if err != nil || *unequal != (timeline.FrameAlignment{Anchors: anchors, Cadences: [2]float64{ntsc, 25}}) {
		t.Fatalf("unequal: %+v %v", unequal, err)
	}
	if math.Abs(unequal.Speed()-ntsc/25) > 1e-12 {
		t.Fatalf("B speed %v", unequal.Speed())
	}
	if a, err := buildAlignment(syncTimestamp, [2]float64{}, anchors); a != nil || err != nil {
		t.Fatal("timestamp mode has no alignment")
	}
	if _, err := buildAlignment(syncAnchoredSame, [2]float64{ntsc, 25}, anchors); err == nil {
		t.Fatal("same-cadence accepted different rates")
	}
}

func TestPlanSyncRates(t *testing.T) {
	anchors := [2]float64{}
	native := [2]float64{ntsc, 25}
	constant := [2]bool{true, true}

	plan, err := planSync(syncAnchoredUnequal, [2]float64{}, native, constant, anchors, nil)
	if err != nil || plan.rates != native {
		t.Fatalf("index rates: %+v %v", plan, err)
	}
	// An override replaces the index rate for that side only.
	plan, err = planSync(syncAnchoredUnequal, [2]float64{0, 24}, native, constant, anchors, nil)
	if err != nil || plan.rates != [2]float64{ntsc, 24} {
		t.Fatalf("override: %+v %v", plan, err)
	}
	// An override stands in for a source whose index is unusable.
	plan, err = planSync(syncAnchoredUnequal, [2]float64{0, 24}, [2]float64{ntsc, 23.1}, [2]bool{true, false}, anchors, nil)
	if err != nil || plan.rates[1] != 24 {
		t.Fatalf("override of a variable-rate source: %+v %v", plan, err)
	}
	// Without index rate or override the mode is refused, naming the side.
	_, err = planSync(syncAnchoredUnequal, [2]float64{}, [2]float64{ntsc, 0}, [2]bool{true, false}, anchors, nil)
	if err == nil || !strings.Contains(err.Error(), "B rate unknown") {
		t.Fatalf("missing index rate: %v", err)
	}
	_, err = planSync(syncAnchoredUnequal, [2]float64{}, [2]float64{ntsc, 24.7}, [2]bool{true, false}, anchors, nil)
	if err == nil || !strings.Contains(err.Error(), "not at one constant rate") {
		t.Fatalf("variable rate: %v", err)
	}
	// Same-cadence is refused for unequal index rates, accepted once overridden equal.
	if _, err = planSync(syncAnchoredSame, [2]float64{}, native, constant, anchors, nil); err == nil {
		t.Fatal("same-cadence on 23.976 vs 25")
	}
	if plan, err = planSync(syncAnchoredSame, [2]float64{ntsc, ntsc}, native, constant, anchors, nil); err != nil || plan.alignment.FPS != ntsc {
		t.Fatalf("same-cadence override: %+v %v", plan, err)
	}
	// Timestamp mode needs no rates at all.
	if plan, err = planSync(syncTimestamp, [2]float64{}, [2]float64{}, [2]bool{}, anchors, nil); err != nil || plan.alignment != nil {
		t.Fatalf("timestamp: %+v %v", plan, err)
	}
	// A failing grid check refuses the plan.
	want := errors.New("grid")
	if _, err = planSync(syncAnchoredUnequal, [2]float64{}, native, constant, anchors, func(*timeline.FrameAlignment) error { return want }); !errors.Is(err, want) {
		t.Fatalf("validation error lost: %v", err)
	}
}

func TestOverrideAfterKey(t *testing.T) {
	// Unequal mode moves one side.
	got := overrideAfterKey(syncAnchoredUnequal, [2]float64{}, 1)
	if got != [2]float64{0, timeline.StandardRates[0]} {
		t.Fatalf("unequal: %v", got)
	}
	// Same-cadence has one cadence: both sides move together.
	got = overrideAfterKey(syncAnchoredSame, [2]float64{}, 0)
	if got != [2]float64{timeline.StandardRates[0], timeline.StandardRates[0]} {
		t.Fatalf("same: %v", got)
	}
}

func TestSyncReadout(t *testing.T) {
	unequal := &timeline.FrameAlignment{Anchors: [2]float64{1.001, 1.04}, Cadences: [2]float64{ntsc, 25}}
	got := syncReadout(syncAnchoredUnequal, unequal, 0, [2]float64{0, 25})
	want := "SYNC ANCHORED UNEQUAL CADENCE A 23.976 B 25.000 FPS ANCHORS A 1.001 B 1.040 (OVERRIDE B)"
	if got != want {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
	same := &timeline.FrameAlignment{Anchors: [2]float64{0, .5}, FPS: 24}
	if got := syncReadout(syncAnchoredSame, same, 0, [2]float64{}); got != "SYNC ANCHORED SAME CADENCE 24.000 FPS ANCHORS A 0.000 B 0.500" {
		t.Fatalf("same: %q", got)
	}
	if got := syncReadout(syncTimestamp, nil, 0, [2]float64{}); got != "SYNC TIMESTAMP" {
		t.Fatalf("timestamp: %q", got)
	}
	if got := syncReadout(syncTimestamp, nil, -.2, [2]float64{}); got != "SYNC TIMESTAMP B OFFSET -0.200" {
		t.Fatalf("timestamp with offset: %q", got)
	}
	if got := syncTitle(syncAnchoredUnequal, unequal, 0); !strings.Contains(got, "anchored unequal-cadence") || !strings.Contains(got, "B speed 0.95904x") {
		t.Fatalf("title: %q", got)
	}
}

// The strip can only draw these characters (status_chars in native.c); any other
// would print as '?'. Keep every readout inside it.
const stripGlyphs = statusGlyphSet

func TestStripReadoutsUseGlyphSet(t *testing.T) {
	unequal := &timeline.FrameAlignment{Anchors: [2]float64{1.001, 1.04}, Cadences: [2]float64{ntsc, 25}}
	same := &timeline.FrameAlignment{Anchors: [2]float64{0, .5}, FPS: 24}
	for _, text := range []string{
		syncReadout(syncAnchoredUnequal, unequal, 0, [2]float64{ntsc, 25}),
		syncReadout(syncAnchoredSame, same, 0, [2]float64{24, 24}),
		syncReadout(syncTimestamp, nil, -.2, [2]float64{}),
		displayRate(25, false, (24000.0/1001)/25, true),
		displayRate(24.7, true, 1, true),
		displayRate(0, false, 1, false),
		displayStatus("B", timeline.Source{FPS: 25, End: 10}, 12.5, 25, false, 1, true),
	} {
		for _, r := range text {
			if !strings.ContainsRune(stripGlyphs, r) {
				t.Errorf("%q: %q has no glyph in the status strip", text, r)
			}
		}
	}
}

func TestOverrideNote(t *testing.T) {
	if got := overrideNote(1, 24, 24000./1001); got != "B SET TO 24 - MEASURED 23.976" {
		t.Fatal(got)
	}
	if got := overrideNote(0, 24000./1001, 23.97599); got != "" {
		t.Fatalf("within the warning threshold: %q", got)
	}
	if overrideNote(0, 0, 24) != "" || overrideNote(0, 24, 0) != "" {
		t.Fatal("unknown rates say nothing")
	}
	drawable(t, overrideNote(1, 25, 23.986))
}
