// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"fmt"
	"time"

	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
)

// fullPhase is where the optional full packet scan stands.
type fullPhase int

const (
	fullPending fullPhase = iota // Not started: the sampled check runs first.
	fullRunning
	fullDone
	fullFailed
	fullOff // Not run: switched off, or a measurement that has its own index.
)

// timingState is what the window knows about the pair's picture timing: each
// file's sampled grid (read in seconds), the full scan's result (read in the
// background), and the on-screen words for both. It belongs to the render
// goroutine; the indexing goroutines hand results over a channel.
type timingState struct {
	sampled       [2]*sampledSource
	sampledFailed [2]bool
	full          [2]*timeline.Grid
	fullPhase     fullPhase
	fullSide      int
	phaseStart    time.Time
	// unthrottled is set when the full scan cannot be paused during playback: it
	// runs flat out and competes with the player for the link.
	unthrottled bool
}

// samplingDone reports whether the sampled check has finished for both files,
// well or badly.
func (t *timingState) samplingDone() bool {
	for i := range t.sampled {
		if t.sampled[i] == nil && !t.sampledFailed[i] {
			return false
		}
	}
	return true
}

// sampledBoth reports whether both files have a sampled grid: the point from
// which anchored modes are available.
func (t *timingState) sampledBoth() bool { return t.sampled[0] != nil && t.sampled[1] != nil }

// grid is the best-known Grid for side i: the full scan's once it exists.
func (t *timingState) grid(i int) (timeline.Grid, bool) {
	switch {
	case t.full[i] != nil:
		return *t.full[i], true
	case t.sampled[i] != nil:
		return t.sampled[i].Grid, true
	}
	return timeline.Grid{}, false
}

// advertised is the rate side i's container claims.
func (t *timingState) advertised(i int) float64 {
	if t.sampled[i] != nil {
		return t.sampled[i].Advertised
	}
	return 0
}

// findings lists what is known about side i against its label.
func (t *timingState) findings(i int) []timeline.Finding {
	g, ok := t.grid(i)
	if !ok {
		return nil
	}
	return g.Findings(t.advertised(i))
}

// warnings is the on-screen text of every warning for both sides, glyph-safe.
func (t *timingState) warnings() []string {
	var out []string
	for i := range t.sampled {
		for _, f := range t.findings(i) {
			if f.Warn {
				out = append(out, fitNotice(fmt.Sprintf("%s %s", string("AB"[i]), f.Short), noticeMax))
			}
		}
	}
	return out
}

// verified is what the sync line says about anchored modes: nothing once the full
// scan agreed, UNVERIFIED while it runs, SAMPLED when none will.
func (t *timingState) verified() string {
	switch t.fullPhase {
	case fullDone:
		return ""
	case fullOff, fullFailed:
		return "SAMPLED"
	}
	return "UNVERIFIED"
}

// progress is the persistent state line, "" when there is nothing to say.
func (t *timingState) progress(now time.Time) string {
	secs := int(now.Sub(t.phaseStart).Seconds())
	switch {
	case !t.samplingDone():
		return fmt.Sprintf("CHECKING RATES %d S - ANCHORED SYNC NEEDS IT", secs)
	case t.fullPhase == fullRunning && t.sampledBoth() && t.unthrottled:
		return fmt.Sprintf("FULL SCAN (%s) %d S - NOT YIELDING TO PLAYBACK - UNVERIFIED", string("AB"[t.fullSide&1]), secs)
	case t.fullPhase == fullRunning && t.sampledBoth():
		return fmt.Sprintf("FULL SCAN (%s) %d S - ANCHORED SYNC UNVERIFIED UNTIL DONE", string("AB"[t.fullSide&1]), secs)
	case t.fullPhase == fullRunning || t.fullPhase == fullPending:
		return fmt.Sprintf("INDEXING PACKETS (%s) %d S - ANCHORED SYNC NEEDS IT", string("AB"[t.fullSide&1]), secs)
	case t.fullPhase == fullFailed && t.sampledBoth():
		return "FULL SCAN FAILED - RATES STAY UNVERIFIED"
	case t.fullPhase == fullFailed:
		return "INDEX UNAVAILABLE - ANCHORED SYNC OFF"
	case t.fullPhase == fullOff && t.sampledBoth():
		return "RATES SAMPLED - NO FULL SCAN WILL RUN"
	case !t.sampledBoth() && t.fullPhase != fullDone:
		return "INDEX UNAVAILABLE - ANCHORED SYNC OFF"
	}
	return ""
}

// lines is every persistent status line; the strip shows one at a time.
func (t *timingState) lines(now time.Time) []string {
	var out []string
	if p := t.progress(now); p != "" {
		out = append(out, p)
	}
	return append(out, t.warnings()...)
}

// rotate picks the line to show at now, changing every three seconds.
func rotate(lines []string, now time.Time) string {
	if len(lines) == 0 {
		return ""
	}
	return lines[int(now.Unix()/3)%len(lines)]
}

// nativeRate is the rate and constancy interactive sync uses for a source once its
// full scan is in: the gap-aware Grid's, except when the Grid could not be fitted
// (then DetectRate's answer on the packet list stands).
func nativeRate(g timeline.Grid, detected float64, detectedConstant bool) (float64, bool) {
	if r, c := g.NativeRate(); r > 0 {
		return r, c
	}
	return detected, detectedConstant
}
