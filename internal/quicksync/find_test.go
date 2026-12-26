// SPDX-License-Identifier: GPL-3.0-or-later

package quicksync

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"testing"

	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
)

const (
	ntsc = 24000. / 1001
	fw   = 160
	fh   = 90
)

// movie draws a made-up film: shots of random length, each with its own moving
// pattern, so that every moment looks different from the next.
type movie struct {
	cuts  []float64
	shots [][6]float64
}

func newMovie(seed uint64, seconds float64) *movie {
	r := rand.New(rand.NewPCG(seed, 1))
	m := &movie{}
	for t := 0.; t < seconds; t += 1 + 5*r.Float64() {
		m.cuts = append(m.cuts, t)
		m.shots = append(m.shots, [6]float64{2 + 5*r.Float64(), 2 + 4*r.Float64(), 6 * r.Float64(), 8*r.Float64() - 4, 8*r.Float64() - 4, 60 + 80*r.Float64()})
	}
	return m
}

func (m *movie) at(t, x, y float64) float64 {
	s := m.shots[max(0, sort.SearchFloat64s(m.cuts, t+1e-9)-1)]
	return s[5] + 35*math.Sin(s[0]*x+s[3]*t+s[2]) + 35*math.Sin(s[1]*y+s[4]*t) + 15*math.Sin(9*x*y+t)
}

// release is one file of a film: which moment of the film each picture shows.
type release struct {
	film     *movie
	num, den int // Picture rate.
	moments  []float64
	graded   bool // Darker, less contrast, and letterboxed.
}

func (r release) write(t *testing.T, name string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name+".mkv")
	cmd := exec.Command("ffmpeg", "-v", "error", "-f", "rawvideo", "-pix_fmt", "gray", "-s", "160x90", "-r", fmt.Sprintf("%d/%d", r.num, r.den), "-i", "-", "-c:v", "libx264", "-preset", "ultrafast", "-crf", "20", "-g", "48", "-pix_fmt", "yuv420p", path)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	w := bufio.NewWriterSize(in, 1<<20)
	for _, at := range r.moments {
		for y := range fh {
			for x := range fw {
				v, py := 0., float64(y)/fh
				if r.graded {
					py = (py - .125) / .75
				}
				if py >= 0 && py < 1 {
					if v = r.film.at(at, float64(x)/fw, py); r.graded {
						v = .7*v + 5
					}
				}
				w.WriteByte(byte(max(0, min(255, v))))
			}
		}
	}
	w.Flush()
	in.Close()
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	return path
}

// run is the film from from to to, at fps pictures a second.
func run(fps, from, to float64) (m []float64) {
	for i := 0; ; i++ {
		t := from + float64(i)/fps
		if t >= to-1e-9 {
			return m
		}
		m = append(m, t)
	}
}

func find(t *testing.T, a, b release) (Result, []timeline.TimeMap, error) {
	t.Helper()
	paths := [2]string{a.write(t, "a"), b.write(t, "b")}
	early := []timeline.TimeMap{}
	r, err := Find(context.Background(), paths, Options{Early: func(m timeline.TimeMap) { early = append(early, m) }, Log: t.Logf})
	return r, early, err
}

// check compares, for every picture of A, the picture of B the map names with the
// one that shows the same moment. It returns how many pictures of A it says have
// no counterpart.
func check(t *testing.T, m timeline.TimeMap, a, b release) (none int) {
	t.Helper()
	fa, fb := float64(a.num)/float64(a.den), float64(b.num)/float64(b.den)
	// The same pictures on both sides must match exactly. Otherwise the picture on
	// screen at that moment is right, which can have started up to a picture before.
	off := 1e-6
	if m.Scale == 1 && fa != fb {
		off = 1.01 * math.Max(1/fa, 1/fb)
	}
	wrong := 0
	for i, want := range a.moments {
		at, ok := m.At((float64(i) + .5) / fa)
		j := int(math.Floor(at * fb))
		best := 0 // B's picture showing A's moment, if it has one.
		for k, v := range b.moments {
			if math.Abs(v-want) < math.Abs(b.moments[best]-want) {
				best = k
			}
		}
		has := math.Abs(b.moments[best]-want) < .6/fb
		if j < 0 || j >= len(b.moments) {
			ok = false
		}
		if !ok {
			none++
		}
		if ok != has || ok && math.Abs(b.moments[j]-want) > off {
			if wrong++; wrong < 5 {
				t.Errorf("A picture %d shows %.3f; the map says B picture %d (%t), it is %d (%t)", i, want, j, ok, best, has)
			}
		}
	}
	if wrong > 0 {
		t.Errorf("%d of %d pictures wrong", wrong, len(a.moments))
	}
	return none
}

func needFFmpeg(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not found")
	}
}

func TestSameRate(t *testing.T) {
	needFFmpeg(t)
	film := newMovie(1, 300)
	a := release{film, 24000, 1001, run(ntsc, 12, 212), false}
	b := release{film, 24000, 1001, run(ntsc, 12-200/ntsc, 230), true} // 200 pictures more at the start.
	r, early, err := find(t, a, b)
	if err != nil {
		t.Fatal(err)
	}
	if len(early) != 1 || len(r.Map.Segments) != 1 || r.Map.Scale != 1 {
		t.Fatalf("early %+v, final %+v", early, r.Map)
	}
	check(t, early[0], a, b)
	check(t, r.Map, a, b)
}

// B lacks two pictures at one place and has nine seconds more at another.
func TestOffsetChanges(t *testing.T) {
	needFFmpeg(t)
	film := newMovie(2, 400)
	a := release{film, 24, 1, append(run(24, 0, 170), run(24, 179, 300)...), false}
	b := release{film, 24, 1, append(run(24, 0, 80), run(24, 80+2./24, 300)...), false}
	r, _, err := find(t, a, b)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Map.Segments) != 3 {
		t.Fatalf("segments %+v", r.Map.Segments)
	}
	if none := check(t, r.Map, a, b); none != 2 {
		t.Errorf("%d pictures of A have no counterpart, want 2", none)
	}
}

// The change lies inside the stretch compared at one of the places, past its
// middle, so that place reports the shift from before it.
func TestChangeInsideAPlace(t *testing.T) {
	needFFmpeg(t)
	film := newMovie(7, 300)
	a := release{film, 24, 1, run(24, 0, 240), false}
	b := release{film, 24, 1, append(run(24, 0, 63), run(24, 63+1./24, 240)...), false}
	r, _, err := find(t, a, b)
	if err != nil {
		t.Fatal(err)
	}
	if none := check(t, r.Map, a, b); none != 1 || len(r.Map.Segments) != 2 {
		t.Errorf("%d pictures of A have no counterpart, want 1; segments %+v", none, r.Map.Segments)
	}
}

// A has a scene of eight seconds that B lacks: no match inside it.
func TestSceneOnlyInA(t *testing.T) {
	needFFmpeg(t)
	film := newMovie(3, 400)
	a := release{film, 24, 1, run(24, 0, 260), false}
	b := release{film, 24, 1, append(run(24, 0, 100), run(24, 108, 260)...), false}
	r, _, err := find(t, a, b)
	if err != nil {
		t.Fatal(err)
	}
	if none := check(t, r.Map, a, b); none != 8*24 {
		t.Errorf("%d pictures of A have no counterpart, want %d", none, 8*24)
	}
}

// B lacks eight seconds of the opening, before the first places compared.
func TestEditInTheOpening(t *testing.T) {
	needFFmpeg(t)
	film := newMovie(8, 600)
	a := release{film, 24, 1, run(24, 0, 500), false}
	b := release{film, 24, 1, append(run(24, 0, 18), run(24, 26, 500)...), false}
	r, _, err := find(t, a, b)
	if err != nil {
		t.Fatal(err)
	}
	if none := check(t, r.Map, a, b); none != 8*24 {
		t.Errorf("%d pictures of A have no counterpart, want %d", none, 8*24)
	}
}

func TestMixedRates(t *testing.T) {
	needFFmpeg(t)
	film := newMovie(4, 300)
	a := release{film, 24000, 1001, run(ntsc, 10, 230), false}
	for name, c := range map[string]struct {
		b     release
		scale float64
	}{
		// B plays A's pictures faster, so it runs shorter.
		"25 faster": {release{film, 25, 1, run(ntsc, 10-72/ntsc, 230), false}, ntsc / 25},
		"24 faster": {release{film, 24, 1, run(ntsc, 10-72/ntsc, 230), false}, ntsc / 24},
		// B runs at A's speed, with other pictures at other moments.
		"25 same length": {release{film, 25, 1, run(25, 7, 230), false}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			r, _, err := find(t, a, c.b)
			if err != nil {
				t.Fatal(err)
			}
			if math.Abs(r.Map.Scale-c.scale) > 1e-9 || len(r.Map.Segments) != 1 {
				t.Fatalf("map %+v, want scale %.5f and one segment", r.Map, c.scale)
			}
			check(t, r.Map, a, c.b)
		})
	}
}

// A decoder that does not work is passed over, and the others give the same pictures.
func TestDecoders(t *testing.T) {
	needFFmpeg(t)
	path := release{newMovie(9, 20), 24, 1, run(24, 0, 12), false}.write(t, "a")
	var want *clip
	for _, ways := range [][]string{{"none"}, {"nonsense", "none"}, {"cuda", "auto", "none"}, {"auto"}} {
		src, err := open(context.Background(), path)
		if err != nil {
			t.Fatal(err)
		}
		f := &finder{opt: Options{Log: t.Logf}, slots: make(chan struct{}, 1), ways: ways}
		c, err := f.read(context.Background(), src, 3, 5)
		if err != nil {
			t.Fatal(ways, err)
		}
		if want == nil {
			want = c
		}
		if len(c.at) != 5*24 || !slices.Equal(c.at, want.at) || !slices.EqualFunc(c.raw, want.raw, bytes.Equal) {
			t.Errorf("%v: %d pictures, not those of %d", ways, len(c.at), len(want.at))
		}
	}
}

func TestUnrelated(t *testing.T) {
	needFFmpeg(t)
	a := release{newMovie(5, 300), 24, 1, run(24, 0, 200), false}
	b := release{newMovie(6, 300), 24, 1, run(24, 0, 200), false}
	_, early, err := find(t, a, b)
	if !errors.Is(err, ErrNoMatch) || len(early) != 0 {
		t.Fatalf("err %v, early %v", err, early)
	}
}

// Text that rolls by changes the picture at an even beat, so the change signals also line
// up some pictures off. The pictures then say which it is.
func TestRollingText(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 1))
	lines := make([][cols]float64, 200)
	for i := range lines {
		for k := range lines[i] {
			lines[i][k] = r.Float64()
		}
	}
	rolling := func(from, n int) *clip {
		c := &clip{step: 1 / ntsc}
		for i := range n {
			var p [cols * rows]float64
			at, mean, size := float64(from+i)/4, 0., 0.
			for k := range p {
				y := at + float64(k/cols)
				up := y - math.Floor(y)
				p[k] = (1-up)*lines[int(y)][k%cols] + up*lines[int(y)+1][k%cols]
				mean += p[k] / float64(len(p))
			}
			for k := range p {
				p[k] -= mean
				size += p[k] * p[k]
			}
			for k := range p {
				p[k] /= math.Sqrt(size)
			}
			c.at, c.pics = append(c.at, float64(i)/ntsc), append(c.pics, p)
		}
		return c
	}
	a, b := rolling(100, 300), rolling(40, 420) // The same picture comes 60 later in b.
	for _, off := range []float64{0, 5, -5, 20} {
		got, _, sure := exact(a, b, 1, nearby(a, b, 1, (60+off)/ntsc))
		if !sure || math.Abs(got-60/ntsc) > 1e-6 {
			t.Errorf("%g pictures off: %.4f s (%t), want %.4f", off, got, sure, 60/ntsc)
		}
	}
}
