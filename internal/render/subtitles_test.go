// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/subfiles"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/titles"
)

// srt is a subtitle file with a line of text in each of these seconds.
func srt(text string, seconds ...int) []byte {
	var b bytes.Buffer
	for i, s := range seconds {
		fmt.Fprintf(&b, "%d\n00:%02d:%02d,000 --> 00:%02d:%02d,900\n%s %d\n\n", i+1, s/60, s%60, s/60, s%60, text, s)
	}
	return b.Bytes()
}

func upTo(n int) (out []int) {
	for i := range n {
		out = append(out, i)
	}
	return
}

// pgs is a Blu-ray subtitle file for pictures of 320x180: a white block of 160x20 in the
// lower part, for nine tenths of each of these seconds.
func pgs(seconds ...int) []byte {
	var out bytes.Buffer
	be := func(v ...any) []byte {
		var b bytes.Buffer
		for _, x := range v {
			binary.Write(&b, binary.BigEndian, x)
		}
		return b.Bytes()
	}
	const x, y, w, h = uint16(80), uint16(130), uint16(160), uint16(20)
	segment := func(at int, kind byte, data []byte) {
		out.WriteString("PG")
		out.Write(be(uint32(at), uint32(0), kind, uint16(len(data))))
		out.Write(data)
	}
	window := be(byte(1), byte(0), x, y, w, h)
	var rle []byte
	for range h {
		rle = append(rle, 0, 0xc0, byte(w), 1, 0, 0)
	}
	size := len(rle) + 4
	for i, s := range seconds {
		from, to := s*90000, s*90000+81000
		segment(from, 0x16, be(uint16(320), uint16(180), byte(0x10), uint16(2*i), byte(0x80), byte(0), byte(0), byte(1), uint16(0), byte(0), byte(0), x, y))
		segment(from, 0x17, window)
		segment(from, 0x14, []byte{0, 0, 1, 235, 128, 128, 255})
		segment(from, 0x15, append(be(uint16(0), byte(0), byte(0xc0), byte(size>>16), uint16(size), w, h), rle...))
		segment(from, 0x80, nil)
		segment(to, 0x16, be(uint16(320), uint16(180), byte(0x10), uint16(2*i+1), byte(0), byte(0), byte(0), byte(0)))
		segment(to, 0x17, window)
		segment(to, 0x80, nil)
	}
	return out.Bytes()
}

func TestSubtitleBoard(t *testing.T) {
	a0, a1, b0 := trackID{0, 0}, trackID{0, 1}, trackID{1, 0}
	b := newSubtitleBoard()
	b.step(1)
	b.start(0)
	if b.now != noTrack {
		t.Fatal("a track without any")
	}
	b.add([]soundTrack{{id: b0}})
	b.add([]soundTrack{{id: a0}, {id: a1}})
	if b.now != noTrack {
		t.Fatal("one is shown that nobody chose")
	}
	var walk []trackID
	for range 4 {
		b.step(1)
		walk = append(walk, b.now)
	}
	if want := []trackID{a0, a1, b0, noTrack}; !slices.Equal(walk, want) {
		t.Fatalf("Down goes %v, want %v", walk, want)
	}
	if b.step(-1); b.now != b0 {
		t.Fatalf("Up from none: %v", b.now)
	}
	b.choose(b.last)
	if b.now != noTrack {
		t.Fatalf("flipped to %v, want none", b.now)
	}
	if b.choose(b.last); b.now != b0 {
		t.Fatalf("and back to %v", b.now)
	}
	b.keep(a1)
	if b.defaultTrack() != noTrack {
		t.Error("a kept one is the default, though nobody said so")
	}
	b.makeFirst(b0)
	if b.defaultTrack() != b0 || !slices.Contains(b.kept, b0) {
		t.Errorf("default %v, kept %v", b.defaultTrack(), b.kept)
	}
	if b.makeFirst(b0); b.defaultTrack() != noTrack || !slices.Contains(b.kept, b0) {
		t.Errorf("taken back: default %v, kept %v", b.defaultTrack(), b.kept)
	}
}

// Kept subtitles come back, those of separate files by the path, whatever else is found first.
func TestKeepSubtitles(t *testing.T) {
	dir := t.TempDir()
	first, second := filepath.Join(dir, "film.de.srt"), filepath.Join(dir, "film.en.forced.srt")
	for _, p := range []string{first, second} {
		if err := os.WriteFile(p, srt("x", 1), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	video := filepath.Join(dir, "film.mkv")
	sounds, b := newSoundBoard(), newSubtitleBoard()
	b.add([]soundTrack{{id: trackID{0, 0}}, {id: trackID{0, 1}}})
	b.add(b.separate(0, subfiles.Beside(video)))
	if len(b.tracks) != 4 || b.tracks[3].sub.file != second || !b.tracks[3].sub.forced || b.tracks[3].name != "English" {
		t.Fatalf("%+v", b.tracks)
	}
	b.keep(b.tracks[1].id)
	b.nudge[b.tracks[1].id] = 40
	b.makeFirst(b.tracks[3].id)
	k := keepOf(0, -1, &sounds, &b)
	if want := (titles.Keep{Subtitles: []titles.Subtitle{{Index: 1, Nudge: 40}, {File: second, Default: true}}}); !reflect.DeepEqual(k, want) {
		t.Fatalf("%+v, want %+v", k, want)
	}
	again := newSubtitleBoard() // Before the files are read, and with the video elsewhere.
	again.restoreSubtitles(0, k, keptFiles("/elsewhere/film.mkv", k))
	if got := keepOf(0, -1, &sounds, &again); !reflect.DeepEqual(got, k) {
		t.Errorf("%+v, want %+v", got, k)
	}
	again.add(again.separate(0, subfiles.Beside(video)))
	if len(again.tracks) != 2 || !slices.Contains(again.kept, again.tracks[1].id) || again.tracks[1].sub.file != second {
		t.Errorf("%+v, kept %v", again.tracks, again.kept)
	}
	// Another program renames the video and its subtitles.
	renamed := filepath.Join(dir, "The Film (2001).en.forced.srt")
	if err := os.Rename(second, renamed); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "The Film (2001).srt"), srt("x", 1), 0o600); err != nil {
		t.Fatal(err)
	}
	newVideo := filepath.Join(dir, "The Film (2001).mkv")
	followed := followFiles(newVideo, titles.Keep{Subtitles: slices.Clone(k.Subtitles)})
	if followed.Subtitles[1].File != renamed || !followed.Subtitles[1].Default || followed.Subtitles[0] != k.Subtitles[0] {
		t.Errorf("after the renaming: %+v", followed)
	}
	if err := os.Remove(renamed); err != nil {
		t.Fatal(err)
	}
	if f := followFiles(newVideo, titles.Keep{Subtitles: slices.Clone(k.Subtitles)}); f.Subtitles[1].File != second {
		t.Errorf("another file was taken for one that is gone: %+v", f)
	}
	gone := newSubtitleBoard()
	if name := gone.restoreSubtitles(0, k, keptFiles(video, k)); name != filepath.Base(second) {
		t.Errorf("gone: %q", name)
	}
	if got := keepOf(0, -1, &sounds, &gone); len(got.Subtitles) != 1 || got.Subtitles[0].File != "" {
		t.Errorf("a file that is gone is still kept: %+v", got)
	}
}

func TestSubtitleTracks(t *testing.T) {
	is := media.Fact[bool]{Value: true}
	stream := func(codec, language, title string) (s media.SubtitleStream) {
		s.Codec, s.Language, s.Title = media.Some(codec), media.Some(language), media.Some(title)
		return s
	}
	forced, sdh := stream("hdmv_pgs_subtitle", "fre", ""), stream("subrip", "eng", "For all")
	forced.Forced, sdh.HearingImpaired = is, is
	got := subtitleTracks(3, media.Source{Subtitles: []media.SubtitleStream{
		forced, sdh, stream("mov_text", "und", ""), stream("dvd_subtitle", "ger", ""), stream("ass", "jpn", ""), stream("arib_caption", "jpn", ""),
	}})
	for i, want := range []struct{ name, tags string }{
		{"French", "PGS|Picture|Forced"}, {"English - For all", "SRT|Text|SDH"}, {"Language not given", "MP4 text|Text"},
		{"German", "VobSub|Picture"}, {"Japanese", "ASS|Text"}, {"Japanese", "ARIB_CAPTION"},
	} {
		var tags []string
		for _, tag := range got[i].sub.tags() {
			tags = append(tags, tag.text)
		}
		if s := strings.Join(tags, "|"); got[i].id != (trackID{3, i}) || got[i].name != want.name || s != want.tags || (got[i].broken != "") != (i == 5) {
			t.Errorf("%d: %+v with %s, want %+v", i, got[i], s, want)
		}
	}
}

func TestCommentary(t *testing.T) {
	a0, a1, b0, b1 := trackID{0, 0}, trackID{0, 1}, trackID{1, 0}, trackID{1, 1}
	b, none := newSoundBoard(), newSubtitleBoard()
	b.add([]soundTrack{{id: a0, commentary: true}, {id: a1}})
	b.add([]soundTrack{{id: b0}, {id: b1}})
	order := func() (out []trackID) {
		for _, x := range b.tracks {
			out = append(out, x.id)
		}
		return
	}
	if got := order(); !slices.Equal(got, []trackID{a1, a0, b0, b1}) {
		t.Fatalf("order %v", got)
	}
	b.start(0)
	if b.now != a1 {
		t.Errorf("starts with %v", b.now)
	}
	b.keep(a0)
	b.keep(b1)
	if b.defaultTrack() != b1 {
		t.Errorf("default %v, want the first one that is no commentary", b.defaultTrack())
	}
	if b.makeFirst(a0); b.defaultTrack() != b1 {
		t.Error("a commentary is the default")
	}
	b.makeFirst(b1)
	b.changeCommentary(b1)
	b.changeCommentary(a0)
	if got := order(); !slices.Equal(got, []trackID{a0, a1, b0, b1}) || b.now != a1 || b.defaultTrack() != a0 {
		t.Errorf("changed: order %v, now %v, default %v", got, b.now, b.defaultTrack())
	}
	rows := b.soundRows(func(soundTrack) string { return "" })
	if r := rows[3]; !r.first || !r.commentary || !r.kept || r.isFirst {
		t.Errorf("%+v", r)
	}
	// What the person said is saved, for tracks that are not kept too.
	b.keep(a0)
	keeps := []titles.Keep{keepOf(0, -1, &b, &none), keepOf(1, -1, &b, &none)}
	if want := []titles.Keep{{Commentary: map[int]bool{0: false}}, {Sounds: []titles.Sound{{Index: 1}}, Commentary: map[int]bool{1: true}}}; !reflect.DeepEqual(keeps, want) {
		t.Fatalf("%+v", keeps)
	}
	again := newSoundBoard()
	again.restore(0, keeps[0])
	again.restore(1, keeps[1])
	again.add([]soundTrack{{id: a0, commentary: true}, {id: a1}, {id: b0}, {id: b1}})
	if b = again; !slices.Equal(order(), []trackID{a0, a1, b0, b1}) || !reflect.DeepEqual(keepOf(1, -1, &b, &none), keeps[1]) {
		t.Errorf("restored: %v", order())
	}
	b.changeCommentary(b1) // As the file says again: nothing to remember.
	if k := keepOf(1, -1, &b, &none); k.Commentary != nil {
		t.Errorf("%+v", k)
	}
}

func TestClipSpan(t *testing.T) {
	from, to, c := clipSpan(100)
	if from != 85 || to != 130 || !c.covers(100) || !c.covers(95) || c.covers(88) || c.covers(131) {
		t.Errorf("%v to %v: %+v", from, to, c)
	}
	if from, _, c = clipSpan(4); from != 0 || !c.covers(0) || !c.covers(-1) {
		t.Errorf("%v: %+v", from, c)
	}
}

// ffmpeg takes a stretch out of a video, and stops there also where a track has nothing for
// long.
func TestReadClip(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("needs ffmpeg")
	}
	dir := t.TempDir()
	in := func(name string, b []byte) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	run := func(args ...string) {
		t.Helper()
		if b, err := exec.Command("ffmpeg", append([]string{"-v", "error", "-y"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, b)
		}
	}
	lines, few, blocks := in("lines.srt", srt("line", upTo(300)...)), in("few.srt", srt("few", 2)), in("blocks.sup", pgs(3, 105, 200))
	video, mp4 := filepath.Join(dir, "video.mkv"), filepath.Join(dir, "video.mp4")
	picture := []string{"-f", "lavfi", "-i", "testsrc2=s=320x180:r=24:d=300"}
	run(append(picture, "-i", lines, "-i", few, "-i", blocks, "-map", "0", "-map", "1", "-map", "2", "-map", "3", "-c:v", "libx264", "-preset", "ultrafast", "-g", "48", "-c:s", "srt", "-c:s:2", "copy", video)...)
	run("-i", video, "-map", "0:v", "-map", "0:s:0", "-c:v", "copy", "-c:s", "mov_text", mp4)
	texts := func(path string, track int) (out []string) {
		b, err := exec.Command("ffmpeg", "-v", "error", "-copyts", "-i", path, "-map", fmt.Sprintf("0:s:%d", track), "-f", "srt", "-").Output()
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(l, "line") || strings.HasPrefix(l, "few") || strings.Contains(l, "-->") {
				out = append(out, strings.TrimSpace(l))
			}
		}
		return
	}
	for _, c := range []struct {
		name, video string
		how         []string
		from, to    float64
		ended, some bool
	}{
		{"all tracks", video, []string{"copy", "copy", "copy"}, 85, 130, false, true},
		{"without one", video, []string{"", "copy", "copy"}, 85, 130, false, true},
		{"nothing there", video, []string{"", "copy", ""}, 85, 130, false, false},
		{"to the end", video, []string{"copy", "copy", "copy"}, 285, 330, true, true},
		{"mp4", mp4, []string{"srt"}, 85, 130, false, true},
	} {
		out := filepath.Join(dir, c.name+".mks")
		ended, some, err := readClip(context.Background(), c.video, c.how, c.from, c.to, out)
		if err != nil || ended != c.ended || some != c.some {
			t.Errorf("%s: ended %t, some %t, %v", c.name, ended, some, err)
			continue
		}
		if c.how[0] != "" {
			at := int(c.from) + 5
			got := texts(out, 0)
			i := slices.Index(got, fmt.Sprintf("line %d", at))
			if want := fmt.Sprintf("00:%02d:%02d,000 --> ", at/60, at%60); i < 1 || !strings.HasPrefix(got[i-1], want) {
				t.Errorf("%s: line %d is not at its time: %v", c.name, at, got)
			}
		}
	}
	if _, _, err := readClip(context.Background(), filepath.Join(dir, "gone.mkv"), []string{"copy"}, 0, 30, filepath.Join(dir, "x.mks")); err == nil {
		t.Error("no error for a file that is not there")
	}
}
