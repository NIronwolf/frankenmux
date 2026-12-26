// SPDX-License-Identifier: GPL-3.0-or-later

package quicksync

import (
	"math"
	"sort"
)

const (
	tick = 48 // Samples a second of the change signal.

	// A place counts when the change signals line up this well, and this much
	// better than at any other offset, and the pictures themselves agree. Real
	// related pairs reach .93 against .53; unrelated films stay under .4.
	minChange  = .7
	minLead    = .15
	minPicture = .8
	// The least the pictures must differ from their neighbours to tell them apart.
	minContrast = .002
)

// Spot is one place that was compared.
type Spot struct {
	At       float64 // A time.
	B        float64 // B time of the same moment.
	Change   float64 // How well the change signals line up, at most 1.
	RunnerUp float64 // The same for the best other offset.
	Picture  float64 // How alike the pictures are, at most 1.
	OK       bool

	half float64 // Half the length compared.
}

func (s Spot) shift(scale float64) float64 { return s.B - scale*s.At }

// changes is how much the picture changes, over time: log light change per
// picture, relative to the clip's usual amount, placed on A's clock.
func changes(c *clip, scale, from float64, n int) []float64 {
	diff := make([]float64, max(0, len(c.raw)-1))
	for i := range diff {
		sum := 0
		for k, v := range c.raw[i+1] {
			d := int(v) - int(c.raw[i][k])
			sum += max(d, -d)
		}
		diff[i] = float64(sum) / (wide * high)
	}
	usual := 0.
	if len(diff) > 0 {
		s := append([]float64(nil), diff...)
		sort.Float64s(s)
		usual = s[len(s)/2]
	}
	peak := make([]float64, n+2)
	for i, d := range diff {
		if k := int(math.Round((c.at[i+1]/scale - from) * tick)); k >= 0 && k < n {
			peak[k+1] = math.Max(peak[k+1], math.Log1p(d/(usual+.3)))
		}
	}
	out := make([]float64, n)
	for i := range out {
		out[i] = peak[i]/2 + peak[i+1] + peak[i+2]/2
	}
	return out
}

// compare finds where a plays in b: a covers length seconds from A time at, and
// the shift is looked for between lo and hi (seconds of B).
func compare(a, b *clip, scale, at, length, lo, hi float64) Spot {
	s := Spot{At: at + length/2, half: length / 2}
	n := int(length * tick)
	lags := int((hi-lo)/scale*tick) + 1
	if len(a.at) < 2 || len(b.at) < 2 || n < 2*tick {
		return s
	}
	x := changes(a, 1, at, n)
	y := changes(b, scale, at+lo/scale, n+lags)
	mean, size := 0., 0.
	for _, v := range x {
		mean += v / float64(n)
	}
	for i := range x {
		x[i] -= mean
		size += x[i] * x[i]
	}
	if size < 1e-9 {
		return s
	}
	score := make([]float64, lags)
	sum, square := 0., 0.
	for i := range n {
		sum += y[i]
		square += y[i] * y[i]
	}
	best := 0
	for k := range score {
		dot := 0.
		for i, v := range x {
			dot += v * y[k+i]
		}
		if spread := square - sum*sum/float64(n); spread > 1e-6 {
			score[k] = dot / math.Sqrt(spread*size)
		}
		if score[k] > score[best] {
			best = k
		}
		sum += y[k+n] - y[k]
		square += y[k+n]*y[k+n] - y[k]*y[k]
	}
	s.Change = score[best]
	for k, v := range score {
		if k <= best-tick || k >= best+tick {
			s.RunnerUp = math.Max(s.RunnerUp, v)
		}
	}
	shift, picture, sure := exact(a, b, scale, nearby(a, b, scale, lo+float64(best)*scale/tick))
	s.B, s.Picture = scale*s.At+shift, picture
	s.OK = sure && s.Change >= minChange && s.Change >= s.RunnerUp+minLead && s.Picture >= minPicture
	return s
}

// alike is the mean likeness of a's pictures and the ones b shows at the same
// moments, and how many pictures could be compared.
func alike(a, b *clip, scale, shift float64) (mean float64, n int) {
	for i := range a.at {
		if v, ok := likeness(a, b, i, scale, shift); ok {
			mean += v
			n++
		}
	}
	return mean / math.Max(1, float64(n)), n
}

// likeness compares picture i of a with the one b shows at its middle.
func likeness(a, b *clip, i int, scale, shift float64) (float64, bool) {
	j := b.showing(scale*(a.at[i]+a.step/2) + shift)
	if j < 0 {
		return 0, false
	}
	dot, any := 0., false
	for k, v := range a.pics[i] {
		dot += v * b.pics[j][k]
		any = any || v != 0
	}
	return dot, any
}

// nearby is the shift within a second of around at which the pictures are most alike.
// Text that rolls by, as in end credits, changes the picture at so even a beat that the
// change signals also line up a few pictures off, and RunnerUp does not look that close.
func nearby(a, b *clip, scale, around float64) float64 {
	const better = .002 // Less says nothing: a still scene is as good everywhere.
	first, _ := alike(a, b, scale, around)
	top, shift := first+better, around
	for i := -int(1 / b.step); i <= int(1/b.step); i++ {
		at := around + float64(i)*b.step
		if v, n := alike(a, b, scale, at); n >= 24 && v > top {
			top, shift = v, at
		}
	}
	return shift
}

// exact finds the shift to the picture, by looking at the pictures themselves
// around a shift that is good to a picture or two. sure is false when the
// neighbouring pictures would do as well (a still scene).
func exact(a, b *clip, scale, around float64) (shift, picture float64, sure bool) {
	const steps, reach = 8, 4 // Per picture of B, and pictures each way.
	score := make([]float64, 2*steps*reach+1)
	at := func(i int) float64 { return around + float64(i-steps*reach)*b.step/steps }
	best, worst := 0, 0
	for i := range score {
		v, n := alike(a, b, scale, at(i))
		if n < 24 {
			return around, 0, false
		}
		score[i] = v
		if v > score[best] {
			best = i
		}
		if v < score[worst] {
			worst = i
		}
	}
	// The same pictures are compared over a whole picture length of shifts: take
	// the middle of that plateau.
	rim := score[best] - .1*(score[best]-score[worst])
	lo, hi := best, best
	for lo > 0 && score[lo-1] >= rim {
		lo--
	}
	for hi < len(score)-1 && score[hi+1] >= rim {
		hi++
	}
	shift = (at(lo) + at(hi)) / 2
	if math.Abs(scale*a.step/b.step-1) < 1e-3 {
		// The same pictures on both sides: read the shift off their times.
		var d []float64
		for i := range a.at {
			mid := scale * (a.at[i] + a.step/2)
			if j := b.showing(mid + shift); j >= 0 {
				d = append(d, b.at[j]+b.step/2-mid)
			}
		}
		if len(d) > 0 {
			sort.Float64s(d)
			shift = d[len(d)/2]
		}
	}
	sure = hi-lo <= 2*steps && score[best]-score[worst] > minContrast
	return shift, score[best], sure
}

// median of a non-empty slice.
func median(v []float64) float64 {
	s := append([]float64(nil), v...)
	sort.Float64s(s)
	return s[len(s)/2]
}
