// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"fmt"
	"math"
	"slices"
	"sort"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/autoalign"
	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
)

// Reviewing a suggested alignment (issue 88, docs/design/auto-alignment.md section
// 10): the user steps through the matched cuts, compares the pictures by eye, and
// accepts or goes back. This file holds the review's state, its keys and its
// words; render.go supplies what they do to the players.

// Keys of the review. GLFW key codes.
const (
	keySuggest   = 83  // S
	keyNextCut   = 78  // N
	keyPrevCut   = 80  // P
	keyGoBack    = 259 // Backspace
	keyAcceptCut = keySetAnchor
)

// isReviewKey reports whether a key belongs to the suggestion controls alone.
// Enter does too while a review is open, and is the anchor key otherwise.
func isReviewKey(key int) bool {
	return key == keySuggest || key == keyNextCut || key == keyPrevCut || key == keyGoBack
}

// syncRelation is everything that says how B follows A.
type syncRelation struct {
	mode       syncMode
	alignment  *timeline.FrameAlignment
	override   [2]float64
	offsetB    float64
	fps        [2]float64          // Declared cadences; zero in timestamp mode.
	unverified []autoalign.Stretch // Of an accepted suggestion, by A time.
}

// reviewPlace is where a review was opened, so that going back is exact.
type reviewPlace struct {
	relation syncRelation
	at       [2]float64 // The pictures on screen.
	aligning bool       // They were a pair stepped by hand, not yet adopted.
	playing  bool
}

// reviewControls is what a review can do to the players.
type reviewControls struct {
	show  func(at [2]float64) error     // Show a pair, paused. The relation in force stays.
	apply func(p autoalign.Piece) error // Make p the relation. On an error nothing changed.
	leave func(resume bool) error       // Restore the place and relation the review was opened at.
}

// alignReview is an open review. The zero value is closed.
type alignReview struct {
	pieces     []autoalign.Piece // Best first.
	piece, cut int
}

func (r *alignReview) active() bool { return len(r.pieces) > 0 }

func (r *alignReview) current() autoalign.Pair { return r.pieces[r.piece].Pairs[r.cut] }

func (r *alignReview) show(c reviewControls) error {
	v := r.current()
	return c.show([2]float64{v.A, v.B})
}

// open starts at the matched cut nearest playhead, A's position.
func (r *alignReview) open(pieces []autoalign.Piece, playhead float64, c reviewControls) error {
	*r = alignReview{pieces: slices.Clone(pieces)}
	sort.SliceStable(r.pieces, func(i, j int) bool { return len(r.pieces[i].Pairs) > len(r.pieces[j].Pairs) })
	for i, v := range r.pieces[0].Pairs {
		if math.Abs(v.A-playhead) < math.Abs(r.current().A-playhead) {
			r.cut = i
		}
	}
	if err := r.show(c); err != nil {
		*r = alignReview{}
		_ = c.leave(true)
		return err
	}
	return nil
}

// key acts on a key while the review is open. Every key that is not the review's
// and changes the pictures ends the review first, back where it was opened and
// paused, and then does its own work (handled is false): nothing but Enter can
// make a suggestion stick.
func (r *alignReview) key(key, shift int, c reviewControls) (handled bool, err error) {
	if key == 0 || isUIKey(key) {
		return false, nil
	}
	cuts := len(r.pieces[r.piece].Pairs)
	switch key {
	case keyNextCut:
		r.cut = (r.cut + 1) % cuts
		if shift == 1 {
			r.cut = cuts - 1
		}
		return true, r.show(c)
	case keyPrevCut:
		r.cut = (r.cut + cuts - 1) % cuts
		if shift == 1 {
			r.cut = 0
		}
		return true, r.show(c)
	case keySuggest:
		r.piece, r.cut = (r.piece+1)%len(r.pieces), 0
		return true, r.show(c)
	case keyAcceptCut:
		if err := c.apply(r.pieces[r.piece]); err != nil {
			return true, err
		}
		*r = alignReview{}
		return true, nil
	}
	*r = alignReview{}
	err = c.leave(key == keyGoBack)
	return key == keyGoBack || err != nil, err
}

// asAccepted replaces the B time of every matched cut by the picture the
// suggestion maps A's to, which can be a neighbour of the matched one: the review
// must show the pairs that accepting gives.
func asAccepted(p autoalign.Piece, src [2]timeline.Source) autoalign.Piece {
	p.Pairs = slices.Clone(p.Pairs)
	for i, v := range p.Pairs {
		if b, ok := p.Alignment.Target(src, v.A); ok {
			p.Pairs[i].B = b
		}
	}
	return p
}

// clockText is a file position as H:MM:SS.
func clockText(seconds float64) string {
	s := int(math.Max(0, seconds))
	return fmt.Sprintf("%d:%02d:%02d", s/3600, s/60%60, s%60)
}

func rangeClock(r timeline.Range) string { return "A " + clockText(r[0]) + " TO " + clockText(r[1]) }

// lines are the status strip's two lines about the review: what is suggested, and
// what to do, or the notice on screen. They never call the pictures verified: matched cuts are evidence
// about timing, and the user's eyes are what confirms.
func (r *alignReview) lines(notice string) string {
	p := r.pieces[r.piece]
	text := "SUGGESTED"
	if len(r.pieces) > 1 {
		text += fmt.Sprintf(" %d OF %d (S: NEXT)", r.piece+1, len(r.pieces))
	}
	switch shift := p.Alignment.Anchors[1] - p.Alignment.Anchors[0]; {
	case p.Alignment.Kind == timeline.OrdinalCadence:
		text += fmt.Sprintf(": B AT %.3fx SPEED", p.Alignment.Speed())
	case shift > 5e-4:
		text += fmt.Sprintf(": B %.3f S LATER", shift)
	case shift < -5e-4:
		text += fmt.Sprintf(": B %.3f S EARLIER", -shift)
	default:
		text += ": NO OFFSET"
	}
	text += " - " + rangeClock(p.Alignment.Range)
	open := 0.0
	for _, v := range p.Unverified {
		open += v.End - v.Start
	}
	if open >= 1 {
		text += " - UNVERIFIED " + clockText(open)
	}
	text += fmt.Sprintf(" - SCORE %.2f", p.Confidence)
	if notice != "" {
		return text + "\n" + notice
	}
	return text + fmt.Sprintf("\nCUT %d OF %d SAME PICTURE? N NEXT - ENTER ACCEPT - BACKSPACE BACK", r.cut+1, len(p.Pairs))
}

// noSuggestionNotice says in plain words why nothing is suggested.
func noSuggestionNotice(reason string, measuring bool) string {
	if !measuring {
		return "NO SUGGESTION - BRIGHTNESS MEASURING IS OFF FOR THIS SESSION"
	}
	switch reason {
	case autoalign.G1Events.Message(), autoalign.G2Matches.Message(), autoalign.G5Spread.Message():
		return "NO SUGGESTION YET - NOT ENOUGH CUTS SEEN - WATCH MORE OF BOTH FILES"
	case autoalign.G3Inliers.Message(), autoalign.G7Null.Message():
		return "NO SUGGESTION YET - TOO FEW CUTS LINE UP - WATCH MORE OF BOTH FILES"
	case autoalign.G4Residual.Message(), autoalign.G9Stable.Message():
		return "NO SUGGESTION - THE CUTS LINE UP ONLY ROUGHLY - TRY ANOTHER PART"
	case autoalign.G6Unique.Message():
		return "NO SUGGESTION - MORE THAN ONE ALIGNMENT FITS - TRY ANOTHER PART"
	case autoalign.G8Clean.Message():
		return "NO SUGGESTION - FLICKER OR EVENLY SPACED CUTS - TRY ANOTHER PART"
	}
	return fitNotice("NO SUGGESTION - "+reason, noticeMax)
}

// unverifiedAt reports whether A's position is in a stretch the accepted
// suggestion maps without evidence (ADR 0004 point 4).
func unverifiedAt(s []autoalign.Stretch, t float64) bool {
	i := sort.Search(len(s), func(i int) bool { return s[i].End > t+1e-3 })
	return i < len(s) && t >= s[i].Start-1e-3
}
