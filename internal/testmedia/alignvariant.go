// SPDX-License-Identifier: GPL-3.0-or-later

package testmedia

import (
	"context"
	"fmt"
	"math"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Drift is F4's timestamp fault: from picture K onward the timeline runs
// (1+D) times slow, at the input's rate FPSNum/FPSDen.
type Drift struct {
	FPSNum, FPSDen, K int
	D                 float64
}

// Time is the drifted time in seconds of picture n.
func (d Drift) Time(n int) float64 {
	t := float64(n) + float64(max(0, n-d.K))*d.D
	return t * float64(d.FPSDen) / float64(d.FPSNum)
}

// DriftVariant re-encodes input as FFV1 with the drifted, variable-rate
// timestamps, keeping every picture. Audio is dropped. Matroska rounds each
// time to 1 ms. It writes only into dir.
func DriftVariant(ctx context.Context, input, dir string, d Drift) (string, error) {
	if d.FPSNum <= 0 || d.FPSDen <= 0 || d.K < 0 || d.D <= -1 {
		return "", fmt.Errorf("invalid drift")
	}
	period := float64(d.FPSDen) / float64(d.FPSNum)
	filter := fmt.Sprintf("settb=1/1000000,setpts='(N+max(0,N-%d)*%.9f)*%.12f/TB'", d.K, d.D, period)
	output := filepath.Join(dir, fmt.Sprintf("%s-drift%dppm-from%d.mkv", baseName(input), int(math.Round(d.D*1e6)), d.K))
	args := []string{"-v", "error", "-y", "-i", input, "-map", "0:v", "-vf", filter, "-fps_mode", "passthrough", "-enc_time_base", "1:1000000", "-c:v", "ffv1", "-threads", "1", output}
	if out, err := exec.CommandContext(ctx, "ffmpeg", args...).CombinedOutput(); err != nil {
		return "", fmt.Errorf("drift fixture: %w: %s", err, out)
	}
	return output, nil
}

// OffsetRemux is F5: a stream copy whose container timestamps start at offset
// seconds instead of zero. It writes only into dir.
func OffsetRemux(ctx context.Context, input, dir string, offset float64) (string, error) {
	if offset <= 0 {
		return "", fmt.Errorf("invalid offset")
	}
	o := strconv.FormatFloat(offset, 'f', 3, 64)
	output := filepath.Join(dir, baseName(input)+"-ts"+strings.ReplaceAll(o, ".", "p")+".mkv")
	args := []string{"-v", "error", "-y", "-i", input, "-map", "0", "-c", "copy", "-output_ts_offset", o, output}
	if out, err := exec.CommandContext(ctx, "ffmpeg", args...).CombinedOutput(); err != nil {
		return "", fmt.Errorf("offset remux: %w: %s", err, out)
	}
	return output, nil
}

func baseName(path string) string {
	return strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
}

// PairSide is one rendered file of the grade-and-rate pair with its ground
// truth. Events holds the time in seconds of each hard event of Truth.
type PairSide struct {
	Path   string
	FPS    float64
	Truth  ShotTruth
	Events []float64
}

// RatePair is one B side of the main test pair and its relation to A.
type RatePair struct {
	Name  string // native25, resampled25 or retimed25
	B     PairSide
	Piece Piece // B time = Ratio*A time + Offset
}

// GradeRatePair renders the main test pair of F1: A is AlignmentList at
// 24000/1001, and every B is the same list with grade at 25 fps, generated
// natively, resampled (same wall time) or retimed (same pictures). Event times
// of the resampled side are the first 25 fps picture showing each event.
func GradeRatePair(ctx context.Context, w, h int, grade Grade, dir string) (PairSide, []RatePair, error) {
	const film = 24000.0 / 1001
	side := func(l ShotList, fps float64) (PairSide, error) {
		path, truth, err := GenerateShots(ctx, l, VariantA, dir)
		if err != nil {
			return PairSide{}, err
		}
		return newSide(path, fps, truth, func(n int) float64 { return float64(n) / fps }), nil
	}
	a, err := side(AlignmentList(w, h, 24000, 1001), film)
	if err != nil {
		return a, nil, err
	}
	native := AlignmentList(w, h, 25, 1)
	native.Grade = grade
	nb, err := side(native, 25)
	if err != nil {
		return a, nil, err
	}
	graded := AlignmentList(w, h, 24000, 1001)
	graded.Grade = grade
	source, err := side(graded, film)
	if err != nil {
		return a, nil, err
	}
	seconds := float64(a.Truth.Pictures) / film
	whole := Piece{A: [2]float64{0, seconds}, B: [2]float64{0, seconds}, Ratio: 1}
	pairs := []RatePair{{Name: "native25", B: nb, Piece: whole}}
	times, err := packetStarts(ctx, source.Path)
	if err != nil {
		return a, nil, err
	}
	if len(times) != source.Truth.Pictures {
		return a, nil, fmt.Errorf("graded source has %d packets for %d pictures", len(times), source.Truth.Pictures)
	}
	for _, retimed := range []bool{false, true} {
		path, err := CadenceVariant(ctx, source.Path, dir, retimed)
		if err != nil {
			return a, nil, err
		}
		p := RatePair{Name: "resampled25", Piece: whole}
		at := func(n int) float64 {
			// fps=round=up on the input's millisecond timestamps.
			return math.Ceil(math.Round(times[n]*1000)*25/1000-1e-9) / 25
		}
		if retimed {
			p.Name, p.Piece = "retimed25", whole.Retimed(film, 25)
			at = func(n int) float64 { return float64(n) / 25 }
		}
		p.B = newSide(path, 25, source.Truth, at)
		pairs = append(pairs, p)
	}
	return a, pairs, nil
}

// packetStarts lists the video presentation times of path in seconds.
func packetStarts(ctx context.Context, path string) ([]float64, error) {
	out, err := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-select_streams", "v", "-show_entries", "packet=pts_time", "-of", "csv=p=0", path).Output()
	if err != nil {
		return nil, fmt.Errorf("ffprobe %s: %w", filepath.Base(path), err)
	}
	var times []float64
	for _, f := range strings.Fields(string(out)) {
		v, err := strconv.ParseFloat(strings.Trim(f, ","), 64)
		if err != nil {
			return nil, err
		}
		times = append(times, v)
	}
	slices.Sort(times)
	return times, nil
}

// newSide times the hard events of truth with at. Truth's picture numbers stay
// those of the file it came from.
func newSide(path string, fps float64, truth ShotTruth, at func(int) float64) PairSide {
	s := PairSide{Path: path, FPS: fps, Truth: truth}
	for _, e := range truth.HardEvents() {
		s.Events = append(s.Events, at(e.Picture))
	}
	return s
}
