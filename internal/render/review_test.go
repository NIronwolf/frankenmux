// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/autoalign"
	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
)

// fakePlayers stands in for the players: T7 of docs/design/auto-alignment.md.
type fakePlayers struct {
	shown   [][2]float64
	applied []autoalign.Piece
	left    []bool // The resume argument of each leave.
	fail    error
}

func (f *fakePlayers) controls() reviewControls {
	return reviewControls{
		show: func(at [2]float64) error { f.shown = append(f.shown, at); return f.fail },
		apply: func(p autoalign.Piece) error {
			if f.fail == nil {
				f.applied = append(f.applied, p)
			}
			return f.fail
		},
		leave: func(resume bool) error { f.left = append(f.left, resume); return nil },
	}
}

func testPiece(from float64, cuts int) autoalign.Piece {
	var p autoalign.Piece
	for i := range cuts {
		t := from + 10*float64(i)
		p.Pairs = append(p.Pairs, autoalign.Pair{A: t, B: t + 3})
	}
	last := p.Pairs[cuts-1].A
	p.Alignment = timeline.FrameAlignment{Kind: timeline.TimestampOffset, Anchors: [2]float64{from, from + 3}, Range: timeline.Range{from, last}}
	p.Confidence = .62
	return p
}

func TestReviewAppliesOnlyOnEnter(t *testing.T) {
	var f fakePlayers
	var r alignReview
	c := f.controls()
	press := func(key, shift int, wantHandled bool) {
		t.Helper()
		if handled, err := r.key(key, shift, c); handled != wantHandled || err != nil {
			t.Fatalf("key %d: handled=%t err=%v", key, handled, err)
		}
	}
	// The suggestion with the most cuts comes first, at the cut nearest A.
	small, big := testPiece(500, 9), testPiece(100, 12)
	if err := r.open([]autoalign.Piece{small, big}, 131, c); err != nil {
		t.Fatal(err)
	}
	press(keyNextCut, 0, true)
	press(keyNextCut, 1, true) // Last.
	press(keyNextCut, 0, true) // Around to the first.
	press(keyPrevCut, 0, true)
	press(keyPrevCut, 1, true)
	press(0, 0, false)
	press(keyHelpH, 0, false)
	press(keySuggest, 0, true) // The other suggestion.
	want := [][2]float64{{130, 133}, {140, 143}, {210, 213}, {100, 103}, {210, 213}, {100, 103}, {500, 503}}
	if !slices.Equal(f.shown, want) {
		t.Fatalf("shown %v, want %v", f.shown, want)
	}
	if len(f.applied) != 0 || len(f.left) != 0 || !r.active() {
		t.Fatalf("stepping applied %d, left %v, active %t", len(f.applied), f.left, r.active())
	}
	// A refused accept changes nothing and keeps the review open.
	f.fail = errors.New("refused")
	if handled, err := r.key(keyAcceptCut, 0, c); !handled || err == nil || !r.active() || len(f.applied) != 0 {
		t.Fatalf("refused accept: handled=%t err=%v active=%t", handled, err, r.active())
	}
	f.fail = nil
	press(keyAcceptCut, 0, true)
	if len(f.applied) != 1 || f.applied[0].Alignment != small.Alignment || len(f.left) != 0 || r.active() {
		t.Fatalf("accept: applied %+v left %v active %t", f.applied, f.left, r.active())
	}
}

func TestReviewLeavesWithoutApplying(t *testing.T) {
	for _, k := range []struct {
		key             int
		handled, resume bool
	}{{keyGoBack, true, true}, {32, false, false}, {44, false, false}, {46, false, false}, {48, false, false}, {262, false, false}, {267, false, false}, {keySyncMode, false, false}, {keyRateChoice, false, false}} {
		var f fakePlayers
		var r alignReview
		c := f.controls()
		if err := r.open([]autoalign.Piece{testPiece(0, 8)}, 0, c); err != nil {
			t.Fatal(err)
		}
		handled, err := r.key(k.key, 0, c)
		if err != nil || handled != k.handled || r.active() || len(f.applied) != 0 || !slices.Equal(f.left, []bool{k.resume}) {
			t.Errorf("key %d: handled=%t err=%v active=%t applied=%d left=%v", k.key, handled, err, r.active(), len(f.applied), f.left)
		}
	}
	// A pair that cannot be shown puts everything back.
	f := fakePlayers{fail: errors.New("seek failed")}
	var r alignReview
	if err := r.open([]autoalign.Piece{testPiece(0, 8)}, 0, f.controls()); err == nil || r.active() || !slices.Equal(f.left, []bool{true}) {
		t.Errorf("failed open: err=%v active=%t left=%v", err, r.active(), f.left)
	}
}

func TestReviewText(t *testing.T) {
	late, same, early, speed := testPiece(3600, 120), testPiece(0, 8), testPiece(60, 8), testPiece(60, 8)
	late.Unverified = []autoalign.Stretch{{Span: autoalign.Span{Start: 3700, End: 3761}, Why: autoalign.Hole}}
	same.Alignment.Anchors[1] = same.Alignment.Anchors[0]
	early.Alignment.Anchors[1] = early.Alignment.Anchors[0] - 45
	speed.Alignment.Kind, speed.Alignment.Cadences = timeline.OrdinalCadence, [2]float64{ntsc, 25}
	for _, c := range []struct {
		r    alignReview
		want string
	}{
		{alignReview{pieces: []autoalign.Piece{late, same}, cut: 99}, "SUGGESTED 1 OF 2 (S: NEXT): B 3.000 S LATER - A 1:00:00 TO 1:19:50 - UNVERIFIED 0:01:01 - SCORE 0.62"},
		{alignReview{pieces: []autoalign.Piece{same}}, "SUGGESTED: NO OFFSET - A 0:00:00 TO 0:01:10 - SCORE 0.62"},
		{alignReview{pieces: []autoalign.Piece{early}}, "SUGGESTED: B 45.000 S EARLIER - A 0:01:00 TO 0:02:10 - SCORE 0.62"},
		{alignReview{pieces: []autoalign.Piece{speed}}, "SUGGESTED: B AT 0.959x SPEED - A 0:01:00 TO 0:02:10 - SCORE 0.62"},
	} {
		top, prompt, _ := strings.Cut(c.r.lines(""), "\n")
		if top != c.want {
			t.Errorf("%q, want %q", top, c.want)
		}
		if len(top) > 105 { // What a 1280 pixel window shows.
			t.Errorf("%q is %d glyphs", top, len(top))
		}
		assertDrawable(t, top[:min(len(top), noticeMax)])
		assertDrawable(t, top[max(0, len(top)-noticeMax):])
		assertDrawable(t, prompt)
		if _, got, _ := strings.Cut(c.r.lines("REFUSED"), "\n"); got != "REFUSED" {
			t.Errorf("notice hidden: %q", got)
		}
	}
}

func TestNoSuggestionNotices(t *testing.T) {
	for g := autoalign.G1Events; g <= autoalign.G10Valid; g++ {
		for _, measuring := range []bool{true, false} {
			text := noSuggestionNotice(g.Message(), measuring)
			assertDrawable(t, text)
			if !strings.HasPrefix(text, "NO SUGGESTION") {
				t.Errorf("%s: %q", g, text)
			}
		}
	}
	if got := noSuggestionNotice(autoalign.G2Matches.Message(), true); !strings.Contains(got, "WATCH MORE OF BOTH FILES") {
		t.Errorf("too few matches: %q", got)
	}
}

func TestUnverifiedAt(t *testing.T) {
	s := []autoalign.Stretch{{Span: autoalign.Span{Start: 10, End: 20}}, {Span: autoalign.Span{Start: 30, End: 40}}}
	for at, want := range map[float64]bool{9: false, 10: true, 19.9: true, 20: false, 25: false, 35: true, 40: false} {
		if unverifiedAt(s, at) != want {
			t.Errorf("at %v: want %t", at, want)
		}
	}
	if unverifiedAt(nil, 5) {
		t.Error("no stretches")
	}
}

func TestReviewShowsWhatAcceptingGives(t *testing.T) {
	starts := make([]float64, 200)
	for i := range starts {
		starts[i] = float64(i) / 25
	}
	frames, err := timeline.New(starts, 8)
	if err != nil {
		t.Fatal(err)
	}
	side := timeline.Source{Frames: frames, End: 8}
	p := autoalign.Piece{Pairs: []autoalign.Pair{{A: 1, B: 2}, {A: 2, B: 3.04}}} // The second is a picture off.
	p.Alignment = timeline.FrameAlignment{Kind: timeline.TimestampOffset, Anchors: [2]float64{1, 2}, Range: timeline.Range{1, 2}}
	got := asAccepted(p, [2]timeline.Source{side, side})
	if got.Pairs[0].B != 2 || got.Pairs[1].B != 3 || p.Pairs[1].B != 3.04 {
		t.Fatalf("review pairs %+v from %+v", got.Pairs, p.Pairs)
	}
}
