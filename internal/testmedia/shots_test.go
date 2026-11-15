// SPDX-License-Identifier: GPL-3.0-or-later

package testmedia

import (
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// readGray streams every decoded picture of path as full-resolution 8-bit luma.
func readGray(ctx context.Context, t *testing.T, path string, w, h int, each func(i int, pix []byte)) int {
	t.Helper()
	cmd := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-i", path, "-map", "0:v", "-fps_mode", "passthrough", "-f", "rawvideo", "-pix_fmt", "gray", "-")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pix := make([]byte, w*h)
	n := 0
	for {
		if _, err = io.ReadFull(out, pix); err != nil {
			break
		}
		each(n, pix)
		n++
	}
	if err != io.EOF {
		t.Fatalf("read pictures: %v", err)
	}
	if err = cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	return n
}

// cutDetector is the deliberately simple reference detector: mean absolute
// luma difference below the frame code band. A cut at i must differ from
// i-1, persist into i+1, and differ from i-2, which rejects single flash
// pictures; slow changes (dissolves, fades, pans) stay under the threshold.
type cutDetector struct {
	history [][]byte
}

const cutThreshold = 14

func (d *cutDetector) diff(a, b int) float64 {
	pa, pb := d.history[a], d.history[b]
	sum := 0
	for i := range pa {
		v := int(pa[i]) - int(pb[i])
		sum += max(v, -v)
	}
	return float64(sum) / float64(len(pa))
}

func detectCuts(frames [][]byte) ([]int, []float64) {
	d := cutDetector{history: frames}
	step := make([]float64, len(frames))
	var cuts []int
	for i := 1; i < len(frames); i++ {
		step[i] = d.diff(i-1, i)
		if step[i] <= cutThreshold || i+1 >= len(frames) || d.diff(i-1, i+1) <= cutThreshold {
			continue
		}
		if i >= 2 && d.diff(i-2, i) <= cutThreshold {
			continue
		}
		cuts = append(cuts, i)
	}
	return cuts, step
}

// checkShots decodes every picture of a rendered variant: frame IDs must
// follow the truth spans, and the reference detector must find exactly the
// true cuts while rejecting every trap.
func checkShots(ctx context.Context, t *testing.T, l ShotList, path string, truth ShotTruth) {
	t.Helper()
	skip := CodeHeight(l.Height) + 2
	var ids []int
	var below [][]byte
	n := readGray(ctx, t, path, l.Width, l.Height, func(i int, pix []byte) {
		id, err := DecodeFrameIndex(&image.Gray{Pix: pix, Stride: l.Width, Rect: image.Rect(0, 0, l.Width, l.Height)})
		if err != nil {
			id = -1
		}
		ids = append(ids, id)
		// Quarter-resolution luma below the band keeps memory small.
		s := make([]byte, 0, (l.Width/4)*((l.Height-skip)/4))
		for y := skip; y+4 <= l.Height; y += 4 {
			for x := 0; x+4 <= l.Width; x += 4 {
				s = append(s, pix[y*l.Width+x])
			}
		}
		below = append(below, s)
	})
	if n != truth.Pictures {
		t.Fatalf("decoded %d pictures, truth says %d", n, truth.Pictures)
	}
	o := 0
	for _, span := range truth.Spans {
		for k := 0; k < span[1]; k++ {
			if ids[o] != span[0]+k {
				t.Fatalf("picture %d: frame ID %d, want %d", o, ids[o], span[0]+k)
			}
			o++
		}
	}
	cuts, step := detectCuts(below)
	if !slices.Equal(cuts, truth.Cuts) {
		t.Fatalf("detected cuts %v\ntrue cuts     %v", cuts, truth.Cuts)
	}
	// Traps must be real: each flash is a large single-picture change, and
	// gradual ranges and pans actually change picture to picture.
	for _, f := range truth.Flashes {
		if step[f] <= cutThreshold {
			t.Fatalf("flash at %d changes only %.1f", f, step[f])
		}
	}
	for _, r := range append(slices.Clone(truth.Gradual), truth.Pans...) {
		peak := 0.0
		for i := r[0] + 1; i < r[1]; i++ {
			peak = max(peak, step[i])
		}
		if peak < 0.5 || peak > cutThreshold {
			t.Fatalf("range %v peak change %.1f, want visible but under %d", r, peak, cutThreshold)
		}
	}
	// Near-identical cut: the smallest true-cut change, logged for tuning.
	smallest := 255.0
	for _, c := range truth.Cuts {
		smallest = min(smallest, step[c])
	}
	t.Logf("pictures=%d cuts=%d gradual=%d flashes=%d pans=%d smallest_cut_change=%.1f", n, len(truth.Cuts), len(truth.Gradual), len(truth.Flashes), len(truth.Pans), smallest)
}

func TestShotTruth(t *testing.T) {
	l := TestShotList(320, 180, 24, 1)
	a, err := l.Truth(VariantA)
	if err != nil {
		t.Fatal(err)
	}
	b, err := l.Truth(VariantB)
	if err != nil {
		t.Fatal(err)
	}
	// B gains the B-only shot, loses the A-only shot, and loses TrimB.
	only := func(o int) int {
		for i, s := range l.Shots {
			if s.Only == o {
				p, _ := l.plan(VariantA)
				return p[i].frames
			}
		}
		return 0
	}
	if want := a.Pictures + only(2) - only(1) - l.frame(1); b.Pictures != want {
		t.Fatalf("B pictures %d, want %d", b.Pictures, want)
	}
	if len(a.Spans) != 2 || len(b.Spans) != 3 {
		t.Fatalf("spans A %v B %v", a.Spans, b.Spans)
	}
	if len(a.Gradual) != 3 || len(a.Flashes) != 1 || len(a.Pans) != 1 {
		t.Fatalf("traps %+v", a)
	}
	for _, edits := range []bool{false, true} {
		long := LongShotList(1920, 1080, 25, 1, 1800, edits)
		lt, err := long.Truth(VariantA)
		if err != nil {
			t.Fatal(err)
		}
		if want := 1 + btoi(edits); len(lt.Spans) != want || lt.Pictures != 45000 {
			t.Fatalf("long edits=%v: %d spans, %d pictures", edits, len(lt.Spans), lt.Pictures)
		}
	}
	bad := l
	bad.Shots = slices.Clone(l.Shots)
	bad.Shots[3].InSeconds = 20
	if _, err := bad.Truth(VariantA); err == nil {
		t.Fatal("accepted a transition longer than its shot")
	}
	bad.Shots = slices.Clone(l.Shots)
	bad.Shots[2].Only = 1
	if _, err := bad.Truth(VariantA); err == nil {
		t.Fatal("accepted a dissolve from a shot missing in B")
	}
}

func TestShots(t *testing.T) {
	ctx := mediaContext(t)
	dir := t.TempDir()
	for _, c := range []struct {
		v        Variant
		num, den int
	}{{VariantA, 24, 1}, {VariantB, 24, 1}, {VariantA, 25, 1}, {VariantA, 24000, 1001}} {
		t.Run(fmt.Sprintf("%s-%d-%d", c.v, c.num, c.den), func(t *testing.T) {
			l := TestShotList(320, 180, c.num, c.den)
			l.Audio = c.num == 25
			path, truth, err := GenerateShots(ctx, l, c.v, dir)
			if errors.Is(err, ErrUnsupported) {
				t.Skip(err)
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(strings.TrimSuffix(path, ".mkv") + ".json"); err != nil {
				t.Fatal(err)
			}
			out, err := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-show_entries", "stream=codec_type,avg_frame_rate", "-of", "csv=p=0", path).Output()
			if err != nil {
				t.Fatal(err)
			}
			want := fmt.Sprintf("video,%d/%d", c.num, c.den)
			if !strings.Contains(string(out), want) || l.Audio != strings.Contains(string(out), "audio") {
				t.Fatalf("streams %q, want %s audio=%v", out, want, l.Audio)
			}
			checkShots(ctx, t, l, path, truth)
		})
	}
}

// TestLongShots renders the full-length 1080p pair into FRANKENMUX_LONG_DIR
// and checks it like TestShots. Opt-in: it takes minutes and gigabytes of
// decode bandwidth. FRANKENMUX_LONG_MINUTES overrides the 30 minute length.
func TestLongShots(t *testing.T) {
	dir := os.Getenv("FRANKENMUX_LONG_DIR")
	if dir == "" {
		t.Skip("set FRANKENMUX_LONG_DIR to render the long shot fixtures")
	}
	minutes := 30.0
	if m := os.Getenv("FRANKENMUX_LONG_MINUTES"); m != "" {
		var err error
		if minutes, err = strconv.ParseFloat(m, 64); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
	defer cancel()
	l := LongShotList(1920, 1080, 24, 1, minutes*60, true)
	for _, v := range []Variant{VariantA, VariantB} {
		start := time.Now()
		path, truth, err := GenerateShots(ctx, l, v, dir)
		if err != nil {
			t.Fatal(err)
		}
		st, _ := os.Stat(path)
		t.Logf("%s: %s generated in %s, %.1f MB", v, path, time.Since(start).Round(time.Second), float64(st.Size())/1e6)
		checkShots(ctx, t, l, path, truth)
	}
}
