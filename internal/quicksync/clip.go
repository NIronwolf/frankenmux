// SPDX-License-Identifier: GPL-3.0-or-later

package quicksync

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"regexp"
	"runtime"
	"strconv"
	gosync "sync"
	"sync/atomic"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/tool"
)

const (
	wide, high = 64, 36 // Size the pictures are decoded to, gray.
	cols, rows = 16, 9  // Size they are compared at, black bars removed.
	black      = 24     // Darker rows and columns are bars.
)

// How much runs at once, for this machine: ffmpeg processes, and threads of each
// when it decodes on the processor.
var (
	jobs    = max(2, min(8, runtime.NumCPU()/4))
	threads = max(2, min(8, runtime.NumCPU()/2))
)

// decoders are the values of ffmpeg's -hwaccel to try, in order; one that fails for
// a file is not used again for it. The pictures are the same with all. Hardware helps
// smaller machines, and leaves more of their processor to the player; "auto" takes the
// processor when there is nothing better. Large machines keep to the processor.
// NVIDIA's decoder could also shrink the pictures (-resize), but not to the same ones.
func decoders() []string {
	if runtime.NumCPU() > 16 {
		return []string{"none"}
	}
	return []string{"cuda", "auto", "none"}
}

// file is one side of the pair.
type file struct {
	path                 string
	start, duration, fps float64
	way                  atomic.Int32 // Which of the decoders is in use.

	mu  gosync.Mutex
	lit int       // Pictures bright enough to tell black bars from the picture,
	row [high]int // and in how many of them each row and column was not black.
	col [wide]int
}

func open(ctx context.Context, path string) (*file, error) {
	s, err := media.Probe(ctx, path)
	if err != nil {
		return nil, err
	}
	if len(s.Video) == 0 {
		return nil, fmt.Errorf("no video stream")
	}
	f := &file{path: path}
	f.start, _ = s.Container.Start.Get()
	f.duration, _ = s.Container.Duration.Get()
	r, ok := s.Video[0].AvgFrameRate.Get()
	if !ok || r.Float() <= 0 {
		r, _ = s.Video[0].RealFrameRate.Get()
	}
	f.fps = timeline.SnapRate(r.Float())
	if !(f.duration > 0) || !(f.fps > 0) || !timeline.Finite(f.fps) {
		return nil, fmt.Errorf("the file does not state its length and picture rate")
	}
	return f, nil
}

// clip is a short run of decoded pictures.
type clip struct {
	at   []float64              // Start of each picture, seconds from the start of the file.
	raw  [][]byte               // wide x high gray.
	pics [][cols * rows]float64 // Compared form: zero mean, unit length. All zero when flat.
	step float64                // Length of one picture.
}

var (
	showTime = regexp.MustCompile(`(?m) pts:\s*(-?\d+) `)
	showBase = regexp.MustCompile(`config in time_base: (\d+)/(\d+)`)
)

// read decodes the pictures of f from from for length seconds.
func (f *finder) read(ctx context.Context, src *file, from, length float64) (*clip, error) {
	select {
	case f.slots <- struct{}{}:
		defer func() { <-f.slots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	from = math.Max(0, from)
	for {
		way := src.way.Load()
		c, err := f.decode(ctx, src, from, length, f.ways[way])
		if err == nil || ctx.Err() != nil || int(way) == len(f.ways)-1 {
			return c, err
		}
		f.opt.Log("decoding with %s failed: %v", f.ways[way], err)
		src.way.CompareAndSwap(way, way+1)
	}
}

func (f *finder) decode(ctx context.Context, src *file, from, length float64, hwaccel string) (*clip, error) {
	cmd := tool.Command(ctx, "ffmpeg", "-hide_banner", "-nostdin", "-nostats", "-copyts",
		"-hwaccel", hwaccel, "-threads", strconv.Itoa(threads), "-ss", strconv.FormatFloat(from, 'f', 3, 64), "-t", strconv.FormatFloat(length, 'f', 3, 64), "-i", src.path,
		"-map", "0:v:0", "-vf", fmt.Sprintf("sidedata=mode=delete,showinfo=checksum=0,scale=%d:%d:flags=area,format=gray", wide, high),
		"-fps_mode", "passthrough", "-f", "rawvideo", "-")
	var out, info bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &info
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	if f.opt.Started != nil {
		f.opt.Started(cmd.Process)
	}
	if err := cmd.Wait(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("ffmpeg: %w", err)
	}
	base := showBase.FindSubmatch(info.Bytes())
	if base == nil {
		return nil, fmt.Errorf("ffmpeg did not report picture times")
	}
	num, _ := strconv.ParseFloat(string(base[1]), 64)
	den, _ := strconv.ParseFloat(string(base[2]), 64)
	c := &clip{step: 1 / src.fps}
	pixels := out.Bytes()
	for _, m := range showTime.FindAllSubmatch(info.Bytes(), -1) {
		if len(pixels) < wide*high {
			break
		}
		p, _ := strconv.ParseFloat(string(m[1]), 64)
		c.at = append(c.at, p*num/den-src.start)
		c.raw = append(c.raw, pixels[:wide*high])
		pixels = pixels[wide*high:]
	}
	src.learn(c)
	return c, nil
}

// learn notes which rows and columns are black. A bar is black in nearly every
// picture; an opening logo that fills the frame must not hide it.
func (s *file) learn(c *clip) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range c.raw {
		var row [high]int
		var col [wide]int
		brightest := 0
		for y := range high {
			for x := range wide {
				v := int(p[y*wide+x])
				row[y] += v
				col[x] += v
			}
			brightest = max(brightest, row[y]/wide)
		}
		if brightest < 60 {
			continue
		}
		s.lit++
		for y, v := range row {
			if v >= black*wide {
				s.row[y]++
			}
		}
		for x, v := range col {
			if v >= black*high {
				s.col[x]++
			}
		}
	}
}

// box is the picture area without black bars: x0, x1, y0, y1.
func (s *file) box() (b [4]int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	edges := func(v []int) (lo, hi int) {
		for hi = len(v); lo < len(v)/3 && v[lo]*10 < s.lit; lo++ {
		}
		for ; hi > len(v)-len(v)/3 && v[hi-1]*10 < s.lit; hi-- {
		}
		return
	}
	b[0], b[1] = edges(s.col[:])
	b[2], b[3] = edges(s.row[:])
	return
}

// prepare fills pics from raw for the picture area of s.
func (c *clip) prepare(s *file) {
	b := s.box()
	c.pics = make([][cols * rows]float64, len(c.raw))
	// Area-average the box down to cols x rows.
	weights := func(lo, hi, n int) [][]float64 {
		w := make([][]float64, n)
		size := float64(hi-lo) / float64(n)
		for i := range w {
			w[i] = make([]float64, hi)
			from, to := float64(lo)+float64(i)*size, float64(lo)+float64(i+1)*size
			for k := lo; k < hi; k++ {
				w[i][k] = math.Max(0, math.Min(to, float64(k+1))-math.Max(from, float64(k))) / size
			}
		}
		return w
	}
	wx, wy := weights(b[0], b[1], cols), weights(b[2], b[3], rows)
	for n, p := range c.raw {
		var half [high][cols]float64
		for y := b[2]; y < b[3]; y++ {
			for i := range cols {
				for x := b[0]; x < b[1]; x++ {
					if w := wx[i][x]; w > 0 {
						half[y][i] += w * float64(p[y*wide+x])
					}
				}
			}
		}
		v := &c.pics[n]
		mean, size := 0., 0.
		for j := range rows {
			for i := range cols {
				for y := b[2]; y < b[3]; y++ {
					v[j*cols+i] += wy[j][y] * half[y][i]
				}
				mean += v[j*cols+i] / (cols * rows)
			}
		}
		for k := range v {
			v[k] -= mean
			size += v[k] * v[k]
		}
		if size = math.Sqrt(size); size < 12 { // About one gray level of contrast: nothing to compare.
			*v = [cols * rows]float64{}
			continue
		}
		for k := range v {
			v[k] /= size
		}
	}
}

// showing is the picture on screen at time t, or -1.
func (c *clip) showing(t float64) int {
	lo, hi := 0, len(c.at)
	for lo < hi {
		if m := (lo + hi) / 2; c.at[m] <= t {
			lo = m + 1
		} else {
			hi = m
		}
	}
	if lo == 0 || t >= c.at[lo-1]+1.5*c.step {
		return -1
	}
	return lo - 1
}
