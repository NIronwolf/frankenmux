// SPDX-License-Identifier: GPL-3.0-or-later

package autoalign_test

// End to end on the F1-F10 fixtures (design note sections 11 and 12, T3-T5):
// render, extract with ffmpeg, run the core, judge the result by the burned-in
// frame IDs. A wrong proposal fails; a refusal is logged. The results are
// summarised in docs/auto-alignment-tuning.md.
//
//	go test ./internal/autoalign -run TestEndToEnd -v
//	FRANKENMUX_E2E=all go test ./internal/autoalign -run TestEndToEnd -v
//
// The default run is the part CI can afford; "all" adds the rest.

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/autoalign"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/testmedia"
)

const (
	width, height = 160, 90
	filmRate      = 24000.0 / 1001
)

var (
	ntsc = media.Rational{Num: 24000, Den: 1001}
	f24  = media.Rational{Num: 24, Den: 1}
	pal  = media.Rational{Num: 25, Den: 1}
)

type harness struct {
	ctx context.Context
	dir string
	all bool
}

func newHarness(t *testing.T) harness {
	t.Helper()
	if testing.Short() {
		t.Skip("short")
	}
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " not found")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 9*time.Minute)
	t.Cleanup(cancel)
	return harness{ctx: ctx, dir: t.TempDir(), all: os.Getenv("FRANKENMUX_E2E") == "all"}
}

func (h harness) check(t *testing.T, err error) {
	t.Helper()
	if errors.Is(err, testmedia.ErrUnsupported) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func (h harness) load(t *testing.T, path string, rate media.Rational, idRate float64) clip {
	t.Helper()
	c, err := extract(h.ctx, path, width, height, rate, idRate)
	h.check(t, err)
	return c
}

func (h harness) render(t *testing.T, l testmedia.ShotList, v testmedia.Variant) (clip, testmedia.ShotTruth) {
	t.Helper()
	path, truth, err := testmedia.GenerateShots(h.ctx, l, v, h.dir)
	h.check(t, err)
	r := media.Rational{Num: int64(l.FPSNum), Den: int64(l.FPSDen)}
	return h.load(t, path, r, r.Float()), truth
}

// outcome judges one search. The error of a proposal is the largest distance, in
// pictures of the slower grid, between the content of an A picture and of the B
// picture the applied alignment shows for it, over the anchors, the matched
// landmarks and every picture called consistent.
func outcome(t *testing.T, a, b clip) (autoalign.Result, float64) {
	t.Helper()
	res, err := autoalign.Suggest(context.Background(), a.side("a"), b.side("b"), autoalign.DefaultParams())
	if err != nil {
		t.Fatal(err)
	}
	sources := [2]timeline.Source{a.source, b.source}
	rate := min(a.idRate, b.idRate)
	worst := 0.0
	for i, p := range res.Pieces {
		apart := func(x, y int) float64 {
			return math.Abs(float64(a.ids[x])/a.idRate-float64(b.ids[y])/b.idRate) * rate
		}
		at := func(c clip, pts float64) int {
			n, ok := c.source.Frames.At(c.source.ObservedStart(pts))
			if !ok {
				t.Fatalf("no picture at %.3f", pts)
			}
			return n
		}
		own := 0.0
		for _, v := range p.Pairs {
			own = max(own, apart(at(a, v.A), at(b, v.B)))
		}
		own = max(own, apart(at(a, p.Alignment.Anchors[0]), at(b, p.Alignment.Anchors[1])))
		j := 0
		for n, f := range a.source.Frames {
			for j < len(p.Consistent) && p.Consistent[j].End <= f.Start+1e-6 {
				j++
			}
			if j == len(p.Consistent) || f.Start < p.Consistent[j].Start-1e-6 {
				continue
			}
			u, ok := p.Alignment.Target(sources, f.Start)
			if !ok {
				t.Errorf("piece %d: consistent A %.3f has no B picture", i, f.Start)
				continue
			}
			own = max(own, apart(n, at(b, u)))
		}
		worst = max(worst, own)
		t.Logf("piece %d: %v, A %.1f-%.1f s, offset %.3f s, ratio %.4f, %d matches, off by %.2f pictures",
			i, p.Alignment.Kind == timeline.OrdinalCadence, p.Span[0], p.Span[1], p.Offset, p.Ratio, len(p.Pairs), own)
	}
	return res, worst
}

// limit is one picture of the slower grid, with a little room for timestamps
// rounded to milliseconds.
const limit = 1.05

// related is a pair that does correspond: a refusal is recorded, a proposal must
// be right. kind is the only alignment kind the pair can be.
func related(t *testing.T, a, b clip, kind timeline.Kind) autoalign.Result {
	t.Helper()
	res, worst := outcome(t, a, b)
	if len(res.Pieces) == 0 {
		t.Logf("RESULT refused: %s", refusal(res))
		return res
	}
	t.Logf("RESULT proposed %d piece(s), off by %.2f pictures", len(res.Pieces), worst)
	if worst > limit {
		t.Errorf("wrong proposal: off by %.2f pictures", worst)
	}
	for _, p := range res.Pieces {
		if p.Alignment.Kind != kind {
			t.Errorf("kind %v, want %v", p.Alignment.Kind, kind)
		}
	}
	return res
}

// refused is a pair that must give no suggestion.
func refused(t *testing.T, a, b clip) {
	t.Helper()
	res, worst := outcome(t, a, b)
	if len(res.Pieces) != 0 {
		t.Errorf("proposed %d piece(s), off by %.2f pictures", len(res.Pieces), worst)
		return
	}
	t.Logf("RESULT refused: %s", refusal(res))
}

// mustPropose fails on a refusal, for the easy pairs: without it a matcher that
// refused everything would pass.
func mustPropose(t *testing.T, res autoalign.Result) {
	t.Helper()
	if len(res.Pieces) == 0 {
		t.Errorf("refused an equal-rate pair: %s", refusal(res))
	}
}

// refusal is the reason and, for the largest rejected candidate, every failed
// gate with its measured values.
func refusal(res autoalign.Result) string {
	var best *autoalign.Candidate
	for i := range res.Rejected {
		if best == nil || len(res.Rejected[i].Pairs) > len(best.Pairs) {
			best = &res.Rejected[i]
		}
	}
	out := res.Reason
	if best == nil {
		return out
	}
	var failed []string
	for _, g := range best.Gates {
		if !g.Passed && !g.Skipped {
			failed = append(failed, fmt.Sprintf("%s %s", g.ID, g.Detail))
		}
	}
	return out + " [" + strings.Join(failed, "; ") + "]"
}

// detected compares the hard events found in a file with the given truth.
// known lists the pictures the detector is known to miss; the test fails when
// that list changes either way, so the tuning report stays true.
func detected(t *testing.T, c clip, p autoalign.Params, want []testmedia.Event, known ...int) {
	t.Helper()
	got := map[int]bool{} // Picture to "is a flash or dropout".
	for _, e := range autoalign.Detect(c.side("a"), p).Events {
		if e.Kind == autoalign.Gradual {
			continue
		}
		n, _ := c.source.Frames.At(c.source.ObservedStart(e.PTS))
		got[n] = e.Kind != autoalign.Cut
	}
	var missed, wrong []int
	for _, e := range want {
		if flash, ok := got[e.Picture]; !ok || flash != (e.Kind == testmedia.FlashEvent) {
			missed = append(missed, e.Picture)
		}
		delete(got, e.Picture)
	}
	for n := range got {
		wrong = append(wrong, n)
	}
	slices.Sort(wrong)
	t.Logf("DETECT %d of %d events; missed %v, extra %v", len(want)-len(missed), len(want), missed, wrong)
	if !slices.Equal(missed, known) || len(wrong) > 0 {
		t.Errorf("events differ from truth: missed or wrong kind at %v (known %v), extra at %v", missed, known, wrong)
	}
}

// F1: grades at one rate, then the graded 25 fps files against film.
func TestEndToEndGradeAndRate(t *testing.T) {
	h := newHarness(t)
	list := testmedia.AlignmentList(width, height, 24000, 1001)
	a, truth := h.render(t, list, testmedia.VariantA)
	// Every grade misses the same one: the cut that ends the slow pan, where
	// the pan has raised the local threshold.
	const panCut = 5538
	t.Run("events", func(t *testing.T) { detected(t, a, autoalign.DefaultParams(), truth.HardEvents(), panCut) })
	const skip = 240
	t.Run("same file, later start", func(t *testing.T) {
		mustPropose(t, related(t, a, a.cut(skip, len(a.ids)), timeline.TimestampOffset))
	})
	grades := []string{"gamma08"}
	if h.all {
		grades = []string{"gamma08", "contrast85", "brightness", "fullrange", "letterbox", "crop"}
	}
	for _, name := range grades {
		t.Run(name, func(t *testing.T) {
			graded := list
			graded.Grade = testmedia.Grades()[name]
			b, truth := h.render(t, graded, testmedia.VariantA)
			detected(t, b, autoalign.DefaultParams(), truth.HardEvents(), panCut)
			mustPropose(t, related(t, a, b.cut(skip, len(b.ids)), timeline.TimestampOffset))
		})
	}

	graded := list
	graded.Grade = testmedia.Grades()["gamma08"]
	path, _, err := testmedia.GenerateShots(h.ctx, graded, testmedia.VariantA, h.dir)
	h.check(t, err)
	for _, c := range []struct {
		name string
		kind timeline.Kind
		load func(t *testing.T) clip
	}{
		{"native25", timeline.TimestampOffset, func(t *testing.T) clip {
			native := testmedia.AlignmentList(width, height, 25, 1)
			native.Grade = graded.Grade
			b, _ := h.render(t, native, testmedia.VariantA)
			return b
		}},
		{"resampled25", timeline.TimestampOffset, func(t *testing.T) clip {
			p, err := testmedia.CadenceVariant(h.ctx, path, h.dir, false)
			h.check(t, err)
			return h.load(t, p, pal, filmRate)
		}},
		{"retimed25", timeline.OrdinalCadence, func(t *testing.T) clip {
			p, err := testmedia.CadenceVariant(h.ctx, path, h.dir, true)
			h.check(t, err)
			return h.load(t, p, pal, filmRate)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			b := c.load(t)
			related(t, a, b, c.kind)
			t.Run("later start", func(t *testing.T) { related(t, a, b.cut(250, len(b.ids)), c.kind) })
		})
	}
}

// F2: an opening and a tail only A has.
func TestEndToEndOpeningAndTail(t *testing.T) {
	h := newHarness(t)
	l := testmedia.OpeningTailList(width, height, 24, 1)
	a, truth := h.render(t, l, testmedia.VariantA)
	b, _ := h.render(t, l, testmedia.VariantB)
	detected(t, a, autoalign.DefaultParams(), truth.HardEvents())
	mustPropose(t, related(t, a, b, timeline.TimestampOffset))
}

// F3 (T4): content that must not produce a suggestion. B is the same file
// starting six seconds later. The repeated list is instead tried against one
// copy of its pattern, so either copy could be the one.
func TestEndToEndPatterns(t *testing.T) {
	h := newHarness(t)
	patterns := []testmedia.Pattern{testmedia.Strobing, testmedia.Repeated, testmedia.SlowRegular}
	if h.all {
		patterns = []testmedia.Pattern{testmedia.Metronome, testmedia.Sparse, testmedia.Static, testmedia.Strobing, testmedia.Repeated, testmedia.SlowRegular}
	}
	for _, p := range patterns {
		t.Run(string(p), func(t *testing.T) {
			a, _ := h.render(t, testmedia.PatternList(p, width, height, 24, 1), testmedia.VariantA)
			if p == testmedia.Repeated {
				once := a.cut(6*24, len(a.ids)/2)
				refused(t, once, a)
				// The other way round the check does not see the second copy
				// (G6 looks for competitors of A's piece in B only) and one
				// copy is proposed. It is correct as far as it goes; the
				// tuning report lists it.
				t.Run("twice against once", func(t *testing.T) { related(t, a, once, timeline.TimestampOffset) })
				return
			}
			refused(t, a, a.cut(6*24, len(a.ids)))
			if p == testmedia.SlowRegular {
				b, _ := h.render(t, testmedia.PatternList(p, width, height, 25, 1), testmedia.VariantA)
				t.Run("24 against 25", func(t *testing.T) { refused(t, a, b) })
			}
		})
	}
}

// F4 (T5): a timeline that runs slow from a third of the way in.
func TestEndToEndDrift(t *testing.T) {
	h := newHarness(t)
	if !h.all {
		t.Skip("set FRANKENMUX_E2E=all")
	}
	path, _, err := testmedia.GenerateShots(h.ctx, testmedia.AlignmentList(width, height, 24000, 1001), testmedia.VariantA, h.dir)
	h.check(t, err)
	a := h.load(t, path, ntsc, filmRate)
	for _, retimed := range []bool{false, true} {
		name, kind := "resampled25", timeline.TimestampOffset
		if retimed {
			name, kind = "retimed25", timeline.OrdinalCadence
		}
		input, err := testmedia.CadenceVariant(h.ctx, path, h.dir, retimed)
		h.check(t, err)
		pictures := len(h.load(t, input, pal, filmRate).ids)
		for _, d := range []float64{0.0002, 0.002} {
			out, err := testmedia.DriftVariant(h.ctx, input, h.dir, testmedia.Drift{FPSNum: 25, FPSDen: 1, K: pictures / 3, D: d})
			h.check(t, err)
			t.Run(fmt.Sprintf("%s %gppm", name, d*1e6), func(t *testing.T) {
				b := h.load(t, out, pal, filmRate)
				related(t, a, b, kind)
				// The first 200 s: a hull short enough for 200 ppm to stay
				// within a picture.
				t.Run("first 200s", func(t *testing.T) { related(t, a.cut(0, 4795), b.cut(0, 200*25), kind) })
			})
		}
	}
}

// F5: a nonzero container start changes nothing.
func TestEndToEndContainerOffset(t *testing.T) {
	h := newHarness(t)
	path, _, err := testmedia.GenerateShots(h.ctx, testmedia.AlignmentList(width, height, 24000, 1001), testmedia.VariantA, h.dir)
	h.check(t, err)
	remux, err := testmedia.OffsetRemux(h.ctx, path, h.dir, 12.5)
	h.check(t, err)
	a, b := h.load(t, path, ntsc, filmRate), h.load(t, remux, ntsc, filmRate)
	res := related(t, a, b, timeline.TimestampOffset)
	mustPropose(t, res)
	for _, p := range res.Pieces {
		if math.Abs(p.Offset) > 0.002 {
			t.Errorf("offset %.4f, want 0", p.Offset)
		}
	}
}

// F6 (T4): unrelated films.
func TestEndToEndUnrelated(t *testing.T) {
	h := newHarness(t)
	seeds := 2
	if h.all {
		seeds = 4
	}
	var clips []clip
	for i := range seeds {
		c, _ := h.render(t, testmedia.UnrelatedList(uint64(i+1), width, height, 24, 1), testmedia.VariantA)
		clips = append(clips, c)
	}
	for i := range clips {
		for j := i + 1; j < len(clips); j++ {
			t.Run(fmt.Sprintf("seed %d against %d", i+1, j+1), func(t *testing.T) { refused(t, clips[i], clips[j]) })
		}
	}
}

// F7, F8 and F9: the detector against truth, and the short pair they make.
func TestEndToEndFlashesAndCloseCuts(t *testing.T) {
	h := newHarness(t)
	t.Run("F7 flashes", func(t *testing.T) {
		l, _ := testmedia.FlashList(width, height, 24, 1)
		a, truth := h.render(t, l, testmedia.VariantA)
		detected(t, a, autoalign.DefaultParams(), truth.HardEvents())
		related(t, a, a.cut(72, len(a.ids)), timeline.TimestampOffset)
	})
	t.Run("F8 close cuts", func(t *testing.T) {
		l, cases := testmedia.CloseCutList(width, height, 24, 1)
		a, _ := h.render(t, l, testmedia.VariantA)
		var want []testmedia.Event
		for _, c := range cases {
			want = append(want, c.Want...)
		}
		// The list's shot lengths are near enough to even that the montage rule
		// drops its events, so the close-cut rules are checked with that rule
		// off. The pair below runs with the defaults.
		p := autoalign.DefaultParams()
		p.Detect.RegularEvents = math.MaxInt32
		detected(t, a, p, want)
		related(t, a, a.cut(72, len(a.ids)), timeline.TimestampOffset)
	})
	t.Run("F9 twins", func(t *testing.T) {
		a, truth := h.render(t, testmedia.TwinList(width, height, 24, 1), testmedia.VariantA)
		detected(t, a, autoalign.DefaultParams(), truth.HardEvents())
		related(t, a, a.cut(48, len(a.ids)), timeline.TimestampOffset)
	})
}

// F10 (T5): insertions, quiet stretches and two offsets.
func TestEndToEndEdits(t *testing.T) {
	h := newHarness(t)
	for _, f := range testmedia.EditFixtures(width, height, 24, 1) {
		if !h.all && f.Name != "insert-1s" {
			continue
		}
		t.Run(f.Name, func(t *testing.T) {
			a, _ := h.render(t, f.List, testmedia.VariantA)
			b, _ := h.render(t, f.List, testmedia.VariantB)
			pieces, err := testmedia.Pieces(f.List, testmedia.VariantA, f.List, testmedia.VariantB)
			h.check(t, err)
			for _, p := range pieces {
				t.Logf("truth: A %.1f-%.1f s, offset %.3f s", p.A[0], p.A[1], p.Offset)
			}
			if f.Static[1] > 0 {
				t.Logf("truth: event-free A %.1f-%.1f s", f.Static[0], f.Static[1])
			}
			related(t, a, b, timeline.TimestampOffset)
		})
	}
}
