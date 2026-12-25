// SPDX-License-Identifier: GPL-3.0-or-later

package autoalign_test

// The reference extractor (design note sections 3 and 12, T3): it turns a
// synthetic fixture into the brightness samples the renderer would measure,
// with ffmpeg and without any GL. It exists only for tests.

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"io"
	"os/exec"
	"slices"
	"strconv"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/autoalign"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/testmedia"
)

// clip is one decoded file: what the matcher gets, plus the burned-in frame ID
// of every picture, which only the test's judgement reads.
type clip struct {
	rate media.Rational
	// idRate is the rate the frame IDs count at: ID/idRate is content time.
	// It differs from rate for retimed and resampled files.
	idRate float64
	source timeline.Source
	ids    []int
	luma   [][autoalign.Blocks]float32
}

// packetIndex reads the video timeline the way the renderer does: packet times
// relative to the container's start.
func packetIndex(ctx context.Context, path string) (timeline.Timeline, error) {
	out, err := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-select_streams", "v:0", "-show_entries", "packet=pts_time,duration_time:format=start_time", "-of", "json", path).Output()
	if err != nil {
		return nil, fmt.Errorf("ffprobe: %w", err)
	}
	var data struct {
		Format struct {
			Start float64 `json:"start_time,string"`
		}
		Packets []struct {
			PTS      float64 `json:"pts_time,string"`
			Duration float64 `json:"duration_time,string"`
		}
	}
	if err = json.Unmarshal(out, &data); err != nil {
		return nil, err
	}
	var starts []float64
	end := 0.0
	for _, p := range data.Packets {
		starts = append(starts, p.PTS-data.Format.Start)
		end = max(end, p.PTS-data.Format.Start+p.Duration)
	}
	slices.Sort(starts)
	if n := len(starts); n > 1 && end <= starts[n-1] {
		end = 2*starts[n-1] - starts[n-2]
	}
	return timeline.New(starts, end)
}

// extract decodes every picture to full-range gray and averages a 16x9 grid
// over everything below the frame code band.
func extract(ctx context.Context, path string, w, h int, rate media.Rational, idRate float64) (clip, error) {
	c := clip{rate: rate, idRate: idRate}
	frames, err := packetIndex(ctx, path)
	if err != nil {
		return c, err
	}
	c.source = timeline.Source{Frames: frames, End: frames[len(frames)-1].End, FPS: rate.Float()}
	cmd := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-i", path, "-map", "0:v:0", "-fps_mode", "passthrough", "-vf", "scale=out_range=pc,format=gray", "-f", "rawvideo", "-")
	out, err := cmd.StdoutPipe()
	if err != nil {
		return c, err
	}
	if err = cmd.Start(); err != nil {
		return c, err
	}
	r := bufio.NewReaderSize(out, 1<<20)
	pix := make([]byte, w*h)
	code := testmedia.CodeHeight(h)
	for {
		if _, err = io.ReadFull(r, pix); err != nil {
			break
		}
		id, e := testmedia.DecodeFrameIndex(&image.Gray{Pix: pix, Stride: w, Rect: image.Rect(0, 0, w, h)})
		if e != nil {
			err = e
			break
		}
		var sum, count [autoalign.Blocks]int
		for y := code; y < h; y++ {
			row := (y - code) * 9 / (h - code) * 16
			for x := range w {
				k := row + x*16/w
				sum[k] += int(pix[y*w+x])
				count[k]++
			}
		}
		var luma [autoalign.Blocks]float32
		for k := range luma {
			luma[k] = float32(sum[k]) / float32(count[k])
		}
		c.ids, c.luma = append(c.ids, id), append(c.luma, luma)
	}
	if err != io.EOF {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return c, fmt.Errorf("decode: %w", err)
	}
	if err = cmd.Wait(); err != nil {
		return c, fmt.Errorf("ffmpeg: %w", err)
	}
	if len(c.ids) != len(frames) {
		return c, fmt.Errorf("decoded %s pictures, index has %s", strconv.Itoa(len(c.ids)), strconv.Itoa(len(frames)))
	}
	return c, nil
}

// cut returns pictures [from, to) as a file of their own starting at zero. It
// stands for a release that opens later without rendering a second file.
func (c clip) cut(from, to int) clip {
	to = min(to, len(c.ids))
	base := c.source.Frames[from].Start
	frames := make(timeline.Timeline, to-from)
	for i := range frames {
		f := c.source.Frames[from+i]
		frames[i] = timeline.Frame{Start: f.Start - base, End: f.End - base}
	}
	c.source.Frames, c.source.End = frames, frames[len(frames)-1].End
	c.ids, c.luma = c.ids[from:to], c.luma[from:to]
	return c
}

// side is the whole file played once.
func (c clip) side(id string) autoalign.Side {
	s := autoalign.Side{ID: id, Source: c.source, Rate: c.rate, Samples: make([]autoalign.Sample, len(c.ids))}
	for n := range s.Samples {
		s.Samples[n] = autoalign.Sample{PTS: c.source.Frames[n].Start, Gen: 1, Luma: c.luma[n]}
	}
	return s
}
