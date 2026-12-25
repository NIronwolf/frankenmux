// SPDX-License-Identifier: GPL-3.0-or-later

package testmedia

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"math"
	"os/exec"
	"regexp"
	"strconv"
	"testing"
)

// The darkest and the brightest level of each picture.
var lumaLevels = regexp.MustCompile(`signalstats\.Y(?:MIN|MAX)=(\d+)`)

func TestSyncPop(t *testing.T) {
	const seconds = 4
	for _, rate := range PopRates {
		fps := float64(rate[0]) / float64(rate[1])
		t.Run(strconv.FormatFloat(fps, 'g', 5, 64), func(t *testing.T) {
			path, err := SyncPop(context.Background(), rate, seconds, t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			b, err := exec.Command("ffprobe", "-v", "error", "-show_frames", "-select_streams", "v:0", "-show_streams", "-show_entries", "frame=pts_time:stream=start_time", "-of", "json", path).Output()
			if err != nil {
				t.Fatal(err)
			}
			var p struct {
				Frames []struct {
					PTS float64 `json:"pts_time,string"`
				}
			}
			if err := json.Unmarshal(b, &p); err != nil {
				t.Fatal(err)
			}
			b, err = exec.Command("ffprobe", "-v", "error", "-select_streams", "a:0", "-show_entries", "stream=start_time", "-of", "csv=p=0", path).Output()
			if err != nil {
				t.Fatal(err)
			}
			soundStart := 0.
			if err := json.Unmarshal(b, &soundStart); err != nil {
				t.Fatal(err)
			}
			levels, err := exec.Command("ffmpeg", "-v", "error", "-i", path, "-vf", "signalstats,metadata=print:file=-", "-fps_mode", "passthrough", "-f", "null", "-").Output()
			if err != nil {
				t.Fatal(err)
			}
			found := lumaLevels.FindAllSubmatch(levels, -1)
			every := int(math.Round(fps))
			if len(found) != 2*seconds*every || len(p.Frames) != seconds*every {
				t.Fatalf("%d levels and %d pictures, want %d pictures", len(found), len(p.Frames), seconds*every)
			}
			var white []float64
			for i := range p.Frames {
				want := "16"
				if i > 0 && i%every == 0 {
					want = "235"
					white = append(white, p.Frames[i].PTS)
				}
				if a, b := string(found[2*i][1]), string(found[2*i+1][1]); a != want || b != want {
					t.Fatalf("picture %d has levels %s to %s, want %s", i, a, b, want)
				}
			}
			raw, err := exec.Command("ffmpeg", "-v", "error", "-i", path, "-map", "0:a", "-f", "s16le", "-").Output()
			if err != nil {
				t.Fatal(err)
			}
			var starts, ends []int
			last := -popSampleRate
			for i := range len(raw) / 4 {
				if int16(binary.LittleEndian.Uint16(raw[4*i:])) == 0 {
					continue
				}
				if i-last > popSampleRate/10 {
					starts, ends = append(starts, i), append(ends, i)
				}
				ends[len(ends)-1], last = i, i
			}
			if len(starts) != len(white) || len(white) != seconds-1 {
				t.Fatalf("%d pops and %d white pictures", len(starts), len(white))
			}
			for i, at := range white {
				if d := float64(starts[i])/popSampleRate + soundStart - at; math.Abs(d) > .5/popSampleRate {
					t.Errorf("pop %d starts %.6f s after its picture", i+1, d)
				}
				// The last sample of the tone can be zero.
				if n := float64(ends[i] - starts[i] + 1); math.Abs(n-popSampleRate/fps) > 1.6 {
					t.Errorf("pop %d lasts %.0f samples, a picture %.1f", i+1, n, popSampleRate/fps)
				}
			}
		})
	}
}
