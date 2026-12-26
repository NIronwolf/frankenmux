// SPDX-License-Identifier: GPL-3.0-or-later

package merge

import (
	"bufio"
	"cmp"
	"context"
	"crypto/md5"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
)

// tolerance is how far a packet may be from its planned time. Matroska counts milliseconds,
// and the times are rounded to them up to three times on the way.
const tolerance = .002

// check compares a built file with the originals and the plan (docs/merge.md). It reads all
// of them whole. The error says what is wrong.
func (p *Plan) check(ctx context.Context, path string, progress func(float64)) error {
	if err := p.checkLayout(ctx, path); err != nil {
		return err
	}
	end, err := p.checkPackets(ctx, path, progress)
	if err != nil {
		return err
	}
	return p.checkDecoding(ctx, path, end)
}

// where names a track for the person.
func (t Planned) where() string { return fmt.Sprintf("The %s from %s", t.Kind, filepath.Base(t.in())) }

// checkLayout checks everything about the file but the content of its tracks.
func (p *Plan) checkLayout(ctx context.Context, path string) error {
	got, err := probe(ctx, path)
	if err != nil {
		return fmt.Errorf("It cannot be read: %w", err)
	}
	fonts, covers := p.attachments()
	if len(got.Streams) != len(p.Tracks)+len(fonts)+len(covers) {
		return fmt.Errorf("It has %d tracks and attachments instead of %d", len(got.Streams), len(p.Tracks)+len(fonts)+len(covers))
	}
	for i, t := range p.Tracks {
		if err := t.checkHeader(got.Streams[i]); err != nil {
			return err
		}
	}
	for i, a := range fonts {
		if s := got.Streams[len(p.Tracks)+i]; s.Type != "attachment" || a.Content == "" || s.Content != a.Content || s.Tags["filename"] != a.Tags["filename"] {
			return fmt.Errorf("The attachment %s is not the same", a.Tags["filename"])
		}
	}
	for i, c := range covers {
		if s := got.Streams[len(p.Tracks)+len(fonts)+i]; !s.cover() || s.Codec != c.Codec {
			return errors.New("The cover is not there")
		}
	}
	if err := p.checkChapters(got); err != nil {
		return err
	}
	now, err := media.Probe(ctx, path)
	if err != nil {
		return fmt.Errorf("It cannot be read: %w", err)
	}
	if was, r := p.rate(), now.Video[0].AvgFrameRate.Or(media.Rational{Den: 1}); p.pace != 1 && was > 0 && math.Abs(float64(r.Num)/float64(r.Den)*p.pace/was-1) > 1e-5 {
		return errors.New("It does not say the right number of pictures per second")
	}
	return samePicture(p.files[0].media.Video[0], now.Video[0])
}

func (t Planned) checkHeader(s stream) error {
	if s.Type != t.stream.Type || s.Codec != t.stream.Codec {
		return fmt.Errorf("%s is %s now instead of %s", t.where(), s.Codec, t.stream.Codec)
	}
	// The styles of ASS and the colors of VobSub are not in the packets but in a header. DVB has the
	// numbers of its pages there, which each container has in a form of its own.
	if t.Kind == Subtitles && s.Codec != "dvb_subtitle" && s.Content != t.stream.Content {
		return fmt.Errorf("%s has lost its styles or colors", t.where())
	}
	want := map[string]bool{}
	for f, on := range t.stream.Disposition {
		want[f] = on == 1
	}
	want["default"] = t.Default
	want["comment"] = want["comment"] || t.Kind == Commentary
	want["forced"] = want["forced"] || t.said.Forced
	want["hearing_impaired"] = want["hearing_impaired"] || t.said.SDH
	// Those that Matroska has.
	for _, f := range []string{"default", "comment", "forced", "hearing_impaired", "visual_impaired", "original"} {
		if on := s.Disposition[f] == 1; on != want[f] {
			return fmt.Errorf("%s has the wrong flag for %q", t.where(), f)
		}
	}
	tags := map[string]string{"language": t.stream.Tags["language"], "title": t.stream.Tags["title"]}
	for _, tag := range t.tags() {
		tags[tag[0]] = tag[1]
	}
	for name, v := range tags {
		if now := s.Tags[name]; now != v && !(name == "language" && undetermined(now) && undetermined(v)) {
			return fmt.Errorf("%s has %q as its %s instead of %q", t.where(), now, name, v)
		}
	}
	return nil
}

func undetermined(language string) bool { return language == "" || language == "und" }

func (p *Plan) checkChapters(got rawProbe) error {
	want := p.files[0].raw.Chapters
	if len(got.Chapters) != len(want) {
		return fmt.Errorf("It has %d chapters instead of %d", len(got.Chapters), len(want))
	}
	for i, c := range want {
		now := got.Chapters[i]
		moved := func(from, to string) bool {
			a, _ := strconv.ParseFloat(from, 64)
			b, _ := strconv.ParseFloat(to, 64)
			return math.Abs(max(0, a-p.files[0].start)*p.pace-b) > tolerance
		}
		if moved(c.Start, now.Start) || moved(cmp.Or(c.End, c.Start), now.End) || c.Tags["title"] != now.Tags["title"] {
			return fmt.Errorf("Chapter %d is not the same", i+1)
		}
	}
	return nil
}

// samePicture compares what the two files say about the picture: its form, colors and HDR data.
func samePicture(a, b media.VideoStream) error {
	near := func(a, b float64) bool { return math.Abs(a-b) <= 1e-3*max(math.Abs(a), 1e-3) }
	lum := func(c media.Color) media.Luminance { return c.Mastering.Value.Luminance.Or(media.Luminance{}) }
	prim := func(c media.Color) [8]float64 {
		p := c.Mastering.Value.Primaries.Or(media.DisplayPrimaries{})
		return [8]float64{p.Red.X, p.Red.Y, p.Green.X, p.Green.Y, p.Blue.X, p.Blue.Y, p.White.X, p.White.Y}
	}
	x, y := a.Color, b.Color
	same := near(lum(x).Min, lum(y).Min) && near(lum(x).Max, lum(y).Max)
	for i, v := range prim(x) {
		same = same && near(v, prim(y)[i])
	}
	switch {
	case a.Width != b.Width || a.Height != b.Height || a.SampleAspect.Or(media.Rational{Num: 1, Den: 1}) != b.SampleAspect.Or(media.Rational{Num: 1, Den: 1}):
		return errors.New("The picture has another size or form")
	case a.Profile != b.Profile || a.PixelFormat != b.PixelFormat:
		return errors.New("The picture has another format")
	case x.Range.Value != y.Range.Value || x.Matrix.Value != y.Matrix.Value || x.Primaries.Value != y.Primaries.Value || x.Transfer.Value != y.Transfer.Value:
		return errors.New("The picture has lost what says how its colors are meant")
	case !same || x.ContentLight.Value != y.ContentLight.Value || x.DolbyVision.Value != y.DolbyVision.Value || x.HDR10Plus.Value != y.HDR10Plus.Value:
		return errors.New("The picture has lost some of its HDR data")
	}
	return nil
}

// copied is a packet as it was read from a file.
type copied struct {
	dts, pts, long int64
	hash           [md5.Size]byte
}

// frames reads streams of a file whole, and hands over each packet with the number of its
// stream in the list and the length of a tick.
func frames(ctx context.Context, path string, streams []stream, annexB bool, heard io.Writer, each func(n int, tick float64, c copied) error) error {
	args := []string{"-copyts", "-i", "file:" + path}
	for _, s := range streams {
		args = append(args, "-map", "0:"+strconv.Itoa(s.Index))
	}
	args = append(args, "-c", "copy", "-copyinkf", "-copypriorss", "1")
	for i, s := range streams {
		// Both change nothing where the packets are in Matroska's form already.
		switch {
		case s.Codec == "hdmv_pgs_subtitle":
			args = append(args, "-bsf:"+strconv.Itoa(i), "pgs_frame_merge")
		case s.Codec == "aac" && annexB:
			args = append(args, "-bsf:"+strconv.Itoa(i), "aac_adtstoasc")
		}
	}
	return md5s(ctx, args, len(streams), heard, each)
}

// md5s has ffmpeg give the MD5 of each packet that it makes of some arguments.
func md5s(ctx context.Context, args []string, streams int, heard io.Writer, each func(n int, tick float64, c copied) error) error {
	ticks := make([]float64, streams)
	return lines(ctx, append(args, "-f", "framemd5", "-"), nil, heard, func(line string) error {
		if tb, ok := strings.CutPrefix(line, "#tb "); ok {
			var n int
			var num, den float64
			if _, err := fmt.Sscanf(tb, "%d: %f/%f", &n, &num, &den); err != nil || n >= len(ticks) {
				return fmt.Errorf("ffmpeg wrote %q", line)
			}
			ticks[n] = num / den
		}
		if strings.HasPrefix(line, "#") || line == "" {
			return nil
		}
		f := strings.SplitN(line, ",", 7) // Stream, dts, pts, duration, size, hash, and maybe more.
		if len(f) < 6 {
			return fmt.Errorf("ffmpeg wrote %q", line)
		}
		var c copied
		n, e1 := strconv.Atoi(strings.TrimSpace(f[0]))
		var e2, e3, e5 error
		c.dts, e5 = strconv.ParseInt(strings.TrimSpace(f[1]), 10, 64)
		c.pts, e2 = strconv.ParseInt(strings.TrimSpace(f[2]), 10, 64)
		c.long, e3 = strconv.ParseInt(strings.TrimSpace(f[3]), 10, 64)
		hash, e4 := hex.DecodeString(strings.TrimSpace(f[5]))
		if errors.Join(e1, e2, e3, e4, e5) != nil || len(hash) != md5.Size || n >= len(ticks) {
			return fmt.Errorf("ffmpeg wrote %q", line)
		}
		copy(c.hash[:], hash)
		return each(n, ticks[n], c)
	})
}

// loose reports whether a file has its streams in the form for broadcasting: pictures with start codes
// (Annex B) and AAC with a header on every packet (ADTS). Matroska has another form for both.
func (f *file) loose() bool {
	format := f.media.Container.Format.Or("")
	return !strings.Contains(format, "matroska") && !strings.Contains(format, "mp4")
}

// expected is the packets of one stream of an original, as they should be in the new file. TrueHD
// has four million in an hour, so they are kept in blocks, each forgotten when it was compared.
type expected struct {
	t      Planned
	pace   float64 // Of its file.
	tick   float64
	filled []filled // The silence that was put in and is not compared yet.
	blocks [][]copied
	next   int // In the first block.
}

// filled is a packet of silence.
type filled struct {
	at   float64
	hash [md5.Size]byte
}

func (e *expected) add(c copied) {
	const most = 1 << 14
	if n := len(e.blocks); n == 0 || len(e.blocks[n-1]) == most {
		e.blocks = append(e.blocks, make([]copied, 0, most))
	}
	last := &e.blocks[len(e.blocks)-1]
	*last = append(*last, c)
}

// peek is the next packet, if there is one.
func (e *expected) peek() (c copied, ok bool) {
	if len(e.blocks) == 0 {
		return c, false
	}
	return e.blocks[0][e.next], true
}

// take is the same, and goes on to the one after it.
func (e *expected) take() (c copied, ok bool) {
	if c, ok = e.peek(); !ok {
		return c, false
	}
	if e.next++; e.next == len(e.blocks[0]) {
		e.blocks[0] = nil
		e.blocks, e.next = e.blocks[1:], 0
	}
	return c, true
}

// checkPackets compares every packet with the original: what is in it, and when it is. It returns
// when the last picture begins.
func (p *Plan) checkPackets(ctx context.Context, path string, progress func(float64)) (end float64, err error) {
	total, before := float64(p.Size), 0.
	for _, f := range p.inputs() {
		total += float64(f.Size)
	}
	at := func(size, t, length float64) {
		if length > 0 {
			progress(min(1, (before+size*min(1, max(0, t/length)))/total))
		}
	}
	want := make([]expected, len(p.Tracks))
	fonts, covers := p.attachments()
	for _, f := range p.inputs() {
		var streams []stream
		var tracks [][]int // Which of the plan's each stream is for.
		add := func(s stream, n int) {
			if i := slices.IndexFunc(streams, func(o stream) bool { return o.Index == s.Index }); i >= 0 {
				tracks[i] = append(tracks[i], n)
				return
			}
			streams, tracks = append(streams, s), append(tracks, []int{n})
		}
		for i, t := range p.Tracks {
			if t.file == f {
				want[i].t, want[i].pace = t, p.paceOf(f)
				for _, s := range t.holes {
					hashes, err := s.hashes(ctx)
					if err != nil {
						return 0, fmt.Errorf("The silence cannot be compared: %w", err)
					}
					for k, h := range hashes {
						want[i].filled = append(want[i].filled, filled{s.at + float64(k)*s.long, h})
					}
				}
				add(t.stream, i)
			}
		}
		for _, c := range covers {
			if c.file == f {
				add(c.stream, len(want))
				want = append(want, expected{pace: 1, t: Planned{Track: Track{File: f.Path}, Kind: Picture, file: f, stream: c.stream}})
			}
		}
		// The others are only read to see how far the file goes.
		for _, s := range f.raw.Streams {
			if slices.Contains([]string{"video", "audio", "subtitle"}, s.Type) && s.Codec != "" && !s.cover() &&
				!slices.ContainsFunc(streams, func(o stream) bool { return o.Index == s.Index }) {
				streams, tracks = append(streams, s), append(tracks, nil)
			}
		}
		read := newReading(f, streams)
		// The times as they are in ffmpeg after the offset that the plan gives it.
		offset := math.Round(p.offset(f)*1e6) / 1e6
		err := frames(ctx, f.Path, streams, f.loose(), read, func(n int, tick float64, c copied) error {
			read.packet(n, tick, c)
			c.pts += int64(math.Round(offset / tick))
			t := float64(c.pts) * tick
			for _, i := range tracks[n] {
				e := &want[i]
				e.tick = tick
				if _, ok := e.when(c); ok {
					e.add(c)
				}
			}
			at(float64(f.Size), t, f.media.Container.Duration.Or(0))
			return nil
		})
		if err != nil {
			return 0, fmt.Errorf("%s cannot be read whole: %w", filepath.Base(f.Path), err)
		}
		if err := read.whole(); err != nil {
			return 0, err
		}
		before += float64(f.Size)
	}

	var streams []stream
	for i, e := range want {
		s := e.t.stream
		if s.Index = i; i >= len(p.Tracks) {
			s.Index += len(fonts)
		}
		streams = append(streams, s)
	}
	units := p.files[0].loose() && slices.Contains([]string{"h264", "hevc"}, p.Tracks[0].stream.Codec)
	err = frames(ctx, path, streams, false, nil, func(n int, tick float64, c copied) error {
		at(float64(p.Size), float64(c.pts)*tick, p.length)
		if n == 0 {
			end = max(end, float64(c.pts)*tick)
		}
		return want[n].compare(tick, c, units && n == 0)
	})
	if err != nil {
		return 0, err
	}
	for _, e := range want {
		if c, more := e.take(); more {
			t, _ := e.when(c)
			return 0, fmt.Errorf("%s ends at %s, too early", e.t.where(), clock(t))
		}
		if len(e.filled) > 0 {
			return 0, fmt.Errorf("%s has too little silence at %s", e.t.where(), clock(e.filled[0].at))
		}
	}
	if units {
		err = p.checkUnits(ctx, path)
	}
	return end, err
}

// when is where a packet of an original belongs in the new file, if it does.
func (e *expected) when(c copied) (float64, bool) {
	lead := e.t.file.lead / e.pace
	t := float64(c.pts)*e.tick - lead
	if e.t.Kind == Picture {
		return t * e.pace, true
	}
	// At another speed ffmpeg cuts the times to whole ticks before the plan's limits are looked at.
	seen := t
	if e.pace != 1 {
		seen = math.Trunc(float64(c.pts)*e.pace)*e.tick/e.pace - lead
	}
	for _, s := range e.t.shifts {
		if s.has(seen) {
			return s.at(t), true
		}
	}
	return 0, false
}

// compare checks the next packet of the new file.
func (e *expected) compare(tick float64, got copied, timeOnly bool) error {
	now := float64(got.pts) * tick
	if len(e.filled) > 0 {
		next, more := e.peek()
		if at, _ := e.when(next); !more || at > e.filled[0].at {
			f := e.filled[0]
			e.filled = e.filled[1:]
			if f.hash != got.hash || math.Abs(now-f.at) > tolerance {
				return fmt.Errorf("%s does not have the silence that it should have at %s", e.t.where(), clock(f.at))
			}
			return nil
		}
	}
	c, ok := e.take()
	if !ok {
		return fmt.Errorf("%s has more at %s than its original", e.t.where(), clock(now))
	}
	at, _ := e.when(c)
	if !timeOnly && c.hash != got.hash {
		return fmt.Errorf("%s is not the same as in the original at %s", e.t.where(), clock(at))
	}
	if e.t.stream.cover() {
		return nil
	}
	if math.Abs(now-at) > tolerance {
		return fmt.Errorf("%s is %.0f ms off at %s", e.t.where(), (now-at)*1000, clock(at))
	}
	if e.t.Kind == Subtitles && c.long > 0 {
		if long := float64(c.long) * e.tick / e.t.shifts[0].scale; math.Abs(float64(got.long)*tick-long) > tolerance {
			return fmt.Errorf("%s stays for the wrong time at %s", e.t.where(), clock(at))
		}
	}
	return nil
}

// checkUnits compares a picture from a broadcast form (.ts) with its copy. Matroska has a length
// before each unit of it instead of a start code, so the hashes of whole packets differ. The units are the same.
func (p *Plan) checkUnits(ctx context.Context, path string) error {
	read := func(path string, index int, split func(io.Reader, func([]byte) error) error, each func([md5.Size]byte) error) error {
		return piped(ctx, []string{"-i", "file:" + path, "-map", "0:" + strconv.Itoa(index), "-c", "copy", "-copyinkf", "-copypriorss", "1", "-f", "data", "-"}, nil, nil, func(r io.Reader) error {
			return split(bufio.NewReaderSize(r, 1<<20), func(unit []byte) error {
				return each(md5.Sum(trimZeros(unit)))
			})
		})
	}
	var want [][md5.Size]byte
	err := read(p.files[0].Path, p.Tracks[0].stream.Index, startCodes, func(h [md5.Size]byte) error {
		want = append(want, h)
		return nil
	})
	if err != nil {
		return fmt.Errorf("%s cannot be read whole: %w", filepath.Base(p.files[0].Path), err)
	}
	n := 0
	err = read(path, 0, lengths, func(h [md5.Size]byte) error {
		if n >= len(want) || h != want[n] {
			return errors.New("The picture is not the same as in the original")
		}
		n++
		return nil
	})
	if err == nil && (n != len(want) || n == 0) {
		err = errors.New("The picture ends too early")
	}
	return err
}

// trimZeros takes off zeros at the end, which belong to no unit.
func trimZeros(b []byte) []byte {
	for len(b) > 0 && b[len(b)-1] == 0 {
		b = b[:len(b)-1]
	}
	return b
}

// startCodes splits at 00 00 01.
func startCodes(r io.Reader, each func([]byte) error) error {
	in := bufio.NewReader(r)
	var unit []byte
	begun, zeros := false, 0
	for {
		c, err := in.ReadByte()
		if err == io.EOF {
			if begun && len(unit) > 0 {
				return each(unit)
			}
			return nil
		}
		if err != nil {
			return err
		}
		if c == 1 && zeros >= 2 {
			if begun {
				if err := each(unit[:len(unit)-2]); err != nil {
					return err
				}
			}
			unit, begun, zeros = unit[:0], true, 0
			continue
		}
		if c == 0 {
			zeros++
		} else {
			zeros = 0
		}
		if begun {
			unit = append(unit, c)
		}
	}
}

// lengths splits where each unit has its length in four bytes before it.
func lengths(r io.Reader, each func([]byte) error) error {
	var unit []byte
	for {
		var head [4]byte
		if _, err := io.ReadFull(r, head[:]); err == io.EOF {
			return nil
		} else if err != nil {
			return err
		}
		n := int(binary.BigEndian.Uint32(head[:]))
		if n > 256<<20 {
			return errors.New("The picture is not the same as in the original")
		}
		unit = slices.Grow(unit[:0], n)[:n]
		if _, err := io.ReadFull(r, unit); err != nil {
			return err
		}
		if err := each(unit); err != nil {
			return err
		}
	}
}

// decoded is how much is decoded in each place, in seconds.
const decoded = 3.

// checkDecoding decodes the start, the middle and the end of the picture, and where sound was cut.
func (p *Plan) checkDecoding(ctx context.Context, path string, end float64) error {
	places := []float64{0}
	if end > decoded {
		places = append(places, end/2, end-decoded)
	}
	sounds := p.Tracks[1:]
	if i := slices.IndexFunc(sounds, func(t Planned) bool { return t.Kind == Subtitles }); i >= 0 {
		sounds = sounds[:i]
	}
	for _, t := range sounds {
		for _, s := range t.shifts[1:] {
			places = append(places, s.at(s.lo)-1)
		}
		for _, s := range t.holes {
			places = append(places, s.at-1)
		}
	}
	for _, at := range places {
		pictures, said, err := decode(ctx, path, at, 0, len(sounds)+1)
		if err != nil {
			return fmt.Errorf("It cannot be played at %s: %w", clock(at), err)
		}
		if pictures == 0 {
			return fmt.Errorf("It has no picture at %s", clock(at))
		}
		if said == "" {
			continue
		}
		// A decoder also complains where it starts in the middle of something, or at the end of a
		// file. That is only wrong if it does not say the same of the original.
		for i, t := range p.Tracks[:len(sounds)+1] {
			_, said, err := decode(ctx, path, at, i, 1)
			if err == nil && said == "" {
				continue
			}
			var usual []string
			places := []float64{t.file.media.Container.Duration.Or(0) - decoded}
			if from, ok := t.original(at, p.pace); ok {
				places = append(places, from)
			}
			for _, from := range places {
				_, before, _ := decode(ctx, t.File, from, t.stream.Index, 1)
				usual = append(usual, complaints(before)...)
			}
			if err != nil || slices.ContainsFunc(complaints(said), func(c string) bool { return !slices.Contains(usual, c) }) {
				return fmt.Errorf("%s does not decode at %s: %s", t.where(), clock(at), said)
			}
		}
	}
	return nil
}

var changing = regexp.MustCompile(`^\[[^\]]*\] |0x[0-9a-f]+|[0-9]+`)

// complaints is what decoders said, without the numbers in it.
func complaints(said string) (out []string) {
	for line := range strings.Lines(said) {
		if line = strings.TrimSpace(changing.ReplaceAllString(line, "")); line != "" && !strings.HasPrefix(line, "Last message repeated") {
			out = append(out, line)
		}
	}
	return out
}

// original is the time in the track's file for a moment of the new one.
func (t Planned) original(at, pace float64) (float64, bool) {
	if t.Kind == Picture {
		return at / pace, true
	}
	for _, s := range t.shifts {
		if from := at*s.scale + s.shift; from >= s.lo && from < s.hi {
			return from, true
		}
	}
	return 0, false
}

// decode decodes some seconds of n streams from the first on, and returns how many pictures there
// were and what the decoders complained about.
func decode(ctx context.Context, path string, at float64, first, n int) (pictures int, said string, err error) {
	args := []string{"-ss", seconds(at), "-t", seconds(decoded), "-i", "file:" + path}
	for i := range n {
		args = append(args, "-map", "0:"+strconv.Itoa(first+i))
	}
	return decoding(ctx, append(args, "-nostats", "-progress", "pipe:1", "-f", "null", "-"))
}
