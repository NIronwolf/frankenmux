// SPDX-License-Identifier: GPL-3.0-or-later

// Package autoalign suggests a viewing alignment between two files from the
// brightness of pictures that were actually shown (design note
// docs/design/auto-alignment.md): detect cuts, flashes and fades on each side,
// match them, split the matches into pieces and judge each piece. It applies
// nothing. When the evidence is too thin, too regular or ambiguous it proposes
// nothing and says why.
//
// A suggestion is a hypothesis about timing and needs visual confirmation. Only
// the times of brightness changes are compared, never what the pictures show:
// two different sets of pictures cut at the same moments (another language's
// opening, a re-shot scene on the same cue sheet) match as well as the same
// pictures do, and Consistent then says only that the timing held up.
package autoalign

import (
	"context"
	"fmt"
	"math"
	"math/big"
	"slices"
	"sort"

	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
)

// Why names the reason a stretch of A is not Consistent.
type Why int

const (
	Hole         Why = iota // Not measured on both sides.
	Quiet                   // No events speak for it, inside a Range.
	Unbacked                // Measured, but no matched events around it without a hole.
	Boundary                // Between pieces with different alignments.
	LongGap                 // A scanned gap too long to bridge.
	Unmatched               // Events present, none lines up.
	Lost                    // Played on a side, but not measured.
	Seam                    // Measured, but the change into the picture was not observed.
	Strobe                  // Flicker on a side.
	Contradicted            // Matches or events in between speak against the mapping.
	OtherPicture            // The anchor shows another picture than the matches stand for.
	Busy                    // Change too high on a side for a cut to have been seen.

	consistent Why = -1
)

func (w Why) String() string {
	return [...]string{"hole", "quiet", "unbacked", "uncertain boundary", "long gap", "unmatched", "lost", "unseen change", "flicker", "contradicted", "another picture", "busy"}[w]
}

// Stretch is a span of A time with its reason.
type Stretch struct {
	Span
	Why Why
}

// Piece is one suggestion: an alignment scoped to a Range (ADR 0004).
type Piece struct {
	Candidate
	// Alignment has the provisional anchor, and Range the hull of the matched
	// events. Nothing outside the Range has a mapping.
	Alignment timeline.FrameAlignment
	// Consistent and Unverified divide the pictures of the Range.
	//
	// Consistent means measured on both sides, quiet enough that a cut there would
	// have been seen, and consistent with the matched landmarks around it. It does
	// not mean picture-exact: an edit with no detected event between two
	// landmarks is consistent too (design note 6.5), and at different rates a
	// picture is only held within one slower-grid picture.
	//
	// Pairs are matched timing landmarks: times at which both sides changed.
	// Matching establishes that timing, not that the pictures are the same, so
	// only the user's review confirms pictures.
	//
	// Unverified time is mapped on the assumption that the alignment holds, and
	// must be shown as UNVERIFIED.
	Consistent []Span
	Unverified []Stretch
	// Drift is a least-squares estimate relative to the nominal ratio, for
	// display only. It is not an error bound.
	DriftPPM, DriftErrorPPM float64
	Drifting                bool
	// EditStep is the offset change from the previous piece of the same ratio:
	// positive when B has extra content. Zero when there is no edit label.
	EditStep float64

	sources      [2]timeline.Source
	ev           *evidence
	contradicted []Span  // A time between matches that evidence speaks against.
	quietOver    float64 // A longer stretch between matches is quiet.
}

// Land is the piece under anchors that were actually landed (design note 6.6).
// The alignment's validation, its envelope, the B picture it selects at every
// matched event, the picture offset of equal rates and the clean gate are judged
// again, and Consistent is computed for the new mapping. The piece itself is not
// changed. Anchors with the piece's own time offset land with the same warnings
// the piece carries; success is not a confirmation of the pictures.
func (p Piece) Land(anchors [2]float64) (Piece, error) {
	q := p
	q.Alignment.Anchors = anchors
	if err := q.Alignment.Validate(q.sources); err != nil {
		return Piece{}, err
	}
	if err := q.ev.stable(q.Alignment, q.eventPairs(), q.Picture); err != nil {
		return Piece{}, err
	}
	// Anchors that map as the piece already does are not refused for it: what
	// that mapping gets wrong is already unverified.
	if q.indexed && math.Abs((anchors[1]-anchors[0])-(p.Alignment.Anchors[1]-p.Alignment.Anchors[0])) > 1e-7 && !q.ev.keeps(q.Alignment, q.offset, q.Span[0], q.Span[1]) {
		return Piece{}, fmt.Errorf("anchored at %.3f, some pictures are not the ones the matches stand for", anchors[0])
	}
	if lost, flicker := q.ev.unclean(q.Alignment, q.Span[0], q.Span[1]); lost > q.ev.maxLost || flicker > q.ev.maxFlick {
		return Piece{}, fmt.Errorf("%s: %.1f%% lost, %.1f%% flicker", G8Clean.Message(), lost*100, flicker*100)
	}
	q.cover()
	return q, nil
}

// LandingAnchor returns the piece anchored at the matched pair nearest the
// playhead (A local time) whose mapping shows every matched event as it should:
// pairs inside the envelope that select a wrong picture at one, or between files
// of one rate do not keep the picture offset, are passed over. If every pair is,
// or the first that is not does not land, it returns the piece with its
// provisional anchor and fellBack says why: tell the user.
//
// A landing is where the hypothesis is applied, not a confirmation of it.
func (p Piece) LandingAnchor(playhead float64) (landed Piece, fellBack error) {
	near := slices.Clone(p.Pairs)
	sort.SliceStable(near, func(i, j int) bool { return math.Abs(near[i].A-playhead) < math.Abs(near[j].A-playhead) })
	pairs := p.eventPairs()
	judged := map[int64]error{} // By time offset and ratio, which is all the mapping depends on.
	var passed error
	for _, v := range near {
		a := p.Alignment
		a.Anchors = [2]float64{v.A, v.B}
		shift := int64(math.Round((v.B - a.Speed()*v.A) * 1e7))
		err, known := judged[shift]
		if !known || a.Kind == timeline.OrdinalCadence { // Which counts from the anchor's picture.
			switch {
			case p.indexed && !p.ev.keeps(a, p.offset, p.Span[0], p.Span[1]):
				err = fmt.Errorf("anchored at %.3f, some pictures are not the ones the matches stand for", v.A)
			case a.CheckMatches(pairs, p.Picture) == nil: // Else it is tried, and fails.
				err = p.ev.selected(a, pairs, p.Picture)
			default:
				err = nil
			}
			judged[shift] = err
		}
		if err != nil {
			if passed == nil {
				passed = err
			}
			continue
		}
		if landed, err = p.Land(a.Anchors); err != nil {
			return p, err
		}
		return landed, nil
	}
	return p, passed
}

// cover divides the Range into consistent and unverified time, picture by picture
// through the piece's alignment.
func (p *Piece) cover() {
	frames := p.sources[0].Frames
	type picture struct {
		Span
		why Why
	}
	var pictures []picture
	previous := -1
	for n, f := range frames {
		if f.Start < p.Span[0]-frameSnap || f.Start > p.Span[1]+frameSnap {
			continue
		}
		j, ok := p.ev.shows(p.Alignment, n)
		why := p.ev.label(n, j, ok, previous)
		if why == consistent && p.indexed && j != n-p.offset {
			why = OtherPicture
		}
		pictures = append(pictures, picture{Span{f.Start, f.End}, why})
		previous = -1
		if ok {
			previous = j
		}
	}
	// Between two neighbouring matches: quiet when long, backed when nothing in
	// between is a hole.
	var quiet, backed []Span
	i := 0
	for k := 1; k < len(p.Pairs); k++ {
		between := Span{p.Pairs[k-1].A, p.Pairs[k].A}
		compared, holed := 0.0, false
		for ; i < len(pictures) && pictures[i].Start < between.End-frameSnap; i++ {
			if pictures[i].why == Hole {
				holed = true
			} else {
				compared += pictures[i].End - pictures[i].Start
			}
		}
		switch {
		case compared > p.quietOver:
			quiet = append(quiet, between)
		case !holed:
			backed = append(backed, between)
		}
	}
	quiet, backed = normalize(quiet), normalize(backed)
	p.Consistent, p.Unverified = nil, nil
	for _, v := range pictures {
		// The last matched picture belongs to the interval that ends at it.
		why, at := v.why, math.Min(v.Start+(v.End-v.Start)/2, p.Span[1]-sliver)
		if why == consistent {
			switch {
			case spanAt(p.contradicted, at, 0) >= 0:
				why = Contradicted
			case spanAt(quiet, at, 0) >= 0:
				why = Quiet
			case spanAt(backed, at, 0) < 0:
				why = Unbacked
			}
		}
		if why == consistent {
			p.Consistent = append(p.Consistent, v.Span)
		} else if n := len(p.Unverified); n > 0 && p.Unverified[n-1].Why == why && v.Start <= p.Unverified[n-1].End+sliver {
			p.Unverified[n-1].End = v.End
		} else {
			p.Unverified = append(p.Unverified, Stretch{v.Span, why})
		}
	}
	p.Consistent = normalize(p.Consistent)
}

// Result is the outcome of one search.
type Result struct {
	Pieces []Piece // Suggestions, by A time. Empty when nothing is proposed.
	// Rejected are candidates that failed a gate: diagnostics, not suggestions.
	Rejected []Candidate
	// Regions are the stretches of A outside every Range.
	Regions []Stretch
	// Reason is why nothing is proposed; empty when Pieces is not.
	Reason string
	A, B   Signature
}

// Suggest detects events on both sides and matches them. The error is only for
// invalid parameters and cancellation; refusing is a Result with a Reason.
func Suggest(ctx context.Context, a, b Side, p Params) (Result, error) {
	if err := p.validate(); err != nil {
		return Result{}, err
	}
	return Match(ctx, Detect(a, p), Detect(b, p), p)
}

// Match proposes alignments between two signatures.
func Match(ctx context.Context, a, b Signature, p Params) (Result, error) {
	res := Result{A: a, B: b}
	if err := p.validate(); err != nil {
		return res, err
	}
	if err := ctx.Err(); err != nil {
		return res, err
	}
	m, reason := prepare(a, b, p)
	if reason != "" {
		res.Reason = reason
		return res, nil
	}
	for _, r := range m.ratios {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		m.global = append(m.global, m.voter.vote(m.pa, m.pb, r, m.tau, p.Match.GradualWeight, p.Match.PeakPairs, p.Match.Peaks)...)
	}
	// A ratio left unsearched could hold the competitor that makes this ambiguous.
	if m.voter.capped {
		res.Reason = "offset search over the histogram limit"
		return res, nil
	}
	chain, _ := assign(m.pa, m.pb, m.global, p.Match.SwitchPenalty, p.Match.GradualWeight, m.covered)

	segments, breaks := m.split(chain)
	for _, s := range segments {
		if err := m.consider(ctx, &res, s, true); err != nil {
			return res, err
		}
	}
	if len(res.Pieces) == 0 {
		res.Reason = G2Matches.Message()
		most := 0
		for _, c := range res.Rejected {
			if id, failed := c.Failed(); failed && len(c.Pairs) > most {
				most, res.Reason = len(c.Pairs), id.Message()
			}
		}
	}
	m.label(&res)
	res.Regions = m.regions(res.Pieces, breaks)
	return res, nil
}

// prepare makes the checks that refuse a pair of files as a whole and sets up
// the matcher. reason is empty when matching may go on.
func prepare(a, b Signature, p Params) (m *matcher, reason string) {
	m = &matcher{a: a, b: b, p: p, scannedA: a.Scanned(), scannedB: b.Scanned()}
	m.ev = &evidence{sources: [2]timeline.Source{a.Source, b.Source}, maxLost: p.Gates.MaxLost, maxFlick: p.Gates.MaxFlicker}
	for i, s := range []Signature{a, b} {
		switch {
		case len(s.Source.Frames) == 0:
			return m, "no packet index"
		case s.Source.IncompleteTiming:
			return m, G8Clean.Message()
		case !orderly(s.Source.Frames):
			return m, "unusable packet index"
		case s.Rate.Num <= 0 || s.Rate.Den <= 0:
			return m, "unknown picture rate"
		}
		m.cadences[i] = s.Rate.Float()
		if m.cadences[i] < minRate || m.cadences[i] > maxRate {
			return m, "unusable picture rate"
		}
		if scanned := length(s.Scanned()); scanned > 0 && length(s.Flicker)/scanned > p.Gates.MaxFlicker {
			return m, G8Clean.Message()
		}
		m.ev.sides[i] = states(s)
		// Measurements with no picture have no position, so they are judged once
		// against the whole file rather than against each piece.
		total := s.Unresolved
		for _, v := range m.ev.sides[i] {
			if v&scanned != 0 {
				total++
			}
		}
		if total > 0 && float64(s.Unresolved)/float64(total) > p.Gates.MaxLost {
			return m, G8Clean.Message()
		}
	}
	m.tau = 1 / math.Min(m.cadences[0], m.cadences[1])
	m.pa, m.pb = points(a.Events, m.tau), points(b.Events, m.tau)
	for _, s := range [][]point{m.pa, m.pb} {
		hard := 0
		for _, v := range s {
			hard += boolInt(!v.gradual)
			m.widest = math.Max(m.widest, v.tol)
		}
		if hard < p.Gates.MinEvents {
			return m, G1Events.Message()
		}
	}
	m.ratios = []float64{1}
	// The ratio is built from the exact rationals, which may not fit a product in
	// 64 bits.
	ratio := new(big.Rat).Quo(big.NewRat(a.Rate.Num, a.Rate.Den), big.NewRat(b.Rate.Num, b.Rate.Den))
	if r, _ := ratio.Float64(); r != 1 {
		m.ratios = append(m.ratios, r)
	}
	m.watchedA = subtract(a.watched(p.Detect), a.Flicker)
	m.watchedB = subtract(b.watched(p.Detect), b.Flicker)

	return m, ""
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

// orderly reports whether the pictures are finite, have a length and follow one
// another.
func orderly(t timeline.Timeline) bool {
	for i, f := range t {
		if !timeline.Finite(f.Start) || !timeline.Finite(f.End) || !(f.End > f.Start) || i > 0 && !(f.Start >= t[i-1].End-frameSnap && f.Start > t[i-1].Start) {
			return false
		}
	}
	return true
}

// segment is a run of matched hard pairs under one chain hypothesis.
type segment struct {
	pairs []match
	h     hypothesis
}

// split cuts the chain into pieces (design note 6.3): at every change of
// hypothesis, at every scanned gap longer than Q_max, and where the events
// between two matches contradict the alignment. Holes never split. No matched
// pair is dropped: a stray one ends up in a piece of its own, which the gates
// refuse and Result.Rejected lists.
func (m *matcher) split(chain []match) (out []segment, breaks []Stretch) {
	var previous match
	for _, v := range chain {
		if m.pa[v.i].gradual {
			continue
		}
		if len(out) > 0 {
			h := m.global[previous.h]
			from, to := m.pa[previous.i].t, m.pa[v.i].t
			a, b := m.contrary(h, from, to, m.pb[previous.j].t, m.pb[v.j].t)
			switch {
			case v.h != previous.h:
				breaks = append(breaks, Stretch{Span{from, to}, Boundary})
			case length(clip(m.overlap(h), from, to)) > m.p.Match.MaxGapSeconds:
				breaks = append(breaks, Stretch{Span{from, to}, LongGap})
			case !m.bridged(h, a, b):
				breaks = append(breaks, Stretch{Span{from, to}, Unmatched})
			default:
				s := &out[len(out)-1]
				s.pairs = append(s.pairs, v)
				previous = v
				continue
			}
		}
		out = append(out, segment{[]match{v}, m.global[v.h]})
		previous = v
	}
	return out, breaks
}

// consider judges a segment and, when it fails, retries it once split at its
// largest internal gap.
func (m *matcher) consider(ctx context.Context, res *Result, s segment, retry bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	h := m.choose(s.pairs, s.h)
	c, err := m.judge(ctx, s.pairs, h)
	if err != nil {
		return err
	}
	if _, failed := c.Failed(); !failed {
		res.Pieces = append(res.Pieces, m.piece(c, h))
		return nil
	}
	if retry && len(s.pairs) > 1 {
		at, largest := 1, -1.0
		overlap := m.overlap(h)
		for i := 1; i < len(s.pairs); i++ {
			if g := length(clip(overlap, m.pa[s.pairs[i-1].i].t, m.pa[s.pairs[i].i].t)); g > largest {
				at, largest = i, g
			}
		}
		var halves Result
		for _, half := range []segment{{s.pairs[:at], s.h}, {s.pairs[at:], s.h}} {
			if err := m.consider(ctx, &halves, half, false); err != nil {
				return err
			}
		}
		if len(halves.Pieces) > 0 {
			res.Pieces = append(res.Pieces, halves.Pieces...)
			res.Rejected = append(res.Rejected, halves.Rejected...)
			return nil
		}
	}
	res.Rejected = append(res.Rejected, c)
	return nil
}

// quietOver is how long a stretch without a match is before it is quiet: long
// beside the usual spacing of A's events in the compared overlap.
func (m *matcher) quietOver(h hypothesis) float64 {
	overlap := intersect(m.a.watched(m.p.Detect), mapSpans(m.b.watched(m.p.Detect), h.r, h.o))
	var spacing []float64
	previous, at := 0.0, -1
	for _, v := range m.pa {
		if v.gradual {
			continue
		}
		s := spanAt(overlap, v.t, m.tau)
		if s >= 0 && s == at {
			spacing = append(spacing, v.t-previous)
		}
		previous, at = v.t, s
	}
	long := m.p.Match.QuietSeconds
	if len(spacing) > 0 {
		long = math.Max(long, m.p.Match.QuietFactor*median(spacing))
	}
	return long
}

// piece turns a passing candidate into a suggestion.
func (m *matcher) piece(c Candidate, h hypothesis) Piece {
	p := Piece{
		Candidate: c,
		Alignment: m.alignment(h, c.anchor, c.Span),
		sources:   m.ev.sources,
		ev:        m.ev,
		quietOver: m.quietOver(h),
	}
	// Fewer events speaking against a stretch than split it still keep it from
	// being Consistent, and so does a matched pair a picture off the offset the
	// others share.
	off := func(v Pair) bool {
		a, b, ok := m.ev.indices(v)
		return c.indexed && (!ok || a-b != c.offset)
	}
	for i := 1; i < len(c.Pairs); i++ {
		x, y := c.Pairs[i-1], c.Pairs[i]
		if a, b := m.contrary(h, x.A, y.A, x.B, y.B); off(x) || off(y) || len(a) >= 2 || len(b) >= 2 || len(a) == 1 && len(b) == 1 {
			p.contradicted = append(p.contradicted, Span{x.A, y.A})
		}
	}
	p.contradicted = normalize(p.contradicted)
	p.cover()

	// The drift estimate (6.4).
	n := float64(len(c.Pairs))
	var meanT, meanR float64
	for _, v := range c.Pairs {
		meanT += v.A / n
		meanR += (v.B - h.r*v.A) / n
	}
	var sxx, sxy float64
	for _, v := range c.Pairs {
		sxx += (v.A - meanT) * (v.A - meanT)
		sxy += (v.A - meanT) * (v.B - h.r*v.A - meanR)
	}
	if sxx > 0 {
		slope := sxy / sxx
		var square float64
		for _, v := range c.Pairs {
			e := v.B - h.r*v.A - meanR - slope*(v.A-meanT)
			square += e * e
		}
		sigma := math.Max(math.Sqrt(square/n), m.tau/math.Sqrt(12)) / math.Sqrt(sxx)
		p.DriftPPM, p.DriftErrorPPM = slope*1e6, sigma*1e6
		p.Drifting = math.Abs(slope) > 2*sigma
	}
	return p
}

// label marks edits and drift between neighbouring pieces (section 8).
func (m *matcher) label(res *Result) {
	sort.Slice(res.Pieces, func(i, j int) bool { return res.Pieces[i].Span[0] < res.Pieces[j].Span[0] })
	for i := 1; i < len(res.Pieces); i++ {
		a, b := res.Pieces[i-1], &res.Pieces[i]
		if a.Ratio == b.Ratio && math.Abs(b.Offset-a.Offset) >= 2*m.tau {
			b.EditStep = b.Offset - a.Offset
		}
	}
	// Three or more pieces whose offsets move one way look like drift.
	for i := 2; i < len(res.Pieces); i++ {
		x, y, z := &res.Pieces[i-2], &res.Pieces[i-1], &res.Pieces[i]
		if x.Ratio == y.Ratio && y.Ratio == z.Ratio && (x.Offset < y.Offset && y.Offset < z.Offset || x.Offset > y.Offset && y.Offset > z.Offset) {
			x.Drifting, y.Drifting, z.Drifting = true, true, true
		}
	}
}

// regions describes the A time outside every Range.
func (m *matcher) regions(pieces []Piece, breaks []Stretch) []Stretch {
	frames := m.a.Source.Frames
	var ranges []Span
	for _, p := range pieces {
		end := p.Span[1]
		if n, ok := frames.At(end); ok {
			end = frames[n].End
		}
		ranges = append(ranges, Span{p.Span[0], end})
	}
	outside := subtract([]Span{{frames[0].Start, frames[len(frames)-1].End}}, normalize(ranges))
	var out []Stretch
	for _, v := range subtract(outside, m.scannedA) {
		out = append(out, Stretch{v, Hole})
	}
	scanned := intersect(outside, m.scannedA)
	var broken []Span
	for _, b := range breaks {
		for _, v := range intersect(scanned, []Span{b.Span}) {
			out = append(out, Stretch{v, b.Why})
			broken = append(broken, v)
		}
	}
	for _, v := range subtract(scanned, normalize(broken)) {
		if slices.ContainsFunc(m.pa, func(p point) bool { return !p.gradual && p.t >= v.Start && p.t < v.End }) {
			out = append(out, Stretch{v, Unmatched})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Start < out[j].Start })
	return out
}
