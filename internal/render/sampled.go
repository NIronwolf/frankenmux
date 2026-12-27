// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	gosync "sync"
	"time"

	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/tool"
)

// The sampled check reads packet timestamps in a few short windows instead of
// the whole file (internal/sync/grid.go does the arithmetic). At the jump
// positions it asks ffprobe for windowPictures packets, which is a few seconds
// of picture plus the run-up from the keyframe before the position, so a
// two-hour remux costs on the order of a hundred megabytes however fast the
// link is, against every byte for the full scan.

const (
	windowPictures = 96 // Packets read at each position.
	tailSeconds    = 4  // The last window starts this far before the end and reads to EOF.
	shortFile      = 40 // Seconds. A file this short is read whole in one window.
	windowJobs     = 3  // Windows read at once.
)

// sampledSource is what the sampled check learned about one file.
type sampledSource struct {
	Grid       timeline.Grid
	Advertised float64 // The container's own label: the rate it says, not the rate it has.
	HDR        bool
	Duration   float64
	Elapsed    time.Duration
	Cached     bool
}

// timingRecord is the compact form stored in the cache, one per level.
type timingRecord struct {
	Grid       timeline.Grid `json:"grid"`
	Advertised float64       `json:"advertised,omitempty"`
	HDR        bool          `json:"hdr,omitempty"`
	Duration   float64       `json:"duration,omitempty"`
}

// timingSchema is the version of timingRecord's JSON. Raise it when the meaning
// of a field changes; old records then read as absent and are measured again.
const timingSchema = 1

// Cache levels, matching internal/cache.
const (
	levelSampled = 1
	levelFull    = 2
	levelPair    = 3
)

// TimingStore is where compact timing records live between runs. A file is
// found by its fingerprint and identity, so a record is never applied to
// different bytes. The implementation is internal/cache's timing table
// (NewCacheTimings); a nil store disables caching.
type TimingStore interface {
	// Entry identifies the file. Cached values are read from, and written to,
	// the handle it returns.
	Entry(ctx context.Context, path string) (TimingEntry, error)
	// Pair is the same for the two files together, in this order.
	Pair(ctx context.Context, paths [2]string) (TimingEntry, error)
}

// TimingEntry is one file's records.
type TimingEntry interface {
	Load(level int) (payload []byte, ok bool)
	Save(level int, payload []byte) error
}

func loadRecord(e TimingEntry, level int) (timingRecord, bool) {
	if e == nil {
		return timingRecord{}, false
	}
	b, ok := e.Load(level)
	if !ok {
		return timingRecord{}, false
	}
	var r timingRecord
	if json.Unmarshal(b, &r) != nil || r.Grid.Rate <= 0 {
		return timingRecord{}, false
	}
	return r, true
}

func saveRecord(e TimingEntry, level int, r timingRecord) error {
	if e == nil {
		return nil
	}
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return e.Save(level, b)
}

// streamHeader is what ffprobe says about the video stream without reading a
// packet.
type streamHeader struct {
	Start      float64
	Duration   float64
	Advertised float64
	Declared   int // The container's own picture count, 0 if it states none.
	HDR        bool
}

// parseRational reads "24000/1001" (or "25") as a rate; "0/0" is zero.
func parseRational(s string) float64 {
	n, d, ok := strings.Cut(s, "/")
	num, err := strconv.ParseFloat(n, 64)
	if err != nil || !timeline.Finite(num) {
		return 0
	}
	if !ok {
		return num
	}
	den, err := strconv.ParseFloat(d, 64)
	if err != nil || den == 0 || !timeline.Finite(den) {
		return 0
	}
	return num / den
}

func parseSeconds(s string) float64 {
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || !timeline.Finite(v) || v < 0 {
		return 0
	}
	return v
}

// parseHeader reads ffprobe's json for -show_entries format and stream fields.
func parseHeader(b []byte) (streamHeader, error) {
	var data struct {
		Format struct {
			Start    string `json:"start_time"`
			Duration string `json:"duration"`
		} `json:"format"`
		Streams []struct {
			Avg      string            `json:"avg_frame_rate"`
			R        string            `json:"r_frame_rate"`
			NbFrames string            `json:"nb_frames"`
			Duration string            `json:"duration"`
			Transfer string            `json:"color_transfer"`
			Tags     map[string]string `json:"tags"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(b, &data); err != nil {
		return streamHeader{}, err
	}
	if len(data.Streams) == 0 {
		return streamHeader{}, fmt.Errorf("no video stream")
	}
	s := data.Streams[0]
	h := streamHeader{Start: parseSeconds(data.Format.Start), Duration: parseSeconds(data.Format.Duration)}
	if h.Duration == 0 {
		h.Duration = parseSeconds(s.Duration)
	}
	if h.Advertised = parseRational(s.Avg); h.Advertised <= 0 {
		h.Advertised = parseRational(s.R)
	}
	if n, err := strconv.Atoi(s.NbFrames); err == nil && n > 0 {
		h.Declared = n
	}
	for k, v := range s.Tags { // mkvmerge's NUMBER_OF_FRAMES, with or without a language suffix.
		if strings.HasPrefix(strings.ToUpper(k), "NUMBER_OF_FRAMES") {
			if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n > 0 {
				h.Declared = n
			}
		}
	}
	h.HDR = s.Transfer == "smpte2084" || s.Transfer == "arib-std-b67"
	return h, nil
}

// window is one place the sampled check reads.
type windowPlan struct {
	At    float64
	Count int // Packets to read; zero reads to the end of the file.
}

// planWindows places the windows: the start, then each tenth of the file (the
// 0-9 jump positions), then the end. A very short file is read whole.
func planWindows(duration float64) []windowPlan {
	switch {
	case duration <= 0:
		return []windowPlan{{0, windowPictures}}
	case duration < shortFile:
		return []windowPlan{{0, 0}}
	}
	var out []windowPlan
	for k := range 10 {
		out = append(out, windowPlan{duration * float64(k) / 10, windowPictures})
	}
	return append(out, windowPlan{math.Max(0, duration-tailSeconds), 0})
}

func (w windowPlan) interval() string {
	if w.Count > 0 {
		return fmt.Sprintf("%.3f%%+#%d", w.At, w.Count)
	}
	return fmt.Sprintf("%.3f%%", w.At)
}

// parsePTS reads ffprobe's one-time-per-line packet output, rebased by start
// (mpv rebases to the format start time), sorted and without duplicates. ffprobe 8.0 puts a
// comma after each time of a transport stream.
func parsePTS(b []byte, start float64) []float64 {
	var pts []float64
	for _, line := range strings.Split(string(b), "\n") {
		v, err := strconv.ParseFloat(strings.TrimRight(strings.TrimSpace(line), ","), 64)
		if err != nil || !timeline.Finite(v) {
			continue
		}
		pts = append(pts, v-start)
	}
	sort.Float64s(pts)
	out := pts[:0]
	for i, p := range pts {
		if i == 0 || p != pts[i-1] {
			out = append(out, p)
		}
	}
	return out
}

// ffprobeRunner runs ffprobe with args and returns stdout. Tests and the
// evidence harness replace it.
type ffprobeRunner func(ctx context.Context, args ...string) ([]byte, error)

func runFFprobe(ctx context.Context, args ...string) ([]byte, error) {
	var stderr bytes.Buffer
	cmd := tool.Command(ctx, "ffprobe", args...)
	cmd.Stderr = &stderr
	b, err := cmd.Output()
	if err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return nil, fmt.Errorf("%w: %s", err, msg)
		}
		return nil, err
	}
	return b, nil
}

func readHeader(ctx context.Context, input string, run ffprobeRunner) (streamHeader, error) {
	b, err := run(ctx, "-v", "error", "-select_streams", "v:0", "-show_entries", "format=start_time,duration:stream=avg_frame_rate,r_frame_rate,nb_frames,duration,color_transfer:stream_tags", "-of", "json", input)
	if err != nil {
		return streamHeader{}, err
	}
	return parseHeader(b)
}

// readWindow is the times of the pictures in an interval of ffprobe's, from start on.
func readWindow(ctx context.Context, input, interval string, start float64, run ffprobeRunner) ([]float64, error) {
	b, err := run(ctx, "-v", "error", "-select_streams", "v:0", "-read_intervals", interval, "-show_entries", "packet=pts_time", "-of", "csv=p=0", input)
	if err != nil {
		return nil, err
	}
	return parsePTS(b, start), nil
}

// sampledProbe measures one file by reading short windows of packet timestamps.
// input is a path or any URL ffprobe can open.
func sampledProbe(ctx context.Context, input string, run ffprobeRunner) (sampledSource, error) {
	t0 := time.Now()
	h, err := readHeader(ctx, input, run)
	if err != nil {
		return sampledSource{}, err
	}
	plans := planWindows(h.Duration)
	windows := make([]timeline.Window, len(plans))
	errs := make([]error, len(plans))
	var wg gosync.WaitGroup
	slots := make(chan struct{}, windowJobs)
	for i, p := range plans {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			pts, err := readWindow(ctx, input, p.interval(), h.Start, run)
			if err != nil {
				errs[i] = err
				return
			}
			windows[i] = timeline.Window{At: p.At, PTS: pts, Tail: p.Count == 0}
		}()
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return sampledSource{}, err
	}
	var read []timeline.Window
	for i, w := range windows {
		if errs[i] == nil && len(w.PTS) > 0 {
			read = append(read, w)
		}
	}
	if len(read) < (len(plans)+1)/2 {
		for _, e := range errs {
			if e != nil {
				return sampledSource{}, e
			}
		}
		return sampledSource{}, fmt.Errorf("sampled windows held too few packets")
	}
	g := timeline.MeasureWindows(read, h.Declared)
	if g.Rate <= 0 {
		return sampledSource{}, fmt.Errorf("too few regular pictures to measure a rate")
	}
	return sampledSource{Grid: g, Advertised: h.Advertised, HDR: h.HDR, Duration: h.Duration, Elapsed: time.Since(t0)}, nil
}
