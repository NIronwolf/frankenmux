// SPDX-License-Identifier: GPL-3.0-or-later

package testmedia

import (
	"context"
	"errors"
	"image"
	"io"
	"math"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// These tests read pictures the way the alignment detector does: display-code
// luma averaged over a 16x9 grid of blocks. changeFloor is the design note's
// T_min: a real cut changes the blocks by more, noise and gradual changes less.
const changeFloor = 6.0

const film = 24000.0 / 1001

func alignContext(t *testing.T) context.Context {
	t.Helper()
	mediaContext(t) // skips without ffmpeg
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	t.Cleanup(cancel)
	return ctx
}

type measured struct {
	ids    []int
	blocks [][144]float64
}

// The first two block rows hold the frame code band at 160x90. The band changes
// every picture, by up to 6 codes of whole-picture mean, so it is left out.
const bandBlocks = 32

// m is the mean absolute block change into picture n.
func (s measured) m(n int) float64 {
	sum := 0.0
	for k := bandBlocks; k < 144; k++ {
		sum += math.Abs(s.blocks[n][k] - s.blocks[n-1][k])
	}
	return sum / (144 - bandBlocks)
}

// level is the mean of picture n below the code band.
func (s measured) level(n int) float64 {
	sum := 0.0
	for _, v := range s.blocks[n][bandBlocks:] {
		sum += v
	}
	return sum / (144 - bandBlocks)
}

// measure decodes every picture of path to full-range gray.
func measure(ctx context.Context, t *testing.T, path string, w, h int) measured {
	t.Helper()
	var s measured
	cmd := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-i", path, "-map", "0:v", "-fps_mode", "passthrough", "-vf", "scale=out_range=pc,format=gray", "-f", "rawvideo", "-")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pix := make([]byte, w*h)
	for readFull(out, pix) {
		id, err := DecodeFrameIndex(&image.Gray{Pix: pix, Stride: w, Rect: image.Rect(0, 0, w, h)})
		if err != nil {
			t.Fatalf("%s: picture %d: %v", path, len(s.ids), err)
		}
		var b [144]float64
		for y := range h {
			row := y * 9 / h * 16
			for x := range w {
				b[row+x*16/w] += float64(pix[y*w+x])
			}
		}
		for k := range b {
			b[k] /= float64(w * h / 144)
		}
		s.ids, s.blocks = append(s.ids, id), append(s.blocks, b)
	}
	if err = cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	return s
}

func readFull(r io.Reader, p []byte) bool {
	_, err := io.ReadFull(r, p)
	return err == nil
}

func render(ctx context.Context, t *testing.T, l ShotList, v Variant, dir string) (string, ShotTruth) {
	t.Helper()
	path, truth, err := GenerateShots(ctx, l, v, dir)
	if errors.Is(err, ErrUnsupported) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	return path, truth
}

// checkTruth renders one variant and checks it against its truth: frame IDs
// follow the spans, every cut changes the picture, and nothing else does
// outside pulses and strobing.
func checkTruth(ctx context.Context, t *testing.T, l ShotList, v Variant, dir string) (measured, ShotTruth) {
	t.Helper()
	path, truth := render(ctx, t, l, v, dir)
	s := measure(ctx, t, path, l.Width, l.Height)
	if len(s.ids) != truth.Pictures {
		t.Fatalf("decoded %d pictures, truth says %d", len(s.ids), truth.Pictures)
	}
	n := 0
	for _, span := range truth.Spans {
		for k := range span[1] {
			if s.ids[n] != span[0]+k {
				t.Fatalf("picture %d: frame ID %d, want %d", n, s.ids[n], span[0]+k)
			}
			n++
		}
	}
	excused := map[int]bool{}
	for _, p := range truth.Pulses {
		for k := p[0]; k <= p[0]+p[1]; k++ {
			excused[k] = true
		}
	}
	for _, r := range truth.Flicker {
		for k := r[0]; k <= r[1]; k++ {
			excused[k] = true
		}
	}
	for _, c := range truth.Cuts {
		if s.m(c) < changeFloor {
			t.Errorf("cut at %d changes only %.1f", c, s.m(c))
		}
		excused[c] = true
	}
	for _, f := range truth.Flashes {
		if s.m(f) < changeFloor {
			t.Errorf("flash at %d changes only %.1f", f, s.m(f))
		}
	}
	for k := 1; k < len(s.ids); k++ {
		if !excused[k] && s.m(k) >= changeFloor {
			t.Errorf("unexplained change %.1f at picture %d", s.m(k), k)
		}
	}
	return s, truth
}

func seconds(truth ShotTruth, fps float64) []float64 {
	var e []float64
	for _, h := range truth.HardEvents() {
		e = append(e, float64(h.Picture)/fps)
	}
	return e
}

func gapCV(times []float64) float64 {
	var sum, sq float64
	n := float64(len(times) - 1)
	for i := 1; i < len(times); i++ {
		g := times[i] - times[i-1]
		sum, sq = sum+g, sq+g*g
	}
	return math.Sqrt(max(0, sq/n-(sum/n)*(sum/n))) / (sum / n)
}

// checkIrregular fails if the detector's flicker rule would drop events: eight
// consecutive events with a gap CV below 0.2.
func checkIrregular(t *testing.T, times []float64) {
	t.Helper()
	for i := 0; i+8 <= len(times); i++ {
		if cv := gapCV(times[i : i+8]); cv < 0.2 {
			t.Errorf("events from %.1fs look regular (CV %.2f)", times[i], cv)
		}
	}
}

// F1: the grade-and-rate pair.
func TestGradeRatePair(t *testing.T) {
	ctx := alignContext(t)
	dir := t.TempDir()
	a, pairs, err := GradeRatePair(ctx, 160, 90, Grades()["gamma08"], dir)
	if errors.Is(err, ErrUnsupported) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	checkIrregular(t, a.Events)
	am := measure(ctx, t, a.Path, 160, 90)
	for _, p := range pairs {
		t.Run(p.Name, func(t *testing.T) {
			bm := measure(ctx, t, p.B.Path, 160, 90)
			events := p.B.Truth.HardEvents()
			if len(p.B.Events) != len(a.Events) || len(events) != len(a.Events) {
				t.Fatalf("A has %d events, B %d", len(a.Events), len(p.B.Events))
			}
			for i, at := range a.Events {
				if d := math.Abs(p.Piece.Ratio*at + p.Piece.Offset - p.B.Events[i]); d > 1/p.B.FPS+1e-3 {
					t.Errorf("event %d: piece is %.3fs off", i, d)
				}
				n := int(math.Round(p.B.Events[i] * p.B.FPS))
				if bm.m(n) < changeFloor {
					t.Errorf("event %d: B picture %d changes only %.1f", i, n, bm.m(n))
				}
				// Where B shows A's pictures, its event picture must carry
				// the ID of A's event picture.
				x := int(math.Round(at * a.FPS))
				if p.Name != "native25" && bm.ids[n] != am.ids[x] {
					t.Errorf("event %d: B shows ID %d, A %d", i, bm.ids[n], am.ids[x])
				}
				if p.Name == "native25" {
					if d := math.Abs(float64(bm.ids[n])/25 - float64(am.ids[x])/a.FPS); d > 1.0/film {
						t.Errorf("event %d: content %.3fs apart", i, d)
					}
				}
			}
			want := len(am.ids)
			if p.Name != "retimed25" {
				want = int(math.Round(float64(len(am.ids)) * 25 / a.FPS))
			}
			if d := len(bm.ids) - want; d < -2 || d > 2 {
				t.Errorf("%d pictures, want about %d", len(bm.ids), want)
			}
		})
	}
}

// F1: each grade changes the picture the way it says, keeps the frame IDs, and
// leaves the events of the alignment list in place.
func TestGrades(t *testing.T) {
	ctx := alignContext(t)
	dir := t.TempDir()
	l := AlignmentList(160, 90, 24000, 1001)
	plain, truth := checkTruth(ctx, t, l, VariantA, dir)
	edge := -1 // a picture in the first Edge shot
	at := 0.0
	for _, s := range l.Shots {
		if s.Edge {
			edge = l.frame(at + s.Seconds/2)
			break
		}
		at += s.Seconds
	}
	// Block 64 is the left end of the middle row, where the edge box is.
	edgeContrast := func(s measured) float64 { return s.blocks[edge][64] - s.blocks[edge][66] }
	if edge < 0 || edgeContrast(plain) < 60 {
		t.Fatalf("no edge object at picture %d", edge)
	}
	lum := func(v, gamma, contrast, add float64) float64 {
		return 255 * min(1, max(0, 0.5+(math.Pow(v/255, gamma)-0.5)*contrast+add/255))
	}
	for name, g := range Grades() {
		t.Run(name, func(t *testing.T) {
			graded := l
			graded.Grade = g
			s, got := checkTruth(ctx, t, graded, VariantA, dir)
			if !slices.Equal(got.HardEvents(), truth.HardEvents()) {
				t.Fatal("grade changed the truth")
			}
			// Block 120 (row 7) is inside the picture in every grade but
			// crop, and away from the code band.
			before, after := plain.blocks[100][120], s.blocks[100][120]
			switch name {
			case "gamma08", "contrast85", "brightness":
				gamma, contrast := g.Gamma, g.Contrast
				if gamma == 0 {
					gamma = 1
				}
				if contrast == 0 {
					contrast = 1
				}
				// The mean of a mapped block is only near the mapped mean.
				if want := lum(before, gamma, contrast, g.Brightness); math.Abs(after-want) > 4 || math.Abs(after-before) < 2 {
					t.Errorf("block %.1f became %.1f, want about %.1f", before, after, want)
				}
			case "fullrange":
				if math.Abs(after-before) > 2 {
					t.Errorf("displayed level moved: %.1f to %.1f", before, after)
				}
				path, _ := render(ctx, t, graded, VariantA, dir)
				out, err := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-select_streams", "v", "-show_entries", "stream=color_range", "-of", "csv=p=0", path).Output()
				if err != nil || strings.TrimSpace(string(out)) != "pc" {
					t.Errorf("color_range %q, %v", out, err)
				}
			case "letterbox":
				for k := 128; k < 144; k++ {
					if s.blocks[edge][k] > 2 {
						t.Fatalf("bottom block %d is %.1f, want black", k, s.blocks[edge][k])
					}
				}
			case "crop":
				if d := edgeContrast(s); d > 30 {
					t.Errorf("edge object still there: %.1f above its surround", d)
				}
			}
		})
	}
}

// F2: an opening and a tail only A has.
func TestOpeningAndTailEdits(t *testing.T) {
	ctx := alignContext(t)
	dir := t.TempDir()
	l := OpeningTailList(160, 90, 24, 1)
	_, a := checkTruth(ctx, t, l, VariantA, dir)
	bm, b := checkTruth(ctx, t, l, VariantB, dir)
	pieces, err := Pieces(l, VariantA, l, VariantB)
	if err != nil {
		t.Fatal(err)
	}
	if len(pieces) != 1 || len(b.Spans) != 1 {
		t.Fatalf("pieces %+v, B spans %v", pieces, b.Spans)
	}
	p := pieces[0]
	opening, tail := p.A[0], float64(a.Pictures)/24-p.A[1]
	if math.Abs(opening-45) > 0.1 || math.Abs(tail-60) > 0.1 || p.Offset != -opening || p.B != [2]float64{0, float64(b.Pictures) / 24} {
		t.Fatalf("piece %+v", p)
	}
	if first := int(math.Round(p.A[0] * 24)); bm.ids[0] != first {
		t.Fatalf("B starts at ID %d, want %d", bm.ids[0], first)
	}
}

// Pieces also relates the same list at two rates: same wall time, ratio 1.
func TestPiecesAcrossRates(t *testing.T) {
	edits := EditFixtures(160, 90, 24, 1)
	f := edits[len(edits)-1] // two-offsets
	b := f.List
	b.FPSNum = 25
	pieces, err := Pieces(f.List, VariantA, b, VariantB)
	if err != nil {
		t.Fatal(err)
	}
	if len(pieces) != 2 || pieces[0].Ratio != 1 || math.Abs(pieces[0].Offset) > 2.0/24 || math.Abs(pieces[1].Offset+10) > 2.0/24 {
		t.Fatalf("pieces %+v", pieces)
	}
}

// F3: the lists that must not produce a suggestion.
func TestPatterns(t *testing.T) {
	ctx := alignContext(t)
	dir := t.TempDir()
	check := func(t *testing.T, p Pattern, num, den int) (measured, ShotTruth, []float64) {
		s, truth := checkTruth(ctx, t, PatternList(p, 160, 90, num, den), VariantA, dir)
		return s, truth, seconds(truth, float64(num)/float64(den))
	}
	equalGaps := func(t *testing.T, e []float64, gap, picture float64) {
		for i := 1; i < len(e); i++ {
			if math.Abs(e[i]-e[i-1]-gap) > picture+1e-9 {
				t.Fatalf("gap %.3f, want %v", e[i]-e[i-1], gap)
			}
		}
	}
	t.Run("metronome", func(t *testing.T) {
		_, truth, e := check(t, Metronome, 24, 1)
		if truth.Pictures != 14400 || len(e) != 59 {
			t.Fatalf("%d pictures, %d events", truth.Pictures, len(e))
		}
		equalGaps(t, e, 10, 1.0/24)
	})
	t.Run("slow-regular", func(t *testing.T) {
		for _, rate := range [][2]int{{24000, 1001}, {24, 1}, {25, 1}} {
			_, _, e := check(t, SlowRegular, rate[0], rate[1])
			if len(e) != 74 {
				t.Fatalf("%d events", len(e))
			}
			equalGaps(t, e, 4, float64(rate[1])/float64(rate[0]))
		}
	})
	t.Run("sparse", func(t *testing.T) {
		_, truth, e := check(t, Sparse, 24, 1)
		if truth.Pictures != 14400 || len(e) != 4 {
			t.Fatalf("%d pictures, %d events", truth.Pictures, len(e))
		}
	})
	t.Run("static", func(t *testing.T) {
		_, truth, _ := check(t, Static, 24, 1)
		if truth.Pictures != 14400 || len(truth.Cuts) != 0 || len(truth.Flashes) != 2 {
			t.Fatalf("truth %+v", truth)
		}
	})
	t.Run("strobe", func(t *testing.T) {
		s, truth, e := check(t, Strobing, 24, 1)
		if len(truth.Flicker) != 1 || len(e) != 2 {
			t.Fatalf("truth %+v", truth)
		}
		r := truth.Flicker[0]
		rises := 0
		for k := r[0]; k < r[1]; k++ {
			if s.m(k) >= changeFloor && s.level(k) > s.level(k-1) {
				rises++
			}
		}
		if length := float64(r[1]-r[0]) / 24; length != 20 || float64(rises)/length != 8 || length/(float64(truth.Pictures)/24) <= 0.3 {
			t.Fatalf("%d flashes in %v s", rises, length)
		}
	})
	t.Run("repeated", func(t *testing.T) {
		s, truth, e := check(t, Repeated, 24, 1)
		half := truth.Pictures / 2
		if half != 7200 || len(e)%2 != 1 { // two equal halves and the join
			t.Fatalf("%d pictures, %d events", truth.Pictures, len(e))
		}
		for k := range half {
			if d := math.Abs(s.level(k) - s.level(k+half)); d > 1 {
				t.Fatalf("picture %d differs by %.1f from its repeat", k, d)
			}
		}
		checkIrregular(t, e)
	})
}

// F4: drift from picture K on, over a wall-time pair and a retimed pair.
func TestDriftVariant(t *testing.T) {
	ctx := alignContext(t)
	dir := t.TempDir()
	a, _ := render(ctx, t, AlignmentList(160, 90, 24000, 1001), VariantA, dir)
	inputs := []struct {
		name     string
		path     string
		num, den int
	}{{name: "film", path: a, num: 24000, den: 1001}}
	for _, retimed := range []bool{false, true} {
		p, err := CadenceVariant(ctx, a, dir, retimed)
		if err != nil {
			t.Fatal(err)
		}
		name := map[bool]string{false: "resampled25", true: "retimed25"}[retimed]
		inputs = append(inputs, inputs[0])
		inputs[len(inputs)-1].name, inputs[len(inputs)-1].path, inputs[len(inputs)-1].num, inputs[len(inputs)-1].den = name, p, 25, 1
	}
	for _, in := range inputs {
		source := measure(ctx, t, in.path, 160, 90)
		for _, d := range []float64{0.0002, 0.002} {
			t.Run(in.name+"-"+strconv.FormatFloat(d, 'f', -1, 64), func(t *testing.T) {
				drift := Drift{FPSNum: in.num, FPSDen: in.den, K: len(source.ids) / 3, D: d}
				out, err := DriftVariant(ctx, in.path, dir, drift)
				if err != nil {
					t.Fatal(err)
				}
				pts := packetTimes(ctx, t, out)
				if !slices.Equal(measure(ctx, t, out, 160, 90).ids, source.ids) {
					t.Fatal("pictures changed")
				}
				shortest, longest := math.Inf(1), 0.0
				for n, got := range pts {
					if math.Abs(got-drift.Time(n)) > 0.0011 {
						t.Fatalf("picture %d at %.4f, want %.4f", n, got, drift.Time(n))
					}
					if n > drift.K {
						g := got - pts[n-1]
						shortest, longest = min(shortest, g), max(longest, g)
					}
				}
				period := float64(in.den) / float64(in.num)
				end := len(pts) - 1
				shift := pts[end] - float64(end)*period
				if want := float64(end-drift.K) * d * period; math.Abs(shift-want) > 0.0011 || shift < 0.04 {
					t.Fatalf("end shifted %.4f s, want %.4f", shift, want)
				}
				if longest-shortest < 0.0005 {
					t.Fatalf("timeline is not variable: intervals %.4f to %.4f", shortest, longest)
				}
			})
		}
	}
}

func packetTimes(ctx context.Context, t *testing.T, path string) []float64 {
	t.Helper()
	times, err := packetStarts(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	return times
}

// F5: a stream copy with a nonzero container start.
func TestOffsetRemux(t *testing.T) {
	ctx := alignContext(t)
	dir := t.TempDir()
	a, _ := render(ctx, t, AlignmentList(160, 90, 24000, 1001), VariantA, dir)
	const offset = 12.5
	b, err := OffsetRemux(ctx, a, dir, offset)
	if err != nil {
		t.Fatal(err)
	}
	pa, pb := packetTimes(ctx, t, a), packetTimes(ctx, t, b)
	if len(pa) != len(pb) || pb[0] != offset {
		t.Fatalf("%d and %d packets, first at %v", len(pa), len(pb), pb[0])
	}
	for n := range pa {
		if math.Abs(pb[n]-pa[n]-offset) > 0.0011 {
			t.Fatalf("packet %d moved by %v", n, pb[n]-pa[n])
		}
	}
	// Same coded pictures: nothing was re-encoded.
	hash := func(p string) string {
		out, err := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-i", p, "-map", "0:v", "-c", "copy", "-f", "streamhash", "-").Output()
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	if hash(a) != hash(b) {
		t.Fatal("packets changed")
	}
}

// F6: lists with different seeds share so little that no offset, at either
// rate ratio, lines up a quarter of their events within a picture.
func TestUnrelatedLists(t *testing.T) {
	const seeds = 6
	var events [seeds][]float64
	for i := range events {
		truth, err := UnrelatedList(uint64(i), 160, 90, 24000, 1001).Truth(VariantA)
		if err != nil {
			t.Fatal(err)
		}
		events[i] = seconds(truth, film)
		checkIrregular(t, events[i])
	}
	worst := 0.0
	for i := range seeds {
		for j := range seeds {
			if i == j {
				continue
			}
			for _, r := range []float64{1, film / 25} {
				if f := float64(bestCoincidence(events[i], events[j], r, 1.0/film)) / float64(min(len(events[i]), len(events[j]))); f > worst {
					worst = f
				}
			}
		}
	}
	if worst >= 0.25 {
		t.Fatalf("an offset lines up %.0f%% of the events", 100*worst)
	}
	if n := bestCoincidence(events[0], events[0], 1, 1.0/film); n != len(events[0]) {
		t.Fatalf("the measure finds only %d of a list in itself", n)
	}
	t.Logf("best chance coincidence %.0f%%", 100*worst)
	ctx := alignContext(t)
	dir := t.TempDir()
	for i := range uint64(2) {
		checkTruth(ctx, t, UnrelatedList(i, 160, 90, 24000, 1001), VariantA, dir)
	}
}

// bestCoincidence is the most events of a that some offset puts within tol of
// an event of b.
func bestCoincidence(a, b []float64, r, tol float64) int {
	var offsets []float64
	for _, t := range a {
		for _, u := range b {
			offsets = append(offsets, u-r*t)
		}
	}
	slices.Sort(offsets)
	best, lo := 0, 0
	for hi := range offsets {
		for offsets[hi]-offsets[lo] > 2*tol {
			lo++
		}
		best = max(best, hi-lo+1)
	}
	return min(best, len(a), len(b))
}

// F7: flash and dropout shapes.
func TestFlashList(t *testing.T) {
	ctx := alignContext(t)
	l, cases := FlashList(160, 90, 24, 1)
	s, truth := checkTruth(ctx, t, l, VariantA, t.TempDir())
	if len(truth.Flashes) != len(cases) || len(truth.Cuts) != len(cases)-1 {
		t.Fatalf("truth %+v", truth)
	}
	for i, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			if truth.Flashes[i] != c.At {
				t.Fatalf("truth at %d, case at %d", truth.Flashes[i], c.At)
			}
			base := s.level(c.At - 1)
			for k, want := range c.Levels {
				got := s.level(c.At+k) - base
				// The grid lines clip first, so large offsets fall a little short.
				if math.Abs(got-float64(want)) > 3+0.06*math.Abs(float64(want)) {
					t.Errorf("picture %d: level %+.1f, want %+d", k, got, want)
				}
			}
			end := c.At + len(c.Levels)
			if d := math.Abs(s.level(end) - base); d > 1 {
				t.Errorf("level did not return: %.1f off", d)
			}
			if c.Name == "return edges below threshold" {
				for k := c.At + 1; k <= end; k++ {
					if s.m(k) >= changeFloor {
						t.Errorf("return edge %d changes %.1f", k-c.At, s.m(k))
					}
				}
			}
		})
	}
}

// F8: close cuts and the weak blend.
func TestCloseCutList(t *testing.T) {
	ctx := alignContext(t)
	l, cases := CloseCutList(160, 90, 24, 1)
	path, truth := render(ctx, t, l, VariantA, t.TempDir())
	s := measure(ctx, t, path, 160, 90)
	var changes []int
	for k := 1; k < len(s.ids); k++ {
		if s.ids[k] != k {
			t.Fatalf("picture %d has ID %d", k, s.ids[k])
		}
		if s.m(k) >= changeFloor {
			changes = append(changes, k)
		}
	}
	var want []int
	for _, c := range cases {
		if !strings.HasPrefix(c.Name, "blend") {
			want = append(want, c.Changes...)
			continue
		}
		// The first mixed picture is below the floor but at least a quarter
		// of the step that follows it.
		x := c.Changes[len(c.Changes)-1]
		want = append(want, c.Changes[:len(c.Changes)-1]...)
		want = append(want, x+1)
		if first, next := s.m(x), s.m(x+1); first >= changeFloor || first < 0.25*next {
			t.Errorf("blend changes %.1f then %.1f", first, next)
		}
	}
	if !slices.Equal(changes, want) {
		t.Fatalf("changes at %v\nwant       %v", changes, want)
	}
	if len(truth.Flashes) != 0 {
		t.Fatalf("a blend is not a flash: %v", truth.Flashes)
	}
	for _, c := range cases[:6] {
		x, y := c.Changes[len(c.Changes)-2], c.Changes[len(c.Changes)-1]
		rise := math.Abs(s.level(x) - s.level(x-1))
		back := math.Abs(s.level(y) - s.level(x-1))
		if returns := strings.HasPrefix(c.Name, "return"); returns != (back <= 0.25*rise) {
			t.Errorf("%s: level moved %.1f and ends %.1f away", c.Name, rise, back)
		}
		if gap := y - x; !strings.Contains(c.Name, strconv.Itoa(gap)+" apart") {
			t.Errorf("%s: cuts %d apart", c.Name, gap)
		}
	}
}

// F9: equal mean, opposite layout.
func TestTwinList(t *testing.T) {
	ctx := alignContext(t)
	s, truth := checkTruth(ctx, t, TwinList(160, 90, 24, 1), VariantA, t.TempDir())
	if len(truth.Cuts) != 1 || len(truth.Gradual) != 1 {
		t.Fatalf("truth %+v", truth)
	}
	c, g := truth.Cuts[0], truth.Gradual[0]
	if d := math.Abs(s.level(c) - s.level(c-1)); d > 1 {
		t.Errorf("means differ by %.1f across the cut", d)
	}
	if s.m(c) < 60 {
		t.Errorf("layouts differ by only %.1f", s.m(c))
	}
	sum := 0.0
	for k := g[0] + 1; k < g[1]; k++ {
		if s.m(k) >= changeFloor {
			t.Errorf("dissolve step %d changes %.1f", k, s.m(k))
		}
		if d := math.Abs(s.level(k) - s.level(g[0])); d > 2 {
			t.Errorf("dissolve mean moves by %.1f", d)
		}
		sum += s.m(k)
	}
	if sum < 20 || g[1]-g[0] < 8 {
		t.Errorf("dissolve of %d pictures changes %.1f in total", g[1]-g[0], sum)
	}
}

// F10: edit lists and their pieces.
func TestEditFixtures(t *testing.T) {
	ctx := alignContext(t)
	dir := t.TempDir()
	// Piece offsets in seconds, B minus A.
	want := map[string][]float64{
		"insert-1s": {0, 1}, "split-50-50": {0, 90}, "static-180s": {17}, "static-150s": {17},
		"static-100s": {17}, "static-45s": {17}, "two-offsets": {0, -10},
	}
	fixtures := EditFixtures(160, 90, 24, 1)
	if len(fixtures) != len(want) {
		t.Fatalf("%d fixtures", len(fixtures))
	}
	for _, f := range fixtures {
		t.Run(f.Name, func(t *testing.T) {
			am, a := checkTruth(ctx, t, f.List, VariantA, dir)
			bm, _ := checkTruth(ctx, t, f.List, VariantB, dir)
			pieces, err := Pieces(f.List, VariantA, f.List, VariantB)
			if err != nil {
				t.Fatal(err)
			}
			if len(pieces) != len(want[f.Name]) {
				t.Fatalf("pieces %+v", pieces)
			}
			for i, p := range pieces {
				if math.Abs(p.Offset-want[f.Name][i]) > 1e-9 {
					t.Errorf("piece %d offset %v, want %v", i, p.Offset, want[f.Name][i])
				}
				for k := int(math.Round(p.A[0] * 24)); k < int(math.Round(p.A[1]*24)); k += 97 {
					if j := k + int(math.Round(p.Offset*24)); am.ids[k] != bm.ids[j] {
						t.Fatalf("piece %d: A %d and B %d show IDs %d and %d", i, k, j, am.ids[k], bm.ids[j])
					}
				}
			}
			e := seconds(a, 24)
			checkIrregular(t, e)
			var gaps []float64
			for i := 1; i < len(e); i++ {
				gaps = append(gaps, e[i]-e[i-1])
			}
			slices.Sort(gaps)
			if median := gaps[len(gaps)/2]; median >= 7.5 {
				t.Errorf("median gap %.1f s", median)
			}
			if f.Static == ([2]float64{}) {
				if gaps[len(gaps)-1] > 30 {
					t.Errorf("unexpected gap of %.1f s", gaps[len(gaps)-1])
				}
				return
			}
			// The stretch is exactly the gap between two events.
			length := f.Static[1] - f.Static[0]
			if math.Abs(gaps[len(gaps)-1]-length) > 2.0/24 || gaps[len(gaps)-2] > 30 {
				t.Errorf("largest gaps %v, want one of %v s", gaps[len(gaps)-2:], length)
			}
		})
	}
}

// Real-size F1 files, opt-in like the other long fixtures.
func TestLongGradeRatePair(t *testing.T) {
	dir := os.Getenv("FRANKENMUX_LONG_DIR")
	if dir == "" {
		t.Skip("set FRANKENMUX_LONG_DIR to render the real-size alignment pair")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
	defer cancel()
	start := time.Now()
	a, pairs, err := GradeRatePair(ctx, 1920, 1080, Grades()["gamma08"], dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("generated in %s", time.Since(start).Round(time.Second))
	if len(pairs) != 3 || len(a.Events) == 0 {
		t.Fatalf("%d pairs, %d events", len(pairs), len(a.Events))
	}
}
