// SPDX-License-Identifier: GPL-3.0-or-later

package merge

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
)

func at(scale, shift float64) timeline.TimeMap {
	return timeline.TimeMap{Scale: scale, Segments: []timeline.Segment{{Shift: shift}}}
}

func TestExact(t *testing.T) {
	const film = 7200.
	for _, c := range []struct{ measured, want float64 }{
		{1, 1}, {1.001, 1.001}, {24 / 23.976, 1.001}, {24 / 23.97621, 1.001}, {25. / 24, 25. / 24}, {23.976 / 25, 24000. / 1001 / 25}, {.959, .959}, {1.00102, 1.00102}, {1.000001, 1},
	} {
		in := timeline.TimeMap{Scale: c.measured, Segments: []timeline.Segment{{Shift: 1}, {From: 4000, Shift: 3}}}
		got := exact(in, film)
		if math.Abs(got.Scale-c.want) > 1e-15 {
			t.Errorf("%v became %v, want %v", c.measured, got.Scale, c.want)
		}
		for i, a := range []float64{2000, 5600} { // The middle of each stretch.
			if was, now := in.Scale*a+in.Segments[i].Shift, got.Scale*a+got.Segments[i].Shift; math.Abs(was-now) > 1e-9 {
				t.Errorf("%v: %v moved to %v", c.measured, was, now)
			}
		}
	}
}

// apart is how far a track is from the pictures that lie beside it in the file, in seconds.
func (b bench) apart(path string) (most float64) {
	b.Helper()
	raw, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "packet=stream_index,dts_time", "-of", "csv=p=0", path).Output()
	if err != nil {
		b.Fatal(err)
	}
	picture := 0.
	for line := range strings.Lines(string(raw)) {
		var n int
		var t float64
		if k, _ := fmt.Sscanf(strings.TrimSpace(line), "%d,%f", &n, &t); k == 2 {
			if n == 0 {
				picture = t
			}
			most = max(most, math.Abs(t-picture))
		}
	}
	return most
}

// The picture takes the speed of the default sound, and everything of its file goes along.
func TestSpeed(t *testing.T) {
	b := newBench(t)
	const long = 300
	chapters := b.write("chapters.txt", ";FFMETADATA1\n[CHAPTER]\nTIMEBASE=1/1000\nSTART=0\nEND=100000\ntitle=One\n[CHAPTER]\nTIMEBASE=1/1000\nSTART=100000\nEND=200000\ntitle=A\\=b\\; 映画 \\#2\n")
	lines := ""
	for i := range long / 5 {
		lines += fmt.Sprintf("%d\n00:%02d:%02d,300 --> 00:%02d:%02d,300\nLine %d\n\n", i+1, i*5/60, i*5%60, (i*5+2)/60, (i*5+2)%60, i)
	}
	srt := b.write("s.srt", lines)
	picture := func(rate string) []string {
		return []string{"-f", "lavfi", "-i", fmt.Sprintf("testsrc2=s=64x64:r=%s:d=%d", rate, long)}
	}
	sound := b.make("sound.mkv", join(soundOf(330, 20), []string{"-c:a", "ac3"})...)
	other := b.write("other.srt", "1\n00:00:01,000 --> 00:00:03,000\nOne\n\n2\n00:04:00,000 --> 00:04:01,000\nTwo\n")
	for _, c := range []struct {
		name, rate, encoder string
		measured, k         float64
		now, says           string
	}{
		{"a.mkv", "24", "libx264", 24 / 23.976, 1.001, "24000/1001", "0.1% slower to match the sound, at 23.976 pictures per second instead of 24"},
		{"b.mp4", "25", "libx264", 25. / 24, 25. / 24, "24/1", "4% slower to match the sound, at 24 pictures per second instead of 25"},
		{"c.mkv", "24000/1001", "libx265", 23.976 / 25, 24000. / 1001 / 25, "25/1", "4.3% faster to match the sound, at 25 pictures per second instead of 23.976"},
		{"d.ts", "24", "libx264", 24. / 25, .96, "25/1", "4.2% faster to match the sound, at 25 pictures per second instead of 24"},
	} {
		args := join(picture(c.rate), soundOf(long, 30), []string{"-c:v", c.encoder, "-preset", "ultrafast", "-bf", "2", "-g", "48", "-c:a", "ac3"})
		own := !strings.HasSuffix(c.name, ".ts")
		if own {
			args = join(picture(c.rate), soundOf(long, 30), []string{"-i", chapters, "-i", srt, "-map", "0", "-map", "1", "-map", "3", "-map_chapters", "2"},
				[]string{"-c:v", c.encoder, "-preset", "ultrafast", "-bf", "2", "-g", "48", "-c:a", "ac3", "-c:s", map[bool]string{true: "mov_text", false: "srt"}[strings.HasSuffix(c.name, ".mp4")]})
		}
		a := b.make(c.name, args...)
		job := Job{Picture: a, Sound: []Track{{File: sound, Sync: at(c.measured, 1.5), Default: true}},
			Subtitles: []Track{{File: sound, Separate: other, Sync: at(c.measured, 1.5)}}}
		if strings.HasSuffix(c.name, ".mkv") {
			job.Subtitles = append(job.Subtitles, Track{File: a, Nudge: 20})
		}
		plan, out := b.build(job)
		if len(plan.Warnings) == 0 || plan.Warnings[0] != "The picture will run "+c.says {
			t.Errorf("%s: %q", c.name, plan.Warnings)
		}
		got, want, start := b.packets(out, "0"), b.packets(a, "0"), b.start(a)
		if len(got) != len(want) || len(got) < 7000 {
			t.Fatalf("%s: %d pictures, want %d", c.name, len(got), len(want))
		}
		slices.SortFunc(got, func(x, y seen) int { return int(math.Copysign(1, x.at-y.at)) })
		slices.SortFunc(want, func(x, y seen) int { return int(math.Copysign(1, x.at-y.at)) })
		for i := range want {
			if math.Abs(got[i].at-(want[i].at-start)*c.k) > .0021 || own && got[i].hash != want[i].hash {
				t.Fatalf("%s: picture %d at %.4f, was at %.4f", c.name, i, got[i].at, want[i].at-start)
			}
		}
		shift := plan.Tracks[1].shifts[0].shift
		if math.Abs(shift-1.5) > 1e-5*150 {
			t.Errorf("%s: the offset became %f", c.name, shift)
		}
		b.same(c.name+" sound", out, "1", sound, "0", moved(shift, -plan.Tracks[1].stream.padding(), plan))
		b.same(c.name+" other's subtitles", out, "2", other, "0", moved(shift, 0, plan))
		if len(job.Subtitles) == 2 {
			if n := b.same(c.name+" own subtitles", out, "3", a, "2", func(t float64) (float64, bool) { return t*c.k + .02, true }); n != long/5 {
				t.Errorf("%d lines", n)
			}
			if p, q := b.packets(out, "3"), b.packets(a, "2"); math.Abs(p[9].long-q[9].long*c.k) > .0021 {
				t.Errorf("a line stays for %.3f", p[9].long)
			}
		}
		probed, err := probe(context.Background(), out)
		if err != nil {
			t.Fatal(err)
		}
		if ch := probed.Chapters; own && (len(ch) != 2 || ch[1].Tags["title"] != "A=b; 映画 #2" || ch[1].Start != fmt.Sprintf("%.6f", (100-start)*c.k)) {
			t.Errorf("%s: chapters %+v", c.name, ch)
		}
		info, err := media.Probe(context.Background(), out)
		if err != nil {
			t.Fatal(err)
		}
		v := info.Video[0]
		if avg, real := v.AvgFrameRate.Or(media.Rational{}), v.RealFrameRate.Or(media.Rational{}); fmt.Sprintf("%d/%d", avg.Num, avg.Den) != c.now || avg != real {
			t.Errorf("%s: %v and %v pictures per second", c.name, avg, real)
		}
		if d := b.apart(out); d > 6 { // There are 5 s between two lines.
			t.Errorf("%s: a track is %.1f s from its pictures in the file", c.name, d)
		}
		// The check sees a picture that runs at another speed, however little.
		for k, want := range map[float64]string{1: "", c.k * (1 + 9e-6): " ms off at 0:0"} {
			q := b.plan(job)
			q.pace = k
			path := b.dir + "/other.mkv"
			if err := q.write(context.Background(), path, func(Progress) {}); err != nil {
				t.Fatal(err)
			}
			if err := plan.check(context.Background(), path, func(float64) {}); err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s at %f: %v, want %q", c.name, k, err, want)
			}
		}
		// Sound at the picture's own speed does not fit any more.
		b.refused(Job{Picture: a, Sound: job.Sound, Commentary: []Track{{File: a}}}, "The commentary from "+c.name+" cannot be used. This sound runs at another speed than the default sound")
		b.refused(Job{Picture: a, Sound: []Track{{File: sound, Sync: at(c.measured, 1.5)}, {File: a, Default: true}}}, "The sound from sound.mkv cannot be used. This sound runs at another speed")
	}
	// Subtitles alone take the picture's speed, and lie beside their pictures.
	a := b.make("e.mkv", join(picture("24"), []string{"-c:v", "libx264", "-preset", "ultrafast"})...)
	p, out := b.build(Job{Picture: a, Subtitles: []Track{{File: a, Separate: srt, Sync: at(25./24, 0)}}})
	if d := b.apart(out); d > 6 || p.pace != 1 {
		t.Errorf("subtitles are %.1f s from their pictures in the file", d)
	}
	b.same("subtitles", out, "1", srt, "0", func(t float64) (float64, bool) { return t * .96, true })
}

// holes is a sync map: the picture has two scenes more than the other version, of three seconds and of a half.
var twoHoles = timeline.TimeMap{Scale: 1, Segments: []timeline.Segment{{Shift: .4}, {From: 7, Shift: -2.6}, {From: 10, Shift: -3.1}}}

// samples decodes a stream, one packet after the other and without a look at the times or at what
// is only there to start the decoder.
func (b bench) samples(path, stream string) []float32 {
	b.Helper()
	raw, err := exec.Command("ffmpeg", "-v", "error", "-xerror", "-flags2", "+skip_manual", "-i", path, "-map", "0:"+stream, "-af", "asetpts=N/SR/TB", "-f", "f32le", "-").Output()
	if err != nil {
		b.Fatalf("%s: %v", path, err)
	}
	out := make([]float32, len(raw)/4)
	for i := range out {
		out[i] = math.Float32frombits(binary.LittleEndian.Uint32(raw[4*i:]))
	}
	return out
}

func TestHoles(t *testing.T) {
	b := newBench(t)
	a := b.make("a.mkv", join(pictureOf(15), x264)...)
	six := []string{"-f", "lavfi", "-i", "aevalsrc=exprs='0.3*sin(2*PI*(200+20*t)*t)|0.2*sin(2*PI*(300+30*t)*t)|0.2*sin(900*t)|0.1*sin(300*t)|0.2*sin(4000*t*t)|0.2*sin(5000*t)':c=5.1(side):s=48000:d=14"}
	formats := []struct {
		name string
		args []string
	}{
		{"ac3.mkv", join(soundOf(14, 200), []string{"-c:a", "ac3", "-b:a", "192k"})}, {"ac3-51.ts", join(six, []string{"-c:a", "ac3", "-b:a", "640k"})},
		{"eac3.mkv", join(soundOf(14, 200), []string{"-c:a", "eac3"})}, {"eac3-51.mp4", join(six, []string{"-c:a", "eac3", "-b:a", "768k"})},
		{"dts.mkv", join(soundOf(14, 200), []string{"-c:a", "dca", "-strict", "-2"})}, {"dts-51.mkv", join(six, []string{"-c:a", "dca", "-strict", "-2", "-b:a", "1509k"})},
		{"truehd.mkv", join(soundOf(14, 200), []string{"-c:a", "truehd", "-strict", "-2"})}, {"truehd-51.mkv", join(six, []string{"-c:a", "truehd", "-strict", "-2", "-sample_fmt", "s32p"})},
		{"aac.mkv", join(soundOf(14, 200), []string{"-c:a", "aac"})}, {"aac-51.mkv", join(six, []string{"-af", "aformat=cl=5.1", "-c:a", "aac"})}, {"aac.mp4", join(soundOf(14, 200), []string{"-c:a", "aac"})},
		{"flac.mkv", join(soundOf(14, 200), []string{"-c:a", "flac"})}, {"flac-51.mkv", join(six, []string{"-c:a", "flac", "-sample_fmt", "s32", "-bits_per_raw_sample", "24"})},
	}
	var tracks []Track
	for i, f := range formats {
		tracks = append(tracks, Track{File: b.make(f.name, append(f.args, "-metadata:s:0", "language=ger", "-metadata:s:0", "title=T")...), Sync: twoHoles, Default: i == 0})
	}
	plan, out := b.build(Job{Picture: a, Sound: tracks, Commentary: []Track{{File: tracks[0].File}}})
	if all := strings.Join(plan.Warnings, "\n"); strings.Count(all, "No sound from 0:00:04 to 0:00:07") != len(formats) || strings.Count(all, "No sound for 0.") != len(formats) || !strings.Contains(all, "No sound from 0:00:04 to 0:00:07 (sound from flac.mkv)") || !strings.Contains(all, "The sound from ac3.mkv would be silent for 2") {
		t.Errorf("%s", all)
	}
	b.same("the other track", out, fmt.Sprint(len(formats)+1), tracks[0].File, "0", moved(0, -.006, plan))
	for i, f := range formats {
		got, from, holes := b.packets(out, fmt.Sprint(i+1)), b.packets(tracks[i].File, "0"), plan.Tracks[i+1].holes
		start := b.start(tracks[i].File)
		if len(holes) != 2 {
			t.Fatalf("%s: %d holes", f.name, len(holes))
		}
		// Between two packets is never more than one could fill, and each is silence or from the original.
		original := map[string]bool{}
		for _, p := range from {
			original[p.hash] = true
		}
		k, quiet, end := 0, 0, got[0].at
		first := -1
		for _, p := range got {
			if gap := p.at - end; gap > hole || gap < -.004 {
				t.Errorf("%s: %.0f ms of nothing at %.3f", f.name, gap*1000, p.at)
			}
			if i := slices.IndexFunc(holes, func(h silence) bool { return !original[p.hash] && p.at > h.at-.002 && p.at < h.end()-h.long+.002 }); i >= 0 {
				quiet++
				end = holes[i].at + math.Round((p.at-holes[i].at)/holes[i].long+1)*holes[i].long
				continue
			}
			for k < len(from) && from[k].hash != p.hash {
				k++
			}
			if k == len(from) {
				t.Errorf("%s: the packet at %.3f is not from the original", f.name, p.at)
				break
			}
			if first < 0 {
				first = k
			}
			shift := .4
			if p.at > 9.6 {
				shift = -3.1
			} else if p.at > 6.9 {
				shift = -2.6
			}
			if math.Abs(from[k].at-start-shift-p.at) > .0021 {
				t.Errorf("%s: at %.3f is what the original has at %.3f", f.name, p.at, from[k].at-start)
				break
			}
			end = p.at + holes[0].long
			k++
		}
		if n := holes[0].packets + holes[1].packets; quiet != n || end < 14.8 {
			t.Errorf("%s: %d packets of silence, want %d; it ends at %.3f", f.name, quiet, n, end)
		}
		// What is heard: the original on both sides but for a moment at each seam, and nothing in the holes.
		channels := 2
		if strings.Contains(f.name, "51") {
			channels = 6
		}
		sound, before := b.samples(out, fmt.Sprint(i+1)), b.samples(tracks[i].File, "0")
		pad := func(packets []seen, n int) int { return n * int(math.Round(holes[0].long*48000)) * channels }
		n0 := 0
		for _, p := range got {
			if p.at < holes[0].at-.002 {
				n0++
			}
		}
		from0, to0 := pad(got, n0), pad(got, n0+holes[0].packets)
		settle := 48 * 45 * channels // Lossy decoders lean on the packet before.
		if strings.HasPrefix(f.name, "aac") {
			settle *= 2
		}
		for k := from0 + settle; k < to0-settle; k++ {
			if math.Abs(float64(sound[k])) > 1e-4 {
				t.Errorf("%s: a sound of %f in the silence, %d of %d samples in", f.name, sound[k], k-from0, to0-from0)
				break
			}
		}
		loud, wrong := 0., 0.
		skip := pad(from, first)
		for k := settle; k < from0-settle && k+skip < len(before); k++ {
			loud, wrong = max(loud, math.Abs(float64(sound[k]))), max(wrong, math.Abs(float64(sound[k]-before[k+skip])))
		}
		if wrong > 1e-4 || loud < .1 {
			t.Errorf("%s: up to %f off before the hole, of %f", f.name, wrong, loud)
		}
	}

	ts := b.make("aac.ts", join(soundOf(14, 200), []string{"-c:a", "aac"})...)
	b.refused(Job{Picture: a, Sound: []Track{{File: ts, Sync: twoHoles}}}, "has nothing for the picture at 0:00:04, and silence cannot be made for sound like this (AAC stereo)")

	// A hole in a film that is slowed down as well.
	slow := timeline.TimeMap{Scale: 1.001, Segments: []timeline.Segment{{Shift: .4}, {From: 7, Shift: -2.6}}}
	plan, _ = b.build(Job{Picture: a, Sound: []Track{{File: tracks[0].File, Sync: slow}}})
	if h := plan.Tracks[1].holes; len(h) != 1 || math.Abs(h[0].end()-7.007) > .07 {
		t.Errorf("%+v", h)
	}
}

func TestNoSilence(t *testing.T) {
	b := newBench(t)
	good := b.make("a.mkv", join(soundOf(4, 200), []string{"-c:a", "eac3"})...)
	raw, err := probe(context.Background(), good)
	if err != nil {
		t.Fatal(err)
	}
	for what, change := range map[string]func(s *stream){
		"":          func(*stream) {},
		"Atmos":     func(s *stream) { s.Profile = "Dolby Digital Plus + Dolby Atmos" },
		"7.1":       func(s *stream) { s.Layout = "7.1" },
		"TrueHD":    func(s *stream) { s.Codec, s.SampleFormat, s.Bits, s.Layout = "truehd", "s32", "24", "7.1" },
		"no layout": func(s *stream) { s.Layout = "" },
		"DTS-HD":    func(s *stream) { s.Codec, s.Profile = "dts", "DTS-HD MA" },
	} {
		s := raw.Streams[0]
		change(&s)
		long := map[string]float64{"truehd": 40. / 48000, "dts": 512. / 48000}[s.Codec]
		if long == 0 {
			long = .032
		}
		if _, ok, err := silent(context.Background(), s, long); ok != (what == "") || err != nil {
			t.Errorf("%q: %t, %v", what, ok, err)
		}
	}
	if _, ok, _ := silent(context.Background(), raw.Streams[0], .016); ok {
		t.Error("packets of another length")
	}
}

// The check knows the silence, and sees what is wrong with it.
func TestCheckSilence(t *testing.T) {
	b := newBench(t)
	a := b.make("a.mkv", join(pictureOf(12), x264)...)
	c := b.make("b.mkv", join(soundOf(12, 200), []string{"-c:a", "ac3", "-b:a", "192k"})...)
	job := Job{Picture: a, Sound: []Track{{File: c, Sync: timeline.TimeMap{Scale: 1, Segments: []timeline.Segment{{}, {From: 7, Shift: -3}}}}}}
	plan, _ := b.build(job)
	for what, change := range map[string]func(h *silence){
		"":                       func(*silence) {},
		"has the silence that i": func(h *silence) { h.at += .005 },
		"noise":                  func(h *silence) { h.source = "aevalsrc=exprs=random(0)|random(1):s=48000" },
		"one packet less":        func(h *silence) { h.packets-- },
	} {
		p := b.plan(job)
		change(&p.Tracks[1].holes[0])
		path := b.dir + "/other.mkv"
		if err := p.write(context.Background(), path, func(Progress) {}); err != nil {
			t.Fatal(err)
		}
		if err := plan.check(context.Background(), path, func(float64) {}); (err == nil) != (what == "") || err != nil && !strings.Contains(err.Error(), "does not have the silence that it should have") {
			t.Errorf("%s: %v", what, err)
		}
	}
	// What makes the silence can fail too, and nothing is left then.
	p := b.plan(job)
	p.Tracks[1].holes[0].source = "nothing"
	b.staging = t.TempDir()
	if _, err := p.Build(context.Background(), b.staging, nil); err == nil || !strings.Contains(err.Error(), "could not be built") {
		t.Error(err)
	}
	b.onlyInStaging()
}
