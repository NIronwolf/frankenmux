// SPDX-License-Identifier: GPL-3.0-or-later

package merge

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
)

// Sound cannot run at another speed without encoding it, but pictures can: only their time stamps
// change. So the picture is stretched to the speed of the default sound, and all that belongs to
// it along with it. The times of the plan are those of the stretched picture.

// exactly is how near a speed has to be to that between two usual frame rates to be taken for it.
// Files give their rate rounded, some to a millionth of a second for each picture.
const exactly = 1e-5

// exact is a sync map with its speed as the ratio that was meant, such as 1001/1000. The middle of
// each stretch stays where it was measured.
func exact(m timeline.TimeMap, length float64) timeline.TimeMap {
	scale := m.Scale
	for _, a := range timeline.StandardRates {
		for _, b := range timeline.StandardRates {
			if math.Abs(a/b/m.Scale-1) < exactly { // No two of these are so near each other.
				scale = a / b
			}
		}
	}
	out := timeline.TimeMap{Scale: scale, Segments: slices.Clone(m.Segments)}
	for i := range out.Segments {
		s, end := &out.Segments[i], length
		if i+1 < len(m.Segments) {
			end = m.Segments[i+1].From
		}
		s.Shift += (m.Scale - scale) * (max(0, s.From) + end) / 2
	}
	return out
}

// sync is the map of a track for the picture as its file has it.
func (t Track) sync(length float64) (timeline.TimeMap, error) {
	if len(t.Sync.Segments) == 0 {
		return timeline.TimeMap{Scale: 1, Segments: []timeline.Segment{{}}}, nil
	}
	return exact(t.Sync, length), t.Sync.Validate()
}

// stretched is a map for a picture that takes k times as long.
func stretched(m timeline.TimeMap, k float64) timeline.TimeMap {
	out := timeline.TimeMap{Scale: m.Scale / k, Segments: slices.Clone(m.Segments)}
	if math.Abs(out.Scale-1) < 1e-9 {
		out.Scale = 1
	}
	for i := range out.Segments {
		out.Segments[i].From *= k
	}
	return out
}

// settle finds the speed of the default sound, and has the picture run at it.
func (p *Plan) settle(job Job) {
	p.pace = 1
	sound := slices.Concat(job.Sound, job.Commentary)
	if len(sound) == 0 {
		return
	}
	t := sound[max(0, slices.IndexFunc(sound, func(t Track) bool { return t.Default }))]
	m, err := t.sync(p.length)
	if err != nil || m.Scale == 1 {
		return // An error comes up again with the track.
	}
	p.pace = m.Scale
	p.length *= p.pace
	how := "slower"
	if p.pace < 1 {
		how = "faster"
	}
	text := fmt.Sprintf("The picture will run %.2g%% %s to match the sound", 100*math.Abs(1/p.pace-1), how)
	if was := p.rate(); was > 0 {
		text += fmt.Sprintf(", at %s pictures per second instead of %s", rateText(was/p.pace), rateText(was))
	}
	p.warn("%s", text)
}

// rate is how many pictures the picture's file has in a second, or 0.
func (p *Plan) rate() float64 {
	r, ok := p.files[0].media.Video[0].AvgFrameRate.Get()
	if !ok || r.Den == 0 {
		return 0
	}
	return float64(r.Num) / float64(r.Den)
}

func rateText(r float64) string {
	return strings.TrimSuffix(strings.TrimRight(strconv.FormatFloat(r, 'f', 3, 64), "0"), ".")
}

// paceOf is what ffmpeg multiplies the times of a file by when it reads it. It writes together
// what it reads at the same time, so without this a track would get far away from its pictures.
func (p *Plan) paceOf(f *file) float64 {
	if f == p.files[0] {
		return p.pace
	}
	for _, t := range p.Tracks {
		if t.file == f && len(t.shifts) > 0 {
			return 1 / t.shifts[0].scale
		}
	}
	return 1
}

// chapters is the picture's chapters for its new speed, in the form that ffmpeg reads.
func (p *Plan) chapters() string {
	var out strings.Builder
	out.WriteString(";FFMETADATA1\n")
	escape := strings.NewReplacer("\\", "\\\\", "=", "\\=", ";", "\\;", "#", "\\#", "\n", "\\\n")
	us := func(s string) int64 {
		t, _ := strconv.ParseFloat(s, 64)
		return int64(math.Round(max(0, t-p.files[0].start) * p.pace * 1e6))
	}
	for _, c := range p.files[0].raw.Chapters {
		fmt.Fprintf(&out, "[CHAPTER]\nTIMEBASE=1/1000000\nSTART=%d\nEND=%d\n", us(c.Start), us(cmp.Or(c.End, c.Start)))
		for k, v := range c.Tags {
			fmt.Fprintf(&out, "%s=%s\n", escape.Replace(k), escape.Replace(v))
		}
	}
	return out.String()
}
