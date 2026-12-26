// SPDX-License-Identifier: GPL-3.0-or-later

package merge

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
)

// The versions are made here by ffmpeg. What comes out is compared with them through ffprobe,
// apart from the engine's own check.

type bench struct {
	*testing.T
	dir, staging string
}

func newBench(t *testing.T) bench {
	b := bench{t, t.TempDir(), t.TempDir()}
	return b
}

// make has ffmpeg make a file. The sound sweeps up, so that no packet is like another.
func (b bench) make(name string, args ...string) string {
	b.Helper()
	path := filepath.Join(b.dir, name)
	args = append(append([]string{"-hide_banner", "-nostdin", "-v", "error", "-y"}, args...), path)
	if out, err := exec.Command("ffmpeg", args...).CombinedOutput(); err != nil {
		b.Fatalf("%s: %v\n%s", name, err, out)
	}
	return path
}

func (b bench) write(name, content string) string {
	b.Helper()
	path := filepath.Join(b.dir, name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		b.Fatal(err)
	}
	return path
}

func pictureOf(seconds int) []string {
	return []string{"-f", "lavfi", "-i", fmt.Sprintf("testsrc2=s=320x180:r=24000/1001:d=%d", seconds)}
}

func soundOf(seconds, base int) []string {
	return []string{"-f", "lavfi", "-i", fmt.Sprintf("aevalsrc=exprs='0.3*sin(2*PI*(%d+20*t)*t)|0.2*sin(2*PI*(%d+30*t)*t)':s=48000:d=%d", base, base, seconds)}
}

var x264 = []string{"-c:v", "libx264", "-preset", "veryfast", "-bf", "3", "-g", "48"}

func join(parts ...[]string) []string { return slices.Concat(parts...) }

// offset is a sync map with one offset: the file's time is that of the picture plus shift.
func offset(shift float64) timeline.TimeMap {
	return timeline.TimeMap{Scale: 1, Segments: []timeline.Segment{{Shift: shift}}}
}

func (b bench) plan(j Job) *Plan {
	b.Helper()
	p, err := Make(context.Background(), j)
	if err != nil {
		b.Fatal(err)
	}
	return p
}

func (b bench) build(j Job) (*Plan, string) {
	b.Helper()
	b.staging = b.TempDir()
	p := b.plan(j)
	built, err := p.Build(context.Background(), b.staging, nil)
	if err != nil {
		b.Fatal(err)
	}
	b.onlyInStaging(built.File.Path)
	return p, built.File.Path
}

// onlyInStaging checks that nothing else is there.
func (b bench) onlyInStaging(paths ...string) {
	b.Helper()
	entries, err := os.ReadDir(b.staging)
	if err != nil {
		b.Fatal(err)
	}
	var got []string
	for _, e := range entries {
		got = append(got, filepath.Join(b.staging, e.Name()))
	}
	if !slices.Equal(got, paths) {
		b.Errorf("in the staging folder: %q, want %q", got, paths)
	}
}

// seen is a packet as ffprobe has it.
type seen struct {
	at, long float64
	hash     string
}

func (b bench) packets(path, stream string) (out []seen) {
	b.Helper()
	raw, err := exec.Command("ffprobe", "-v", "error", "-select_streams", stream, "-show_packets", "-show_data_hash", "sha256", "-of", "json", path).Output()
	if err != nil {
		b.Fatal(err)
	}
	var in struct {
		Packets []struct {
			At   string `json:"pts_time"`
			Long string `json:"duration_time"`
			Hash string `json:"data_hash"`
		}
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		b.Fatal(err)
	}
	for _, p := range in.Packets {
		at, err := strconv.ParseFloat(p.At, 64)
		if err != nil {
			b.Fatalf("%s: a packet without a time", path)
		}
		long, _ := strconv.ParseFloat(p.Long, 64)
		out = append(out, seen{at, long, p.Hash})
	}
	return out
}

// start is the time in a file that counts as 0. Separate subtitles have none.
func (b bench) start(path string) float64 {
	if slices.Contains([]string{".srt", ".vtt", ".sup", ".ass"}, filepath.Ext(path)) {
		return 0
	}
	s, err := media.Probe(context.Background(), path)
	if err != nil {
		b.Fatal(err)
	}
	return s.Container.Start.Or(0)
}

// same checks that a stream of out is the packets of one of from for which where gives a time, at
// that time. where gets the time in from after its start. It returns how many there are.
func (b bench) same(what, out, stream, from, fromStream string, where func(float64) (float64, bool)) int {
	b.Helper()
	got, all, start := b.packets(out, stream), b.packets(from, fromStream), b.start(from)
	var want []seen
	for _, p := range all {
		if at, ok := where(p.at - start); ok {
			want = append(want, seen{at, p.long, p.hash})
		}
	}
	if len(got) != len(want) || len(got) == 0 {
		b.Errorf("%s: %d packets, want %d", what, len(got), len(want))
		return len(got)
	}
	for i := range got {
		if got[i].hash != want[i].hash || math.Abs(got[i].at-want[i].at) > .0021 {
			b.Errorf("%s: packet %d of %d is %+v, want %+v", what, i, len(got), got[i], want[i])
			return len(got)
		}
	}
	return len(got)
}

// moved is a constant offset, with what begins before first or after the picture has ended cut off.
func moved(shift, first float64, plan *Plan) func(float64) (float64, bool) {
	return func(t float64) (float64, bool) {
		return t - shift, t-shift >= first-.00035 && t-shift < plan.length-.00035
	}
}

const font = "not really a font, but the bytes have to come along"

// A picture with chapters, a font and a cover, and tracks from four other files that begin
// earlier and later.
func TestBuild(t *testing.T) {
	b := newBench(t)
	chapters := b.write("chapters.txt", ";FFMETADATA1\ntitle=The film\n[CHAPTER]\nTIMEBASE=1/1000\nSTART=0\nEND=5000\ntitle=One\n[CHAPTER]\nTIMEBASE=1/1000\nSTART=5000\nEND=12000\ntitle=Zwei – 映画\n")
	fontFile, other := b.write("a.ttf", font), b.write("b.ttf", font+" either")
	cover := b.make("cover.png", "-f", "lavfi", "-i", "color=red:s=64x64", "-frames:v", "1")
	a := b.make("Title (2001) {imdb-tt0000001} [Bluray-1080p][AC3 2.0][HU][x264]-GroupA.mkv", join(pictureOf(12), soundOf(12, 200), []string{"-i", chapters,
		"-map", "0", "-map", "1", "-map", "1", "-map_metadata", "2"}, x264, []string{"-c:a:0", "ac3", "-c:a:1", "aac", "-metadata:s:1", "language=hun", "-metadata:s:2", "language=eng",
		"-metadata:s:2", "title=The director", "-disposition:a:0", "default", "-disposition:a:1", "comment",
		"-attach", fontFile, "-metadata:s:3", "mimetype=font/ttf", "-attach", cover, "-metadata:s:4", "mimetype=image/png", "-metadata:s:4", "filename=cover.png"})...)
	// B has 1.25 seconds before the film begins, C comes in 2.5 seconds late.
	c1 := b.make("Title (2001) [Bluray-1080p][DTS 2.0][FR][x264]-GroupB.mkv", join(pictureOf(14), soundOf(14, 300), []string{"-map", "0", "-map", "1"}, x264,
		[]string{"-c:a", "dca", "-strict", "-2", "-metadata:s:1", "language=fre", "-metadata:s:1", "title=VF", "-disposition:a", "default"})...)
	c2 := b.make("Title.2001.1080p.BluRay.x264-GroupC.mkv", join(soundOf(8, 400), []string{"-c:a", "truehd", "-strict", "-2"})...)
	c3 := b.make("Title.2001.WEB-DL.1080p.H264-GroupD.mp4", join(pictureOf(12), soundOf(12, 500), []string{"-map", "0", "-map", "1"}, x264, []string{"-c:a", "aac"})...)
	e := b.make("Title.2001.1080p.BluRay.x264-GroupE.mkv", join(pictureOf(2), x264)...)
	srt := b.write("Title.2001.1080p.BluRay.x264-GroupE.en.sdh.English.srt", "1\n00:00:00,500 --> 00:00:01,000\nBefore the start\n\n2\n00:00:02,000 --> 00:00:03,500\nHello – é\n\n3\n00:00:09,000 --> 00:00:10,000\nBye\n")
	assFile := b.write("s.ass", "[Script Info]\nScriptType: v4.00+\n\n[V4+ Styles]\nFormat: Name, Fontname, Fontsize\nStyle: Default,A,20\n\n[Events]\nFormat: Layer, Start, End, Style, Text\nDialogue: 0,0:00:03.00,0:00:04.00,Default,{\\i1}Styled{\\i0}\n")
	styled := b.make("Title.2001.720p.BluRay.x264-GroupA.mkv", join(pictureOf(3), []string{"-i", assFile, "-map", "0", "-map", "1"}, x264, []string{"-c:s", "ass", "-metadata:s:1", "language=ger",
		"-metadata:s:1", "title=Schilder", "-disposition:s", "forced", "-attach", other, "-metadata:s:2", "mimetype=font/ttf"})...)
	before := b.contents()

	plan, out := b.build(Job{Picture: a,
		Sound:      []Track{{File: c1, Sync: offset(1.25), Default: true}, {File: a}, {File: c2, Sync: offset(-2.5), Nudge: 40}, {File: c3, Sync: offset(.3)}},
		Commentary: []Track{{File: a, Index: 1}},
		Subtitles:  []Track{{File: e, Separate: srt, Sync: offset(1.25)}, {File: styled, Default: true}}})
	if want := "Title (2001) {imdb-tt0000001} [Bluray-480p][DTS 2.0][FR+HU][x264][GroupA+GroupB+GroupC+GroupD+GroupE]-MERGED.mkv"; plan.Name != want {
		t.Errorf("the name is\n%s, want\n%s", plan.Name, want)
	}
	if b.contents() != before {
		t.Error("an original has changed")
	}

	b.same("picture", out, "0", a, "0", moved(0, -1, plan))
	b.same("DTS", out, "1", c1, "1", moved(1.25, 0, plan))
	b.same("AC-3", out, "2", a, "1", moved(0, -1, plan))
	b.same("TrueHD", out, "3", c2, "0", moved(-2.54, 0, plan))
	b.same("AAC", out, "4", c3, "1", moved(.3, -plan.Tracks[4].stream.padding(), plan))
	b.same("commentary", out, "5", a, "2", moved(0, -1, plan))
	if n := b.same("SRT", out, "6", srt, "0", moved(1.25, 0, plan)); n != 2 {
		t.Errorf("%d lines", n)
	}
	b.same("ASS", out, "7", styled, "1", moved(0, 0, plan))

	type facts struct{ codec, language, title, flags, file, group string }
	got, err := probe(context.Background(), out)
	if err != nil {
		t.Fatal(err)
	}
	var have []facts
	for _, s := range got.Streams {
		var flags []string
		for f, on := range s.Disposition {
			if on == 1 {
				flags = append(flags, f)
			}
		}
		slices.Sort(flags)
		tag := s.Tags
		have = append(have, facts{s.Codec, tag["language"], tag["title"], strings.Join(flags, " "), tag["FROM_FILE"], tag["FROM_GROUP"]})
	}
	base := filepath.Base
	want := []facts{{"h264", "", "", "default", base(a), "GroupA"}, {"dts", "fre", "VF", "default", base(c1), "GroupB"}, {"ac3", "hun", "", "", base(a), "GroupA"},
		{"truehd", "", "", "", base(c2), "GroupC"}, {"aac", "", "", "", base(c3), "GroupD"}, {"aac", "eng", "The director", "comment", base(a), "GroupA"},
		{"subrip", "eng", "English", "hearing_impaired", base(srt), "GroupE"}, {"ass", "ger", "Schilder", "default forced", base(styled), "GroupA"}}
	for i := range want {
		if i >= len(have) {
			t.Fatalf("%d streams", len(have))
		}
		if h := have[i]; h.language == "und" {
			have[i].language = ""
		}
		if have[i] != want[i] {
			t.Errorf("track %d: %+v, want %+v", i, have[i], want[i])
		}
	}
	if len(got.Streams) != 11 || got.Streams[10].Codec != "png" || !got.Streams[10].cover() {
		t.Errorf("%d streams: %+v", len(got.Streams), have)
	}
	for i, content := range []string{font, font + " either"} {
		dump := filepath.Join(b.dir, fmt.Sprint("dump", i))
		exec.Command("ffmpeg", "-v", "error", fmt.Sprint("-dump_attachment:", 8+i), dump, "-i", out).Run() // It complains that there is no output.
		if d, _ := os.ReadFile(dump); string(d) != content {
			t.Errorf("font %d is %q", i, d)
		}
	}
	if c := got.Chapters; len(c) != 2 || c[0].Tags["title"] != "One" || c[1].Tags["title"] != "Zwei – 映画" || c[1].Start != fmt.Sprintf("%.6f", 5-b.start(a)) {
		t.Errorf("chapters: %+v", c)
	}
	if long := plan.Size; long < 1000 {
		t.Errorf("the size is given as %d", long)
	} else if s, _ := os.Stat(out); float64(long) < .7*float64(s.Size()) || float64(long) > 1.5*float64(s.Size()) {
		t.Errorf("the size is given as %d and is %d", long, s.Size())
	}
}

// contents is every file of the bench, to see that nothing changed.
func (b bench) contents() string {
	var out strings.Builder
	entries, _ := os.ReadDir(b.dir)
	for _, e := range entries {
		c, err := os.ReadFile(filepath.Join(b.dir, e.Name()))
		s, _ := e.Info()
		if err != nil {
			b.Fatal(err)
		}
		fmt.Fprintf(&out, "%s %d %x\n", e.Name(), s.ModTime().UnixNano(), hashOf(c))
	}
	return out.String()
}

// pgs is a file with picture subtitles: at each time one is shown, and taken away a second later.
func pgs(times ...float64) string {
	var out bytes.Buffer
	segment := func(at float64, kind byte, data ...byte) {
		out.WriteString("PG")
		binary.Write(&out, binary.BigEndian, uint32(at*90000))
		binary.Write(&out, binary.BigEndian, uint32(0))
		out.WriteByte(kind)
		binary.Write(&out, binary.BigEndian, uint16(len(data)))
		out.Write(data)
	}
	n := byte(0)
	for _, t := range times {
		n++
		segment(t, 0x16, 0, 64, 0, 36, 0x10, 0, n, 0x80, 0, 0, 1, 0, 0, 0, 0, 0, 8, 0, 8)
		segment(t, 0x17, 1, 0, 0, 8, 0, 8, 0, 8, 0, 2)
		segment(t, 0x14, 0, 0, 1, 235-n, 128, 128, 255)
		rle := []byte{1, 1, 1, 1, 1, 1, 1, 1, 0, 0, 1, 1, 1, 1, 1, 1, 1, 1, 0, 0}
		segment(t, 0x15, append([]byte{0, 0, 0, 0xc0, 0, 0, byte(len(rle) + 4), 0, 8, 0, 2}, rle...)...)
		segment(t, 0x80)
		n++
		segment(t+1, 0x16, 0, 64, 0, 36, 0x10, 0, n, 0, 0, 0, 0)
		segment(t+1, 0x17, 1, 0, 0, 8, 0, 8, 0, 8, 0, 2)
		segment(t+1, 0x80)
	}
	return out.String()
}

// From 6 seconds on the other version is 2 seconds behind, as it has 2 seconds there that the
// picture does not have.
var cutMap = timeline.TimeMap{Scale: 1, Segments: []timeline.Segment{{Shift: .5}, {From: 6, Shift: 2.5}}}

func TestChangingOffset(t *testing.T) {
	b := newBench(t)
	a := b.make("a.mkv", join(pictureOf(12), x264)...)
	lines := ""
	for i := range 14 {
		lines += fmt.Sprintf("%d\n00:00:%02d,100 --> 00:00:%02d,900\nLine %d\n\n", i+1, i, i, i)
	}
	srt, sup := b.write("b.srt", lines), b.write("b.sup", pgs(1, 5, 7, 10))
	codecs := map[string][]string{"ac3": {"ac3"}, "eac3": {"eac3"}, "dts": {"dca", "-strict", "-2"}, "truehd": {"truehd", "-strict", "-2"}, "aac": {"aac"}, "flac": {"flac"}}
	var tracks []Track
	names := []string{"ac3", "eac3", "dts", "truehd", "aac", "flac"}
	for i, c := range names {
		tracks = append(tracks, Track{File: b.make(c+".mkv", join(soundOf(16, 200+50*i), []string{"-c:a"}, codecs[c])...), Sync: cutMap})
	}
	_, out := b.build(Job{Picture: a, Sound: tracks, Subtitles: []Track{{File: a, Separate: srt, Sync: cutMap}, {File: a, Separate: sup, Sync: cutMap}}})
	for i, c := range names {
		// Every packet is one of the original at one of the two offsets, none is there twice, and the
		// only step is at the change.
		got, from := b.packets(out, fmt.Sprint(i+1)), b.packets(tracks[i].File, "0")
		start := b.start(tracks[i].File)
		steps, k := 0, 0
		for n, p := range got {
			for k < len(from) && from[k].hash != p.hash {
				k++
			}
			if k == len(from) {
				t.Errorf("%s: packet %d is not from the original, or in another order", c, n)
				break
			}
			shift := .5
			if p.at >= 6-.05 && from[k].at-start > 7 {
				shift = 2.5
			}
			if math.Abs(from[k].at-start-shift-p.at) > .0021 {
				t.Errorf("%s: at %.3f is what the original has at %.3f", c, p.at, from[k].at-start)
				break
			}
			if n > 0 {
				if gap := p.at - got[n-1].at - got[n-1].long; gap < -.003 {
					t.Errorf("%s: two packets at %.3f", c, p.at)
				} else if gap > .003 {
					steps++
					if gap > hole || math.Abs(p.at-6) > .06 {
						t.Errorf("%s: %.0f ms of nothing at %.3f", c, gap*1000, p.at)
					}
				}
			}
			k++
		}
		if steps > 1 || got[0].at > .09 || got[len(got)-1].at < 11.9 {
			t.Errorf("%s: %d steps, from %.3f to %.3f", c, steps, got[0].at, got[len(got)-1].at)
		}
	}
	if n := b.same("SRT", out, "7", srt, "0", func(at float64) (float64, bool) {
		if at < 6.5 {
			return at - .5, at >= .5
		}
		return at - 2.5, at >= 8.5
	}); n != 11 {
		t.Errorf("%d lines", n)
	}
	// The picture shown at 7 s and taken away at 8 s is in what was cut out: both are at the cut.
	var times []float64
	for _, p := range b.packets(out, "8") {
		times = append(times, math.Round(p.at*100)/100)
	}
	if want := []float64{.5, 1.5, 4.5, 5.5, 6, 6, 7.5, 8.5}; !slices.Equal(times, want) {
		t.Errorf("PGS at %v, want %v", times, want)
	}
}

func TestSpeed(t *testing.T) {
	b := newBench(t)
	a := b.make("a.mkv", join(pictureOf(12), x264)...)
	srt := b.write("b.srt", "1\n00:00:01,000 --> 00:00:03,000\nOne\n\n2\n00:00:09,590 --> 00:00:10,549\nTwo\n")
	pal := timeline.TimeMap{Scale: .959, Segments: []timeline.Segment{{Shift: 0}}}
	_, out := b.build(Job{Picture: a, Subtitles: []Track{{File: a, Separate: srt, Sync: pal}}})
	got := b.packets(out, "1")
	for i, want := range []seen{{at: 1.0428, long: 2.0855}, {at: 10, long: 1}} {
		if len(got) != 2 || math.Abs(got[i].at-want.at) > .0021 || math.Abs(got[i].long-want.long) > .0021 {
			t.Fatalf("%+v", got)
		}
	}
	s := b.make("b.mkv", join(soundOf(12, 300), []string{"-c:a", "ac3"})...)
	b.refused(Job{Picture: a, Sound: []Track{{File: s, Sync: pal}}}, "runs at another speed than the picture")
}

// refused checks that a plan says why it cannot be done, and that nothing is built from it.
func (b bench) refused(j Job, want string) {
	b.Helper()
	b.staging = b.TempDir()
	p := b.plan(j)
	if err := p.Err(); err == nil || !strings.Contains(err.Error(), want) {
		b.Errorf("%v, want %q", err, want)
	}
	if _, err := p.Build(context.Background(), b.staging, nil); err == nil || err.Error() != p.Err().Error() {
		b.Errorf("building: %v", err)
	}
	b.onlyInStaging()
}

func TestRefused(t *testing.T) {
	b := newBench(t)
	a := b.make("a.mkv", join(pictureOf(12), x264)...)
	ac3 := b.make("b.mkv", join(soundOf(12, 300), []string{"-c:a", "ac3"})...)
	mp3 := b.make("c.mkv", join(soundOf(16, 300), []string{"-c:a", "libmp3lame"})...)
	srt := b.write("d.srt", "1\n00:00:01,000 --> 00:00:03,000\nOne\n")
	mp4 := b.make("d.mp4", "-i", srt, "-c:s", "mov_text")
	latin := b.write("e.srt", "1\n00:00:01,000 --> 00:00:03,000\n\xe9t\xe9\n")
	adpcm := b.make("f.wav", join(soundOf(12, 300), []string{"-c:a", "adpcm_ms"})...)
	// From 4 to 7 seconds the picture has something that the other version has not.
	gap := timeline.TimeMap{Scale: 1, Segments: []timeline.Segment{{}, {From: 7, Shift: -3}}}
	b.refused(Job{Picture: a, Sound: []Track{{File: ac3, Sync: gap}}}, "has nothing for the picture at 0:00:0")
	b.refused(Job{Picture: a, Sound: []Track{{File: mp3, Sync: cutMap}}}, "sound in this format (MP3) cannot be cut there")
	b.refused(Job{Picture: a, Sound: []Track{{File: ac3, Sync: offset(20)}}}, "no sound for any of the picture")
	b.refused(Job{Picture: a, Sound: []Track{{File: adpcm}}}, "cannot take its format (adpcm_ms)")
	b.refused(Job{Picture: a, Subtitles: []Track{{File: mp4}}}, "only MP4 files can have")
	b.refused(Job{Picture: a, Subtitles: []Track{{File: a, Separate: latin}}}, "not saved as UTF-8")
	for _, j := range []Job{{Picture: ac3}, {Picture: a, Sound: []Track{{File: ac3, Index: 1}}}, {Picture: a, Sound: []Track{{File: filepath.Join(b.dir, "none.mkv")}}}} {
		if _, err := Make(context.Background(), j); err == nil {
			t.Errorf("planned %+v", j)
		}
	}
	// Late, short and nothing at all is only said.
	p := b.plan(Job{Picture: a, Sound: []Track{{File: ac3, Sync: offset(-6)}, {File: ac3, Sync: offset(6)}}})
	if all := strings.Join(p.Warnings, "\n"); !strings.Contains(all, "begins 6 seconds after") || !strings.Contains(all, "ends 6 seconds before") {
		t.Errorf("%q", p.Warnings)
	}
	if p := b.plan(Job{Picture: a}); len(p.Warnings) != 1 || p.Warnings[0] != "There is no sound in it" {
		t.Errorf("%q", p.Warnings)
	}
}

// Other formats that are only moved, also mp3, whose packets lean on those before them.
func TestMoreFormats(t *testing.T) {
	b := newBench(t)
	a := b.make("a.mkv", join(pictureOf(8), x264)...)
	var tracks []Track
	formats := []string{"libmp3lame", "libopus", "libvorbis", "pcm_s24le", "alac", "mp2", "truehd"}
	for i, c := range formats {
		f := b.make(c+".mkv", join(soundOf(10, 200+50*i), []string{"-c:a", c, "-strict", "-2"})...)
		tracks = append(tracks, Track{File: f, Sync: offset(1.111)})
	}
	vtt := b.write("c.vtt", "WEBVTT\n\n00:01.000 --> 00:03.000\nOne\n\n00:04.000 --> 00:05.000\nTwo\n")
	plan, out := b.build(Job{Picture: a, Sound: tracks, Subtitles: []Track{{File: a, Separate: vtt}}})
	for i, c := range formats {
		first := -plan.Tracks[i+1].stream.padding()
		if c == "truehd" { // It has to begin with one of the packets that a decoder can begin with.
			first = b.packets(out, fmt.Sprint(i+1))[0].at
			if first < 0 || first > .12 {
				t.Errorf("TrueHD begins at %.3f", first)
			}
		}
		b.same(c, out, fmt.Sprint(i+1), tracks[i].File, "0", func(at float64) (float64, bool) {
			return at - 1.111, at-1.111 >= first-.00035 && at-1.111 < plan.length-.00035
		})
	}
	b.same("WebVTT", out, fmt.Sprint(len(formats)+1), vtt, "0", moved(0, 0, plan))
}

// units are the NAL units of a picture, by ffmpeg's own filter to the form with start codes. It
// adds parameter sets of its own, so those are left out here.
func (b bench) units(path, codec string) (out []string) {
	name := map[string]string{"h264": "h264_mp4toannexb", "hevc": "hevc_mp4toannexb"}[codec]
	raw, err := exec.Command("ffmpeg", "-v", "error", "-i", path, "-map", "0:v:0", "-c", "copy", "-copyinkf", "-bsf:v", name, "-f", "data", "-").Output()
	if err != nil {
		b.Fatal(err)
	}
	for _, u := range bytes.Split(raw, []byte{0, 0, 1}) {
		if u = bytes.TrimRight(u, "\x00"); len(u) > 0 && !(codec == "h264" && (u[0]&31 == 7 || u[0]&31 == 8)) && !(codec == "hevc" && u[0]>>1 >= 32 && u[0]>>1 <= 34) {
			out = append(out, hashOf(u))
		}
	}
	return out
}

// Pictures and sound from broadcast files, whose times do not begin at 0 and whose streams have another form.
func TestTransportStream(t *testing.T) {
	b := newBench(t)
	for _, c := range []struct{ codec, encoder string }{{"h264", "libx264"}, {"hevc", "libx265"}} {
		ts := b.make(c.codec+".ts", join(pictureOf(8), soundOf(8, 300), []string{"-map", "0", "-map", "1", "-map", "1", "-c:v", c.encoder, "-preset", "ultrafast", "-g", "24", "-c:a:0", "aac", "-c:a:1", "ac3"})...)
		mkv := b.make(c.codec+".mkv", join(pictureOf(8), x264)...)
		plan, out := b.build(Job{Picture: ts, Sound: []Track{{File: ts, Index: 1}, {File: ts}}})
		if got, want := b.units(out, c.codec), b.units(ts, c.codec); !slices.Equal(got, want) || len(got) < 190 {
			t.Errorf("%s: %d units of the picture, want %d", c.codec, len(got), len(want))
		}
		got, want, start := b.packets(out, "0"), b.packets(ts, "0"), b.start(ts)
		for i := range want {
			if len(got) != len(want) || math.Abs(got[i].at-want[i].at+start) > .0021 {
				t.Fatalf("%s: picture %d of %d, %d is not in its place", c.codec, i, len(want), len(got))
			}
		}
		b.same("AC-3", out, "1", ts, "2", moved(0, -1, plan))
		if n := len(b.packets(out, "2")); n != len(b.packets(ts, "1")) {
			t.Errorf("%d packets of AAC", n)
		}
		// And as the one that gives its sound, a second later.
		plan, out = b.build(Job{Picture: mkv, Sound: []Track{{File: ts, Index: 1, Sync: offset(-1)}}})
		b.same("AC-3 moved", out, "1", ts, "2", func(at float64) (float64, bool) { return at + 1, at+1 < plan.length-.00035 })
	}
}

func TestBuildFails(t *testing.T) {
	b := newBench(t)
	a := b.make("a.mkv", join(pictureOf(12), soundOf(12, 300), []string{"-map", "0", "-map", "1"}, x264, []string{"-c:a", "flac"})...)
	job := Job{Picture: a, Sound: []Track{{File: a, Default: true}}}
	p := b.plan(job)
	fails := func(what, want string, ctx context.Context, staging string, progress func(Progress)) {
		t.Helper()
		if built, err := p.Build(ctx, staging, progress); err == nil || built != nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", what, err, want)
		}
		b.onlyInStaging()
	}
	bg := context.Background()
	fails("no staging folder", "is not there. Is its disk connected?", bg, filepath.Join(b.staging, "none"), nil)
	fails("a relative one", "is not there", bg, ".", nil)

	freeSpace = func(string) (int64, error) { return 30 << 20, nil }
	fails("a full disk", "free, and the file needs about", bg, b.staging, nil)
	freeSpace = freeBytes

	ctx, cancel := context.WithCancel(bg)
	fails("cancelled in the check", context.Canceled.Error(), ctx, b.staging, func(p Progress) {
		if p.Checking {
			cancel()
		}
	})
	ctx, cancel = context.WithCancel(bg)
	fails("cancelled in the build", context.Canceled.Error(), ctx, b.staging, func(p Progress) { cancel() })
	cancel()

	ffmpegCommand = filepath.Join(b.dir, "no-ffmpeg")
	fails("no ffmpeg", "could not be built", bg, b.staging, nil)
	ffmpegCommand = "ffmpeg"

	var last Progress
	if _, err := p.Build(bg, b.staging, func(p Progress) {
		if p.Checking == last.Checking && p.Done < last.Done-.02 || last.Checking && !p.Checking || p.Done > 1 {
			t.Errorf("%+v after %+v", p, last)
		}
		last = p
	}); err != nil || !last.Checking || last.Done < .9 {
		t.Errorf("%v, %+v", err, last)
	}
	if err := os.WriteFile(a, []byte("another"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Build(bg, b.staging, nil); err == nil || !strings.Contains(err.Error(), "a.mkv has changed since") {
		t.Error(err)
	}
}

// A disk that is really full, where one is given: a mount of a few megabytes.
func TestFullDisk(t *testing.T) {
	small := os.Getenv("FRANKENMUX_SMALL_DISK")
	if small == "" {
		t.Skip("FRANKENMUX_SMALL_DISK is not set")
	}
	b := newBench(t)
	b.staging = small
	a := b.make("a.mkv", join([]string{"-f", "lavfi", "-i", "testsrc2=s=1280x720:r=24:d=12,noise=alls=60:allf=t"}, x264, []string{"-qp", "8"})...)
	freeSpace = func(string) (int64, error) { return 1 << 40, nil }
	defer func() { freeSpace = freeBytes }()
	if _, err := b.plan(Job{Picture: a}).Build(context.Background(), small, nil); err == nil || err.Error() != "The disk of the staging folder is full" {
		t.Error(err)
	}
	b.onlyInStaging()
}

// The check has to notice whatever is wrong with a file.
func TestCheck(t *testing.T) {
	b := newBench(t)
	a := b.make("a.mkv", join(pictureOf(12), soundOf(12, 300), []string{"-map", "0", "-map", "1"}, x264, []string{"-c:a", "ac3", "-metadata:s:1", "language=eng"})...)
	c := b.make("b.mkv", join(soundOf(14, 500), []string{"-c:a", "ac3", "-metadata:s:0", "language=eng"})...)
	srt := b.write("c.eng.srt", "1\n00:00:01,000 --> 00:00:03,000\nOne\n\n2\n00:00:04,000 --> 00:00:05,000\nTwo\n")
	job := Job{Picture: a, Sound: []Track{{File: c, Sync: offset(1), Default: true}}, Subtitles: []Track{{File: c, Separate: srt}}}
	plan, good := b.build(job)
	content, err := os.ReadFile(good)
	if err != nil {
		t.Fatal(err)
	}
	fails := func(what string, want string, path string) {
		t.Helper()
		if err := plan.check(context.Background(), path, func(float64) {}); (err == nil) != (want == "") || err != nil && !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", what, err, want)
		}
	}
	bad := func(name string, b2 []byte) string { return b.write(name, string(b2)) }
	fails("the good one", "", good)

	// One bit, in the picture, in the sound and in a line of text.
	flipped := func(at int) []byte { d := bytes.Clone(content); d[at] ^= 4; return d }
	for part := 1; part < 10; part++ {
		path := bad("flipped.mkv", flipped(len(content)*part/10))
		if err := plan.check(context.Background(), path, func(float64) {}); err == nil {
			t.Errorf("a changed bit at %d of %d is not noticed", len(content)*part/10, len(content))
		}
	}
	fails("text", "The subtitles from c.eng.srt is not the same", bad("text.mkv", flipped(bytes.Index(content, []byte("Two")))))
	for _, part := range []int{5, 9} {
		path := bad("short.mkv", content[:len(content)*part/10])
		if err := plan.check(context.Background(), path, func(float64) {}); err == nil {
			t.Errorf("%d tenths of the file pass", part)
		}
	}

	// Files that are whole, but were built from something else than was planned.
	other := func(what, want string, change func(p *Plan)) {
		t.Helper()
		p := b.plan(job)
		change(p)
		path := filepath.Join(b.dir, "other.mkv")
		if err := p.write(context.Background(), path, func(Progress) {}); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		fails(what, want, path)
	}
	other("nothing changed", "", func(*Plan) {})
	other("sound 5 ms late", "The sound from b.mkv is ", func(p *Plan) { p.Tracks[1].shifts[0].shift -= .005 })
	other("picture moved", "The picture from a.mkv is ", func(p *Plan) { p.files[0].start -= .01 })
	other("the subtitles 10 ms early", "The subtitles from c.eng.srt is -10 ms off", func(p *Plan) { p.Tracks[2].shifts[0].shift += .01 })
	other("a packet too much cut", "is not the same as in the original", func(p *Plan) { p.Tracks[1].shifts[0].lo += .05 })
	other("the end missing", "too early", func(p *Plan) { p.Tracks[1].shifts[0].hi -= 1 })
	other("more than planned", "has more at", func(p *Plan) { p.Tracks[1].shifts[0].hi += 1 })
	other("the wrong sound", "is not the same as in the original", func(p *Plan) { p.Tracks[1].file, p.Tracks[1].stream = p.files[0], p.files[0].raw.Streams[1] })
	other("no default", "wrong flag", func(p *Plan) { p.Tracks[1].Default = false })
	other("another language", `"ger" as its language`, func(p *Plan) { p.Tracks[2].said.Language = "ger" })
	other("a track missing", "2 tracks and attachments instead of 3", func(p *Plan) { p.Tracks = p.Tracks[:2] })
}

// A picture that is not what it was does not decode, which the hashes would have found before.
func TestCheckDecoding(t *testing.T) {
	b := newBench(t)
	a := b.make("a.mkv", join(pictureOf(12), soundOf(12, 300), []string{"-map", "0", "-map", "1"}, x264, []string{"-c:a", "flac"})...)
	broken := b.make("broken.mkv", "-i", a, "-map", "0", "-c", "copy", "-bsf:v", "noise=amount='if(gt(n,130),20,0)'")
	p := b.plan(Job{Picture: a, Sound: []Track{{File: a}}})
	if err := p.checkDecoding(context.Background(), a, 11.9); err != nil {
		t.Error(err)
	}
	if err := p.checkDecoding(context.Background(), broken, 11.9); err == nil || !strings.Contains(err.Error(), "The picture from a.mkv does not decode") {
		t.Error(err)
	}
	if err := p.checkDecoding(context.Background(), a, 60); err == nil || !strings.Contains(err.Error(), "no picture at") && !strings.Contains(err.Error(), "cannot be played") {
		t.Error(err)
	}
}

// ffmpeg copies what it can read of a damaged file and calls that a success.
func TestDamagedOriginal(t *testing.T) {
	b := newBench(t)
	good := b.make("good.mkv", join(pictureOf(12), x264)...)
	args := join(pictureOf(20), soundOf(20, 300), []string{"-map", "0", "-map", "1"}, x264, []string{"-c:a", "ac3"})
	for _, ext := range []string{".mkv", ".mp4", ".ts"} {
		content, err := os.ReadFile(b.make("a"+ext, args...))
		if err != nil {
			t.Fatal(err)
		}
		for what, bad := range map[string][]byte{
			"cut off":             content[:len(content)*7/10],
			"zeros in the middle": slices.Concat(content[:len(content)/2], make([]byte, 60000), content[len(content)/2+60000:]),
		} {
			if ext == ".ts" && what == "cut off" {
				continue // Such a file does not say how long it was.
			}
			if ext == ".mp4" && what == "cut off" { // Its index is at the end. With it in front the file still opens.
				whole, _ := os.ReadFile(b.make("front.mp4", append(args, "-movflags", "+faststart")...))
				bad = whole[:len(whole)*7/10]
			}
			path := b.write("bad"+ext, string(bad))
			for use, job := range map[string]Job{"both": {Picture: path, Sound: []Track{{File: path}}}, "the sound": {Picture: good, Sound: []Track{{File: path}}}} {
				b.staging = t.TempDir()
				built, err := b.plan(job).Build(context.Background(), b.staging, nil)
				if err == nil || built != nil || !strings.HasPrefix(err.Error(), "bad"+ext+" is damaged or not complete: ") {
					t.Errorf("%s, %s, %s used: %v", ext, what, use, err)
				}
				b.onlyInStaging()
			}
		}
	}
	// Without a word from ffmpeg the length tells.
	p := b.plan(Job{Picture: good})
	p.files[0].media.Container.Duration = media.Some(15.)
	if _, err := p.Build(context.Background(), b.staging, nil); err == nil || err.Error() != "good.mkv is damaged or not complete: it ends at 0:00:12 and should go on to 0:00:15" {
		t.Error(err)
	}
	p = b.plan(Job{Picture: good})
	p.files[0].raw.Streams[0].Tags["DURATION"] = "00:00:15.500000000"
	p.Tracks[0].stream.Tags["DURATION"] = "00:00:15.500000000"
	if _, err := p.Build(context.Background(), b.staging, nil); err == nil || err.Error() != "good.mkv is damaged or not complete: its picture ends at 0:00:12 and should go on to 0:00:15" {
		t.Error(err)
	}
	b.onlyInStaging()
}

func TestSubtitleHeader(t *testing.T) {
	b := newBench(t)
	a := b.make("a.mkv", join(pictureOf(6), x264)...)
	head := "[Script Info]\nScriptType: v4.00+\n\n[V4+ Styles]\nFormat: Name, Fontname, Fontsize\nStyle: Default,A,%d\n\n[Events]\nFormat: Layer, Start, End, Style, Text\nDialogue: 0,0:00:03.00,0:00:04.00,Default,Styled\n"
	path := b.write("a.eng.ass", fmt.Sprintf(head, 20))
	p, out := b.build(Job{Picture: a, Subtitles: []Track{{File: a, Separate: path}}})
	// The same line, but the style is another.
	b.write("a.eng.ass", fmt.Sprintf(head, 90))
	other := filepath.Join(b.dir, "other.mkv")
	if err := p.write(context.Background(), other, func(Progress) {}); err != nil {
		t.Fatal(err)
	}
	b.write("a.eng.ass", fmt.Sprintf(head, 20))
	if err := p.check(context.Background(), out, func(float64) {}); err != nil {
		t.Error(err)
	}
	if err := p.check(context.Background(), other, func(float64) {}); err == nil || err.Error() != "The subtitles from a.eng.ass has lost its styles or colors" {
		t.Error(err)
	}
}
