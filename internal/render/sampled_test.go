// SPDX-License-Identifier: GPL-3.0-or-later

package render

import (
	"context"
	"fmt"
	"math"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/testmedia"
)

// fakeFFprobe answers the two calls sampledProbe makes from a synthetic list of
// presentation times, the way ffprobe does: a header, and the packets from the
// last keyframe before a position.
type fakeFFprobe struct {
	pts        []float64 // Sorted presentation times.
	label      string    // avg_frame_rate
	declared   string    // NUMBER_OF_FRAMES tag, "" for none
	gop        int       // Pictures from the keyframe to the position.
	calls      atomic.Int32
	packetRead atomic.Int64
}

func (f *fakeFFprobe) run(_ context.Context, args ...string) ([]byte, error) {
	f.calls.Add(1)
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "-read_intervals") {
		tags := ""
		if f.declared != "" {
			tags = `,"tags":{"NUMBER_OF_FRAMES":"` + f.declared + `"}`
		}
		dur := f.pts[len(f.pts)-1] + 1.0/24
		return []byte(fmt.Sprintf(`{"streams":[{"avg_frame_rate":"%s","r_frame_rate":"%s"%s}],"format":{"start_time":"0.000000","duration":"%.6f"}}`, f.label, f.label, tags, dur)), nil
	}
	var interval string
	for i, a := range args {
		if a == "-read_intervals" {
			interval = args[i+1]
		}
	}
	at, rest, _ := strings.Cut(interval, "%")
	pos, err := strconv.ParseFloat(at, 64)
	if err != nil {
		return nil, err
	}
	i := sort.SearchFloat64s(f.pts, pos)
	i = max(0, i-f.gop)
	end := len(f.pts)
	if n, ok := strings.CutPrefix(rest, "+#"); ok {
		c, _ := strconv.Atoi(n)
		end = min(len(f.pts), i+c)
	}
	var b strings.Builder
	for _, p := range f.pts[i:end] {
		fmt.Fprintf(&b, "%.6f\n", p)
	}
	f.packetRead.Add(int64(end - i))
	return []byte(b.String()), nil
}

func ntscRate() float64 { return 24000. / 1001 }

// reel builds n pictures at rate with millisecond timestamps, edited by edit.
func reel(n int, rate float64, edit func(i int, t float64) (float64, bool)) []float64 {
	var out []float64
	for i := 0; i < n; i++ {
		t := float64(i) / rate
		if edit != nil {
			var skip bool
			if t, skip = edit(i, t); skip {
				continue
			}
		}
		out = append(out, math.Round(t*1000)/1000)
	}
	return out
}

func TestSampledProbeExactFile(t *testing.T) {
	f := &fakeFFprobe{pts: reel(int(7200*ntscRate()), ntscRate(), nil), label: "24000/1001", gop: 48}
	s, err := sampledProbe(context.Background(), "x.mkv", f.run)
	if err != nil {
		t.Fatal(err)
	}
	if !s.Grid.Constant || s.Grid.Rate != ntscRate() || s.Advertised != ntscRate() || s.Grid.Windows != 11 {
		t.Fatalf("%+v", s)
	}
	if got := f.calls.Load(); got != 12 {
		t.Fatalf("one header and eleven windows, got %d calls", got)
	}
	// The point of sampling: a small fraction of the packets of the file.
	if read := f.packetRead.Load(); float64(read) > .05*float64(len(f.pts)) {
		t.Fatalf("read %d of %d packets", read, len(f.pts))
	}
}

func TestSampledProbeWrongLabelAndStartOffset(t *testing.T) {
	// 23.976 timestamps, labelled 23.81, with a late first picture.
	f := &fakeFFprobe{pts: reel(int(3600*ntscRate()), ntscRate(), func(i int, t float64) (float64, bool) { return t, i == 1 || i == 2 }), label: "500/21", gop: 24}
	s, err := sampledProbe(context.Background(), "x.mkv", f.run)
	if err != nil {
		t.Fatal(err)
	}
	if s.Grid.Rate != ntscRate() || !s.Grid.Constant || s.Grid.LateStart == 0 {
		t.Fatalf("%+v", s.Grid)
	}
	found := false
	for _, fd := range s.Grid.Findings(s.Advertised) {
		found = found || fd.Kind == timeline.FindWrongLabel
	}
	if !found {
		t.Fatalf("a 23.81 label on a 23.976 file must be reported: %+v", s.Grid.Findings(s.Advertised))
	}
}

func TestSampledProbeDeclaredCountFindsDroppedPictures(t *testing.T) {
	pts := reel(int(7200*ntscRate()), ntscRate(), func(i int, t float64) (float64, bool) { return t, i > 0 && i%5000 == 0 })
	f := &fakeFFprobe{pts: pts, label: "24000/1001", declared: strconv.Itoa(len(pts)), gop: 24}
	s, err := sampledProbe(context.Background(), "x.mkv", f.run)
	if err != nil {
		t.Fatal(err)
	}
	if s.Grid.Dropped < 30 {
		t.Fatalf("about 34 pictures are missing: %+v", s.Grid)
	}
}

func TestSampledProbeFailures(t *testing.T) {
	boom := func(context.Context, ...string) ([]byte, error) { return nil, fmt.Errorf("boom") }
	if _, err := sampledProbe(context.Background(), "x", boom); err == nil {
		t.Fatal("a failing ffprobe must fail the check")
	}
	// A file with no timing in its packets cannot be measured.
	f := &fakeFFprobe{pts: []float64{0, .04, .08}, label: "25/1", gop: 0}
	if _, err := sampledProbe(context.Background(), "x", f.run); err == nil {
		t.Fatal("three pictures cannot measure a rate")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	g := &fakeFFprobe{pts: reel(100000, 24, nil), label: "24/1"}
	if _, err := sampledProbe(ctx, "x", g.run); err == nil {
		t.Fatal("a cancelled check must fail")
	}
}

func TestParseHeader(t *testing.T) {
	h, err := parseHeader([]byte(`{"streams":[{"avg_frame_rate":"0/0","r_frame_rate":"25/1","nb_frames":"N/A","color_transfer":"smpte2084","tags":{"NUMBER_OF_FRAMES-eng":"1234"}}],"format":{"start_time":"1.5","duration":"N/A"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if h.Advertised != 25 || h.Declared != 1234 || !h.HDR || h.Start != 1.5 || h.Duration != 0 {
		t.Fatalf("%+v", h)
	}
	if _, err := parseHeader([]byte(`{"streams":[]}`)); err == nil {
		t.Fatal("no video stream accepted")
	}
	if _, err := parseHeader([]byte(`not json`)); err == nil {
		t.Fatal("bad json accepted")
	}
}

func TestPlanWindows(t *testing.T) {
	p := planWindows(7200)
	if len(p) != 11 || p[0].At != 0 || p[1].At != 720 || p[9].At != 6480 || p[10].Count != 0 || math.Abs(p[10].At-7196) > 1e-9 {
		t.Fatalf("%+v", p)
	}
	if p := planWindows(20); len(p) != 1 || p[0].Count != 0 {
		t.Fatalf("a short file is read whole: %+v", p)
	}
	if p := planWindows(0); len(p) != 1 || p[0].Count != windowPictures {
		t.Fatalf("unknown duration: %+v", p)
	}
	if got := (windowPlan{At: 720, Count: 96}).interval(); got != "720.000%+#96" {
		t.Fatal(got)
	}
	if got := (windowPlan{At: 7196}).interval(); got != "7196.000%" {
		t.Fatal(got)
	}
}

func TestParsePTS(t *testing.T) {
	got := parsePTS([]byte("2.08\nN/A\n2.04\n\n2.04\n2.00\nnan\n"), 2)
	want := []float64{0, .04, .08}
	if len(got) != 3 {
		t.Fatalf("%v", got)
	}
	for i := range want {
		if math.Abs(got[i]-want[i]) > 1e-9 {
			t.Fatalf("%v", got)
		}
	}
}

// The sampled check against the real ffprobe on a synthetic file.
func TestSampledProbeRealFFprobe(t *testing.T) {
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, e := exec.LookPath(tool); e != nil {
			t.Skip(tool + " unavailable")
		}
	}
	for name, spec := range map[string]testmedia.Spec{
		"24":    {Width: 160, Height: 90, FPSNum: 24, FPSDen: 1, Frames: 1680},
		"ntsc":  {Width: 160, Height: 90, FPSNum: 24000, FPSDen: 1001, Frames: 1680},
		"short": {Width: 160, Height: 90, FPSNum: 25, FPSDen: 1, Frames: 200},
	} {
		t.Run(name, func(t *testing.T) {
			p, e := testmedia.Generate(context.Background(), spec, t.TempDir())
			if e != nil {
				t.Fatal(e)
			}
			s, err := sampledProbe(context.Background(), p, runFFprobe)
			if err != nil {
				t.Fatal(err)
			}
			want := float64(spec.FPSNum) / float64(spec.FPSDen)
			if !s.Grid.Constant || math.Abs(s.Grid.Rate/want-1) > 1e-9 {
				t.Fatalf("measured %+v, want %.6f", s.Grid, want)
			}
			// Same answer as the full scan's compact form.
			full, err := probe(context.Background(), p)
			if err != nil {
				t.Fatal(err)
			}
			g := timeline.Summarize(full.Timeline)
			if math.Abs(g.Rate/s.Grid.Rate-1) > 1e-6 || len(full.Timeline) != g.Pictures {
				t.Fatalf("full %+v vs sampled %+v", g, s.Grid)
			}
		})
	}
}

func TestDutyYieldsWhilePlaying(t *testing.T) {
	var playing atomic.Bool
	var stops, resumes atomic.Int32
	var stopped atomic.Bool
	done := make(chan struct{})
	ctx := context.Background()
	exit := make(chan struct{})
	go func() {
		defer close(exit)
		duty(ctx, done, playing.Load,
			func() error { stops.Add(1); stopped.Store(true); return nil },
			func() error { resumes.Add(1); stopped.Store(false); return nil },
			func(error) { t.Error("no failure expected") }, 30*time.Millisecond, 90*time.Millisecond)
	}()
	time.Sleep(150 * time.Millisecond)
	if stops.Load() != 0 {
		t.Fatal("a paused pair never stops the scan")
	}
	playing.Store(true)
	time.Sleep(500 * time.Millisecond)
	if stops.Load() < 3 || resumes.Load() < 2 {
		t.Fatalf("playback should cycle the scan: %d stops, %d resumes", stops.Load(), resumes.Load())
	}
	playing.Store(false)
	time.Sleep(200 * time.Millisecond)
	if stopped.Load() {
		t.Fatal("pausing must let the scan run")
	}
	playing.Store(true)
	time.Sleep(60 * time.Millisecond)
	close(done)
	<-exit
	if stopped.Load() {
		t.Fatal("the job must be left running when the duty loop ends")
	}
}

// A failing suspend is reported once, the job is left running, and the loop still
// waits for its caller so the caller's join is uniform.
func TestDutyReportsSuspendFailure(t *testing.T) {
	var playing atomic.Bool
	playing.Store(true)
	var fails atomic.Int32
	var stopCalls atomic.Int32
	done := make(chan struct{})
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		duty(context.Background(), done, playing.Load,
			func() error { stopCalls.Add(1); return fmt.Errorf("access denied") },
			func() error { return nil },
			func(error) { fails.Add(1) }, 10*time.Millisecond, 10*time.Millisecond)
	}()
	time.Sleep(200 * time.Millisecond)
	if fails.Load() != 1 || stopCalls.Load() != 1 {
		t.Fatalf("one failure, one attempt: %d failures, %d attempts", fails.Load(), stopCalls.Load())
	}
	select {
	case <-exited:
		t.Fatal("a failed loop must wait for its caller, not exit early")
	default:
	}
	close(done)
	select {
	case <-exited:
	case <-time.After(time.Second):
		t.Fatal("did not exit after done")
	}
}

func TestThrottleStatus(t *testing.T) {
	var s throttleStatus
	if s.Problem() != "" || !s.Yielding() {
		t.Fatal("fresh status is healthy")
	}
	s.setPriority(fmt.Errorf("denied"))
	if !s.Yielding() || !strings.Contains(s.Problem(), "priority") {
		t.Fatalf("priority failure only: %q yielding=%v", s.Problem(), s.Yielding())
	}
	s.setSuspend(fmt.Errorf("denied"))
	if s.Yielding() || !strings.Contains(s.Problem(), "pause") {
		t.Fatalf("%q", s.Problem())
	}
}

func TestProbeBackgroundMatchesProbe(t *testing.T) {
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, e := exec.LookPath(tool); e != nil {
			t.Skip(tool + " unavailable")
		}
	}
	p, e := testmedia.Generate(context.Background(), testmedia.Spec{Width: 160, Height: 90, FPSNum: 24, FPSDen: 1, Frames: 240}, t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	want, err := probe(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	var playing atomic.Bool
	playing.Store(true) // Even while yielding the scan completes.
	got, err := probeBackground(context.Background(), p, playing.Load, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Timeline) != len(want.Timeline) || got.Timeline[100] != want.Timeline[100] {
		t.Fatalf("background scan differs: %d vs %d pictures", len(got.Timeline), len(want.Timeline))
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := probeBackground(ctx, p, playing.Load, nil); err == nil {
		t.Fatal("a cancelled scan must fail")
	}
	if _, err := probeBackground(context.Background(), p+".missing", nil, nil); err == nil {
		t.Fatal("a missing file must fail")
	}
}

// The throttle state is read on every poll and each failure kind is reported
// once: a priority failure must not hide a suspension failure that comes later
// (a scan that started while paused never tries to suspend until playback begins,
// and the other side's scan may be the one that fails).
func TestThrottleReporterTracksStateAcrossPolls(t *testing.T) {
	var s throttleStatus
	var r throttleReporter
	lines, un, became := r.poll(&s)
	if len(lines) != 0 || un || became || r.reported() {
		t.Fatal("healthy at the start")
	}
	// A scan that started while paused: priority fails at launch.
	s.setPriority(fmt.Errorf("priority denied"))
	lines, un, became = r.poll(&s)
	if len(lines) != 2 || !strings.Contains(lines[0], "priority") || un || became {
		t.Fatalf("priority failure alone does not stop yielding: %q un=%v became=%v", lines, un, became)
	}
	if lines, _, _ := r.poll(&s); len(lines) != 0 {
		t.Fatalf("each kind is reported once: %q", lines)
	}
	// Playback starts and the first suspend fails (the other side's scan, say).
	s.setSuspend(fmt.Errorf("suspend denied"))
	lines, un, became = r.poll(&s)
	if len(lines) != 2 || !strings.Contains(lines[0], "pause") || !un || !became {
		t.Fatalf("a later suspension failure must still be reported and flagged: %q un=%v became=%v", lines, un, became)
	}
	// It stays flagged on later polls, without repeating or re-announcing.
	lines, un, became = r.poll(&s)
	if len(lines) != 0 || !un || became {
		t.Fatalf("state persists quietly: %q un=%v became=%v", lines, un, became)
	}
	// A second failure of either kind (the other side) changes nothing.
	s.setSuspend(fmt.Errorf("again"))
	s.setPriority(fmt.Errorf("again"))
	if lines, un, _ := r.poll(&s); len(lines) != 0 || !un {
		t.Fatal(lines, un)
	}
	// Suspension failing first, with no priority failure at all.
	var s2 throttleStatus
	var r2 throttleReporter
	s2.setSuspend(fmt.Errorf("denied"))
	if lines, un, became := r2.poll(&s2); len(lines) != 2 || !un || !became || r2.priorityReported {
		t.Fatal(lines, un, became)
	}
}
