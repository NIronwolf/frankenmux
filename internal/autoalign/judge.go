// SPDX-License-Identifier: GPL-3.0-or-later

package autoalign

import (
	"context"
	"fmt"
	"math"
	"slices"
	"sort"

	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
)

// GateID names one gate of design note section 7.
type GateID int

const (
	G1Events GateID = iota + 1
	G2Matches
	G3Inliers
	G4Residual
	G5Spread
	G6Unique
	G7Null
	G8Clean
	G9Stable
	G10Valid
)

func (g GateID) String() string { return fmt.Sprintf("G%d", int(g)) }

// The failure messages of section 7.
var gateMessages = map[GateID]string{
	G1Events:   "too few events",
	G2Matches:  "too few matches",
	G3Inliers:  "most events do not line up",
	G4Residual: "residuals too large",
	G5Spread:   "too short a span, or too evenly spaced",
	G6Unique:   "ambiguous (more than one plausible explanation)",
	G7Null:     "no better than chance",
	G8Clean:    "strobing, or scan unreliable",
	G9Stable:   "residuals not stable: drift or a local excursion",
	G10Valid:   "alignment not valid for this kind",
}

// Message is the gate's failure message.
func (g GateID) Message() string { return gateMessages[g] }

// Gate is one gate's outcome on one piece.
type Gate struct {
	ID     GateID
	Passed bool
	// Skipped marks the null test of a piece that had already failed.
	Skipped bool
	// Margin reads as how far past the bar: at least 0.5 exactly when it passed.
	Margin float64
	Detail string // Measured values, for diagnostics.
}

func lowerMargin(value, threshold float64) float64 { return math.Min(1, value/(2*threshold)) }

func upperMargin(value, threshold float64) float64 {
	if value <= 0 {
		return 1
	}
	return math.Min(1, threshold/(2*value))
}

func passFail(ok bool) float64 {
	if ok {
		return 1
	}
	return 0
}

func gate(id GateID, passed bool, margin float64, format string, args ...any) Gate {
	// Rounding at the threshold must not separate the margin from the verdict.
	if passed {
		margin = math.Max(margin, 0.5)
	} else {
		margin = math.Min(margin, math.Nextafter(0.5, 0))
	}
	return Gate{ID: id, Passed: passed, Margin: margin, Detail: fmt.Sprintf(format, args...)}
}

// Pair is one matched hard event.
type Pair struct {
	A, B         float64 // Local PTS on each side: real picture starts.
	KindA, KindB Kind
}

// Candidate is one stretch of matched events and what the gates said about it.
// A candidate alone is diagnostics, not a suggestion: only a Piece carries an
// alignment.
type Candidate struct {
	Span    [2]float64 // First and last matched A time.
	Kind    timeline.Kind
	Ratio   float64 // r in u = r*t + o.
	Offset  float64 // o, fitted over the matched events.
	Picture float64 // One picture of the slower grid, in seconds (tau).
	Pairs   []Pair
	Gates   []Gate
	// Confidence is the smallest gate margin: at least 0.5 exactly when every
	// gate passed. The gates decide, not this number.
	Confidence float64

	anchor Pair // The provisional anchor.
	// Between files of one rate: the picture offset most pairs share, which
	// whatever anchor is applied must keep.
	offset  int
	indexed bool
}

// Failed returns the first failing gate, or false when all passed.
func (c Candidate) Failed() (GateID, bool) {
	for _, g := range c.Gates {
		if !g.Passed && !g.Skipped {
			return g.ID, true
		}
	}
	return 0, false
}

func (c Candidate) eventPairs() [][2]float64 {
	out := make([][2]float64, len(c.Pairs))
	for i, p := range c.Pairs {
		out[i] = [2]float64{p.A, p.B}
	}
	return out
}

// matcher holds what every piece is judged against.
type matcher struct {
	a, b               Signature
	pa, pb             []point
	scannedA, scannedB []Span
	watchedA, watchedB []Span // Observed changes, without flicker.
	ev                 *evidence
	tau                float64
	widest             float64 // Largest tolerance of any matchable event.
	ratios             []float64
	cadences           [2]float64
	global             []hypothesis
	p                  Params
	voter              voter
}

// times returns the A and B times of matched pairs.
func (m *matcher) times(pairs []match) (t, u []float64) {
	t, u = make([]float64, len(pairs)), make([]float64, len(pairs))
	for i, v := range pairs {
		t[i], u[i] = m.pa[v.i].t, m.pb[v.j].t
	}
	return t, u
}

// fit is the offset of ratio r over matched pairs, and the sum of residuals.
func fit(t, u []float64, r float64) (offset, residual float64) {
	d := make([]float64, len(t))
	for i := range t {
		d[i] = u[i] - r*t[i]
	}
	offset = median(d)
	for _, v := range d {
		residual += math.Abs(v - offset)
	}
	return offset, residual
}

// choose picks, among the ratios equivalent to chain hypothesis h on this piece's
// own interval, the one with the smaller residuals; a tie keeps ratio 1.
func (m *matcher) choose(pairs []match, h hypothesis) hypothesis {
	t, u := m.times(pairs)
	offset, residual := fit(t, u, h.r)
	own := hypothesis{h.r, offset}
	best, bestResidual := own, residual
	for _, r := range m.ratios {
		offset, residual := fit(t, u, r)
		other := hypothesis{r, offset}
		if r == h.r || !equivalent(other, own, t[0], t[len(t)-1], m.tau) {
			continue
		}
		if residual < bestResidual-1e-9 || r == 1 && residual <= bestResidual+1e-9 {
			best, bestResidual = other, residual
		}
	}
	return best
}

// covered is the eligibility of the assignment and of every score.
func (m *matcher) covered(h hypothesis, t, u float64) bool {
	return spanAt(m.scannedB, h.at(t), m.tau) >= 0 && spanAt(m.scannedA, (u-h.o)/h.r, m.tau) >= 0
}

// contrary returns, between two matched pairs, the hard events of each side that
// the other side shows nothing for although its changes there were observed.
// They are evidence that the alignment does not hold in between.
func (m *matcher) contrary(h hypothesis, t0, t1, u0, u1 float64) (a, b []float64) {
	strays := func(own []point, lo, hi float64, other []point, watched []Span, predict func(float64) float64) (out []float64) {
		for i := sort.Search(len(own), func(i int) bool { return own[i].t > lo }); i < len(own) && own[i].t < hi; i++ {
			v := own[i]
			at := predict(v.t)
			if v.gradual {
				continue
			}
			if s := spanAt(watched, at, 0); s < 0 || at-2*m.tau < watched[s].Start || at+2*m.tau > watched[s].End {
				continue
			}
			// Any event there explains it, a ramp seen as such included.
			explained := false
			for j := sort.Search(len(other), func(j int) bool { return other[j].t >= at-m.widest-1e-9 }); j < len(other) && other[j].t <= at+m.widest+1e-9; j++ {
				explained = explained || math.Abs(other[j].t-at) <= math.Max(v.tol, other[j].tol)+1e-9
			}
			if !explained {
				out = append(out, v.t)
			}
		}
		return out
	}
	a = strays(m.pa, t0, t1, m.pb, m.watchedB, h.at)
	b = strays(m.pb, u0, u1, m.pa, m.watchedA, func(u float64) float64 { return (u - h.o) / h.r })
	return a, b
}

// bridged reports whether two matched pairs may stay in one piece despite the
// strays between them.
func (m *matcher) bridged(h hypothesis, a, b []float64) bool {
	p := m.p.Match
	if min(len(a), len(b)) >= p.ContraryBoth || max(len(a), len(b)) >= p.ContraryOne {
		return false
	}
	// Look for another offset that pairs neighbouring strays of one side with
	// neighbouring strays of the other: what an excursion looks like.
	run := p.ContraryAgree
	for i := 0; i+run <= len(a); i++ {
		for j := 0; j+run <= len(b); j++ {
			offset, k := b[j]-h.at(a[i]), 1
			for k < run && math.Abs(b[j+k]-h.at(a[i+k])-offset) <= m.tau+1e-9 {
				k++
			}
			if k == run {
				return false
			}
		}
	}
	return true
}

// overlap is the A time scanned on both sides under h.
func (m *matcher) overlap(h hypothesis) []Span {
	return intersect(m.scannedA, mapSpans(m.scannedB, h.r, h.o))
}

// pieceEvents returns the hard event times of each side inside the piece's
// interval and the compared overlap.
func (m *matcher) pieceEvents(h hypothesis, t0, t1 float64) (a, b []float64) {
	overlap := m.overlap(h)
	for _, p := range m.pa {
		if !p.gradual && p.t >= t0-sliver && p.t <= t1+sliver && spanAt(overlap, p.t, m.tau) >= 0 {
			a = append(a, p.t)
		}
	}
	for _, p := range m.pb {
		if !p.gradual && p.t >= h.at(t0)-m.tau && p.t <= h.at(t1)+m.tau && spanAt(overlap, (p.t-h.o)/h.r, m.tau) >= 0 {
			b = append(b, p.t)
		}
	}
	return a, b
}

// within returns the points with times in [lo, hi].
func within(p []point, lo, hi float64) []point {
	var out []point
	for _, v := range p {
		if v.t >= lo && v.t <= hi {
			out = append(out, v)
		}
	}
	return out
}

// gapCVWithin is the gap CV of matched times t (A) and u (B), counting only gaps
// whose changes were observed throughout on both sides: across unmeasured time
// the spacing of events is unknown.
func gapCVWithin(t, u []float64, watchedA, watchedB []Span) (float64, int) {
	same := func(s []Span, x, y float64) bool {
		at := spanAt(s, x, frameSnap)
		return at >= 0 && at == spanAt(s, y, frameSnap)
	}
	var g []float64
	for i := 1; i < len(t); i++ {
		if same(watchedA, t[i-1], t[i]) && same(watchedB, u[i-1], u[i]) {
			g = append(g, t[i]-t[i-1])
		}
	}
	return gapCV(g), len(g)
}

func (m *matcher) alignment(h hypothesis, anchor Pair, span [2]float64) timeline.FrameAlignment {
	a := timeline.FrameAlignment{Kind: timeline.TimestampOffset, Anchors: [2]float64{anchor.A, anchor.B}, Range: timeline.Range{span[0], span[1]}}
	if h.r != 1 {
		a.Kind, a.Cadences = timeline.OrdinalCadence, m.cadences
	}
	return a
}

// provisional is the median matched pair by A time, the earlier of two.
func provisional(p []Pair) Pair { return p[(len(p)-1)/2] }

// sameRate is how far two picture rates may differ and still number pictures
// alike: 24000/1001 written as 23.976.
const sameRate = 1e-4

// anchor sets the candidate's provisional anchor. It is the median pair, with
// two exceptions.
//
// Between files of one rate, rounded timestamps put some pairs a millisecond to
// the wrong side of a picture boundary. There it is the matched pair nearest the
// median (by order, the earlier first) whose mapping keeps the picture offset on
// every picture of the piece; failing that, the two pictures that offset apart
// nearest the median whose mapping does. When no anchor can, the median stays
// and the pictures it gets wrong are left unverified.
//
// Elsewhere there is no picture offset to keep. When the median is inside the
// envelope but shows a matched event more than a picture from its match, it is
// the nearest pair that does neither. A median outside the envelope is not
// replaced, so that no piece G4 or G9 would refuse gets past them this way.
func (m *matcher) anchor(c *Candidate, h hypothesis) {
	c.anchor = provisional(c.Pairs)
	if h.r == 1 && math.Abs(m.cadences[0]/m.cadences[1]-1) <= sameRate {
		c.offset, c.indexed = m.ev.pictureOffset(c.Pairs)
	}
	if !c.indexed {
		m.anchorShown(c, h)
		return
	}
	tried := map[int64]bool{} // By time offset, which is all the mapping depends on.
	keeps := func(v Pair) bool {
		shift := int64(math.Round((v.B - v.A) * 1e7))
		if tried[shift] {
			return false
		}
		tried[shift] = true
		return m.ev.keeps(m.alignment(h, v, c.Span), c.offset, c.Span[0], c.Span[1])
	}
	middle := (len(c.Pairs) - 1) / 2
	for step := range len(c.Pairs) {
		for _, i := range []int{middle - step, middle + step} {
			if i < 0 || i >= len(c.Pairs) {
				continue
			}
			if a, b, ok := m.ev.indices(c.Pairs[i]); ok && a-b == c.offset && keeps(c.Pairs[i]) {
				c.anchor = c.Pairs[i]
				return
			}
		}
	}
	a, b := m.ev.sources[0].Frames, m.ev.sources[1].Frames
	at, _ := a.At(c.anchor.A)
	first, _ := a.At(c.Span[0])
	last, _ := a.At(c.Span[1])
	for step := range last - first + 1 {
		for _, n := range []int{at - step, at + step} {
			if n < first || n > last || n-c.offset < 0 || n-c.offset >= len(b) {
				continue
			}
			if v := (Pair{A: a[n].Start, B: b[n-c.offset].Start}); keeps(v) {
				c.anchor = v
				return
			}
		}
	}
}

// anchorShown moves the anchor off a median that selects a wrong picture at a
// matched event.
func (m *matcher) anchorShown(c *Candidate, h hypothesis) {
	pairs := c.eventPairs()
	median := m.alignment(h, c.anchor, c.Span)
	if median.CheckMatches(pairs, m.tau) != nil || m.ev.selected(median, pairs, m.tau) == nil {
		return
	}
	tried := map[int64]bool{}
	middle := (len(c.Pairs) - 1) / 2
	for step := range len(c.Pairs) {
		for _, i := range []int{middle - step, middle + step} {
			if i < 0 || i >= len(c.Pairs) {
				continue
			}
			v := c.Pairs[i]
			// The mapping of a timestamp offset depends on the time offset only.
			if shift := int64(math.Round((v.B - h.r*v.A) * 1e7)); !tried[shift] {
				tried[shift] = true
				if m.ev.stable(m.alignment(h, v, c.Span), pairs, m.tau) == nil {
					c.anchor = v
					return
				}
			}
		}
	}
}

// judge runs every gate on one piece with hypothesis h.
func (m *matcher) judge(ctx context.Context, matches []match, h hypothesis) (Candidate, error) {
	g := m.p.Gates
	t, u := m.times(matches)
	n := len(matches)
	t0, t1 := t[0], t[n-1]
	c := Candidate{Span: [2]float64{t0, t1}, Ratio: h.r, Offset: h.o, Picture: m.tau}
	for i := range matches {
		a, b := Kind(Cut), Kind(Cut)
		for _, e := range m.a.Events {
			if e.PTS == t[i] && e.Hard() {
				a = e.Kind
			}
		}
		for _, e := range m.b.Events {
			if e.PTS == u[i] && e.Hard() {
				b = e.Kind
			}
		}
		c.Pairs = append(c.Pairs, Pair{t[i], u[i], a, b})
	}
	m.anchor(&c, h)
	align := m.alignment(h, c.anchor, c.Span)
	c.Kind = align.Kind

	eventsA, eventsB := m.pieceEvents(h, t0, t1)
	fewest := min(len(eventsA), len(eventsB))
	c.Gates = append(c.Gates,
		gate(G1Events, fewest >= g.MinEvents, lowerMargin(float64(fewest), float64(g.MinEvents)), "%d and %d hard events", len(eventsA), len(eventsB)),
		gate(G2Matches, n >= g.MinMatches, lowerMargin(float64(n), float64(g.MinMatches)), "%d matched", n))
	inliers := 0.0
	if fewest > 0 {
		inliers = float64(n) / float64(fewest)
	}
	c.Gates = append(c.Gates, gate(G3Inliers, inliers >= g.MinInliers, lowerMargin(inliers, g.MinInliers), "%.0f%% of %d", inliers*100, fewest))

	square, worst := 0.0, 0.0
	for i := range t {
		r := u[i] - h.at(t[i])
		square += r * r
		worst = math.Max(worst, math.Abs(u[i]-(align.Anchors[1]+h.r*(t[i]-align.Anchors[0]))))
	}
	rms := math.Sqrt(square/float64(n)) / m.tau
	worst /= m.tau
	c.Gates = append(c.Gates, gate(G4Residual, rms <= g.MaxRMS+1e-9 && worst <= g.MaxResidual+1e-9,
		math.Min(upperMargin(rms, g.MaxRMS), passFail(worst <= g.MaxResidual+1e-9)), "RMS %.2f, worst %.2f pictures", rms, worst))

	span := t1 - t0
	cv, gapsUsed := gapCVWithin(t, u, m.a.watched(m.p.Detect), m.b.watched(m.p.Detect))
	c.Gates = append(c.Gates, gate(G5Spread, span >= g.MinSpan && gapsUsed >= g.MinGaps && cv >= g.MinGapCV,
		math.Min(lowerMargin(span, g.MinSpan), lowerMargin(cv, g.MinGapCV)), "span %.1f s, gap CV %.2f over %d gaps", span, cv, gapsUsed))

	piece := within(m.pa, t0-sliver, t1+sliver)
	own := weigh(piece, m.pb, h, m.p.Match.GradualWeight, m.covered)
	// A competitor must not hide behind the global peak list, so the piece's own
	// events are voted again.
	competitors := slices.Clone(m.global)
	for _, r := range m.ratios {
		competitors = append(competitors, m.voter.vote(piece, m.pb, r, m.tau, m.p.Match.GradualWeight, 1, m.p.Match.Peaks)...)
	}
	runnerUp := 0.0
	for _, other := range competitors {
		if !equivalent(other, h, t0, t1, m.tau) {
			runnerUp = math.Max(runnerUp, weigh(piece, m.pb, other, m.p.Match.GradualWeight, m.covered))
		}
	}
	share := 1.0
	if own > 0 {
		share = runnerUp / own
	}
	c.Gates = append(c.Gates, gate(G6Unique, share <= g.MaxRunnerUp+1e-9, upperMargin(share, g.MaxRunnerUp), "runner-up %.1f of %.1f", runnerUp, own))

	if _, failed := c.Failed(); failed {
		c.Gates = append(c.Gates, Gate{ID: G7Null, Skipped: true, Detail: "not run: an earlier gate failed"})
	} else {
		nullA, nullB := m.eligiblePoints(piece, h, t0, t1)
		score := weigh(nullA, nullB, h, m.p.Match.GradualWeight, m.covered)
		best, err := m.null(ctx, nullA, nullB, h, t0, t1, score)
		if err != nil {
			return c, err
		}
		over := math.Inf(1)
		if best > 0 {
			over = score / best
		}
		c.Gates = append(c.Gates, gate(G7Null, over >= g.MinOverNull, lowerMargin(over, g.MinOverNull), "score %.1f, best null %.1f", score, best))
	}

	// Loss and flicker are counted over the overlap the alignment projects.
	lost, flicker := m.ev.unclean(align, t0, t1)
	c.Gates = append(c.Gates, gate(G8Clean, lost <= g.MaxLost && flicker <= g.MaxFlicker,
		math.Min(upperMargin(lost, g.MaxLost), upperMargin(flicker, g.MaxFlicker)), "%.1f%% lost, %.1f%% flicker", lost*100, flicker*100))

	// G9 and G10 are internal/sync's own envelope and validation, so a proposal
	// and the applied alignment are judged by the same code.
	err := m.ev.stable(align, c.eventPairs(), m.tau)
	c.Gates = append(c.Gates, gate(G9Stable, err == nil, passFail(err == nil), "%s", errText(err)))
	err = align.Validate([2]timeline.Source{m.a.Source, m.b.Source})
	c.Gates = append(c.Gates, gate(G10Valid, err == nil, passFail(err == nil), "%s", errText(err)))

	c.Confidence = 1
	for _, v := range c.Gates {
		if !v.Skipped {
			c.Confidence = math.Min(c.Confidence, v.Margin)
		}
	}
	return c, nil
}

func errText(err error) string {
	if err == nil {
		return "ok"
	}
	return err.Error()
}
