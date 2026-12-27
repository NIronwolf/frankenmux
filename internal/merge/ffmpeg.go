// SPDX-License-Identifier: GPL-3.0-or-later

package merge

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os/exec"
	"strconv"
	"strings"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/tool"
)

// Tests replace this.
var ffmpegCommand = "ffmpeg"

// rawProbe is what package media does not tell: numbers and flags as ffmpeg wants them back.
type rawProbe struct {
	Streams  []stream
	Chapters []struct {
		Start string `json:"start_time"`
		End   string `json:"end_time"`
		Tags  map[string]string
	}
}

type stream struct {
	Index        int
	Type         string `json:"codec_type"`
	Codec        string `json:"codec_name"`
	Profile      string
	Padding      int    `json:"initial_padding"` // In samples.
	SampleRate   string `json:"sample_rate"`
	SampleFormat string `json:"sample_fmt"`
	Bits         string `json:"bits_per_raw_sample"`
	BitRate      string `json:"bit_rate"`
	Layout       string `json:"channel_layout"`
	Start        string `json:"start_time"`
	Duration     string
	Disposition  map[string]int
	Tags         map[string]string
	Content      string `json:"extradata_hash"` // Of an attachment, or the header of a track.

	start float64
}

func (s stream) cover() bool { return s.Disposition["attached_pic"] == 1 }

// padding is how long the part is that only starts the decoder, in seconds.
func (s stream) padding() float64 {
	rate, _ := strconv.ParseFloat(s.SampleRate, 64)
	if rate <= 0 {
		return 0
	}
	return float64(s.Padding) / rate
}

// rate is the bits per second that the file states, or 0.
func (s stream) rate(m media.Source) float64 {
	for _, a := range m.Audio {
		if a.Index == s.Index {
			return float64(a.BitRate.Value)
		}
	}
	return 0
}

// nth is a file's stream of a type, as package media counts them.
func (r rawProbe) nth(kind string, n int) (stream, bool) {
	for _, s := range r.Streams {
		if s.Type != kind || s.cover() {
			continue
		}
		if n--; n < 0 {
			return s, true
		}
	}
	return stream{}, false
}

func ffprobe(ctx context.Context, path string, into any, args ...string) error {
	args = append([]string{"-v", "error", "-of", "json"}, args...)
	out, err := output(tool.Command(ctx, "ffprobe", append(args, "-i", "file:"+path)...))
	if err != nil {
		return err
	}
	return json.Unmarshal(out, into)
}

func output(cmd *exec.Cmd) ([]byte, error) {
	var out bytes.Buffer
	cmd.Stdout = &out
	err := run(cmd)
	return out.Bytes(), err
}

// run runs a program and has the end of its complaints in the error.
func run(cmd *exec.Cmd) error {
	var said tail
	cmd.Stderr = &said
	return said.explain(cmd.Run())
}

// tail keeps the end of what a program writes.
type tail struct{ b []byte }

func (t *tail) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if len(t.b) > 8192 {
		t.b = append([]byte(nil), t.b[len(t.b)-4096:]...)
	}
	return len(p), nil
}

func (t *tail) explain(err error) error {
	if err == nil || len(t.b) == 0 {
		return err
	}
	lines := strings.Split(strings.TrimSpace(strings.ToValidUTF8(string(t.b), "?")), "\n")
	return fmt.Errorf("%w: %s", err, strings.Join(lines[max(0, len(lines)-3):], " / "))
}

func probe(ctx context.Context, path string) (r rawProbe, err error) {
	err = ffprobe(ctx, path, &r, "-show_streams", "-show_chapters", "-show_data_hash", "md5")
	for i := range r.Streams {
		r.Streams[i].start, _ = strconv.ParseFloat(r.Streams[i].Start, 64)
	}
	return r, err
}

// packet is one from the file, by its place in time.
type packet struct {
	at, long float64
	first    bool // Decoding can begin with it.
}

type rawPackets struct {
	Packets []struct {
		At    string `json:"pts_time"`
		Long  string `json:"duration_time"`
		Size  string
		Flags string
	}
}

// packetsAround lists the packets of a stream from about a second before a moment to one after it.
func (f *file) packetsAround(ctx context.Context, s stream, at float64) ([]packet, error) {
	from := max(0, at-1) + f.start
	var raw rawPackets
	err := ffprobe(ctx, f.Path, &raw, "-select_streams", strconv.Itoa(s.Index), "-show_entries", "packet=pts_time,duration_time,flags",
		"-read_intervals", fmt.Sprintf("%.3f%%%.3f", from, max(from, at+f.start)+1))
	if err != nil {
		return nil, err
	}
	var out []packet
	for _, r := range raw.Packets {
		t, err := strconv.ParseFloat(r.At, 64)
		if err != nil {
			return nil, fmt.Errorf("The sound at %s has no time stamp", clock(at))
		}
		p := packet{at: t - f.start}
		p.long, _ = strconv.ParseFloat(r.Long, 64)
		// Two can have the same time in a file that only counts milliseconds. The first of them would
		// come along then.
		p.first = strings.Contains(r.Flags, "K") && (len(out) == 0 || p.at-out[len(out)-1].at > slack)
		if n := len(out); n > 0 && out[n-1].long == 0 {
			out[n-1].long = p.at - out[n-1].at
		}
		out = append(out, p)
	}
	return out, nil
}

// sampledRate measures the bits per second of a stream in three places.
func sampledRate(ctx context.Context, f *file, s stream) float64 {
	const long = 5.
	length := f.media.Container.Duration.Or(0)
	bytes, seconds := 0., 0.
	for _, part := range []float64{.2, .5, .8} {
		from := f.start + part*max(0, length-long)
		var raw rawPackets
		if ffprobe(ctx, f.Path, &raw, "-select_streams", strconv.Itoa(s.Index), "-show_entries", "packet=size", "-read_intervals", fmt.Sprintf("%.3f%%%.3f", from, from+long)) != nil {
			continue
		}
		for _, p := range raw.Packets {
			n, _ := strconv.ParseFloat(p.Size, 64)
			bytes += n
		}
		seconds += math.Min(long, max(length, .1))
	}
	if seconds == 0 {
		return 0
	}
	return bytes * 8 / seconds
}

// lines runs ffmpeg and hands over what it writes, line by line. An error from each ends it. heard
// gets what it says besides, down to warnings, each with its level, and it reads in; both can be nil.
func lines(ctx context.Context, args []string, in io.Reader, heard io.Writer, each func(string) error) error {
	return piped(ctx, args, in, heard, func(r io.Reader) error {
		in := bufio.NewScanner(r)
		in.Buffer(nil, 1<<20)
		for in.Scan() {
			if err := each(in.Text()); err != nil {
				return err
			}
		}
		return in.Err()
	})
}

// piped runs ffmpeg and hands over what it writes.
func piped(ctx context.Context, args []string, in io.Reader, heard io.Writer, read func(io.Reader) error) error {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	var said tail
	level, to := "error", io.Writer(&said)
	if heard != nil {
		level, to = "level+warning", io.MultiWriter(&said, heard)
	}
	cmd := tool.Command(ctx, ffmpegCommand, append([]string{"-hide_banner", "-nostdin", "-v", level}, args...)...)
	cmd.Stdin, cmd.Stderr = in, to
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return errors.New("ffmpeg was not found")
		}
		return err
	}
	if err := read(out); err != nil {
		stop()
		cmd.Wait()
		return err
	}
	return said.explain(cmd.Wait())
}

// decoding runs ffmpeg to decode something, and returns how many pictures there were and what it
// complained about.
func decoding(ctx context.Context, args []string) (pictures int, said string, err error) {
	cmd := tool.Command(ctx, ffmpegCommand, append([]string{"-hide_banner", "-nostdin", "-v", "error"}, args...)...)
	var out bytes.Buffer
	var complaints tail
	cmd.Stdout, cmd.Stderr = &out, &complaints
	if err := cmd.Run(); err != nil {
		return 0, "", complaints.explain(err)
	}
	for line := range strings.Lines(out.String()) {
		if n, ok := strings.CutPrefix(strings.TrimSpace(line), "frame="); ok {
			pictures, _ = strconv.Atoi(strings.TrimSpace(n))
		}
	}
	// What reading the file has to say is not about decoding: after a jump to the middle of a
	// file with TrueHD it always finds packets that nothing can begin with. Nor is what the output
	// says of times: it counts pictures by the frame rate, and two can round to the same one.
	var decoders []string
	for line := range strings.Lines(string(complaints.b)) {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "[in#") && !strings.HasPrefix(line, "[matroska") && !strings.HasPrefix(line, "[null") {
			decoders = append(decoders, line)
		}
	}
	return pictures, strings.Join(decoders, "\n"), nil
}
