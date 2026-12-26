// SPDX-License-Identifier: GPL-3.0-or-later

package merge

import (
	"cmp"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// ffmpeg goes on where it finds damage, and ends without an error where it can read no
// further. A copy of that would lack the same as the original does, and the two would match. So
// each original is watched while it is read for the check.

// damaged is why an original cannot be used: it is not whole.
type damaged struct{ file, why string }

func (d damaged) Error() string {
	return fmt.Sprintf("%s is damaged or not complete: %s", d.file, d.why)
}

// short is how much earlier than stated a file or track may end. What files state is not exact.
const short = 2.

// reading watches one original.
type reading struct {
	file    *file
	streams []stream
	ends    []float64 // Where each stream is over so far, from the start of the file.
	last    []float64 // The same by the decoding times, which only go up. -1 before the first packet.
	line    []byte    // What ffmpeg has said of a line so far.
	said    string    // The first damage that ffmpeg tells of. It writes while the packets are read,
	found   string    // so that is apart from the first in the packets.
}

func newReading(f *file, streams []stream) *reading {
	r := &reading{file: f, streams: streams, ends: make([]float64, len(streams)), last: make([]float64, len(streams))}
	for i := range r.last {
		r.last[i] = -1
	}
	return r
}

var saysLevel = regexp.MustCompile(`^\[([^\]]*)\] (?:\[[^\]]*\] )*?\[(\w+)\] (.*)`)

// Write takes what ffmpeg says.
func (r *reading) Write(p []byte) (int, error) {
	for _, c := range p {
		if c != '\n' {
			if len(r.line) < 1000 {
				r.line = append(r.line, c)
			}
			continue
		}
		if r.said == "" && r.isDamage(string(r.line)) {
			r.said = "ffmpeg says " + strconv.Quote(saysLevel.FindStringSubmatch(string(r.line))[3])
		}
		r.line = r.line[:0]
	}
	return len(p), nil
}

// isDamage tells what is wrong with the file from the many things that are only remarkable: errors
// of the part that takes the file apart, and packets that it calls corrupt.
func (r *reading) isDamage(line string) bool {
	m := saysLevel.FindStringSubmatch(line)
	if m == nil {
		return false
	}
	who, level, what := m[1], m[2], m[3]
	if what == "Referenced QT chapter track not found" {
		return false // Many whole MP4 files name a track of chapter titles that they do not have.
	}
	if strings.HasPrefix(who, "in#") || strings.HasPrefix(who, r.file.media.Container.Format.Or("?")) {
		return level == "error" || level == "fatal" || strings.Contains(strings.ToLower(what), "corrupt")
	}
	return !r.file.loose() && strings.HasPrefix(what, "Invalid NAL unit size")
}

// packet takes each packet of the file, with its own times.
func (r *reading) packet(n int, tick float64, c copied) {
	start := float64(c.dts)*tick - r.file.start
	format, kind := r.file.media.Container.Format.Or(""), r.streams[n].Type
	// Sound in MP4 has no gaps: each packet has its length and no time. And .ts says nothing of
	// a missing stretch.
	gap := start - r.last[n]
	if r.found == "" && r.last[n] >= 0 && (strings.Contains(format, "mp4") && kind == "audio" && gap > .005 || format == "mpegts" && kind == "video" && gap > .5) {
		r.found = fmt.Sprintf("something is missing at %s", clock(r.last[n]))
	}
	r.last[n] = max(r.last[n], start+float64(c.long)*tick)
	r.ends[n] = max(r.ends[n], float64(c.pts+c.long)*tick-r.file.start)
}

// whole is called once ffmpeg has ended, and returns what is wrong with the file.
func (r *reading) whole() error {
	why := func(s string) error { return damaged{filepath.Base(r.file.Path), s} }
	if first := cmp.Or(r.said, r.found); first != "" {
		return why(first)
	}
	if r.file.separate {
		return nil // Those state no length.
	}
	stated, ok := r.file.media.Container.Duration.Get()
	if !ok {
		return why("it does not say how long it is")
	}
	// Matroska's length is counted from 0, not from the first time stamp.
	offset := 0.
	if strings.Contains(r.file.media.Container.Format.Or(""), "matroska") {
		offset = max(0, r.file.start)
	}
	end := 0.
	for i, s := range r.streams {
		end = max(end, r.ends[i])
		if long := s.stated(); s.Type != "subtitle" && !s.cover() && r.ends[i]+offset < long-short {
			return why(fmt.Sprintf("its %s ends at %s and should go on to %s", map[string]string{"video": "picture", "audio": "sound"}[s.Type], clock(r.ends[i]), clock(long)))
		}
	}
	if end+offset < stated-short {
		return why(fmt.Sprintf("it ends at %s and should go on to %s", clock(end), clock(stated)))
	}
	return nil
}

// stated is how long the file says that the track is, or 0.
func (s stream) stated() float64 {
	if long, err := strconv.ParseFloat(s.Duration, 64); err == nil {
		return long
	}
	var h, m int
	var sec float64
	if n, _ := fmt.Sscanf(s.Tags["DURATION"], "%d:%d:%f", &h, &m, &sec); n == 3 {
		return float64(h*3600+m*60) + sec
	}
	return 0
}
