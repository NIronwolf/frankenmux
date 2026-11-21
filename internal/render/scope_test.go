// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"strings"
	"testing"

	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
)

// An outside-Range measured sample is "no matching frame" and nothing else, and a
// reference that missed its control stays the control failure it always was
// (ADR 0004 point 5).
func TestOutsideCounters(t *testing.T) {
	if m, n := outsideCounters(false); m != 0 || n != 1 {
		t.Fatalf("an outside sample must feed the one no-match counter only: mismatch %d no-match %d", m, n)
	}
	if m, n := outsideCounters(true); m != 1 || n != 0 {
		t.Fatalf("a control failure is reported on its own and is not a no-match sample: mismatch %d no-match %d", m, n)
	}
}

func TestNoMatchWordsDistinguishTheCauses(t *testing.T) {
	if got := noMatchStatus(false); got != " NO MATCH" {
		t.Fatalf("missing coverage keeps its text: %q", got)
	}
	if got := noMatchStatus(true); got != " NO MATCH OUTSIDE ALIGNED RANGE" {
		t.Fatalf("outside the range adds its reason: %q", got)
	}
	if got := noMatchTitle(false); got != " | B: no matching frame" {
		t.Fatalf("title text for missing coverage changed: %q", got)
	}
	if got := noMatchTitle(true); !strings.HasPrefix(got, " | B: no matching frame") || !strings.Contains(got, "outside aligned range") {
		t.Fatalf("title for outside the range: %q", got)
	}
	for _, text := range []string{noMatchStatus(true), noMatchStatus(false), rangeText(timeline.Range{4.004, 8.008}), rangeText(timeline.Range{})} {
		for _, r := range strings.ToUpper(text) {
			if !strings.ContainsRune(stripGlyphs, r) {
				t.Errorf("%q: %q has no glyph in the status strip", text, r)
			}
		}
	}
}

// A scoped alignment shows its Range in the readouts; every unscoped readout is
// unchanged. A timestamp offset is the timestamp relation, with its offset taken
// from the anchors.
func TestScopedReadouts(t *testing.T) {
	scoped := &timeline.FrameAlignment{FPS: 24, Anchors: [2]float64{5, 5.5}, Range: timeline.Range{4, 8}}
	got := syncReadout(syncAnchoredSame, scoped, 0, [2]float64{})
	if got != "SYNC ANCHORED SAME CADENCE 24.000 FPS ANCHORS A 5.000 B 5.500 RANGE A 4.000-8.000" {
		t.Fatal(got)
	}
	if got := syncTitle(syncAnchoredSame, scoped, 0); !strings.Contains(got, "range A 4.000-8.000") {
		t.Fatal(got)
	}
	ts := &timeline.FrameAlignment{Kind: timeline.TimestampOffset, Anchors: [2]float64{5, 6}, Range: timeline.Range{4, 8}}
	if alignmentMode(ts) != syncTimestamp {
		t.Fatal("a timestamp offset is the timestamp mode")
	}
	if got := syncReadout(syncTimestamp, ts, 0, [2]float64{}); got != "SYNC TIMESTAMP B OFFSET -1.000 RANGE A 4.000-8.000" {
		t.Fatal(got)
	}
	if syncSpeed(ts) != 1 {
		t.Fatal("a timestamp offset runs B at speed one")
	}
	for _, text := range []string{got, syncReadout(syncTimestamp, ts, 0, [2]float64{})} {
		for _, r := range text {
			if !strings.ContainsRune(stripGlyphs, r) {
				t.Errorf("%q has no glyph in the status strip", text)
			}
		}
	}
}

// A held follower is released only after its seek has landed, and A is judged
// again at that moment (ADR 0004 point 6). A short Range, or a stalled decoder,
// can have A out on the far side by then. in is shorthand for the inputs.
func in(valid, repair, busy, frame bool) reentryInput {
	return reentryInput{valid: valid, repair: repair, busy: busy, frame: frame}
}

func TestFollowerReentry(t *testing.T) {
	t.Run("lands inside: seek, wait, release", func(t *testing.T) {
		var r followerReentry
		if got := r.step(0, in(false, false, false, false)); got != reentryNone {
			t.Fatalf("outside: %v", got)
		}
		if got := r.step(1, in(true, false, false, false)); got != reentrySeek {
			t.Fatalf("entering: %v", got)
		}
		for i := range 10 {
			if got := r.step(1+float64(i)*.01, in(true, false, true, true)); got != reentryNone {
				t.Fatalf("seek outstanding, still inside: %v at %d (B must stay paused)", got, i)
			}
		}
		if got := r.step(1.2, in(true, false, false, false)); got != reentryRelease {
			t.Fatalf("landed inside: %v", got)
		}
	})
	t.Run("A leaves the range before the seek lands: never released", func(t *testing.T) {
		var r followerReentry
		r.step(1, in(true, false, false, false)) // Seek requested.
		for i := range 20 {
			// A crosses the far edge while the seek is slow: outstanding, outside now.
			if got := r.step(1.01+float64(i)*.01, in(i < 3, false, true, true)); got != reentryNone {
				t.Fatalf("outstanding: %v at %d, must not release or act", got, i)
			}
		}
		if got := r.step(1.3, in(false, false, false, false)); got != reentryRehold {
			t.Fatalf("landed with A outside: %v, want the follower sent back to the hold", got)
		}
		if got := r.step(1.31, in(false, false, false, false)); got != reentryNone {
			t.Fatalf("after the rehold: %v", got)
		}
	})
	// The harmless timeout: the seek was to the picture B already shows, so the command
	// and seek finish but no new-picture notification ever arrives.
	t.Run("no new-picture notification after a finished seek is accepted after the limit", func(t *testing.T) {
		var r followerReentry
		r.step(0, in(true, false, false, false))
		if got := r.step(reentryLimit-.01, in(true, false, false, true)); got != reentryNone {
			t.Fatalf("before the limit: %v", got)
		}
		if got := r.step(reentryLimit, in(true, false, false, true)); got != reentryRelease {
			t.Fatalf("at the limit, command and seek done, A inside: %v", got)
		}
		r.step(2, in(true, false, false, false))
		if got := r.step(2+reentryLimit, in(false, false, false, true)); got != reentryRehold {
			t.Fatalf("at the limit, command and seek done, A outside: %v", got)
		}
	})
	// The unfinished seek: an outstanding command or an active seek is never accepted as
	// landed. Reissue once, then keep holding and say so once.
	t.Run("an outstanding seek is never released: reissued once, then held with one warning", func(t *testing.T) {
		var r followerReentry
		r.step(0, in(true, false, false, false))
		var seeks, stalls int
		for i := 0; i < 1000; i++ { // Ten simulated seconds of an unfinished seek, A inside throughout.
			switch got := r.step(.01*float64(i), in(true, false, true, true)); got {
			case reentrySeek:
				seeks++
			case reentryStalled:
				stalls++
			case reentryNone:
			default:
				t.Fatalf("an unconfirmed landing produced %v at %.2f s", got, .01*float64(i))
			}
		}
		if seeks != 1 || stalls != 1 {
			t.Fatalf("reissued %d times and warned %d times, want once each", seeks, stalls)
		}
		// When the seek finally finishes the re-entry completes: released with A inside.
		if got := r.step(10.5, in(true, false, false, false)); got != reentryRelease {
			t.Fatalf("after the late landing: %v", got)
		}
	})
	t.Run("the same with a stalled command and A outside: held, then sent back", func(t *testing.T) {
		var r followerReentry
		r.step(0, in(true, false, false, false))
		for i := 0; i < 500; i++ {
			if got := r.step(.01*float64(i), in(false, false, true, false)); got == reentryRelease || got == reentryRehold {
				t.Fatalf("acted on an unconfirmed landing: %v", got)
			}
		}
		if got := r.step(6, in(false, false, false, false)); got != reentryRehold {
			t.Fatalf("after the late landing with A outside: %v", got)
		}
	})
	t.Run("reset forgets a re-entry in flight", func(t *testing.T) {
		var r followerReentry
		r.step(0, in(true, false, false, false))
		r.reset()
		if got := r.step(.01, in(false, false, true, false)); got != reentryNone {
			t.Fatalf("after reset: %v", got)
		}
	})
}

// One owner for the release (interleaving 1): a repair that is running when the
// re-entry would finish keeps the follower held. The re-entry neither starts nor
// finishes during the repair, and gets a fresh limit when the repair ends.
func TestReentryWaitsForRepair(t *testing.T) {
	var r followerReentry
	if got := r.step(0, in(true, true, false, false)); got != reentryNone {
		t.Fatalf("a re-entry must not start during a repair: %v", got)
	}
	r.step(1, in(true, false, false, false)) // Seek requested once the repair is over.
	// A repair starts while the seek is outstanding, then the seek completes under it.
	for i := range 30 {
		if got := r.step(1.01+float64(i)*.01, in(true, true, i < 10, false)); got != reentryNone {
			t.Fatalf("re-entry acted during a repair: %v at %d (the landing is the repair's)", got, i)
		}
	}
	// The repair ends; A is inside and nothing is outstanding: now the re-entry releases.
	if got := r.step(1.4, in(true, false, false, false)); got != reentryRelease {
		t.Fatalf("after the repair: %v", got)
	}
	// A long repair does not use up the re-entry's limit.
	var late followerReentry
	late.step(0, in(true, false, false, false))
	late.step(.5, in(true, false, true, true))
	for i := range 500 {
		late.step(1+float64(i)*.01, in(true, true, false, false)) // Five seconds of repair.
	}
	if got := late.step(6, in(true, false, true, true)); got != reentryNone {
		t.Fatalf("the limit ran during the repair: %v", got)
	}
}

// One owner for the release (interleaving 2): a repair's release keeps the follower
// paused when it is held for any reason, including missing coverage in an unscoped
// mode, and releases a free follower with the reference.
func TestRepairReleaseKeepsTheHold(t *testing.T) {
	for _, c := range []struct {
		name                 string
		held, reentry, valid bool
		keep                 bool
	}{
		{"free follower, pair mapped", false, false, true, false},
		{"re-entry in flight, A back in range, seek unconfirmed", true, true, true, true},
		{"parked on a hold, A back in range, re-entry not started yet", true, false, true, true},
		{"A outside a scoped range, not parked yet", false, false, false, true},
		{"missing coverage in an unscoped mode, not parked yet", false, false, false, true},
		{"missing coverage in an unscoped mode, parked", true, false, false, true},
	} {
		if got := keepHoldAtRepairRelease(c.held, c.reentry, c.valid); got != c.keep {
			t.Errorf("%s: keep = %v, want %v", c.name, got, c.keep)
		}
	}
	// End to end through both owners: a repair deadline arrives while a re-entry seek is
	// outstanding. The release keeps B held; the re-entry then waits for the landing and
	// releases exactly once, after the repair is over.
	var r followerReentry
	r.step(0, in(true, false, false, false))
	releases := 0
	for i := 0; i < 100; i++ {
		now := .01 * float64(i+1)
		repair := i >= 20 && i < 40
		busy := i < 60 // The seek is still outstanding well past the repair.
		if repair && !keepHoldAtRepairRelease(true, r.active, true) {
			t.Fatal("the repair would release B under an outstanding re-entry")
		}
		if r.step(now, in(true, repair, busy, false)) == reentryRelease {
			releases++
			if busy || repair {
				t.Fatalf("released at %.2f s with the seek outstanding or the repair running", now)
			}
			break // The follower is free now; the owner has nothing left to do.
		}
	}
	if releases != 1 {
		t.Fatalf("released %d times, want once", releases)
	}
}
