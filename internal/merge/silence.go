// SPDX-License-Identifier: GPL-3.0-or-later

package merge

import (
	"bufio"
	"bytes"
	"context"
	"crypto/md5"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/tool"
)

// Where a version has nothing for the picture, its sound gets silent packets that ffmpeg makes in the
// same form. All packets of the original stay as they are.

// silence is a stretch of a track with such packets.
type silence struct {
	at, long float64 // Of the first one in the new file, and of each.
	packets  int
	// Matroska moves a track by the time that its decoder needs to start, as its description says.
	// The silence gets the description of the original, and this is how much more it was moved.
	moved  float64
	codec  []string // The options for ffmpeg, each with the number of the stream left out.
	source string
}

func (s silence) end() float64 { return s.at + float64(s.packets)*s.long }

// encoders has for each format that can be filled how many samples a packet has. FLAC has
// one of several.
var encoders = map[string]struct {
	name    string
	samples []int
	lossy   bool
}{
	"ac3": {"ac3", []int{1536}, true}, "eac3": {"eac3", []int{1536}, true}, "dts": {"dca", []int{512}, true},
	"truehd": {"truehd", nil, false}, "aac": {"aac", []int{1024}, false},
	"flac": {"flac", []int{1024, 1152, 2048, 2304, 4096, 4608, 8192, 9216, 16384}, false},
}

// silent makes silence for a track whose packets last about long. ok is false if ffmpeg cannot make
// it in just the form of the track.
func silent(ctx context.Context, s stream, long float64) (out silence, ok bool, err error) {
	e, known := encoders[s.Codec]
	rate, _ := strconv.Atoi(s.SampleRate)
	if !known || rate <= 0 || s.Layout == "" {
		return out, false, nil
	}
	sizes := e.samples
	if s.Codec == "truehd" {
		sizes = []int{40 * max(1, rate/48000)}
	}
	i := slices.IndexFunc(sizes, func(n int) bool { return math.Abs(long*float64(rate)/float64(n)-1) < .02 })
	if i < 0 {
		return out, false, nil
	}
	out = silence{long: float64(sizes[i]) / float64(rate), packets: 8, source: fmt.Sprintf("anullsrc=r=%d:cl=%s", rate, s.Layout), codec: []string{"-c", e.name}}
	if s.BitRate != "" && e.lossy {
		out.codec = append(out.codec, "-b", s.BitRate)
	}
	if !e.lossy && s.Codec != "aac" {
		format := s.SampleFormat
		if s.Codec == "truehd" {
			format += "p"
		}
		out.codec = append(out.codec, "-sample_fmt", format, "-bits_per_raw_sample", s.Bits)
	}
	if s.Codec == "flac" {
		out.codec = append(out.codec, "-frame_size", strconv.Itoa(sizes[i]))
	}
	// Encoders quietly take the nearest thing that they can do, so look at what came out.
	made, err := output(tool.Command(ctx, ffmpegCommand, slices.Concat([]string{"-hide_banner", "-nostdin", "-v", "error"},
		out.input(), []string{"-map", "0"}, out.output(0), []string{"-strict", "-2", "-f", "matroska", "-"})...))
	if err != nil {
		return out, false, ctx.Err()
	}
	probe := tool.Command(ctx, "ffprobe", "-v", "error", "-of", "json", "-show_streams", "-i", "pipe:0")
	probe.Stdin = bytes.NewReader(made)
	text, err := output(probe)
	if err != nil {
		return out, false, ctx.Err()
	}
	var got rawProbe
	if err := json.Unmarshal(text, &got); err != nil || len(got.Streams) != 1 {
		return out, false, err
	}
	g := got.Streams[0]
	out.moved = g.padding() - s.padding()
	return out, g.Codec == s.Codec && g.Profile == s.Profile && g.SampleRate == s.SampleRate && g.Layout == s.Layout && g.SampleFormat == s.SampleFormat &&
		(e.lossy || g.Bits == s.Bits), nil
}

// input is what ffmpeg makes the silence from: a little more than is needed.
func (s silence) input() []string {
	return []string{"-f", "lavfi", "-i", s.source + ":d=" + seconds(float64(s.packets+4)*s.long+.1)}
}

// output has stream n of the output be the silence, at its place.
func (s silence) output(n int) (out []string) {
	for i := 0; i < len(s.codec); i += 2 {
		out = append(out, s.codec[i]+":"+strconv.Itoa(n), s.codec[i+1])
	}
	return append(out, "-bsf:"+strconv.Itoa(n), fmt.Sprintf("noise=drop='gte(n,%d)',setts=ts='round((%.6f+N*%.12f)/TB)'", s.packets, s.at-s.moved, s.long))
}

// hashes are the MD5 of each packet of it.
func (s silence) hashes(ctx context.Context) (out [][md5.Size]byte, err error) {
	args := slices.Concat(s.input(), []string{"-map", "0"}, s.output(0), []string{"-strict", "-2"})
	err = md5s(ctx, args, 1, nil, func(_ int, _ float64, c copied) error {
		out = append(out, c.hash)
		return nil
	})
	if err == nil && len(out) != s.packets {
		err = fmt.Errorf("ffmpeg made %d packets of silence instead of %d", len(out), s.packets)
	}
	return out, err
}

// filled is the tracks that get silence. They are put together before the new file is.
func (p *Plan) filled() (out []Planned) {
	for _, t := range p.Tracks {
		if len(t.holes) > 0 {
			out = append(out, t)
		}
	}
	return out
}

// fill writes a Matroska stream with the filled tracks at their places in the new file. ffmpeg can
// put packets of two streams only into two tracks, so it does that, and then the blocks of
// silence get the number of the track that they are for.
func (p *Plan) fill(ctx context.Context, to io.Writer) error {
	var in, out []string
	inputs, streams := 0, 0
	number := map[uint64]uint64{}
	for _, t := range p.filled() {
		in = append(in, p.input(t.file)...)
		n := strconv.Itoa(streams)
		out = append(out, "-map", fmt.Sprintf("%d:%d", inputs, t.stream.Index), "-c:"+n, "copy", "-bsf:"+n, t.shifts.filter(t.file.lead, 1),
			"-map_metadata:s:"+n, fmt.Sprintf("%d:s:%d", inputs, t.stream.Index))
		track := uint64(streams + 1)
		number[track] = track
		inputs, streams = inputs+1, streams+1
		for _, s := range t.holes {
			in = append(in, s.input()...)
			out = append(append(out, "-map", strconv.Itoa(inputs)), s.output(streams)...)
			number[uint64(streams+1)] = track
			inputs, streams = inputs+1, streams+1
		}
	}
	args := slices.Concat([]string{"-copyts"}, in, out, []string{"-copyinkf", "-copypriorss", "1", "-map_chapters", "-1"},
		[]string{"-strict", "-2", "-default_mode", "passthrough", "-avoid_negative_ts", "disabled", "-write_crc32", "0", "-f", "matroska", "-"})
	return piped(ctx, args, nil, nil, func(r io.Reader) error { return renumber(r, to, number) })
}

// The parts of Matroska that renumber looks into or changes.
const (
	idSegment, idTracks, idTrack, idNumber = 0x18538067, 0x1654AE6B, 0xAE, 0xD7
	idCluster, idGroup, idBlock, idSimple  = 0x1F43B675, 0xA0, 0xA1, 0xA3
	idVoid                                 = 0xEC
)

// renumber copies a Matroska stream and gives the blocks of each track the number that the map has
// for it. The descriptions of tracks that then have no blocks are blanked out.
func renumber(r io.Reader, w io.Writer, number map[uint64]uint64) error {
	in, out := bufio.NewReaderSize(r, 1<<20), bufio.NewWriterSize(w, 1<<20)
	odd := errors.New("ffmpeg wrote a file that cannot be read")
	for {
		id, head, err := vint(in, true)
		if err == io.EOF {
			return out.Flush()
		} else if err != nil {
			return err
		}
		size, more, err := vint(in, false)
		if err != nil {
			return errors.Join(odd, err)
		}
		head = append(head, more...)
		switch id {
		case idSegment, idTracks, idCluster, idGroup: // What is in them comes next.
			out.Write(head)
			continue
		case idTrack, idBlock, idSimple:
			if size > 1<<28 {
				return odd
			}
			body := make([]byte, size)
			if _, err := io.ReadFull(in, body); err != nil {
				return errors.Join(odd, err)
			}
			if id == idTrack {
				n, ok := trackNumber(body)
				if !ok {
					return odd
				}
				if number[n] != n {
					head[0] = idVoid
				}
			} else {
				if size == 0 || body[0]&0x80 == 0 || number[uint64(body[0]&0x7f)] == 0 {
					return odd
				}
				body[0] = 0x80 | byte(number[uint64(body[0]&0x7f)])
			}
			out.Write(head)
			_, err = out.Write(body)
		default:
			out.Write(head)
			_, err = io.CopyN(out, in, int64(size))
		}
		if err != nil {
			return err
		}
	}
}

// trackNumber finds the number in the description of a track.
func trackNumber(b []byte) (uint64, bool) {
	in := bufio.NewReader(bytes.NewReader(b))
	for {
		id, _, err := vint(in, true)
		if err != nil {
			return 0, false
		}
		size, _, err := vint(in, false)
		if err != nil || size > uint64(len(b)) {
			return 0, false
		}
		body := make([]byte, size)
		if _, err := io.ReadFull(in, body); err != nil {
			return 0, false
		}
		if id == idNumber && size <= 8 {
			return binary.BigEndian.Uint64(append(make([]byte, 8-size), body...)), true
		}
	}
}

// vint reads a number of Matroska's. The first byte says how long it is; an ID keeps that mark.
func vint(in *bufio.Reader, id bool) (v uint64, raw []byte, err error) {
	first, err := in.ReadByte()
	if err != nil {
		return 0, nil, err
	}
	n, mark := 1, byte(0x80)
	for ; mark != 0 && first&mark == 0; mark >>= 1 {
		n++
	}
	if mark == 0 {
		return 0, nil, errors.New("not a Matroska file")
	}
	raw = make([]byte, n)
	raw[0] = first
	if _, err := io.ReadFull(in, raw[1:]); err != nil {
		return 0, nil, err
	}
	v = uint64(first)
	if !id {
		v &^= uint64(mark)
	}
	for _, b := range raw[1:] {
		v = v<<8 | uint64(b)
	}
	return v, raw, nil
}
