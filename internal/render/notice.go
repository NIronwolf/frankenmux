// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
)

// On-screen feedback for controls that refuse or change something the user did
// not ask for, and for the packet index that anchored modes wait on. The text is
// drawn by the status strip's bitmap font, so it is upper case, glyph-safe and
// short. The console keeps its fuller wording; nothing here changes behavior.

// noticeDuration is how long a control notice stays on screen.
const noticeDuration = 5 * time.Second

// percentDuration is how long the picture shows its new size in percent.
const percentDuration = 1500 * time.Millisecond

// noticeMax is the longest notice, in glyphs. At 12 pixels per glyph this fits a
// 960-pixel window with its margin.
const noticeMax = 70

// statusGlyphSet is every character the strip can draw (status_chars in
// native.c, plus the line break). TestStatusGlyphSetMatchesNative keeps the two
// in step.
const statusGlyphSet = "0123456789ABCDEFILMNOPRSTX?.- KWHxGYUQV()=:Z%J\n"

// noticeBoard holds the one control notice that is on screen. A newer notice
// replaces an older one.
type noticeBoard struct {
	text  string
	until time.Time
	held  bool // Stays until dismiss, not for a time.
}

// post shows text (already glyph-safe; see fitNotice) from now for noticeDuration.
func (b *noticeBoard) post(now time.Time, text string) {
	if text == "" {
		return
	}
	b.text, b.until, b.held = text, now.Add(noticeDuration), false
}

// hold shows text until dismiss.
func (b *noticeBoard) hold(text string) { b.text, b.held = text, true }

// dismiss takes a held notice away.
func (b *noticeBoard) dismiss() {
	if b.held {
		b.text, b.held = "", false
	}
}

// active is the notice to draw at now, or "".
func (b *noticeBoard) active(now time.Time) string {
	if b.text == "" || !b.held && !now.Before(b.until) {
		return ""
	}
	return b.text
}

// fitNotice makes text drawable and no longer than max glyphs. It upper-cases,
// turns anything the strip cannot draw into a space, collapses runs of spaces,
// and, when still too long, cuts at a word boundary and ends with "..." so the
// cut is visible and never lands mid-word.
func fitNotice(text string, max int) string {
	var b strings.Builder
	space := true
	for _, r := range strings.ToUpper(text) {
		if !strings.ContainsRune(statusGlyphSet, r) || unicode.IsSpace(r) {
			r = ' '
		}
		if r == ' ' {
			if space {
				continue
			}
			space = true
		} else {
			space = false
		}
		b.WriteRune(r)
	}
	s := strings.TrimRight(b.String(), " ")
	if len(s) <= max {
		return s
	}
	const dots = "..."
	cut := s[:max-len(dots)]
	if s[max-len(dots)] != ' ' { // Mid-word: back up to the previous boundary.
		if i := strings.LastIndexByte(cut, ' '); i > 0 {
			cut = cut[:i]
		}
	}
	return strings.TrimRight(cut, " -:") + dots
}

// refusalKind classifies why one candidate sync relation was not usable, so the
// on-screen wording does not depend on parsing the console text.
type refusalKind int

const (
	refuseOther        refusalKind = iota
	refuseNeedsIndex               // No packet index yet (or it failed).
	refuseRateUnknown              // A source has no rate from the index.
	refuseRateNotConst             // A source's packets are not on one constant grid.
	refuseUnequalRates             // Same-cadence with different rates.
	refuseGridMismatch             // The declared rates do not fit the packets or anchors.
)

// syncRefusal is a candidate's failure with its class. Error is the console text.
type syncRefusal struct {
	kind refusalKind
	side int // 0 for A, 1 for B; meaningful for the rate kinds.
	err  error
}

func (e *syncRefusal) Error() string { return e.err.Error() }
func (e *syncRefusal) Unwrap() error { return e.err }

func refuse(kind refusalKind, side int, format string, args ...any) error {
	return &syncRefusal{kind: kind, side: side, err: fmt.Errorf(format, args...)}
}

// syncSkip is one candidate setSync could not use.
type syncSkip struct {
	mode syncMode
	err  error
}

// modeNotice names a mode on screen.
func modeNotice(m syncMode) string {
	switch m {
	case syncAnchoredSame:
		return "SAME CADENCE"
	case syncAnchoredUnequal:
		return "UNEQUAL CADENCE"
	}
	return "TIMESTAMP"
}

// reasonNotice is the short on-screen reason for one refusal. indexFailed tells
// "still indexing" from "indexing failed".
func reasonNotice(err error, indexFailed bool) string {
	var r *syncRefusal
	if !errors.As(err, &r) {
		return err.Error()
	}
	side := string("AB"[r.side&1])
	switch r.kind {
	case refuseNeedsIndex:
		if indexFailed {
			return "INDEX UNAVAILABLE"
		}
		return "STILL INDEXING"
	case refuseRateUnknown:
		return side + " RATE UNKNOWN"
	case refuseRateNotConst:
		return side + " TIMING NOT CONSTANT"
	case refuseUnequalRates:
		return "NEEDS EQUAL RATES"
	case refuseGridMismatch:
		return "RATE DOES NOT FIT PACKETS"
	}
	return err.Error()
}

// syncUnchanged is setSync's error when no choice was usable. Error is the
// console text; notice is what the window shows.
type syncUnchanged struct {
	text   string
	notice string
}

func (e *syncUnchanged) Error() string { return e.text }

// syncRefusedNotice is the on-screen text when no choice was usable. A missing
// index is the one cause the user can fix by waiting, so it leads: "WAIT: STILL
// INDEXING". Otherwise each skipped mode gives its reason, oldest dropped first
// when they do not fit.
func syncRefusedNotice(skips []syncSkip, indexFailed bool) string {
	for _, s := range skips {
		var r *syncRefusal
		if errors.As(s.err, &r) && r.kind == refuseNeedsIndex {
			if indexFailed {
				return "INDEX UNAVAILABLE - ANCHORED SYNC UNCHANGED"
			}
			return "WAIT: STILL INDEXING - SYNC UNCHANGED"
		}
	}
	parts := make([]string, len(skips))
	for i, s := range skips {
		parts[i] = modeNotice(s.mode) + ": " + reasonNotice(s.err, indexFailed)
	}
	for len(parts) > 1 && len("SYNC UNCHANGED - "+strings.Join(parts, " - ")) > noticeMax {
		parts = parts[1:]
	}
	return fitNotice("SYNC UNCHANGED - "+strings.Join(parts, " - "), noticeMax)
}

// syncChangedNotice is the on-screen text for a change that skipped something on
// the way: M passing over a mode that cannot be used, or R passing over rates that
// do not fit the packets. A change that skipped nothing needs no notice; the sync
// line shows it.
func syncChangedNotice(chosen syncMode, skips []syncSkip, indexFailed bool) string {
	if len(skips) == 0 {
		return ""
	}
	same := true
	for _, s := range skips {
		same = same && s.mode == chosen
	}
	if same { // The rate key stepping over rates.
		unit := "RATES"
		if len(skips) == 1 {
			unit = "RATE"
		}
		return fmt.Sprintf("SKIPPED %d %s THAT DO NOT FIT PACKETS", len(skips), unit)
	}
	s := skips[0]
	return fitNotice(fmt.Sprintf("%s - SKIPPED %s: %s", strings.ToUpper(chosen.String()), modeNotice(s.mode), reasonNotice(s.err, indexFailed)), noticeMax)
}

// indexPhase is where the optional packet index stands.
type indexPhase int

const (
	indexBuilding indexPhase = iota // Probing the files, or built and waiting to install.
	indexReady                      // Installed: anchored modes available.
	indexFailed                     // Probing failed: anchored modes unavailable.
)

// indexLine is the persistent index status, "" once the index is installed. It
// gives the file being probed and the time spent: ffprobe reports no progress, so
// elapsed time is the only honest measure.
func indexLine(phase indexPhase, side int, elapsed time.Duration) string {
	switch phase {
	case indexBuilding:
		return fmt.Sprintf("INDEXING PACKETS (%s) %d S", string("AB"[side&1]), int(elapsed.Seconds()))
	case indexFailed:
		return "INDEX UNAVAILABLE"
	}
	return ""
}

// noticeLine is the strip's extra line: a live notice wins over the index status.
func noticeLine(live string, index string) string {
	if live != "" {
		return live
	}
	return index
}

// controlNotice is the on-screen text for a control that returned an error: a
// refused sync change carries its own wording, anything else is shortened.
func controlNotice(err error) string {
	var u *syncUnchanged
	if errors.As(err, &u) {
		return u.notice
	}
	return fitNotice("CONTROL WARNING: "+err.Error(), noticeMax)
}

// spoken is a notice of the strip as a sentence for the help line, which has all letters.
func spoken(notice string) string {
	if notice == "" {
		return ""
	}
	if size, ok := strings.CutSuffix(notice, "%"); ok && strings.Trim(size, "0123456789") == "" { // The new size of the picture.
		return "Picture at " + size + " %"
	}
	parts := strings.Split(notice, " - ")
	for i, p := range parts {
		words := strings.Fields(strings.ToLower(p))
		for j, w := range words {
			switch {
			case w == "b" && (j == 0 || j+1 < len(words)): // The strip has A and B for the two sides.
				words[j] = "right"
			case w == "a" && j == 0:
				words[j] = "left"
			}
		}
		if p = strings.Join(words, " "); p != "" {
			parts[i] = strings.ToUpper(p[:1]) + p[1:]
		}
	}
	return strings.TrimSuffix(strings.Join(parts, ". "), ".")
}
