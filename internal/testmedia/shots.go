// SPDX-License-Identifier: GPL-3.0-or-later

package testmedia

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// Transition is how a shot begins.
type Transition int

const (
	Cut       Transition = iota // hard cut
	Dissolve                    // cross-fade from the previous shot
	FadeBlack                   // previous shot fades to black, this one fades up
)

// Variant selects which edit of a shot list to render.
type Variant int

const (
	VariantA Variant = iota
	VariantB
)

func (v Variant) String() string { return string(rune('A' + int(v))) }

// Shot is one static, low-entropy look. Times are in seconds so one list
// renders the same timeline at any frame rate.
type Shot struct {
	Seconds float64
	// Look indexes the built-in palette. Near repeats the previous shot's
	// look slightly brighter: a real cut with little visible difference.
	Look int
	Near bool
	// In and InSeconds describe a gradual transition occupying the start of
	// this shot. The previous shot must be present and untrimmed in both
	// variants.
	In        Transition
	InSeconds float64
	// Flash, when nonzero, puts one full-frame white picture this many
	// seconds into the shot. Pan scrolls the whole picture sideways.
	Flash float64
	Pan   bool
	// Only limits the shot to one variant (0 both, 1 only A, 2 only B), and
	// TrimB removes this many seconds from the end of the shot in variant B.
	Only  int
	TrimB float64
	// Frames, when nonzero, is the exact shot length in pictures at the list
	// rate and replaces Seconds. It allows shots of one or two pictures.
	Frames int
	// Split, when 1 or 2, replaces the look with two grey halves (dark|light,
	// or light|dark). The two have the same mean luma and opposite layout.
	Split int
	// Edge draws a white box touching the left edge, which a crop removes.
	Edge bool
	// Pulses are whole-picture luma offsets for chosen pictures.
	Pulses []Pulse
	// Strobe flashes single white pictures at a fixed rate for part of the shot.
	Strobe Strobe
}

// Pulse offsets the whole picture's luma, starting At seconds into the shot:
// Levels[k] is added to picture k of the pulse, in 8-bit display code values
// (negative darkens). The offset saturates at black and white.
type Pulse struct {
	At     float64
	Levels []int
	// Blend marks a pulse that makes a cut's first picture a blend rather than
	// a flash or dropout. It is not listed in ShotTruth.Flashes.
	Blend bool
}

// Strobe turns one picture white Hz times a second, from From seconds into the
// shot for Seconds. The zero value does nothing.
type Strobe struct {
	From, Seconds, Hz float64
}

// ShotList is a timeline of shots rendered at one size and rate.
type ShotList struct {
	Width, Height, FPSNum, FPSDen int
	Audio                         bool
	Shots                         []Shot
	// Grade changes the look of every picture, never the frame code band.
	Grade Grade
}

// ShotTruth is the ground truth for one rendered variant, in output picture
// numbers. Cuts include edit joins. Gradual ranges are half-open.
type ShotTruth struct {
	Pictures int      `json:"pictures"`
	Cuts     []int    `json:"cuts"`
	Gradual  [][2]int `json:"gradual"`
	Flashes  []int    `json:"flashes"`
	Pans     [][2]int `json:"pans"`
	// Pulses lists the first picture and length of every flash or dropout made
	// by Shot.Pulses; their first pictures are in Flashes too. Flicker holds
	// half-open strobing ranges, whose pictures are in neither list.
	Pulses  [][2]int `json:"pulses"`
	Flicker [][2]int `json:"flicker"`
	// Spans lists runs of consecutive burned-in frame IDs as {first ID,
	// pictures}; output picture numbers follow the runs in order.
	Spans [][2]int `json:"spans"`
}

// palette background lumas are 30 apart (30-240) with small, roughly
// luma-neutral tints, so any two looks that an edit can make adjacent differ
// clearly in brightness, while dissolves and fades change slowly per picture.
var palette = []struct {
	luma int
	tint [3]int
	box  string
	grid int
}{
	{30, [3]int{20, -10, 0}, "0xffffff@0.35", 6}, {180, [3]int{0, -5, 26}, "0x000000@0.4", 9},
	{60, [3]int{-20, 10, 0}, "0xffffff@0.35", 12}, {210, [3]int{0, 5, -26}, "0x000000@0.4", 7},
	{90, [3]int{0, -5, 26}, "0xffffff@0.35", 10}, {240, [3]int{-10, 0, 10}, "0x000000@0.4", 8},
	{120, [3]int{0, 5, -26}, "0xffffff@0.35", 5}, {150, [3]int{20, -10, 0}, "0x000000@0.4", 11},
}

// TestShotList covers every transition and trap once, in about a minute.
func TestShotList(width, height, fpsNum, fpsDen int) ShotList {
	return ShotList{Width: width, Height: height, FPSNum: fpsNum, FPSDen: fpsDen, Shots: shotPattern(true, 0.025)}
}

// LongShotList repeats the pattern until it reaches seconds, trimming the
// last shot. With edits, the first repetition carries the B edits (Only,
// TrimB), which leave a gap in variant A's frame IDs; without edits, IDs are
// contiguous, as playback measurement assumes.
func LongShotList(width, height, fpsNum, fpsDen int, seconds float64, edits bool) ShotList {
	l := ShotList{Width: width, Height: height, FPSNum: fpsNum, FPSDen: fpsDen, Audio: true}
	total := 0.0
	for rep := 0; total < seconds; rep++ {
		for _, s := range shotPattern(edits && rep == 0, 1) {
			if s.Only == 1+int(VariantB) {
				// B-only shots are not on A's (or the shared) timeline.
				l.Shots = append(l.Shots, s)
				continue
			}
			if total+s.Seconds >= seconds {
				s.Seconds = seconds - total
				if s.Seconds < 2 || s.InSeconds+2 > s.Seconds {
					s.In, s.InSeconds = Cut, 0
				}
				if s.Flash >= s.Seconds-1 {
					s.Flash = 0
				}
				l.Shots = append(l.Shots, s)
				return l
			}
			total += s.Seconds
			l.Shots = append(l.Shots, s)
		}
	}
	return l
}

// shotPattern is about 15 minutes at scale 1. A scale below 1 shortens long
// shots for unit tests while keeping transitions and traps detectable.
func shotPattern(edits bool, scale float64) []Shot {
	d := func(s float64) float64 { return max(min(s, 3), s*scale) }
	p := []Shot{
		{Seconds: d(30)},
		{Seconds: 0.5},
		{Seconds: d(120), Flash: 1.5},
		{Seconds: 8, In: Dissolve, InSeconds: 1},
		{Seconds: d(60)},
		{Seconds: 13, Near: true},
		{Seconds: d(180), In: FadeBlack, InSeconds: 2},
		{Seconds: 3},
		{Seconds: d(90), Pan: true},
		{Seconds: 5},
		{Seconds: d(45), Only: 2},
		{Seconds: d(20), Only: 1},
		{Seconds: d(75), TrimB: 1},
		{Seconds: 1},
		{Seconds: d(240), In: Dissolve, InSeconds: 1},
		{Seconds: 2},
	}
	look := 0
	for i := range p {
		if !p[i].Near {
			p[i].Look = look % len(palette)
			look++
		} else {
			p[i].Look = p[i-1].Look
		}
		if !edits {
			p[i].TrimB = 0
		}
	}
	if !edits {
		var q []Shot
		for _, s := range p {
			if s.Only == 0 {
				q = append(q, s)
			}
		}
		p = q
	}
	return p
}

type segment struct {
	graph  string
	frames int
}

type plannedShot struct {
	start, frames, keep, in int // master start, master length, kept length, transition pictures
	flash                   int // picture within the shot, or -1
	pulses                  []int
	strobe                  [3]int // first picture, end, period; zero when none
}

func (l ShotList) frame(seconds float64) int {
	return int(math.Round(seconds * float64(l.FPSNum) / float64(l.FPSDen)))
}

func (l ShotList) kept(i int, v Variant) bool {
	o := l.Shots[i].Only
	return o == 0 || o == 1+int(v)
}

// plan lays shots on the master timeline (every shot, both variants) and
// validates the edit and transition rules.
func (l ShotList) plan(v Variant) ([]plannedShot, error) {
	if l.Width < 160 || l.Height < 90 || l.Width%2 != 0 || l.Height%2 != 0 || l.FPSNum <= 0 || l.FPSDen <= 0 || len(l.Shots) == 0 {
		return nil, fmt.Errorf("invalid shot list")
	}
	p := make([]plannedShot, len(l.Shots))
	t := 0.0
	for i, s := range l.Shots {
		start := l.frame(t)
		if s.Frames > 0 {
			t += float64(s.Frames*l.FPSDen) / float64(l.FPSNum)
		} else {
			t += s.Seconds
		}
		p[i] = plannedShot{start: start, frames: l.frame(t) - start, flash: -1}
		p[i].keep = p[i].frames
		if v == VariantB {
			p[i].keep -= l.frame(s.TrimB)
		}
		if s.In != Cut {
			p[i].in = l.frame(s.InSeconds)
			prev := i - 1
			if prev < 0 || l.Shots[prev].Only != 0 || l.Shots[prev].TrimB != 0 || p[i].in < 2 || p[i].in+3 > p[i].keep {
				return nil, fmt.Errorf("shot %d: transition needs a shared, untrimmed previous shot and room", i)
			}
		}
		if s.Flash > 0 {
			p[i].flash = l.frame(s.Flash)
			if p[i].flash < p[i].in+3 || p[i].flash+3 > p[i].keep {
				return nil, fmt.Errorf("shot %d: flash too close to an edge", i)
			}
		}
		for _, q := range s.Pulses {
			at := l.frame(q.At)
			if at < p[i].in || len(q.Levels) == 0 || at+len(q.Levels) > p[i].keep {
				return nil, fmt.Errorf("shot %d: pulse outside the shot", i)
			}
			p[i].pulses = append(p[i].pulses, at)
		}
		if s.Strobe != (Strobe{}) {
			from, end := l.frame(s.Strobe.From), l.frame(s.Strobe.From+s.Strobe.Seconds)
			if s.Strobe.Hz <= 0 {
				return nil, fmt.Errorf("shot %d: strobe needs a rate", i)
			}
			period := int(math.Round(float64(l.FPSNum) / float64(l.FPSDen) / s.Strobe.Hz))
			if period < 2 || from < p[i].in+1 || end <= from || end+1 > p[i].keep {
				return nil, fmt.Errorf("shot %d: invalid strobe", i)
			}
			p[i].strobe = [3]int{from, end, period}
		}
		if s.Look < 0 || s.Look >= len(palette) || s.Split < 0 || s.Split > 2 || p[i].keep < 1 || (p[i].keep < 3 && s.Frames == 0) || (s.Near && i == 0) {
			return nil, fmt.Errorf("shot %d: invalid look or length", i)
		}
	}
	if l.frame(t) > MaxFrames {
		return nil, fmt.Errorf("shot list exceeds %d frame IDs", MaxFrames)
	}
	return p, nil
}

// Truth computes the ground truth of variant v without rendering.
func (l ShotList) Truth(v Variant) (ShotTruth, error) {
	p, err := l.plan(v)
	if err != nil {
		return ShotTruth{}, err
	}
	var t ShotTruth
	o, prev := 0, -1 // prev: last kept shot
	for i, s := range l.Shots {
		if !l.kept(i, v) {
			continue
		}
		join := prev >= 0 && (prev != i-1 || p[prev].keep != p[prev].frames)
		switch {
		case prev >= 0 && (s.In == Cut || join):
			t.Cuts = append(t.Cuts, o)
		case s.In != Cut:
			t.Gradual = append(t.Gradual, [2]int{o, o + p[i].in})
		}
		if p[i].flash >= 0 {
			t.Flashes = append(t.Flashes, o+p[i].flash)
		}
		for k, at := range p[i].pulses {
			if q := s.Pulses[k]; !q.Blend {
				t.Flashes = append(t.Flashes, o+at)
				t.Pulses = append(t.Pulses, [2]int{o + at, len(q.Levels)})
			}
		}
		if st := p[i].strobe; st[2] > 0 {
			t.Flicker = append(t.Flicker, [2]int{o + st[0], o + st[1]})
		}
		if s.Pan {
			t.Pans = append(t.Pans, [2]int{o + p[i].in, o + p[i].keep})
		}
		if n := len(t.Spans); n > 0 && !join {
			t.Spans[n-1][1] += p[i].keep
		} else {
			t.Spans = append(t.Spans, [2]int{p[i].start, p[i].keep})
		}
		o += p[i].keep
		prev = i
	}
	slices.Sort(t.Flashes)
	t.Pictures = o
	return t, nil
}

// background is the flat color of shot i's look.
func (l ShotList) background(i, w, h int, seconds float64) string {
	s, c := l.Shots[i], palette[l.Shots[i].Look]
	y := c.luma
	if s.Near {
		y += 24
	}
	ch := func(k int) int { return max(0, min(255, y+c.tint[k])) }
	return fmt.Sprintf("color=c=0x%02x%02x%02x:s=%dx%d:r=%d/%d:d=%.6f,format=yuv420p", ch(0), ch(1), ch(2), w, h, l.FPSNum, l.FPSDen, seconds)
}

func (l ShotList) look(i, w, h int, seconds float64) string {
	s, c := l.Shots[i], palette[l.Shots[i].Look]
	grid := max(16, l.Width/c.grid)
	var g string
	if s.Split != 0 {
		halves := [2]string{"0x3c3c3c", "0xb4b4b4"}
		if s.Split == 2 {
			halves[0], halves[1] = halves[1], halves[0]
		}
		g = fmt.Sprintf("color=c=%s:s=%dx%d:r=%d/%d:d=%.6f,drawbox=x=iw/2:y=0:w=iw/2:h=ih:c=%s:t=fill",
			halves[0], w, h, l.FPSNum, l.FPSDen, seconds, halves[1])
	} else {
		g = l.background(i, w, h, seconds) + fmt.Sprintf(",drawgrid=w=%d:h=%d:t=2:c=white@0.2,drawbox=x=%d:y=%d:w=%d:h=%d:c=%s:t=fill",
			grid, grid, w*(1+s.Look%4)/6, h*(1+s.Look%3)/5, l.Width/6, l.Height/6, c.box)
	}
	if s.Edge {
		g += fmt.Sprintf(",drawbox=x=0:y=%d:w=%d:h=%d:c=white:t=fill", l.Height*2/5, l.Width/16, l.Height/4)
	}
	return g + ",format=yuv420p"
}

// segments renders variant v as small independent graphs, so no command line
// grows with the shot count.
func (l ShotList) segments(v Variant, p []plannedShot) []segment {
	var segs []segment
	// finish grades a picture and then draws the frame code over the result.
	finish := func(offset int) string {
		return l.Grade.filter(l.Width, l.Height) + codeFilter(l.Width, l.Height, offset)
	}
	for i, s := range l.Shots {
		if !l.kept(i, v) {
			continue
		}
		switch secs := func(n int) float64 { return float64(n*l.FPSDen)/float64(l.FPSNum) + 1 }; {
		case s.In == Dissolve:
			d := float64(p[i].in*l.FPSDen) / float64(l.FPSNum)
			segs = append(segs, segment{
				graph:  fmt.Sprintf("%s[a];%s[b];[a][b]xfade=transition=fade:duration=%.6f:offset=0,%s", l.look(i-1, l.Width, l.Height, d+1), l.look(i, l.Width, l.Height, d+1), d, finish(p[i].start)),
				frames: p[i].in,
			})
		case s.In == FadeBlack:
			// Linear fade out, then linear fade up (xfade's fadeblack is
			// steep enough to look like a cut).
			out := p[i].in / 2
			segs = append(segs,
				segment{graph: fmt.Sprintf("%s,fade=t=out:s=0:n=%d,%s", l.look(i-1, l.Width, l.Height, secs(out)), out, finish(p[i].start)), frames: out},
				segment{graph: fmt.Sprintf("%s,fade=t=in:s=0:n=%d,%s", l.look(i, l.Width, l.Height, secs(p[i].in-out)), p[i].in-out, finish(p[i].start+out)), frames: p[i].in - out})
		}
		n := p[i].keep - p[i].in
		secs := float64(n*l.FPSDen)/float64(l.FPSNum) + 1
		g := l.look(i, l.Width, l.Height, secs)
		if s.Pan {
			// A wider canvas with soft stripes, cropped at a moving offset.
			// Only the flat background and the stripes are on it: both repeat
			// every period, so wrapping the offset is not a jump.
			period := max(32, l.Width/15/16*16)
			g = l.background(i, l.Width+period, l.Height, secs)
			for x := 0; x < l.Width+period; x += period {
				g += fmt.Sprintf(",drawbox=x=%d:y=0:w=%d:h=ih:c=white@0.3:t=fill", x, period/2)
			}
			g += fmt.Sprintf(",crop=w=%d:h=%d:x='mod(n*%d,%d)':y=0:exact=1", l.Width, l.Height, max(1, period/32), period)
		}
		if f := p[i].flash - p[i].in; p[i].flash >= 0 {
			g += fmt.Sprintf(",drawbox=x=0:y=0:w=iw:h=ih:c=white:t=fill:enable='eq(n,%d)'", f)
		}
		if st := p[i].strobe; st[2] > 0 {
			g += fmt.Sprintf(",drawbox=x=0:y=0:w=iw:h=ih:c=white:t=fill:enable='between(n,%d,%d)*not(mod(n-%d,%d))'", st[0]-p[i].in, st[1]-p[i].in-1, st[0]-p[i].in, st[2])
		}
		for k, at := range p[i].pulses {
			levels := s.Pulses[k].Levels
			for j := 0; j < len(levels); {
				end := j + 1
				for end < len(levels) && levels[end] == levels[j] {
					end++
				}
				// Luma is limited range here: 219 code values span display 0-255.
				g += fmt.Sprintf(",lutyuv=y='clip(val+(%d),16,235)':enable='between(n,%d,%d)'", int(math.Round(float64(levels[j])*219/255)), at+j-p[i].in, at+end-1-p[i].in)
				j = end
			}
		}
		g += "," + finish(p[i].start+p[i].in)
		segs = append(segs, segment{graph: g, frames: n})
	}
	return segs
}

// GenerateShots renders variant v of l into dir as H.264 Matroska, with its
// ground truth beside it as JSON. Shots are encoded in parallel as raw H.264
// segments, concatenated and muxed once with exact frame timing. Like
// Generate, it writes only inside dir and reuses a finished file.
func GenerateShots(ctx context.Context, l ShotList, v Variant, dir string) (string, ShotTruth, error) {
	p, err := l.plan(v)
	if err != nil {
		return "", ShotTruth{}, err
	}
	truth, _ := l.Truth(v)
	version, err := exec.CommandContext(ctx, "ffmpeg", "-version").Output()
	if err != nil {
		return "", truth, err
	}
	enc, _ := exec.CommandContext(ctx, "ffmpeg", "-hide_banner", "-encoders").Output()
	if !strings.Contains(string(enc), "libx264") {
		return "", truth, fmt.Errorf("%w: libx264 required for shot fixtures", ErrUnsupported)
	}
	data, _ := json.Marshal(struct {
		L ShotList
		V Variant
		G string
	}{l, v, generatorVersion})
	key := fmt.Sprintf("%x", sha256.Sum256(append(data, strings.SplitN(string(version), "\n", 2)[0]...)))
	fps := strconv.FormatFloat(math.Round(float64(l.FPSNum)/float64(l.FPSDen)*1000)/1000, 'f', -1, 64)
	name := fmt.Sprintf("shots%s-fps%s-%dx%d-%df-%s", v, strings.ReplaceAll(fps, ".", ""), l.Width, l.Height, truth.Pictures, key[:8])
	if err = os.MkdirAll(dir, 0755); err != nil {
		return "", truth, err
	}
	path := filepath.Join(dir, name+".mkv")
	if st, e := os.Stat(path); e == nil && st.Size() > 0 {
		return path, truth, nil
	}
	tmp, err := os.MkdirTemp(dir, ".generate-")
	if err != nil {
		return "", truth, err
	}
	defer os.RemoveAll(tmp)

	segs := l.segments(v, p)
	errs := make([]error, len(segs))
	var wg sync.WaitGroup
	sem := make(chan struct{}, runtime.NumCPU())
	for i, s := range segs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			args := []string{"-hide_banner", "-loglevel", "error", "-y", "-filter_complex", s.graph + "[v]", "-map", "[v]", "-frames:v", strconv.Itoa(s.frames),
				"-c:v", "libx264", "-preset", "ultrafast", "-crf", "18", "-bf", "0", "-pix_fmt", "yuv420p", "-threads", "1"}
			if l.Grade.FullRange {
				args = append(args, "-color_range", "pc")
			}
			args = append(args, "-f", "h264", filepath.Join(tmp, fmt.Sprintf("%05d.h264", i)))
			if out, e := exec.CommandContext(ctx, "ffmpeg", args...).CombinedOutput(); e != nil {
				errs[i] = fmt.Errorf("shot segment %d: %w: %s", i, e, out)
			}
		}()
	}
	wg.Wait()
	for _, e := range errs {
		if e != nil {
			return "", truth, e
		}
	}
	// Annex B streams that each start with parameter sets and an IDR picture
	// concatenate byte for byte.
	stream := filepath.Join(tmp, "all.h264")
	if err = concatFiles(stream, tmp, len(segs)); err != nil {
		return "", truth, err
	}
	seconds := float64(truth.Pictures*l.FPSDen) / float64(l.FPSNum)
	args := []string{"-hide_banner", "-loglevel", "error", "-y", "-framerate", fmt.Sprintf("%d/%d", l.FPSNum, l.FPSDen), "-i", stream}
	if l.Audio {
		args = append(args, "-f", "lavfi", "-i", fmt.Sprintf("sine=frequency=440:sample_rate=48000:duration=%.6f", seconds), "-map", "0:v", "-map", "1:a", "-c:a", "flac")
	}
	output := filepath.Join(tmp, "output.mkv")
	args = append(args, "-c:v", "copy", output)
	if out, e := exec.CommandContext(ctx, "ffmpeg", args...).CombinedOutput(); e != nil {
		return "", truth, fmt.Errorf("ffmpeg mux: %w: %s", e, out)
	}
	if j, e := json.MarshalIndent(truth, "", "  "); e == nil {
		if err = os.WriteFile(filepath.Join(dir, name+".json"), j, 0644); err != nil {
			return "", truth, err
		}
	}
	if err = os.Rename(output, path); err != nil {
		return "", truth, err
	}
	return path, truth, nil
}

func concatFiles(dst, dir string, n int) error {
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()
	for i := 0; i < n; i++ {
		in, err := os.Open(filepath.Join(dir, fmt.Sprintf("%05d.h264", i)))
		if err != nil {
			return err
		}
		_, err = io.Copy(out, in)
		in.Close()
		if err != nil {
			return err
		}
	}
	return out.Close()
}
