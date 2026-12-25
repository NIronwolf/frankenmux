// SPDX-License-Identifier: GPL-3.0-or-later

// Package quicksync finds how two releases of a film line up, in seconds, by
// decoding short stretches of both at a few places (issue 103). It runs ffmpeg on
// both files, only ever reading them. The result is a timeline.TimeMap over the
// whole film; there is no dependency on the player.
package quicksync

import (
	"context"
	"errors"
	"math"
	"os"
	"slices"
	"sort"
	gosync "sync"

	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
)

// ErrNoMatch says that the two files do not show the same film, or not enough of it.
var ErrNoMatch = errors.New("the two files do not show the same pictures")

// Options of Find. The zero value is fine.
type Options struct {
	Started func(*os.Process)      // Called with every ffmpeg process, to lower its priority.
	Early   func(timeline.TimeMap) // Called with the first answer, when two places agree.
	// Called each time another place has been compared, also from several goroutines.
	// The last of total is finding where the shift changes, which Find's return ends.
	Progress func(done, total int)
	Log      func(format string, a ...any)
}

// Result is a sync and the places it rests on.
type Result struct {
	Map   timeline.TimeMap
	Spots []Spot
}

type finder struct {
	opt   Options
	slots chan struct{}
	ways  []string // decoders
	a, b  *file
	scale float64

	mu   gosync.Mutex
	done int // places compared
}

// firstPlaces and laterPlaces are where Find compares, as parts of A's length: two
// first, one after the other (again elsewhere if neither lines up), then the rest
// around what they gave.
// The first two later ones are for a different cut of the opening, which is common.
// They and the last often show logos or credits that match nothing: that is no evidence.
var (
	firstPlaces = [][]float64{{.5, .04}, {.75, .25}}
	laterPlaces = []float64{.008, .02, .12, .2, .28, .38, .62, .72, .82, .92, .98}
)

// compared reports one more place, up to most.
func (f *finder) compared(most int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.opt.Progress != nil && f.done < most {
		f.done++
		f.opt.Progress(f.done, len(firstPlaces[0])+len(laterPlaces)+1)
	}
}

// Find compares the two files. It returns ErrNoMatch when they do not line up.
func Find(ctx context.Context, paths [2]string, opt Options) (Result, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if opt.Log == nil {
		opt.Log = func(string, ...any) {}
	}
	f := &finder{opt: opt, slots: make(chan struct{}, jobs), ways: decoders()}
	var files [2]*file
	if err := each(2, func(i int) (err error) { files[i], err = open(ctx, paths[i]); return }); err != nil {
		return Result{}, err
	}
	f.a, f.b = files[0], files[1]
	opt.Log("files read: %.3f fps %.1f s, %.3f fps %.1f s", f.a.fps, f.a.duration, f.b.fps, f.b.duration)

	spots, err := f.first(ctx)
	if err != nil {
		return Result{}, err
	}
	if len(spots) == 2 && opt.Early != nil {
		// Two places a few pictures apart are an answer too: right around both, and
		// at most those pictures off in between until the change is found.
		p, q := spots[0], spots[1]
		var steps []step
		if !f.same(p, q) {
			steps = []step{{(p.At + q.At) / 2, p.shift(f.scale), q.shift(f.scale)}}
		}
		if math.Abs(p.shift(f.scale)-q.shift(f.scale)) < .5 {
			opt.Early(f.assemble(spots, steps))
		}
	}
	places := laterPlaces
	more := make([]Spot, len(places))
	known := spots
	if err := each(len(places), func(i int) (err error) {
		more[i], err = f.near(ctx, places[i]*f.a.duration, known)
		f.compared(len(firstPlaces[0]) + len(places))
		return
	}); err != nil {
		return Result{}, err
	}
	good := slices.Clone(spots)
	for _, s := range more {
		f.log("place", s)
		if s.OK {
			good = append(good, s)
		}
	}
	sort.Slice(good, func(i, j int) bool { return good[i].At < good[j].At })
	good = f.dropStrays(good)
	if len(good) < 5 {
		return Result{Spots: good}, ErrNoMatch
	}
	var steps []step
	found := make([][]step, len(good))
	if err := each(len(good)-1, func(i int) (err error) {
		found[i], err = f.narrow(ctx, good[i], good[i+1], 0)
		return
	}); err != nil {
		return Result{}, err
	}
	for _, s := range found {
		steps = append(steps, s...)
	}
	r := Result{Map: f.assemble(good, steps), Spots: good}
	return r, r.Map.Validate()
}

func (f *finder) log(what string, s Spot) {
	f.opt.Log("%s %.1f s: shift %+.4f s, changes %.2f (next %.2f), pictures %.3f, used %t", what, s.At, s.shift(f.scale), s.Change, s.RunnerUp, s.Picture, s.OK)
}

// each runs do for 0..n-1 at once and returns the first error.
func each(n int, do func(int) error) error {
	errs := make([]error, max(0, n))
	var wg gosync.WaitGroup
	for i := range errs {
		wg.Go(func() { errs[i] = do(i) })
	}
	wg.Wait()
	return errors.Join(errs...)
}

// stretch is one place, read from both files.
type stretch struct {
	a, b               *clip
	at, length, lo, hi float64
}

// look compares length seconds of A from at with B, for shifts from lo to hi at
// one or more scales that differ too little to need their own reading.
func (f *finder) look(ctx context.Context, at, length, lo, hi float64, scales ...float64) ([]Spot, error) {
	c, err := f.take(ctx, at, length, lo, hi, scales...)
	if err != nil {
		return nil, err
	}
	return f.judge(c, scales...), nil
}

// take reads what look compares.
func (f *finder) take(ctx context.Context, at, length, lo, hi float64, scales ...float64) (stretch, error) {
	at = math.Max(0, math.Min(at, f.a.duration-length))
	c := stretch{at: at, length: length, lo: lo, hi: hi}
	err := each(2, func(i int) (err error) {
		if i == 0 {
			c.a, err = f.read(ctx, f.a, at, length)
			return
		}
		// Neighbouring scales move the place by a few seconds.
		from, to := math.Inf(1), math.Inf(-1)
		for _, s := range scales {
			from, to = math.Min(from, s*at+lo), math.Max(to, s*(at+length)+hi)
		}
		from = math.Max(0, from-.5)
		if to -= from; to < 1 {
			c.b = &clip{step: 1 / f.b.fps}
			return
		}
		c.b, err = f.read(ctx, f.b, from, to+.5)
		return
	})
	return c, err
}

// judge compares a stretch at each scale.
func (f *finder) judge(c stretch, scales ...float64) []Spot {
	c.a.prepare(f.a)
	c.b.prepare(f.b)
	out := make([]Spot, len(scales))
	for i, s := range scales {
		out[i] = compare(c.a, c.b, s, c.at, c.length, c.lo, c.hi)
	}
	return out
}

// first compares two places over a wide range and settles the scale. It returns
// the places that lined up: at least one, or ErrNoMatch.
func (f *finder) first(ctx context.Context) ([]Spot, error) {
	// Either both files run at one clock, or one plays the other's pictures at its
	// own rate. The running times say which to try first.
	scales := []float64{1}
	if r := f.a.fps / f.b.fps; math.Abs(r-1) > 1e-4 {
		scales = append(scales, r)
		if math.Abs(f.b.duration-r*f.a.duration) < math.Abs(f.b.duration-f.a.duration) {
			scales = []float64{r, 1}
		}
	}
	tries := [][]float64{scales}
	if len(scales) == 2 && math.Abs(scales[0]-scales[1]) > .005 {
		tries = [][]float64{scales[:1], scales[1:]}
	}
	d := f.a.duration
	length := math.Min(30, d/5)
	for round, places := range firstPlaces {
		for _, try := range tries {
			reach := 45.
			if round > 0 { // Unusual: a long extra opening, or another cut.
				reach = math.Min(150, 45+math.Abs(f.b.duration-try[0]*d))
			}
			// Read little first: about as far as the running times differ, or around
			// what the other place gave.
			small := math.Min(reach, 10+math.Abs(f.b.duration-try[0]*d))
			if round > 0 {
				small = reach
			}
			taken, found := make([]stretch, len(places)), make([][]Spot, len(places))
			for i, place := range places {
				lo, hi := -small, small
				if i > 0 && anyOK(found[0]) {
					lo, hi = around(found[0], try)
				}
				var err error
				if taken[i], err = f.take(ctx, place*d, length, lo, hi, try...); err != nil {
					return nil, err
				}
				found[i] = f.judge(taken[i], try...)
				f.compared(len(places))
			}
			// Then look wide where nothing showed. A dark place can hide where the black
			// bars are until the other one is read, so judge it once more before that.
			if err := each(len(places), func(i int) (err error) {
				if !anyOK(found[i]) {
					found[i] = f.judge(taken[i], try...)
				}
				if !anyOK(found[i]) && taken[i].hi-taken[i].lo < 2*reach {
					found[i], err = f.look(ctx, places[i]*d, length, -reach, reach, try...)
				}
				return
			}); err != nil {
				return nil, err
			}
			// The right scale is the one under which the places agree best.
			var best []Spot
			apart := math.Inf(1)
			for k, scale := range try {
				var good []Spot
				for _, v := range found {
					if v[k].OK {
						good = append(good, v[k])
					}
				}
				gap := 0.
				if len(good) == 2 {
					gap = math.Abs(good[0].shift(scale) - good[1].shift(scale))
				}
				if len(good) > len(best) || len(good) == len(best) && gap < apart {
					best, apart, f.scale = good, gap, scale
				}
				for _, v := range found {
					f.opt.Log("first %.1f s at scale %.5f: shift %+.4f s, changes %.2f (next %.2f), pictures %.3f, used %t", v[k].At, scale, v[k].shift(scale), v[k].Change, v[k].RunnerUp, v[k].Picture, v[k].OK)
				}
			}
			if len(best) > 0 {
				sort.Slice(best, func(i, j int) bool { return best[i].At < best[j].At })
				return best, nil
			}
		}
	}
	return nil, ErrNoMatch
}

func anyOK(s []Spot) bool { return slices.ContainsFunc(s, func(s Spot) bool { return s.OK }) }

// around is the range of shifts to look at next to a place that lined up.
func around(s []Spot, scales []float64) (lo, hi float64) {
	lo, hi = math.Inf(1), math.Inf(-1)
	for i, v := range s {
		if v.OK {
			lo, hi = math.Min(lo, v.shift(scales[i])-4), math.Max(hi, v.shift(scales[i])+4)
		}
	}
	return
}

// near compares the place at A time at, looking around the shifts already known.
func (f *finder) near(ctx context.Context, at float64, known []Spot) (Spot, error) {
	length := math.Min(20, f.a.duration/6)
	short := math.Min(12, length)
	if at < .04*f.a.duration {
		length = short // Openings are cut up more: stay within one stretch.
	}
	lo, hi := math.Inf(1), math.Inf(-1)
	for _, k := range known {
		lo, hi = math.Min(lo, k.shift(f.scale)), math.Max(hi, k.shift(f.scale))
	}
	s, err := f.look(ctx, at, short, lo-4, hi+4, f.scale)
	if err == nil && !s[0].OK && length > short {
		s, err = f.look(ctx, at, length, lo-4, hi+4, f.scale)
	}
	if err == nil && !s[0].OK && s[0].Change < minChange {
		s, err = f.look(ctx, at, length, lo-45, hi+45, f.scale)
	}
	if err != nil {
		return Spot{}, err
	}
	return s[0], nil
}

// same says whether two places have one shift, to the picture.
func (f *finder) same(p, q Spot) bool {
	return math.Abs(p.shift(f.scale)-q.shift(f.scale)) < .6/f.b.fps
}

// dropStrays removes a place that disagrees with two neighbours that agree.
func (f *finder) dropStrays(s []Spot) []Spot {
	var out []Spot
	for i, v := range s {
		if i > 0 && i+1 < len(s) && f.same(s[i-1], s[i+1]) && !f.same(v, s[i-1]) {
			f.log("stray", v)
			continue
		}
		out = append(out, v)
	}
	return out
}

// step is a change of shift: from A time at on, it is shift.
type step struct{ at, before, shift float64 }

// narrow finds where the shift changes between two places that disagree.
func (f *finder) narrow(ctx context.Context, p, q Spot, depth int) ([]step, error) {
	if f.same(p, q) {
		return nil, nil
	}
	if q.At-p.At <= 30 || depth == 8 {
		return f.locate(ctx, p, q)
	}
	// Halving decodes the least; look at more places only if the middle shows nothing.
	points := []Spot{p}
	for _, n := range []int{1, 2, 5} {
		if len(points) > 1 || n == 5 && q.At-p.At < 90 {
			break
		}
		between, err := f.between(ctx, p, q, n)
		if err != nil {
			return nil, err
		}
		points = append(points, between...)
	}
	if len(points) == 1 {
		return f.locate(ctx, p, q)
	}
	points = append(points, q)
	var out []step
	for i := range points[1:] {
		s, err := f.narrow(ctx, points[i], points[i+1], depth+1)
		if err != nil {
			return nil, err
		}
		out = append(out, s...)
	}
	return out, nil
}

// between compares n places between p and q and returns those that line up.
func (f *finder) between(ctx context.Context, p, q Spot, n int) ([]Spot, error) {
	lo, hi := p.shift(f.scale), q.shift(f.scale)
	lo, hi = math.Min(lo, hi), math.Max(lo, hi)
	const length = 12
	between := make([]Spot, n)
	if err := each(n, func(i int) error {
		at := p.At + (q.At-p.At)*float64(i+1)/float64(n+1)
		s, err := f.look(ctx, at-length/2, length, lo-2, hi+2, f.scale)
		if err == nil {
			between[i] = s[0]
		}
		return err
	}); err != nil {
		return nil, err
	}
	for _, s := range between {
		f.log("between", s)
	}
	return slices.DeleteFunc(between, func(s Spot) bool { return !s.OK }), nil
}

// locate finds the picture at which the shift changes from p's to q's, by looking
// at every picture between them under both. A place can itself contain the change,
// so its whole stretch is looked at too.
func (f *finder) locate(ctx context.Context, p, q Spot) ([]step, error) {
	was, is := p.shift(f.scale), q.shift(f.scale)
	from := math.Max(0, p.At-p.half)
	length := math.Min(f.a.duration, q.At+q.half) - from
	if length > 150 {
		return []step{{(p.At + q.At) / 2, was, is}}, nil
	}
	var a, b *clip
	if err := each(2, func(i int) (err error) {
		if i == 0 {
			a, err = f.read(ctx, f.a, from, length)
			return
		}
		lo := f.scale*from + math.Min(was, is) - .5
		b, err = f.read(ctx, f.b, lo, f.scale*length+math.Abs(was-is)+1)
		return
	}); err != nil {
		return nil, err
	}
	if len(a.at) == 0 || len(b.at) == 0 {
		return []step{{(p.At + q.At) / 2, was, is}}, nil
	}
	a.prepare(f.a)
	b.prepare(f.b)
	// Before the change every picture is like B's at the old shift, after it at the
	// new one. Material only A has lies just before the new shift starts, and is
	// like neither.
	n := len(a.at)
	old, now := make([]float64, n+1), make([]float64, n+1) // Sums over the first pictures.
	for i := range n {
		v, _ := likeness(a, b, i, f.scale, was)
		w, _ := likeness(a, b, i, f.scale, is)
		old[i+1], now[i+1] = old[i]+v, now[i]+w
	}
	only := int(math.Round(math.Max(0, was-is) / f.scale / a.step))
	best, top := 0, math.Inf(-1)
	for k := 0; k <= n; k++ {
		if v := old[max(0, k-only)] + now[n] - now[k]; v > top {
			best, top = k, v
		}
	}
	at := q.At + q.half
	if best < n {
		at = a.at[best]
	}
	f.opt.Log("change at %.3f s: shift %+.4f to %+.4f s, likeness %.3f (kept old %.3f, all new %.3f)", at, was, is, top/float64(n), old[n]/float64(n), now[n]/float64(n))
	return []step{{at, was, is}}, nil
}

// assemble builds the map from the places and the changes between them. Each
// stretch takes the middle one of its places' shifts.
func (f *finder) assemble(spots []Spot, steps []step) timeline.TimeMap {
	m := timeline.TimeMap{Scale: f.scale}
	from := 0.
	for i := 0; i <= len(steps); i++ {
		to := math.Inf(1)
		if i < len(steps) {
			to = steps[i].at
		}
		var in []float64
		for _, s := range spots {
			if s.At >= from && s.At < to {
				in = append(in, s.shift(f.scale))
			}
		}
		shift := 0.
		switch {
		case len(in) > 0:
			shift = median(in)
		case i > 0:
			shift = steps[i-1].shift
		default:
			shift = steps[0].before
		}
		if from == 0 || to > from {
			m.Segments = append(m.Segments, timeline.Segment{From: from, Shift: shift})
		}
		from = to
	}
	return m
}
