// SPDX-License-Identifier: GPL-3.0-or-later

package merge

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
)

// shift says that what is in a file from lo to hi goes to (t-shift)/scale in the new file, but
// not before from. Times in a file count from its first time stamp.
type shift struct {
	lo, hi       float64 // They can be infinite.
	shift, scale float64
	from         float64
}

// shifts are in order and do not overlap. What is in none of them is left out.
type shifts []shift

// slack is taken off the limits, so that a packet that begins right on one is never on the
// wrong side of it by rounding. It is no whole number of ticks of any usual clock.
const slack = .00035

func (s shift) at(t float64) float64 { return max(s.from, (t-s.shift)/s.scale) }

func (s shift) has(t float64) bool { return t >= s.lo-slack && t < s.hi-slack }

// filter is the ffmpeg filter that does the same to packets, for a file whose times are multiplied
// by pace when it is read, and then have lead added. The check does not trust it.
func (ss shifts) filter(lead, pace float64) string {
	num := func(v float64) string { return strconv.FormatFloat(v, 'f', 6, 64) }
	var keep []string
	place := ""
	for i := len(ss) - 1; i >= 0; i-- {
		s := ss[i]
		in := "1"
		if !math.IsInf(s.lo, 0) {
			in += "*gte(pts*tb," + num((s.lo-slack)*pace+lead) + ")"
		}
		if !math.IsInf(s.hi, 0) {
			in += "*lt(pts*tb," + num((s.hi-slack)*pace+lead) + ")"
		}
		keep = append(keep, in)
		to := fmt.Sprintf("(PTS*TB-(%s))/%s", num(s.shift*pace+lead), strconv.FormatFloat(s.scale*pace, 'f', 12, 64))
		if !math.IsInf(s.from, 0) {
			to = fmt.Sprintf("max(%s,%s)", num(s.from), to)
		}
		to = "round((" + to + ")/TB)"
		if place == "" {
			place = to
		} else {
			place = fmt.Sprintf("if(lt(PTS*TB,%s),%s,%s)", num((s.hi-slack)*pace+lead), to, place)
		}
	}
	if len(ss) == 0 {
		return "noise=drop=1"
	}
	f := "noise=drop='not(" + strings.Join(keep, "+") + ")',setts=ts='" + place + "'"
	if s := ss[0].scale; s != 1 {
		f += ":duration='round(DURATION/" + strconv.FormatFloat(s, 'f', 12, 64) + ")'"
	}
	return f
}

// fromMap are the shifts of a sync map between two moments of the picture.
func fromMap(m timeline.TimeMap, start, end float64) (out shifts) {
	for i, seg := range m.Segments {
		from, to := math.Inf(-1), math.Inf(1)
		if i > 0 {
			from = seg.From
		}
		if i+1 < len(m.Segments) {
			// The file can run out of this stretch before the next one begins: then the picture
			// has something that the file has not.
			next := m.Segments[i+1]
			to = min(next.From, next.From+(next.Shift-seg.Shift)/m.Scale)
		}
		if from, to = max(from, start), min(to, end); from < to {
			out = append(out, shift{m.Scale*from + seg.Shift, m.Scale*to + seg.Shift, seg.Shift, m.Scale, math.Inf(-1)})
		}
	}
	return out
}

// subtitleShifts moves each line by the offset at its time. Lines in a scene that the picture
// does not have are left out. Subtitles that stay until the next packet would then stay for
// too long, so those packets all come at the moment of the cut, where only the last is seen.
func subtitleShifts(m timeline.TimeMap, length float64, stay bool) shifts {
	end := length
	if end == 0 {
		end = math.Inf(1)
	}
	out := fromMap(m, 0, end)
	if stay {
		before := math.Inf(-1)
		for i := range out {
			out[i].from = max(0, out[i].at(out[i].lo))
			out[i].lo, before = before, out[i].hi
		}
	}
	return out
}

// cuttable is the sound formats that play well when whole packets are taken out, which was tried
// (docs/merge.md).
var cuttable = []string{"ac3", "eac3", "dts", "truehd", "aac", "flac"}

// hole is how long there can be no sound in the middle of a track. mpv does not wait for
// longer ones: it plays what comes after at once, and picture and sound come apart.
const hole = .095

// soundShifts places a sound track. Where the offset changes, the new stretch begins with the
// packet nearest to that moment, and the old one ends with the last that is over by then.
// The holes that this leaves are filled with silence.
func soundShifts(ctx context.Context, f *file, s stream, m timeline.TimeMap, length float64) (shifts, []silence, string, error) {
	end := length
	if end == 0 {
		end = math.Inf(1)
	}
	// Some formats begin with a little that is only there to start the decoder. It lies before 0.
	out := fromMap(m, -s.padding(), end)
	has := f.media.Container.Duration.Or(math.Inf(1))
	if len(out) == 0 || out[0].lo >= has || out[len(out)-1].hi <= 0 {
		return nil, nil, "This version has no sound for any of the picture.", nil
	}
	if s.Codec == "truehd" || s.Codec == "mlp" { // Only some of its packets can be the first.
		if ps, err := f.packetsAround(ctx, s, out[0].lo); err != nil {
			return nil, nil, "", err
		} else if i := slices.IndexFunc(ps, func(p packet) bool { return p.first && p.at >= out[0].lo-slack }); i >= 0 {
			out[0].lo = ps[i].at
		}
	}
	if len(out) == 1 {
		return out, nil, "", nil
	}
	if !slices.Contains(cuttable, s.Codec) || strings.HasPrefix(s.Profile, "DTS-HD") || strings.HasPrefix(s.Profile, "DTS Express") {
		return nil, nil, fmt.Sprintf("Its offset changes partway through, and sound in this format (%s) cannot be cut there without encoding it again.",
			formatName(s)), nil
	}
	var holes []silence
	for i := 1; i < len(out); i++ {
		a, b := &out[i-1], &out[i]
		boundary := b.at(b.lo)
		old, err := f.packetsAround(ctx, s, a.hi)
		if err != nil {
			return nil, nil, "", err
		}
		fresh, err := f.packetsAround(ctx, s, b.lo)
		if err != nil {
			return nil, nil, "", err
		}
		first := -1
		for k, p := range fresh {
			if p.first && (first < 0 || math.Abs(b.at(p.at)-boundary) < math.Abs(b.at(fresh[first].at)-boundary)) {
				first = k
			}
		}
		if first < 0 { // The track has ended before.
			out = out[:i]
			break
		}
		b.lo = fresh[first].at
		joint, stops, limit := b.at(b.lo), math.Inf(-1), a.hi
		for k, p := range old {
			if p.at < limit && a.at(p.at+p.long) <= joint+.0015 {
				stops = a.at(p.at + p.long)
				if k+1 < len(old) {
					a.hi = max(old[k+1].at, p.at+.001)
				}
			}
		}
		if gap := joint - stops; gap > hole {
			var fill silence
			ok := false
			// AAC from .ts has the description that Matroska begins with only in its packets, too late for the pipe.
			if n := len(old) - 1; n > 0 && !math.IsInf(gap, 0) && !(s.Codec == "aac" && f.loose()) {
				if fill, ok, err = silent(ctx, s, (old[n].at-old[0].at)/float64(n)); err != nil {
					return nil, nil, "", err
				}
			}
			if ok {
				// The last one has to begin a millisecond before what comes next, or they could change places.
				fill.at, fill.packets = stops, 1+int((gap-max(.0012, fill.long-.0015))/fill.long)
			}
			if !ok || joint-fill.end() > hole {
				return nil, nil, fmt.Sprintf("This version has nothing for the picture at %s, and silence cannot be made for sound like this (%s).",
					clock(min(boundary, a.at(a.hi))), strings.TrimSpace(formatName(s)+" "+s.Layout)), nil
			}
			holes = append(holes, fill)
		}
	}
	return out, holes, "", nil
}

func formatName(s stream) string {
	if s.Profile == "" || s.Profile == "unknown" || s.Codec == "aac" {
		return strings.ToUpper(s.Codec)
	}
	return s.Profile
}

// tenth is what comes after clock's seconds, for what is shorter than one.
func tenth(t float64) string { return fmt.Sprintf(".%d", int(t*10)%10) }

// clock is a time as people write it.
func clock(t float64) string {
	s := int(max(0, t))
	return fmt.Sprintf("%d:%02d:%02d", s/3600, s/60%60, s%60)
}
