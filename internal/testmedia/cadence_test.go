// SPDX-License-Identifier: GPL-3.0-or-later

package testmedia

import (
	"encoding/json"
	"image"
	"math"
	"os/exec"
	"strconv"
	"testing"

	syncmap "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
)

// Decode every picture code independently of the mapping under test. No expected
// content IDs are synthesized from FPS or requested seek positions.
func cadencePictures(t *testing.T, path string, fps float64) (syncmap.Source, []int) {
	t.Helper()
	out, err := exec.Command("ffprobe", "-v", "error", "-select_streams", "v:0", "-show_frames", "-show_entries", "frame=best_effort_timestamp_time", "-of", "json", path).Output()
	if err != nil {
		t.Fatal(err)
	}
	var p struct {
		Frames []struct {
			PTS string `json:"best_effort_timestamp_time"`
		}
	}
	if err := json.Unmarshal(out, &p); err != nil {
		t.Fatal(err)
	}
	starts := make([]float64, len(p.Frames))
	for i, f := range p.Frames {
		starts[i], err = strconv.ParseFloat(f.PTS, 64)
		if err != nil {
			t.Fatal(err)
		}
	}
	raw, err := exec.Command("ffmpeg", "-v", "error", "-i", path, "-fps_mode", "passthrough", "-f", "rawvideo", "-pix_fmt", "gray", "-").Output()
	if err != nil {
		t.Fatal(err)
	}
	const size = 160 * 80
	if len(raw) != len(starts)*size {
		t.Fatal("decoded frame count differs from timestamps")
	}
	ids := make([]int, len(starts))
	for i := range ids {
		ids[i], err = DecodeFrameIndex(&image.Gray{Pix: raw[i*size : (i+1)*size], Stride: 160, Rect: image.Rect(0, 0, 160, 80)})
		if err != nil {
			t.Fatal(err)
		}
	}
	frames, err := syncmap.New(starts, starts[len(starts)-1]+1/fps)
	if err != nil {
		t.Fatal(err)
	}
	return syncmap.Source{Frames: frames, End: frames[len(frames)-1].End, FPS: fps}, ids
}

func TestCadenceContentRelation(t *testing.T) {
	ctx := mediaContext(t)
	dir := t.TempDir()
	a, err := Generate(ctx, Spec{Width: 160, Height: 80, FPSNum: 24000, FPSDen: 1001, Frames: 720}, dir)
	if err != nil {
		t.Fatal(err)
	}
	sa, ia := cadencePictures(t, a, 24000.0/1001)
	for _, retimed := range []bool{false, true} {
		name := "resampled-walltime"
		if retimed {
			name = "retimed-pictures-EXPECTED-LIMITATION"
		}
		t.Run(name, func(t *testing.T) {
			b, err := CadenceVariant(ctx, a, dir, retimed)
			if err != nil {
				t.Fatal(err)
			}
			sb, ib := cadencePictures(t, b, 25)
			if retimed {
				if len(ia) != len(ib) {
					t.Fatal("retiming changed picture count")
				}
				for n := range ia {
					if ia[n] != ib[n] {
						t.Fatalf("retiming changed picture %d", n)
					}
				}
				if err := (syncmap.FrameAlignment{FPS: sa.FPS}).Validate([2]syncmap.Source{sa, sb}); err == nil {
					t.Fatal("single cadence accepted unequal rates")
				}
			}
			// Late jump, back/forward adjacent pictures, then near EOF. Repeat with and
			// without installed packet metadata; indexing must not hide a wrong relation.
			for _, indexed := range []bool{false, true} {
				target := sb
				if !indexed {
					target.Frames = nil
				}
				mismatches := 0
				for _, n := range []int{600, 599, 600, 601, 700, 718, 719} {
					p, covered := target.Target(sa.Frames[n].Start)
					j, ok := sb.Frames.At(p)
					if !covered || !ok {
						if retimed {
							mismatches++
							continue
						}
						t.Fatal("resampled missing coverage")
					}
					expected := ia[n]
					if !retimed {
						k, valid := sa.Frames.At(sb.Frames[j].Start)
						if !valid {
							t.Fatal("resampled outside original coverage")
						}
						expected = ia[k]
					}
					if expected != ib[j] {
						mismatches++
					}
				}
				if retimed && mismatches == 0 {
					t.Fatal("expected limitation disappeared: review policy and diagnostic")
				}
				if !retimed && mismatches != 0 {
					t.Fatalf("walltime mismatch indexed=%t count=%d", indexed, mismatches)
				}
				t.Logf("retimed=%t indexed=%t late/EOF mismatches=%d", retimed, indexed, mismatches)
			}
			if retimed {
				// B clock must advance at dPTS_B/dPTS_A; a new constant anchor
				// removes the error only at that instant. Pause adds no elapsed time.
				anchor := 300
				slope := sa.FPS / sb.FPS
				for _, elapsed := range []float64{0, 1, 8} {
					ap := sa.Frames[anchor].Start + elapsed
					bp := sb.Frames[anchor].Start + elapsed*slope
					ai, aok := sa.Frames.At(ap)
					bi, bok := sb.Frames.At(bp)
					if elapsed > 0 {
						wrong, covered := sb.Frames.At(sb.Frames[anchor].Start + elapsed)
						if !covered || ia[ai] == ib[wrong] {
							t.Fatal("reanchored 1x clock did not expose playback divergence")
						}
					}
					if !aok || !bok || ia[ai] != ib[bi] {
						t.Fatalf("explicit cadence model failed elapsed=%g A=%d B=%d", elapsed, ai, bi)
					}
				}
				if math.Abs(sa.Frames[719].Start-sb.Frames[719].Start) < 1 {
					t.Fatal("fixture does not accumulate drift")
				}
				t.Log("EXPECTED LIMITATION: unit-slope seeks/playback diverge despite complete packet index; explicit two-cadence relation is model-only, not implemented")
			}
		})
	}
}

// Decode audio independently: retiming must transform the synthetic audio clock,
// rather than leave a longer original track driving EOF/playback.
func TestRetimedAudioDuration(t *testing.T) {
	ctx := mediaContext(t)
	dir := t.TempDir()
	a, err := Generate(ctx, Spec{Width: 160, Height: 80, FPSNum: 24000, FPSDen: 1001, Frames: 240, AudioTracks: 1}, dir)
	if err != nil {
		t.Fatal(err)
	}
	b, err := CadenceVariant(ctx, a, dir, true)
	if err != nil {
		t.Fatal(err)
	}
	durations := [2]float64{}
	for i, p := range []string{a, b} {
		pcm, err := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-i", p, "-map", "0:a:0", "-f", "s16le", "-ac", "1", "-ar", "48000", "-").Output()
		if err != nil {
			t.Fatal(err)
		}
		durations[i] = float64(len(pcm)) / 96000
	}
	if math.Abs(durations[1]-9.6) > .06 || math.Abs(durations[1]/durations[0]-(24000.0/1001)/25) > .006 {
		t.Fatalf("audio durations %v", durations)
	}
}
