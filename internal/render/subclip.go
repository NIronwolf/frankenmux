// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	gosync "sync"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/tool"
)

// Getting the subtitles out of a video (issue 158). mpv could open the video a second time
// for them, as it does for sound. But without a picture or sound beside them it reads on
// until it has the next line, and stops the film for that long: in a large file with few
// lines, such as forced subtitles, for minutes. So ffmpeg copies all subtitle tracks of the
// video around the moment that is shown into a small file, and mpv opens that. More is read as
// the film goes on. Separate files are small. mpv opens those with text as they are. Those
// with pictures are copied as a whole, since mpv shows nothing of them after a jump.

const (
	clipBefore = 15. // Seconds of film before the moment, for a line that is already up,
	clipAfter  = 30. // and after it.
	clipMore   = 12. // So long before its end the next one is read.
	clipSlack  = 5.  // So far back in it, a line that is up could be missing.
)

// clipOf is what a clip is made from: the video of a release, or a separate file.
type clipOf struct {
	release int
	file    string // The separate file, "" for the video.
}

// subClip is one of these files.
type subClip struct {
	clipOf
	from, to float64 // What it covers, in the time of its video.
	path     string  // "" if there are no subtitles in it.
	err      error
}

func (c subClip) covers(at float64) bool { return at >= c.from && at <= c.to }

// clipSpan is what a clip for the moment at is read from and to, and what it covers.
func clipSpan(at float64) (from, to float64, c subClip) {
	from, to = math.Max(0, at-clipBefore), math.Max(0, at)+clipAfter
	if c = (subClip{from: from + clipSlack, to: to}); from == 0 {
		c.from = math.Inf(-1)
	}
	return
}

// subClips has the latest clip of each video and separate file, and reads one at a time.
type subClips struct {
	ctx  context.Context
	jobs *gosync.WaitGroup
	dir  string // Made with the first one.
	n    int
	have map[clipOf]subClip

	reading subClip // Its release is -1 while there is none.
	stop    context.CancelFunc
	out     chan subClip
}

func newSubClips(ctx context.Context, jobs *gosync.WaitGroup) *subClips {
	return &subClips{ctx: ctx, jobs: jobs, have: map[clipOf]subClip{}, reading: subClip{clipOf: clipOf{release: -1}}, stop: func() {}}
}

// at is the clip for a moment, and whether there is one yet. If not, or if it soon ends, the
// next one is read. how is what to do with each track of the video, "" to leave it out.
func (s *subClips) at(of clipOf, video string, how []string, at float64) (c subClip, ok bool) {
	select {
	case r := <-s.out:
		s.reading.release = -1
		s.have[r.clipOf] = r
	default:
	}
	c, ok = s.have[of]
	if ok && c.err != nil {
		return c, true
	}
	ok = ok && c.covers(at)
	if ok && at < c.to-clipMore || s.reading.clipOf == of && s.reading.covers(at) {
		return c, ok
	}
	s.end()
	if s.dir == "" {
		dir, err := os.MkdirTemp("", "frankenmux-subtitles-")
		if err != nil {
			return subClip{clipOf: of, err: err}, true
		}
		s.dir = dir
	}
	from, to, next := clipSpan(at)
	if of.file != "" {
		next.from, next.to = math.Inf(-1), math.Inf(1)
	}
	s.n++
	next.clipOf, next.path = of, filepath.Join(s.dir, fmt.Sprintf("%d.mks", s.n))
	s.reading, s.out = next, make(chan subClip, 1)
	var ctx context.Context
	ctx, s.stop = context.WithCancel(s.ctx)
	out := s.out
	s.jobs.Go(func() {
		var ended, some bool
		var err error
		if of.file != "" {
			ended, some, err = copySubtitles(ctx, of.file, next.path)
		} else {
			ended, some, err = readClip(ctx, video, how, from, to, next.path)
		}
		if next.err = err; !some {
			next.path = ""
		}
		if ended {
			next.to = math.Inf(1)
		}
		out <- next
	})
	return c, ok
}

// end stops the reading.
func (s *subClips) end() {
	s.stop()
	s.reading.release, s.out = -1, nil
}

// letGo ends what reads the file of a release. One that could not be read is tried again.
func (s *subClips) letGo(release int) {
	if s.reading.release == release {
		s.end()
	}
	if of := (clipOf{release: release}); s.have[of].err != nil {
		delete(s.have, of)
	}
}

// used reports whether path is a clip that is still the latest one, or no clip.
func (s *subClips) used(path string) bool {
	if s.dir == "" || filepath.Dir(path) != s.dir {
		return true
	}
	for _, c := range s.have {
		if c.path == path {
			return true
		}
	}
	return false
}

// remove is for the end, when nothing has the files open any more.
func (s *subClips) remove() {
	if s.dir != "" {
		os.RemoveAll(s.dir)
	}
}

// clipArgs has ffmpeg copy the tracks, and print the time of each picture that it passes:
// a stretch without subtitles would otherwise have no end.
func clipArgs(video string, how []string, from float64, attachments bool, out string) []string {
	args := []string{"-v", "error", "-stats_period", "0.05", "-copyts", "-start_at_zero",
		"-ss", strconv.FormatFloat(from, 'f', 3, 64), "-i", "file:" + video}
	var codecs []string
	for i, h := range how {
		if h != "" {
			args = append(args, "-map", fmt.Sprintf("0:s:%d", i))
			codecs = append(codecs, fmt.Sprintf("-c:s:%d", len(codecs)/2), h)
		}
	}
	if attachments { // The fonts of ASS.
		args = append(args, "-map", "0:t?", "-c:t", "copy")
	}
	args = append(append(args, codecs...), "-map_chapters", "-1", "-f", "matroska", "-y", "file:"+out)
	return append(args, "-map", "0:V:0", "-c", "copy", "-flush_packets", "1", "-f", "framecrc", "pipe:1")
}

// readClip copies the subtitle tracks of a video from one moment to another. ended is that
// the video has no more after that, some that there is any subtitle in it.
func readClip(ctx context.Context, video string, how []string, from, to float64, out string) (ended, some bool, err error) {
	for _, attachments := range []bool{true, false} { // Some cannot be copied.
		if ended, err = runClip(ctx, clipArgs(video, how, from, attachments, out), to); err == nil || ctx.Err() != nil {
			break
		}
	}
	if err != nil {
		os.Remove(out)
		return false, false, err
	}
	some, err = hasPackets(out)
	if !some {
		os.Remove(out)
	}
	return ended, some, err
}

// hasPackets looks into a Matroska file. It has all packets in clusters, and one without any
// cannot be opened.
func hasPackets(path string) (bool, error) {
	b, err := os.ReadFile(path)
	return bytes.Contains(b, []byte{0x1f, 0x43, 0xb6, 0x75}), err
}

// copySubtitles copies all tracks of a separate file.
func copySubtitles(ctx context.Context, file, out string) (ended, some bool, err error) {
	b, err := tool.Command(ctx, "ffmpeg", "-v", "error", "-nostdin", "-copyts", "-i", "file:"+file,
		"-map", "0:s", "-c", "copy", "-f", "matroska", "-y", "file:"+out).CombinedOutput()
	if err != nil {
		os.Remove(out)
		return false, false, fmt.Errorf("%w: %s", err, bytes.TrimSpace(b))
	}
	some, err = hasPackets(out)
	return true, some, err
}

func runClip(ctx context.Context, args []string, to float64) (ended bool, err error) {
	cmd := tool.Command(ctx, "ffmpeg", args...)
	var said bytes.Buffer
	cmd.Stderr = &said
	in, err := cmd.StdinPipe()
	if err != nil {
		return false, err
	}
	times, err := cmd.StdoutPipe()
	if err != nil {
		return false, err
	}
	if err = cmd.Start(); err != nil {
		return false, err
	}
	ended = true
	base := 0.
	for lines := bufio.NewScanner(times); lines.Scan(); {
		line := lines.Text()
		if tb, ok := strings.CutPrefix(line, "#tb 0:"); ok {
			num, den, _ := strings.Cut(strings.TrimSpace(tb), "/")
			n, _ := strconv.ParseFloat(num, 64)
			d, _ := strconv.ParseFloat(den, 64)
			if n > 0 && d > 0 {
				base = n / d
			}
			continue
		}
		fields := strings.Split(line, ",")
		if strings.HasPrefix(line, "#") || len(fields) < 2 || !ended {
			continue
		}
		if n, e := strconv.ParseFloat(strings.TrimSpace(fields[1]), 64); e == nil && n*base >= to {
			ended = false
			io.WriteString(in, "q") // It finishes the file and ends.
		}
	}
	err = cmd.Wait()
	in.Close()
	if err != nil {
		return false, fmt.Errorf("%w: %s", err, strings.TrimSpace(said.String()))
	}
	return ended, nil
}
