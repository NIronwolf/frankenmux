// SPDX-License-Identifier: GPL-3.0-or-later

package autoalign

// Synthetic sample streams: no ffmpeg, no media files.

import (
	"math"
	"math/rand/v2"
	"testing"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
)

var (
	ntsc = media.Rational{Num: 24000, Den: 1001}
	film = media.Rational{Num: 24, Den: 1}
	pal  = media.Rational{Num: 25, Den: 1}
)

type look = [Blocks]float32

// shade is a picture of mean level with a zero-mean block pattern chosen by
// layout. Layout 0 is flat.
func shade(level float64, layout uint64) look {
	var v look
	if layout != 0 {
		rng := rand.New(rand.NewPCG(layout, 7))
		var sum float64
		var p [Blocks]float64
		for i := range p {
			p[i] = rng.Float64()*40 - 20
			sum += p[i]
		}
		for i := range v {
			v[i] = float32(level + p[i] - sum/Blocks)
		}
		return v
	}
	for i := range v {
		v[i] = float32(level)
	}
	return v
}

// halves is bright on one side and dark on the other; swapped or not, the mean
// is 100.
func halves(swap bool) look {
	var v look
	for i := range v {
		if (i%16 < 8) != swap {
			v[i] = 150
		} else {
			v[i] = 50
		}
	}
	return v
}

func mix(a, b look, x float64) look {
	for i := range a {
		a[i] += float32(x) * (b[i] - a[i])
	}
	return a
}

func repeat(n int, v look) []look {
	out := make([]look, n)
	for i := range out {
		out[i] = v
	}
	return out
}

func cat(parts ...[]look) []look {
	var out []look
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

func dissolve(n int, a, b look) []look {
	out := make([]look, n)
	for i := range out {
		out[i] = mix(a, b, float64(i+1)/float64(n+1))
	}
	return out
}

func ptsOf(r media.Rational, n int) float64 { return float64(int64(n)*r.Den) / float64(r.Num) }

// blank is a side with a packet index of n pictures and no samples.
func blank(t testing.TB, id string, r media.Rational, n int) Side {
	t.Helper()
	starts := make([]float64, n)
	for i := range starts {
		starts[i] = ptsOf(r, i)
	}
	tl, err := timeline.New(starts, ptsOf(r, n))
	if err != nil {
		t.Fatal(err)
	}
	return Side{ID: id, Rate: r, Source: timeline.Source{Frames: tl, End: ptsOf(r, n), FPS: r.Float()}}
}

// play measures pictures [from, to) of the side as one generation.
func (s *Side) play(from, to int, gen uint64, picture func(n int) look) {
	for n := max(from, 0); n < min(to, len(s.Source.Frames)); n++ {
		s.Samples = append(s.Samples, Sample{PTS: s.Source.Frames[n].Start, Gen: gen, Luma: picture(n)})
	}
}

// stream is a fully played side showing exactly these pictures.
func stream(t testing.TB, r media.Rational, pictures []look) Side {
	s := blank(t, "a", r, len(pictures))
	s.play(0, len(pictures), 1, func(n int) look { return pictures[n] })
	return s
}

// shot is one look from a content time on.
type shot struct {
	at, fade float64 // Start and length of the dissolve from the previous shot.
	v        look
}

// movie is content by time, independent of rate and grade.
type movie struct {
	shots  []shot
	length float64
}

func (m movie) at(t float64) look {
	i := 0
	for i+1 < len(m.shots) && m.shots[i+1].at <= t {
		i++
	}
	s := m.shots[i]
	if i > 0 && t < s.at+s.fade {
		return mix(m.shots[i-1].v, s.v, (t-s.at)/s.fade)
	}
	return s.v
}

// levels alternate far enough apart that every join is a clear cut.
var levels = []float64{40, 110, 180, 75, 145, 215}

// makeMovie cuts at gaps drawn from gap.
func makeMovie(seed uint64, seconds float64, gap func(rng *rand.Rand, i int) float64) movie {
	rng := rand.New(rand.NewPCG(seed, 11))
	m := movie{length: seconds}
	for at, i := 0.0, 0; at < seconds; i++ {
		m.shots = append(m.shots, shot{at: at, v: shade(levels[i%len(levels)], seed*1000+uint64(i)+1)})
		at += gap(rng, i)
	}
	return m
}

func irregular(rng *rand.Rand, _ int) float64 { return 1.5 + rng.ExpFloat64()*4 }

// version is one release of a movie: content time = start + speed*PTS.
type version struct {
	movie        movie
	rate         media.Rational
	start, speed float64
	gamma        float64 // 0 means none.
}

func (v version) speedup() float64 {
	if v.speed == 0 {
		return 1
	}
	return v.speed
}

func (v version) picture(n int) look {
	p := v.movie.at(v.start + v.speedup()*ptsOf(v.rate, n) + 1e-7)
	if v.gamma != 0 {
		for i := range p {
			p[i] = float32(255 * math.Pow(float64(p[i])/255, v.gamma))
		}
	}
	return p
}

// side has a packet index reaching the end of the movie and no samples.
func (v version) side(t testing.TB, id string) Side {
	return blank(t, id, v.rate, int((v.movie.length-v.start)/v.speedup()*v.rate.Float()))
}

// whole is the version played from start to end.
func (v version) whole(t testing.TB, id string) Side {
	s := v.side(t, id)
	s.play(0, len(s.Source.Frames), 1, v.picture)
	return s
}

// signature builds a fully measured signature directly from hard event times,
// each snapped to the nearest picture start.
func signature(t testing.TB, id string, r media.Rational, seconds float64, events []float64) Signature {
	t.Helper()
	side := blank(t, id, r, int(seconds*r.Float())+1)
	s := Signature{ID: id, Source: side.Source, Rate: r, Measured: []Span{{0, side.Source.End}}}
	last := -1
	for _, v := range events {
		n := int(math.Round(v * r.Float()))
		if n <= last || n < 0 || n >= len(side.Source.Frames) {
			continue
		}
		last = n
		s.Events = append(s.Events, Event{PTS: side.Source.Frames[n].Start, Kind: Cut, Strength: 30})
	}
	return s
}

// randomTimes are irregular event times in [from, to).
func randomTimes(seed uint64, from, to, mean float64) []float64 {
	rng := rand.New(rand.NewPCG(seed, 3))
	var out []float64
	for at := from + rng.ExpFloat64()*mean; at < to; at += 1 + rng.ExpFloat64()*mean {
		out = append(out, at)
	}
	return out
}

// shift maps times by u = r*t + o.
func shift(t []float64, r, o float64) []float64 {
	out := make([]float64, len(t))
	for i, v := range t {
		out[i] = r*v + o
	}
	return out
}
