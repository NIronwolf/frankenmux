// SPDX-License-Identifier: GPL-3.0-or-later

package sync

import (
	"fmt"
	"math"
	"sort"
)

// A Grid is the compact form of a source's picture timing: the constant rate its
// pictures sit on, where that grid starts, and the places it does not hold. A
// regular film is a handful of numbers; the exceptions list is the only part
// that grows, and only for files that need it. Two producers fill it:
//
//   - MeasureWindows reads it from short stretches of packet timestamps at a few
//     places in the file (a "sampled" Grid, Full false, Pictures unknown).
//   - Summarize reads it from every packet (a "full" Grid, exact count and a
//     complete exceptions list).
//
// Both tolerate millisecond mux rounding the same way: a picture is on the grid
// when it is within PictureTolerance of a picture of it, not within a fixed
// number of milliseconds.
type Grid struct {
	Rate   float64 `json:"rate"`   // Pictures per second, measured (never the container's label).
	Origin float64 `json:"origin"` // Local time of the grid point of the first picture.
	// Pictures is the exact picture count, known only from a full scan.
	Pictures int `json:"pictures,omitempty"`
	// End is the local time the last known picture ends.
	End float64 `json:"end,omitempty"`
	// Drift is the worst distance of a measured picture from the grid, seconds.
	Drift float64 `json:"drift"`
	// Constant means every measured picture is within PictureTolerance of the
	// grid (whole-picture gaps allowed, see Dropped). Anchored sync needs it.
	Constant bool `json:"constant"`
	// LateStart is the length of an unusually long first interval, if any: the
	// first picture is shown early, then nothing for that long. The rate and
	// origin ignore it.
	LateStart float64 `json:"late_start,omitempty"`
	// Dropped is the number of whole pictures missing in gaps that were seen.
	Dropped int `json:"dropped,omitempty"`
	// Irregular counts intervals that are not a whole number of pictures.
	Irregular int `json:"irregular,omitempty"`
	// CountShort is expected minus declared pictures when the container declares
	// a count (sampled grids only); positive means pictures are missing.
	CountShort int `json:"count_short,omitempty"`
	// Exceptions lists the gaps and irregular intervals, at most MaxExceptions;
	// ExceptionCount is the true number.
	Exceptions     []Exception `json:"exceptions,omitempty"`
	ExceptionCount int         `json:"exception_count,omitempty"`
	// Windows is how many sampled windows contributed (zero for a full scan).
	Windows int  `json:"windows,omitempty"`
	Full    bool `json:"full,omitempty"`
}

// Exception is one place the grid does not hold.
type Exception struct {
	At       float64 `json:"at"`       // Start of the picture before the interval.
	Interval float64 `json:"interval"` // Seconds from that picture to the next.
	// Missing is the number of whole pictures absent from a gap, or -1 when the
	// interval is not a whole number of pictures (irregular timing).
	Missing int `json:"missing"`
}

const (
	// PictureTolerance is how far from its grid point a picture may sit and the
	// file still count as that rate, as a fraction of one picture. Owner's rule
	// (issue 75): millisecond mux rounding and a few milliseconds of drift over a
	// film are far below it.
	PictureTolerance = .25
	// RateWarn is the relative difference between measured and advertised rate
	// above which the label is called wrong: half the 24 versus 23.976 gap.
	RateWarn = 5e-4
	// MaxExceptions bounds the stored list; the count stays exact.
	MaxExceptions = 64
	// DriftNote is the drift worth mentioning even though it is within tolerance.
	DriftNote = .0025

	minRun        = 8      // Fewest pictures a window or scan needs to say anything.
	windowRateTol = 2.5e-4 // Largest relative disagreement between windows' own rates.
	nearTie       = 1.5    // Two rates whose squared errors are within this factor fit equally well.
	jitterFloor   = .003   // Interval deviation always read as mux rounding.
)

// muxRounding is the largest error millisecond mux timestamps can carry. It is
// the snap distance for matching an observed picture time to a packet start; it
// is not the usability gate for a grid, which is Tolerance.
const muxRounding = .0011

// Tolerance is the grid tolerance in seconds at rate fps.
func Tolerance(fps float64) float64 { return PictureTolerance / fps }

// Window is the presentation times read at one sampled position of a file, in
// local (rebased) time, sorted. Tail marks a window that runs to the end of the
// file, so its last pictures are complete; any other window may have its last
// few pictures missing, because packets arrive in decode order and the read
// stops at a packet count.
type Window struct {
	At   float64
	PTS  []float64
	Tail bool
}

// tailTrim is how many of a non-tail window's last pictures are ignored: a
// reordering codec can stop the read before the pictures that precede the last
// packets in presentation order.
const tailTrim = 12

// analysis is one run of regression over a list of presentation times.
type analysis struct {
	rate, origin float64
	drift        float64
	kept         []float64 // Pictures that sit on the fitted grid.
	late         float64
	dropped      int
	irregular    int
	exceptions   []Exception
	constant     bool
}

// analyse fits one constant rate to sorted presentation times. Intervals are
// compared with the median; an interval that is a whole number of pictures
// (a gap) advances the picture count by that many, so a dropped picture does not
// disturb the grid. When first is set (the pictures start at the file's start), a
// long first interval, or a first picture off the grid, is a late start and is
// left out of the rate and the exception list.
func analyse(pts []float64, first bool) (analysis, bool) {
	n := len(pts)
	if n < minRun {
		return analysis{}, false
	}
	d := make([]float64, n-1)
	for i := range d {
		d[i] = pts[i+1] - pts[i]
	}
	sorted := append([]float64(nil), d...)
	sort.Float64s(sorted)
	m := sorted[len(sorted)/2]
	if !(m > 0) {
		return analysis{}, false
	}
	ord := make([]float64, n)
	for i, v := range d {
		ord[i+1] = ord[i] + math.Max(1, math.Round(v/m))
	}
	// First pass over everything, then drop pictures off the grid and refit.
	use := make([]bool, n)
	for i := range use {
		use[i] = true
	}
	var slope, icept float64
	for range 3 {
		var x, y []float64
		for i := range pts {
			if use[i] {
				x, y = append(x, ord[i]), append(y, pts[i])
			}
		}
		if len(x) < minRun {
			return analysis{}, false
		}
		slope, icept = leastSquares(x, y)
		if !(slope > 0) {
			return analysis{}, false
		}
		changed := false
		for i := range pts {
			off := math.Abs(pts[i]-icept-ord[i]*slope) > PictureTolerance*slope
			if use[i] == off {
				use[i] = !off
				changed = true
			}
		}
		if !changed {
			break
		}
	}
	a := analysis{rate: 1 / slope, origin: icept, constant: true}
	for i := range pts {
		e := math.Abs(pts[i] - icept - ord[i]*slope)
		if use[i] {
			a.kept = append(a.kept, pts[i])
			a.drift = math.Max(a.drift, e)
		} else if first && i == 0 && use[1] {
			a.late = pts[1] - pts[0] // Only a first picture may be a late start.
		} else {
			a.constant = false
		}
	}
	for i, v := range d {
		r := math.Round(v / m)
		switch {
		case math.Abs(v-m) <= math.Max(jitterFloor, .08*m):
			continue
		case first && i == 0 && v > m:
			a.late = math.Max(a.late, v)
		case r >= 2 && math.Abs(v-r*m) <= PictureTolerance*m:
			a.dropped += int(r) - 1
			a.exceptions = append(a.exceptions, Exception{At: pts[i], Interval: v, Missing: int(r) - 1})
		default:
			a.irregular++
			a.exceptions = append(a.exceptions, Exception{At: pts[i], Interval: v, Missing: -1})
		}
	}
	return a, true
}

// leastSquares fits y = icept + slope*x.
func leastSquares(x, y []float64) (slope, icept float64) {
	n := float64(len(x))
	var sx, sy float64
	for i := range x {
		sx += x[i]
		sy += y[i]
	}
	mx, my := sx/n, sy/n
	var sxx, sxy float64
	for i := range x {
		sxx += (x[i] - mx) * (x[i] - mx)
		sxy += (x[i] - mx) * (y[i] - my)
	}
	if sxx == 0 {
		return 0, my
	}
	slope = sxy / sxx
	return slope, my - slope*mx
}

// Summarize reduces a complete packet timeline to its compact form. The rate is
// fitted over every picture on the grid, so it is exact to far better than the
// millisecond rounding of the timestamps.
func Summarize(t Timeline) Grid {
	g := Grid{Full: true, Pictures: len(t)}
	if len(t) == 0 {
		return g
	}
	g.End = t[len(t)-1].End
	pts := make([]float64, len(t))
	for i, f := range t {
		pts[i] = f.Start
	}
	a, ok := analyse(pts, true)
	if !ok {
		return g
	}
	g.fill(a)
	return g
}

func (g *Grid) fill(a analysis) {
	g.Rate, g.Origin, g.Drift = a.rate, a.origin, a.drift
	g.Constant, g.LateStart = a.constant, a.late
	g.Dropped, g.Irregular = a.dropped, a.irregular
	g.ExceptionCount = len(a.exceptions)
	g.Exceptions = a.exceptions
	if len(g.Exceptions) > MaxExceptions {
		g.Exceptions = g.Exceptions[:MaxExceptions]
	}
}

// MeasureWindows reads a Grid from sampled windows. Each window is checked on
// its own (regular, rate); the windows' rates must agree; and the windows must
// then sit on one common grid, found by unwrapping phase from the nearest
// window to the farthest, which turns the few-percent precision of a short
// window into the precision of the whole file. declared is the container's
// picture count when it states one (zero otherwise).
func MeasureWindows(ws []Window, declared int) Grid {
	var g Grid
	type part struct {
		a analysis
		w Window
	}
	var parts []part
	variable := false
	for _, w := range ws {
		pts := w.PTS
		if !w.Tail && len(pts) > tailTrim+minRun {
			pts = pts[:len(pts)-tailTrim]
		}
		a, ok := analyse(pts, w.At == 0)
		if !ok {
			continue
		}
		if !a.constant {
			variable = true
		}
		parts = append(parts, part{a, w})
	}
	g.Windows = len(parts)
	if len(parts) == 0 {
		return g
	}
	// Pool the windows' own rates, weighting long regular runs.
	var sum, weight float64
	for _, p := range parts {
		wt := math.Pow(float64(len(p.a.kept)), 3)
		sum += p.a.rate * wt
		weight += wt
	}
	r0 := sum / weight
	for _, p := range parts {
		if math.Abs(p.a.rate/r0-1) > windowRateTol {
			variable = true
		}
		g.Dropped += p.a.dropped
		g.Irregular += p.a.irregular
		for _, e := range p.a.exceptions {
			g.ExceptionCount++
			if len(g.Exceptions) < MaxExceptions {
				g.Exceptions = append(g.Exceptions, e)
			}
		}
	}
	first := parts[0]
	g.LateStart = first.a.late
	t0 := first.a.origin
	sets := make([][]float64, len(parts))
	for i, p := range parts {
		sets[i] = p.a.kept
	}
	rate := refineRate(r0, t0, sets)
	// The windows are evenly spaced, so a rate that is one picture per window spacing off
	// fits them almost as well. A standard rate that fits as well as the one found is
	// the right one.
	if s, ok := nearestStandard(rate); ok && gridDrift2(s, t0, sets) <= nearTie*gridDrift2(rate, t0, sets) {
		rate = s
	}
	// Common-grid check: every picture of every window within tolerance.
	drift := gridDrift(rate, t0, sets, rate)
	if len(parts) > 1 && drift > Tolerance(rate) {
		variable = true
	}
	// Prefer the standard rate when the whole sample sits within tolerance of it.
	if s, ok := nearestStandard(rate); ok {
		if d := gridDrift(rate, t0, sets, s); d <= Tolerance(s) {
			rate, drift = s, d
		}
	}
	g.Rate, g.Drift, g.Constant = rate, drift, !variable
	// Origin: the grid point of the file's first picture, which may lie before
	// the first regular one when a late start was excluded.
	k := math.Floor((t0-first.w.PTS[0])*rate + PictureTolerance)
	if first.w.At > 0 {
		k = 0
	}
	g.Origin = t0 - k/rate
	for _, p := range parts {
		if p.w.Tail && len(p.w.PTS) > 0 {
			g.End = p.w.PTS[len(p.w.PTS)-1] + 1/rate
		}
	}
	if declared > 0 && g.End > g.Origin {
		g.CountShort = int(math.Round((g.End-g.Origin)*rate)) - declared
		if g.CountShort >= 2 {
			g.Dropped = max(g.Dropped, g.CountShort)
		}
	}
	return g
}

// nearestStandard is the standard rate within RateWarn of rate, if any.
func nearestStandard(rate float64) (float64, bool) {
	best, bd := 0., math.Inf(1)
	for _, s := range StandardRates {
		if d := math.Abs(rate/s - 1); d < bd {
			best, bd = s, d
		}
	}
	return best, bd <= RateWarn
}

// gridDrift is the worst distance from the grid origin + n/gridRate over every
// picture, with each picture's n taken from numbering rate. Using the measured
// rate to number and a standard rate to place shows what a standard grid would
// have cost.
func gridDrift(numbering, t0 float64, sets [][]float64, gridRate float64) float64 {
	worst := 0.
	for _, s := range sets {
		for _, p := range s {
			n := math.Round((p - t0) * numbering)
			worst = math.Max(worst, math.Abs(p-t0-n/gridRate))
		}
	}
	return worst
}

// refineRate improves r0 using phase continuity between windows. Windows are
// taken nearest first; each farther window narrows the rate by roughly its
// distance, and the next window's search is confined to that narrower range so
// the integer number of pictures between windows is never ambiguous.
func refineRate(r0, t0 float64, sets [][]float64) float64 {
	order := make([]int, len(sets))
	for i := range order {
		order[i] = i
	}
	sort.Slice(order, func(a, b int) bool { return sets[order[a]][0] < sets[order[b]][0] })
	r := r0
	sigma := r0 * 4e-5 // Four times the precision of the pooled window rates.
	var used [][]float64
	for _, i := range order {
		used = append(used, sets[i])
		far := sets[i][len(sets[i])-1] - t0
		if len(used) < 2 || far <= 1 {
			continue
		}
		step := .004 / far
		n := min(int(2*sigma/step)+1, 40000)
		costs := make([]float64, n+1)
		best := math.Inf(1)
		for k := range costs {
			costs[k] = gridDrift2(r-sigma+float64(k)*step, t0, used)
			best = math.Min(best, costs[k])
		}
		// Among the local minima close to the best, the one nearest the pooled
		// rate: neighbouring minima differ by whole pictures between windows.
		pick, dist := -1, math.Inf(1)
		for k := range costs {
			lo := k == 0 || costs[k] <= costs[k-1]
			hi := k == len(costs)-1 || costs[k] < costs[k+1]
			if !lo || !hi || costs[k] > nearTie*best+1e-12 {
				continue
			}
			if d := math.Abs(float64(k)*step - sigma); d < dist {
				pick, dist = k, d
			}
		}
		if pick < 0 {
			continue
		}
		r = r - sigma + float64(pick)*step
		sigma = math.Min(sigma, .1/far)
	}
	return r
}

// gridDrift2 is the sum of squared grid errors at rate r over the windows.
func gridDrift2(r, t0 float64, sets [][]float64) float64 {
	var c float64
	for _, s := range sets {
		for _, p := range s {
			e := p - t0 - math.Round((p-t0)*r)/r
			c += e * e
		}
	}
	return c
}

// Fits reports whether declaring rate for the file keeps every picture within a
// quarter picture of that grid: the drift a rate that is slightly off would
// build up over the file's whole length stays under Tolerance. A Grid that knows
// no span, or no rate, fits anything.
func (g Grid) Fits(rate float64) bool {
	span := g.End - g.Origin
	if g.Rate <= 0 || !(span > 0) || !(rate > 0) {
		return true
	}
	return span*math.Abs(rate/g.Rate-1) <= Tolerance(rate)
}

// NativeRate is the rate to use for a source whose Grid is known, and whether it
// is constant. It is the standard rate when the whole sample (or file) stays within
// a quarter picture of it, else the measured rate. Unlike DetectRate it counts
// pictures by time, so a whole-picture gap or a long first interval does not make
// a regular file look variable.
func (g Grid) NativeRate() (rate float64, constant bool) {
	if g.Rate <= 0 {
		return 0, false
	}
	if s, ok := nearestStandard(g.Rate); ok && g.Fits(s) {
		return s, g.Constant
	}
	return g.Rate, g.Constant
}

// FindingKind says what a Grid showed about a file.
type FindingKind int

const (
	FindWrongLabel FindingKind = iota // Measured rate is a standard rate, the label is another.
	FindOddRate                       // Constant rate that is no standard rate.
	FindDropped                       // Whole pictures missing.
	FindVariable                      // Timing not constant: variable rate, splice or irregular.
	FindLateStart                     // A long first interval; harmless to the rate.
	FindDrift                         // Constant rate a hair off a standard rate: drift over the film.
)

// Finding is one thing a Grid showed, in words for the console.
type Finding struct {
	Kind FindingKind
	Text string
	// Short is the same in the terse upper-case words of the on-screen strip
	// (digits, letters and . - ( ) only), without the side.
	Short string
	// Warn is true for findings that deserve a warning, false for notes.
	Warn bool
}

// Standard reports whether rate is one of the standard rates, to within the
// precision a measurement can claim.
func Standard(rate float64) bool {
	for _, s := range StandardRates {
		if math.Abs(rate/s-1) < 2e-5 {
			return true
		}
	}
	return false
}

// Findings lists what the Grid showed about a file whose container advertises
// the rate advertised (zero if unknown), most important first.
func (g Grid) Findings(advertised float64) []Finding {
	var out []Finding
	if g.Rate <= 0 {
		return out
	}
	if !g.Constant {
		out = append(out, Finding{FindVariable, "timing is variable or spliced: pictures are off a constant grid", "TIMING VARIABLE OR SPLICED", true})
	}
	if g.Dropped > 0 {
		where, short := "", ""
		for _, e := range g.Exceptions {
			if e.Missing > 0 {
				where = fmt.Sprintf(", first at %.1f s", e.At)
				short = fmt.Sprintf(" - FIRST AT %.0f S", e.At)
				break
			}
		}
		if g.Full {
			out = append(out, Finding{FindDropped, fmt.Sprintf("%d pictures missing in %d gaps%s", g.Dropped, g.gaps(), where), fmt.Sprintf("DROPPED PICTURES: %d%s", g.Dropped, short), true})
		} else {
			out = append(out, Finding{FindDropped, fmt.Sprintf("about %d pictures missing%s", g.Dropped, where), fmt.Sprintf("DROPPED PICTURES: ABOUT %d%s", g.Dropped, short), true})
		}
	}
	if g.Constant {
		diff := 0.
		if advertised > 0 {
			diff = math.Abs(g.Rate/advertised - 1)
		}
		switch {
		case !Standard(g.Rate) && diff > RateWarn:
			out = append(out, Finding{FindOddRate, fmt.Sprintf("odd constant rate: advertised %s, measured %s", rateText(advertised), rateText(g.Rate)), fmt.Sprintf("ODD RATE %s (LABEL %s)", rateText(g.Rate), rateText(advertised)), true})
		case !Standard(g.Rate):
			out = append(out, Finding{FindOddRate, fmt.Sprintf("odd constant rate %s (not a standard rate)", rateText(g.Rate)), fmt.Sprintf("ODD RATE %s", rateText(g.Rate)), true})
		case diff > RateWarn:
			out = append(out, Finding{FindWrongLabel, fmt.Sprintf("wrong label: advertised %s, measured %s", rateText(advertised), rateText(g.Rate)), fmt.Sprintf("LABEL %s IS %s", rateText(advertised), rateText(g.Rate)), true})
		}
	}
	if g.LateStart > 0 {
		out = append(out, Finding{FindLateStart, fmt.Sprintf("first picture shown %.0f ms before the next; rate measured past it", g.LateStart*1000), fmt.Sprintf("FIRST PICTURE EARLY BY %.0f MS", g.LateStart*1000), false})
	}
	if g.Constant {
		// A rate within precision of a standard rate but not exactly it drifts
		// against a true copy: say by how much over the film.
		if s, ok := nearestStandard(g.Rate); ok && g.End > g.Origin && Standard(g.Rate) {
			if d := (g.End - g.Origin) * math.Abs(g.Rate/s-1); d >= DriftNote {
				out = append(out, Finding{FindDrift, fmt.Sprintf("measured %s against %s: drift %.1f ms over the video", rateText(g.Rate), rateText(s), d*1000), fmt.Sprintf("DRIFT %.1f MS OVER VIDEO VS %s", d*1000, rateText(s)), false})
			}
		}
	}
	return out
}

func (g Grid) gaps() int {
	n := 0
	for _, e := range g.Exceptions {
		if e.Missing > 0 {
			n++
		}
	}
	if g.ExceptionCount > len(g.Exceptions) {
		return max(n, g.ExceptionCount-g.Irregular)
	}
	return n
}

func rateText(r float64) string {
	if r <= 0 {
		return "unknown"
	}
	return fmt.Sprintf("%.5g", r)
}
