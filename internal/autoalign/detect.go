// SPDX-License-Identifier: GPL-3.0-or-later

package autoalign

import (
	"fmt"
	"math"
	"slices"
	"sort"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
)

// Kind is what happened at an event.
type Kind int

const (
	Cut     Kind = iota // A hard change that does not come back.
	Flash               // The level rises and returns.
	Dropout             // The level falls and returns.
	Gradual             // A fade or dissolve. It only contributes to scoring.
)

func (k Kind) String() string {
	switch k {
	case Cut:
		return "cut"
	case Flash:
		return "flash"
	case Dropout:
		return "dropout"
	case Gradual:
		return "gradual"
	}
	return fmt.Sprintf("kind %d", int(k))
}

// Event is one detected moment.
type Event struct {
	// PTS is the start of the first changed picture for a hard event, and the
	// midpoint of the ramp for a gradual one.
	PTS      float64
	Kind     Kind
	Strength float64
	// Tolerance is the extra timing slack of a gradual event, in seconds. A hard
	// event has none; the matcher gives it one picture.
	Tolerance float64
	// Approx marks an event next to unmeasured pictures, whose time may be wrong.
	// It takes no part in matching or gates.
	Approx bool
}

// Hard reports whether the event can be matched and counted by the gates.
func (e Event) Hard() bool { return e.Kind != Gradual && !e.Approx }

// Signature is what one side's samples showed. All spans are local PTS.
type Signature struct {
	ID     string
	Source timeline.Source
	Rate   media.Rational
	Events []Event // By PTS, with flickering stretches already removed.
	// Measured and Lost together are the scanned time: Lost played but was not
	// measured. Time in neither was never scanned (a hole).
	Measured, Lost []Span
	// Seams are measured pictures whose previous picture was measured too, but
	// never by the same generation: the change into them was not observed.
	Seams      []Span
	Conflicts  int // Pictures with disagreeing measurements, counted as lost.
	Flicker    []Span
	Sustained  []Span // Stretches of continuous change: motion, not cuts.
	Busy       []Span // Change so high that a cut there would not have been seen.
	Unresolved int    // Measurements with no picture in the packet index.
	Relaxed    bool   // Detected with the relaxed thresholds.
	Merged     int    // Cuts that absorbed a neighbouring edge.
	HDR        bool   // Measured after tone mapping.
}

// Scanned is the measured and lost time together.
func (s Signature) Scanned() []Span {
	return normalize(append(slices.Clone(s.Measured), s.Lost...))
}

// continuous is the scanned time over which successive events are known to be
// successive: holes and long lost stretches break it, because what happened
// there is unknown.
func (s Signature) continuous(p DetectParams) []Span {
	var long []Span
	for _, v := range s.Lost {
		if v.End-v.Start > p.LostBreakSeconds {
			long = append(long, v)
		}
	}
	return subtract(s.Scanned(), long)
}

// watched is the continuous time over which every change was also observed:
// seams between visits break it as holes do.
func (s Signature) watched(p DetectParams) []Span {
	return subtract(s.continuous(p), s.Seams)
}

// Detect finds the events in one side's samples.
func Detect(side Side, p Params) Signature {
	c := buildCoverage(side)
	sig := Signature{
		ID: side.ID, Source: side.Source, Rate: side.Rate, Unresolved: c.unresolved, HDR: side.HDR,
		Measured: c.spans(c.measured),
		Lost:     c.spans(func(n int) bool { return c.lost[n] }),
		Seams:    c.spans(c.seam), Conflicts: c.conflicts,
	}
	runs := c.buildRuns()
	found := detect(c, runs, p.Detect, p.Detect.CandidateFloor, p.Detect.CandidateFactor)
	hard := 0
	for _, e := range found.events {
		if e.Hard() {
			hard++
		}
	}
	if hard < p.Detect.RelaxBelow {
		found = detect(c, runs, p.Detect, p.Detect.RelaxedFloor, p.Detect.RelaxedFactor)
		sig.Relaxed = true
	}
	sig.Merged, sig.Sustained = found.merged, normalize(found.sustained)
	sig.Flicker = normalize(append(flickerSpans(found.events, sig.continuous(p.Detect), p.Detect), c.strobes(runs, p.Detect)...))
	for _, e := range found.events {
		if spanAt(sig.Flicker, e.PTS, sliver) < 0 {
			sig.Events = append(sig.Events, e)
		}
	}
	sig.Busy = c.busy(found, sig.Events, p.Detect)
	return sig
}

// busy is the time in which an ordinary cut would have been missed: the local bar
// stood too high beside the file's typical cut, or change went on too long to
// make any event. A file without a cut has no typical one, so all of it is busy.
func (c coverage) busy(found detection, events []Event, p DetectParams) []Span {
	var cuts []float64
	for _, e := range events {
		if e.Kind == Cut && !e.Approx {
			cuts = append(cuts, e.Strength)
		}
	}
	typical := 0.0
	if len(cuts) > 0 {
		typical = median(cuts)
	}
	hidden := c.spans(func(n int) bool { return found.bar[n] > p.BusyShare*typical })
	return normalize(append(hidden, found.sustained...))
}

// diffRun is a stretch of pictures with every successive change known. Index 0 has
// no change of its own.
type diffRun struct {
	first int       // Frame index of picture 0.
	m, d  []float64 // Mean absolute block change and signed global change.
	level []float64 // Global level relative to picture 0, summed from d.
}

func mean(v *[Blocks]float32) float64 {
	t := 0.0
	for _, x := range v {
		t += float64(x)
	}
	return t / Blocks
}

func (c coverage) buildRuns() []diffRun {
	var out []diffRun
	for _, r := range c.runs() {
		n := r[1] - r[0] + 1
		v := diffRun{first: r[0], m: make([]float64, n), d: make([]float64, n), level: make([]float64, n)}
		for k := 1; k < n; k++ {
			p := c.pictures[r[0]+k]
			a, b := &c.samples[p.prev].Luma, &c.samples[p.cur].Luma
			sum := 0.0
			for i := range a {
				sum += math.Abs(float64(b[i]) - float64(a[i]))
			}
			v.m[k], v.d[k] = sum/Blocks, mean(b)-mean(a)
			v.level[k] = v.level[k-1] + v.d[k]
		}
		out = append(out, v)
	}
	return out
}

// vector is the block change at picture k >= 1 of a run.
func (c coverage) vector(r diffRun, k int) (v [Blocks]float64) {
	p := c.pictures[r.first+k]
	a, b := &c.samples[p.prev].Luma, &c.samples[p.cur].Luma
	for i := range v {
		v[i] = float64(b[i]) - float64(a[i])
	}
	return v
}

func cosine(a, b [Blocks]float64) float64 {
	var ab, aa, bb float64
	for i := range a {
		ab += a[i] * b[i]
		aa += a[i] * a[i]
		bb += b[i] * b[i]
	}
	if aa == 0 || bb == 0 {
		return 0
	}
	return ab / math.Sqrt(aa*bb)
}

// window keeps the changes within half seconds of a moving time, sorted, for the
// local median and MAD. Queries must not go back in time.
type window struct {
	pts, m []float64
	half   float64
	lo, hi int
	sorted []float64
}

// newWindow holds every measured change except the first after each gap, which
// the design leaves out of the statistics.
func (c coverage) newWindow(runs []diffRun, half float64) *window {
	w := &window{half: half}
	for _, r := range runs {
		for k := 2; k < len(r.m); k++ {
			w.pts = append(w.pts, c.frames[r.first+k].Start)
			w.m = append(w.m, r.m[k])
		}
	}
	return w
}

func (w *window) stats(t float64) (median, mad float64) {
	for ; w.hi < len(w.pts) && w.pts[w.hi] <= t+w.half; w.hi++ {
		i, _ := slices.BinarySearch(w.sorted, w.m[w.hi])
		w.sorted = slices.Insert(w.sorted, i, w.m[w.hi])
	}
	for ; w.lo < w.hi && w.pts[w.lo] < t-w.half; w.lo++ {
		i, _ := slices.BinarySearch(w.sorted, w.m[w.lo])
		w.sorted = slices.Delete(w.sorted, i, i+1)
	}
	n := len(w.sorted)
	if n == 0 {
		return 0, 0
	}
	median = (w.sorted[(n-1)/2] + w.sorted[n/2]) / 2
	// The deviations grow outward from the median, so merge the two sides.
	right, _ := slices.BinarySearch(w.sorted, median)
	left := right - 1
	var low, high float64
	for i := 0; i <= n/2; i++ {
		var d float64
		if left >= 0 && (right >= n || median-w.sorted[left] <= w.sorted[right]-median) {
			d = median - w.sorted[left]
			left--
		} else {
			d = w.sorted[right] - median
			right++
		}
		if i == (n-1)/2 {
			low = d
		}
		if i == n/2 {
			high = d
		}
	}
	return median, (low + high) / 2
}

type detection struct {
	events    []Event
	sustained []Span
	merged    int
	bar       []float64 // The change an edge needed, by frame index.
}

// flashAt reports the flash or dropout whose first edge is picture k: the last
// picture of the shape, and the last picture of its settling tail.
func flashAt(r diffRun, k int, p DetectParams) (end, tail int, ok bool) {
	rise := math.Abs(r.d[k])
	sign := 1.0
	if r.d[k] < 0 {
		sign = -1
	}
	// s is the displacement from the level before the edge, in its direction.
	s := func(i int) float64 { return sign * (r.level[i] - r.level[k-1]) }
	near := p.ReturnShare * rise
	found := -1
	for j := 1; j <= p.PlateauPictures && k+j < len(r.m); j++ {
		if s(k+j-1) < p.PlateauHold*rise {
			break
		}
		if math.Abs(s(k+j)) <= near {
			found = k + j
			break
		}
	}
	for j := 1; found < 0 && j <= p.DecayPictures && k+j < len(r.m); j++ {
		if s(k+j)-s(k+j-1) > p.DecayRise*rise || s(k+j) < -near {
			break
		}
		if math.Abs(s(k+j)) <= near {
			found = k + j
		}
	}
	if found < 0 {
		return 0, 0, false
	}
	// The level is within the return band but may still be settling: those edges
	// belong to this flash too and must not become cuts.
	tail = found
	for tail+1 < len(r.m) && tail+1 <= k+p.DecayPictures && s(tail) > 0 && s(tail+1) >= -near && math.Abs(s(tail+1)) < s(tail) {
		tail++
	}
	return found, tail, true
}

func detect(c coverage, runs []diffRun, p DetectParams, floor, factor float64) detection {
	out := detection{bar: make([]float64, len(c.frames))}
	edges := c.newWindow(runs, p.MedianSeconds)
	noise := c.newWindow(runs, p.MedianSeconds)
	for _, r := range runs {
		n := len(r.m)
		candidate := make([]bool, n)
		for k := 1; k < n; k++ {
			median, mad := edges.stats(c.frames[r.first+k].Start)
			out.bar[r.first+k] = math.Max(floor, median+factor*p.MADScale*math.Max(mad, p.MADFloor))
			candidate[k] = r.m[k] >= out.bar[r.first+k]
		}
		// An event touching a lost picture, or starting at the first change after
		// any gap, may be timed wrong.
		approx := func(first, last int) bool {
			after := r.first + last + 1
			return first <= 1 || after < len(c.lost) && c.lost[after]
		}
		at := func(k int) float64 { return c.frames[r.first+k].Start }
		used := make([]bool, n) // Pictures that belong to a hard event.
		var events []Event
		for k := 1; k < n; k++ {
			if !candidate[k] || used[k] || math.Abs(r.d[k]) < math.Max(floor, p.FlashShare*r.m[k]) {
				continue
			}
			end, tail, ok := flashAt(r, k, p)
			if !ok {
				continue
			}
			kind := Flash
			if r.d[k] < 0 {
				kind = Dropout
			}
			events = append(events, Event{PTS: at(k), Kind: kind, Strength: math.Abs(r.d[k]), Approx: approx(k, end)})
			for i := k; i <= tail; i++ {
				used[i] = true
			}
		}
		for k := 1; k < n; k++ {
			if !candidate[k] || used[k] {
				continue
			}
			last, count, peak := k, 1, r.m[k]
			for i := k + 1; i < n && i-last <= p.ClusterGap; i++ {
				if candidate[i] && !used[i] {
					last, count, peak = i, count+1, math.Max(peak, r.m[i])
				}
			}
			first := k
			k = last
			// Change that goes on and on is motion. It makes no hard event, so
			// the pictures stay free for the gradual detector.
			if last-first+1 > p.ClusterPictures {
				out.sustained = append(out.sustained, Span{at(first), c.frames[r.first+last].End})
				continue
			}
			if first > 1 && !used[first-1] && r.m[first-1] >= p.BlendShare*peak {
				first--
			}
			events = append(events, Event{PTS: at(first), Kind: Cut, Strength: peak, Approx: approx(first, last)})
			if count > 1 {
				out.merged++
			}
			for i := first; i <= last; i++ {
				used[i] = true
			}
		}
		events = append(events, c.ramps(r, used, noise, p)...)
		sort.SliceStable(events, func(i, j int) bool { return events[i].PTS < events[j].PTS })
		out.events = append(out.events, events...)
	}
	return out
}

// ramps finds the gradual events of one run among the pictures no hard event
// uses.
func (c coverage) ramps(r diffRun, used []bool, noise *window, p DetectParams) []Event {
	n := len(r.m)
	moving := make([]bool, n)
	for k := 1; k < n; k++ {
		if used[k] || r.m[k] <= p.RampFloor {
			continue
		}
		_, mad := noise.stats(c.frames[r.first+k].Start)
		moving[k] = r.m[k] > math.Max(p.RampFloor, p.RampMADFactor*mad)
	}
	var out []Event
	for k := 1; k < n; k++ {
		if !moving[k] {
			continue
		}
		last := k
		for last+1 < n && moving[last+1] {
			last++
		}
		first := k
		k = last
		if last-first+1 < p.RampPictures {
			continue
		}
		consistent := 0
		for i := max(first, 2); i <= last; i++ {
			if cosine(c.vector(r, i), c.vector(r, i-1)) >= p.RampCosine {
				consistent++
			}
		}
		if float64(consistent) < p.RampConsistent*float64(last-first+1) {
			continue
		}
		before, after := c.pictures[r.first+first-1].sample, c.pictures[r.first+last].sample
		change := 0.0
		for i := range c.samples[before].Luma {
			change += math.Abs(float64(c.samples[after].Luma[i]) - float64(c.samples[before].Luma[i]))
		}
		change /= Blocks
		if change < p.RampChange {
			continue
		}
		start, end := c.frames[r.first+first-1].Start, c.frames[r.first+last].Start
		out = append(out, Event{
			PTS: (start + end) / 2, Kind: Gradual, Strength: change, Tolerance: (end - start) / 4,
			// A ramp cut off by the edge of the run has an unknown midpoint.
			Approx: first <= 1 || last == n-1,
		})
	}
	return out
}

// returns reports whether the change into picture k of a run goes back to one of
// the few pictures before the previous one.
func (c coverage) returns(r diffRun, k int, p DetectParams) bool {
	now := &c.samples[c.pictures[r.first+k].cur].Luma
	for j := 2; j <= 4 && j <= k; j++ {
		then := &c.samples[c.pictures[r.first+k-j].sample].Luma
		sum := 0.0
		for i := range now {
			sum += math.Abs(float64(now[i]) - float64(then[i]))
		}
		if sum/Blocks < p.ReturnShare*r.m[k] {
			return true
		}
	}
	return false
}

// strobes marks windows of dense breaks: large changes that lead nowhere. It
// looks at the changes themselves, not at events, so that a strobe on most
// pictures cannot hide behind the median it raises. It identifies some strobing,
// not all of it: what it misses and would hide a cut is busy.
func (c coverage) strobes(runs []diffRun, p DetectParams) []Span {
	least := int(math.Ceil(p.FlickerPerSecond * p.FlickerSeconds))
	var out []Span
	for _, r := range runs {
		var t []float64 // Every change, and before[k] breaks before k.
		before := []int{0}
		var previous [Blocks]float64 // The last large change.
		have := false
		for k := 1; k < len(r.m); k++ {
			n := before[len(before)-1]
			broke := r.m[k] >= p.CandidateFloor && c.returns(r, k, p)
			if r.m[k] >= p.StrobeChange {
				v := c.vector(r, k)
				broke = broke || have && cosine(v, previous) <= 0
				previous, have = v, true
			}
			if broke {
				n++
			}
			t, before = append(t, c.frames[r.first+k].Start), append(before, n)
		}
		for i, j := 0, 0; i < len(t); i++ {
			for j+1 < len(t) && t[j+1]-t[i] <= p.FlickerSeconds+sliver {
				j++
			}
			breaks := before[j+1] - before[i]
			if breaks < least || float64(breaks) < p.StrobeShare*float64(j-i+1) {
				continue
			}
			first, last := i, j
			for before[first+1] == before[first] {
				first++
			}
			for before[last+1] == before[last] {
				last--
			}
			out = append(out, Span{t[first], t[last] + 2*sliver})
		}
	}
	return normalize(out)
}

// flickerSpans marks strobing (dense hard events) and regular montage (evenly
// spaced ones). Events are only counted as consecutive within one continuous
// stretch.
func flickerSpans(events []Event, scanned []Span, p DetectParams) []Span {
	var out []Span
	for _, stretch := range scanned {
		var t []float64
		for _, e := range events {
			if e.Kind != Gradual && e.PTS >= stretch.Start && e.PTS < stretch.End {
				t = append(t, e.PTS)
			}
		}
		dense := int(math.Ceil(p.FlickerPerSecond * p.FlickerSeconds))
		for i, j := 0, 0; i < len(t); i++ {
			for j+1 < len(t) && t[j+1]-t[i] <= p.FlickerSeconds+sliver {
				j++
			}
			if j-i+1 >= dense {
				out = append(out, Span{t[i], t[j] + 2*sliver})
			}
		}
		for i := 0; i+p.RegularEvents <= len(t); i++ {
			if gapCV(gaps(t[i:i+p.RegularEvents])) < p.RegularCV {
				out = append(out, Span{t[i], t[i+p.RegularEvents-1] + 2*sliver})
			}
		}
	}
	return normalize(out)
}

func gaps(t []float64) []float64 {
	out := make([]float64, 0, len(t))
	for i := 1; i < len(t); i++ {
		out = append(out, t[i]-t[i-1])
	}
	return out
}

// gapCV is the coefficient of variation (standard deviation over mean).
func gapCV(g []float64) float64 {
	if len(g) == 0 {
		return 0
	}
	var sum, square float64
	for _, v := range g {
		sum += v
	}
	m := sum / float64(len(g))
	for _, v := range g {
		square += (v - m) * (v - m)
	}
	if m <= 0 {
		return 0
	}
	return math.Sqrt(square/float64(len(g))) / m
}
