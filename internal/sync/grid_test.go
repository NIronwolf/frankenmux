// SPDX-License-Identifier: GPL-3.0-or-later

package sync

import (
	"math"
	"strings"
	"testing"
)

// film is a synthetic picture timeline: n pictures at rate, timestamps rounded to
// round seconds (0.001 for Matroska), with edit applied to each picture's ideal
// time. edit may return skip to drop the picture.
func film(n int, rate, round float64, edit func(i int, t float64) (float64, bool)) []float64 {
	var out []float64
	for i := 0; i < n; i++ {
		t := float64(i) / rate
		if edit != nil {
			var skip bool
			if t, skip = edit(i, t); skip {
				continue
			}
		}
		if round > 0 {
			t = math.Round(t/round) * round
		}
		out = append(out, t)
	}
	return out
}

// sample reads the windows the product reads: 96 pictures at 0, 10 % ... 90 % of
// the duration, and the last four seconds.
func sample(pts []float64) []Window {
	dur := pts[len(pts)-1]
	var ws []Window
	for k := 0; k < 10; k++ {
		at := dur * float64(k) / 10
		i := 0
		for i < len(pts)-1 && pts[i] < at {
			i++
		}
		ws = append(ws, Window{At: at, PTS: pts[i:min(i+96, len(pts))]})
	}
	i := 0
	for i < len(pts)-1 && pts[i] < dur-4 {
		i++
	}
	return append(ws, Window{At: dur - 4, PTS: pts[i:], Tail: true})
}

const twoHours = 7200

func ntsc() float64 { return 24000. / 1001 }

func kinds(f []Finding) []FindingKind {
	var k []FindingKind
	for _, x := range f {
		k = append(k, x.Kind)
	}
	return k
}

func TestSampledExactNTSC(t *testing.T) {
	pts := film(int(twoHours*ntsc()), ntsc(), .001, nil)
	g := MeasureWindows(sample(pts), 0)
	if !g.Constant || math.Abs(g.Rate-ntsc()) > 1e-9 {
		t.Fatalf("exact 24000/1001: constant=%v rate=%.9f", g.Constant, g.Rate)
	}
	if g.Drift > .0011 {
		t.Fatalf("drift %.6f", g.Drift)
	}
	if f := g.Findings(ntsc()); len(f) != 0 {
		t.Fatalf("a regular file has nothing to report: %v", f)
	}
	if math.Abs(g.Origin) > .001 || g.Windows != 11 {
		t.Fatalf("origin %v windows %d", g.Origin, g.Windows)
	}
}

// The remux of the survey: timestamps at 13978/583 (23.97599), rounded to a
// millisecond. Against exact 24000/1001 it drifts about 10 ms over two hours,
// under a quarter of a picture, so it is usable, and the drift is reported.
func TestSampledDriftingRemux(t *testing.T) {
	rate := 13978. / 583
	pts := film(int(twoHours*rate), rate, .001, nil)
	g := MeasureWindows(sample(pts), 0)
	if !g.Constant {
		t.Fatalf("a 10 ms drift over a film is usable: %+v", g)
	}
	if math.Abs(g.Rate/rate-1) > 3e-7 {
		t.Fatalf("measured %.8f, want %.8f", g.Rate, rate)
	}
	f := g.Findings(23.976)
	if len(f) != 1 || f[0].Kind != FindDrift || f[0].Warn || !strings.Contains(f[0].Text, "ms over the video") {
		t.Fatalf("want one drift note, got %+v", f)
	}
	// The rounded rate the label says, as a grid, is also within a quarter picture.
	// Against exact 24000/1001 the drift is about 11 ms, just over a quarter
	// picture, so the measured rate (not the standard one) is what gets used.
	if d := 7200 * math.Abs(g.Rate/ntsc()-1); d < .008 || d > .015 {
		t.Fatalf("drift against 24000/1001 is %.4f s", d)
	}
	if g.Rate == ntsc() {
		t.Fatal("a drift over a quarter picture must not be snapped to the standard rate")
	}
}

func TestSampledWrongLabel(t *testing.T) {
	pts := film(int(twoHours*ntsc()), ntsc(), .001, nil)
	g := MeasureWindows(sample(pts), 0)
	f := g.Findings(500. / 21) // advertised 23.81
	if len(f) != 1 || f[0].Kind != FindWrongLabel || !f[0].Warn || !strings.Contains(f[0].Text, "advertised 23.81") || !strings.Contains(f[0].Text, "measured 23.976") {
		t.Fatalf("want a wrong-label warning, got %+v", f)
	}
	if g.Rate != ntsc() {
		t.Fatalf("the measured rate wins over the label: %v", g.Rate)
	}
}

func TestSampledOddConstantRate(t *testing.T) {
	for _, rate := range []float64{23.986, 24.083, 17.982, 24.417} {
		pts := film(int(2*3600*rate), rate, .001, nil)
		g := MeasureWindows(sample(pts), 0)
		if !g.Constant || math.Abs(g.Rate/rate-1) > 3e-7 {
			t.Fatalf("%v: constant=%v measured %.8f", rate, g.Constant, g.Rate)
		}
		f := g.Findings(rate)
		if len(f) != 1 || f[0].Kind != FindOddRate {
			t.Fatalf("%v: want an odd-rate warning, got %+v", rate, f)
		}
	}
}

// Evenly spaced windows fit a rate one picture per window spacing off almost as well,
// and the rounding of the times can put the windows' own rates nearer to that one. A
// standard rate has to win at every length; a real odd rate as near must stay.
func TestSampledStandardRateAtAnyLength(t *testing.T) {
	for _, rate := range []float64{ntsc(), 24, 30000. / 1001, 60000. / 1001} {
		wrong := 0
		for minutes := 90.; minutes < 150; minutes++ {
			// Times start anywhere within a millisecond and, as in some real files,
			// can be a millisecond off.
			shift := math.Mod(minutes, 10) * 1e-4
			pts := film(int(minutes*60*rate), rate, .001, func(i int, t float64) (float64, bool) {
				return t + shift + float64(i*7919%11)*1e-4, false
			})
			if g := MeasureWindows(sample(pts), 0); g.Rate != rate {
				wrong++
				t.Logf("%.3f, %.0f minutes: measured %.6f", rate, minutes, g.Rate)
			}
		}
		if wrong > 0 {
			t.Errorf("%.3f: %d lengths measured wrong", rate, wrong)
		}
	}
	for _, rate := range []float64{23.97622, 23.9998} {
		pts := film(int(3*3600*rate), rate, .001, nil)
		if g := MeasureWindows(sample(pts), 0); math.Abs(g.Rate/rate-1) > 3e-7 {
			t.Errorf("odd rate %v measured as %.8f", rate, g.Rate)
		}
	}
}

func TestSampledLateFirstPicture(t *testing.T) {
	// The first picture shows at once; the next comes three pictures later and
	// the film runs on the grid from there.
	pts := film(int(twoHours*ntsc()), ntsc(), .001, func(i int, t float64) (float64, bool) { return t, i == 1 || i == 2 })
	g := MeasureWindows(sample(pts), 0)
	if !g.Constant || math.Abs(g.Rate-ntsc()) > 1e-9 {
		t.Fatalf("late first picture: constant=%v rate=%.9f", g.Constant, g.Rate)
	}
	if math.Abs(g.LateStart-3/ntsc()) > .002 || math.Abs(g.Origin) > .001 {
		t.Fatalf("late start %.4f origin %.6f", g.LateStart, g.Origin)
	}
	f := g.Findings(ntsc())
	if len(f) != 1 || f[0].Kind != FindLateStart || f[0].Warn {
		t.Fatalf("a late start is a note, not a warning: %+v", f)
	}
	// Off the grid by a fraction of a picture: still excluded from the rate.
	odd := film(int(twoHours*ntsc()), ntsc(), .001, func(i int, t float64) (float64, bool) {
		if i == 0 {
			return 0, false
		}
		return t + .0125, false
	})
	g = MeasureWindows(sample(odd), 0)
	if !g.Constant || math.Abs(g.Rate-ntsc()) > 1e-9 || g.LateStart == 0 {
		t.Fatalf("shifted start: %+v", g)
	}
}

// One picture missing every 5000 pictures (about three and a half minutes) is invisible inside a
// window, so the sample only sees it when the container states a picture count;
// the full scan finds each one.
func TestDroppedPictureEveryN(t *testing.T) {
	const every = 5000
	n := int(twoHours * ntsc())
	dropped := 0
	pts := film(n, ntsc(), .001, func(i int, t float64) (float64, bool) {
		if i > 0 && i%every == 0 {
			dropped++
			return t, true
		}
		return t, false
	})
	// Dropped pictures leave the grid intact, so the sample alone measures a
	// clean file.
	g := MeasureWindows(sample(pts), 0)
	if !g.Constant || g.Dropped != 0 {
		t.Fatalf("sample without a count: %+v", g)
	}
	// With the container's count, the shortfall is the dropped pictures.
	g = MeasureWindows(sample(pts), len(pts))
	if g.CountShort < dropped-2 || g.CountShort > dropped+2 || g.Dropped != g.CountShort {
		t.Fatalf("declared count: dropped %d, shortfall %d", dropped, g.CountShort)
	}
	if f := g.Findings(ntsc()); len(f) == 0 || f[0].Kind != FindDropped || !f[0].Warn {
		t.Fatalf("want a dropped-pictures warning, got %+v", f)
	}
	// The full scan counts and locates every one.
	tl := mustTimeline(t, pts)
	full := Summarize(tl)
	if !full.Constant || full.Dropped != dropped || full.ExceptionCount != dropped || full.Pictures != len(pts) {
		t.Fatalf("full scan: dropped=%d exceptions=%d pictures=%d constant=%v, want %d dropped", full.Dropped, full.ExceptionCount, full.Pictures, full.Constant, dropped)
	}
	if len(full.Exceptions) != dropped || full.Exceptions[0].Missing != 1 {
		t.Fatalf("exceptions %d, first %+v", len(full.Exceptions), full.Exceptions[0])
	}
	if want := float64(every-1) / ntsc(); math.Abs(full.Exceptions[0].At-want) > .002 {
		t.Fatalf("first gap at %.3f, want %.3f", full.Exceptions[0].At, want)
	}
	f := full.Findings(ntsc())
	if f[0].Kind != FindDropped || !strings.Contains(f[0].Text, "first at") {
		t.Fatalf("%+v", f)
	}
	// A gap inside a window is seen without a count.
	g = MeasureWindows([]Window{{At: 0, PTS: film(120, 24, .001, func(i int, t float64) (float64, bool) { return t, i == 40 })}}, 0)
	if g.Dropped != 1 || !g.Constant {
		t.Fatalf("in-window drop: %+v", g)
	}
}

func TestVariableTiming(t *testing.T) {
	// Irregular intervals inside the windows.
	jitter := film(int(1800*24), 24, .001, func(i int, t float64) (float64, bool) {
		return t + .012*math.Sin(float64(i)*1.7), false
	})
	if g := MeasureWindows(sample(jitter), 0); g.Constant {
		t.Fatalf("jittered timing must not be constant: %+v", g)
	}
	// A splice: 24 fps for the first half, 25 for the rest.
	half := film(int(900*24), 24, .001, nil)
	end := half[len(half)-1] + 1.0/24
	for _, p := range film(int(900*25), 25, .001, nil) {
		half = append(half, end+p)
	}
	g := MeasureWindows(sample(half), 0)
	if g.Constant {
		t.Fatalf("spliced rates must not be constant: %+v", g)
	}
	f := g.Findings(24)
	if len(f) == 0 || f[0].Kind != FindVariable || !f[0].Warn {
		t.Fatalf("want a variable-timing warning: %+v", f)
	}
	// A splice with a phase jump: same rate, half a picture of timeline removed.
	phase := film(int(1800*24), 24, .001, func(i int, t float64) (float64, bool) {
		if i > 20000 {
			t += .0208
		}
		return t, false
	})
	// A half-picture phase jump can be absorbed by a slightly different rate: the
	// sample accepts such a file provisionally (the full scan sees the step), and
	// only the measured drift shows it. Sampling is not a splice detector.
	if g := MeasureWindows(sample(phase), 0); g.Drift < .005 {
		t.Fatalf("a half-picture phase jump between windows must show as drift: %+v", g)
	}
	// The full scan agrees on all three.
	for name, pts := range map[string][]float64{"jitter": jitter, "splice": half, "phase": phase} {
		if Summarize(mustTimeline(t, pts)).Constant {
			t.Errorf("%s: full scan calls it constant", name)
		}
	}
}

func TestFullScanRegularFileIsTiny(t *testing.T) {
	pts := film(int(twoHours*ntsc()), ntsc(), .001, nil)
	g := Summarize(mustTimeline(t, pts))
	if !g.Constant || g.Pictures != len(pts) || g.ExceptionCount != 0 || g.Dropped != 0 || g.LateStart != 0 {
		t.Fatalf("%+v", g)
	}
	if math.Abs(g.Rate/ntsc()-1) > 1e-8 {
		t.Fatalf("full-scan rate %.10f", g.Rate)
	}
}

func TestGridWithoutEnoughData(t *testing.T) {
	if g := MeasureWindows(nil, 0); g.Rate != 0 || g.Constant {
		t.Fatalf("%+v", g)
	}
	if g := MeasureWindows([]Window{{PTS: []float64{0, .04, .08}}}, 0); g.Rate != 0 {
		t.Fatalf("three pictures say nothing: %+v", g)
	}
	if f := (Grid{}).Findings(24); len(f) != 0 {
		t.Fatal(f)
	}
}

func TestShortFileSingleWindow(t *testing.T) {
	pts := film(70*24, 24, .001, nil)
	g := MeasureWindows([]Window{{At: 0, PTS: pts, Tail: true}}, 0)
	if !g.Constant || g.Rate != 24 {
		t.Fatalf("%+v", g)
	}
}

func mustTimeline(t *testing.T, pts []float64) Timeline {
	t.Helper()
	tl, err := New(pts, pts[len(pts)-1]+1/ntsc())
	if err != nil {
		t.Fatal(err)
	}
	return tl
}
