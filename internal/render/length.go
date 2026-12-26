// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"time"

	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
)

// The running time of the picture track to the picture (issue 159). The container's duration
// is that of its longest track, which often is a sound track. So the first and the last
// packets of the picture are read, which costs a few seconds of the file at its two ends.

// levelLength is the cache level of a pictureLength, after those in sampled.go.
const levelLength = 4

// lengthTime is how long reading it may take. A file without an index would else be read
// as a whole.
const lengthTime = 30 * time.Second

// pictureLength is how long the picture track is.
type pictureLength struct {
	Seconds  float64 `json:"seconds"`
	Rate     float64 `json:"rate,omitempty"`     // Pictures per second; 0 if that varies.
	Pictures int     `json:"pictures,omitempty"` // 0 if they were not counted.
}

// clock is the running time with hours, and the pictures after its last full second: 0 to
// 23 at 23.976 a second. They are "" where the rate varies.
func (l pictureLength) clock() (seconds, pictures string) {
	if l.Rate <= 0 {
		return clock(l.Seconds, max(l.Seconds, 3600)), ""
	}
	n := math.Round(l.Seconds * l.Rate)
	whole := math.Floor(n/l.Rate + 1e-6)
	return clock(whole, max(whole, 3600)), fmt.Sprintf(":%02d", int(n-whole*l.Rate+1e-6))
}

// lengthOf works it out from the times of the first and the last pictures.
func lengthOf(h streamHeader, head, tail []float64) (l pictureLength, err error) {
	if len(head) == 0 || len(tail) == 0 {
		return l, fmt.Errorf("no pictures at an end of the file")
	}
	g := [2]timeline.Grid{timeline.MeasureWindows([]timeline.Window{{PTS: head}}, 0), timeline.MeasureWindows([]timeline.Window{{At: 1, PTS: tail, Tail: true}}, 0)}
	if g[1].Rate <= 0 {
		return l, fmt.Errorf("too few pictures at the end of the file")
	}
	l.Seconds = tail[len(tail)-1] + 1/g[1].Rate - head[0]
	l.Pictures = h.Declared
	near := func(rate float64) bool {
		for _, w := range g {
			if !w.Constant || math.Abs(w.Rate/rate-1) > timeline.RateWarn {
				return false
			}
		}
		return true
	}
	for _, rate := range append([]float64{h.Advertised}, timeline.StandardRates...) {
		if rate <= 0 || !near(rate) || l.Rate > 0 && math.Abs(g[1].Rate-rate) >= math.Abs(g[1].Rate-l.Rate) {
			continue
		}
		l.Rate = rate
	}
	if l.Rate == 0 {
		return l, nil
	}
	l.Seconds = tail[len(tail)-1] - head[0] + 1/l.Rate
	n := l.Seconds * l.Rate
	if h.Declared > 0 { // A few can be missing in the middle; many mean another rate there.
		if math.Abs(n/float64(h.Declared)-1) > .01 {
			l.Rate = 0
		}
	} else if math.Abs(n-math.Round(n)) > timeline.PictureTolerance {
		l.Rate = 0
	} else {
		l.Pictures = int(math.Round(n))
	}
	return l, nil
}

// readLength reads it from the file, or from the cache if it was read before.
func readLength(ctx context.Context, path string, store TimingStore, run ffprobeRunner) (l pictureLength, err error) {
	ctx, done := context.WithTimeout(ctx, lengthTime)
	defer done()
	var e TimingEntry
	if store != nil {
		if e, err = store.Entry(ctx, path); err != nil {
			e = nil
		} else if b, ok := e.Load(levelLength); ok && json.Unmarshal(b, &l) == nil && l.Seconds > 0 {
			return l, nil
		}
	}
	h, err := readHeader(ctx, path, run)
	if err != nil {
		return l, err
	}
	var ends [2][]float64
	last := windowPlan{At: h.Start + max(0, h.Duration-tailSeconds)}
	for i, interval := range []string{fmt.Sprintf("%%+#%d", windowPictures), last.interval()} {
		if ends[i], err = readWindow(ctx, path, interval, 0, run); err != nil {
			return l, err
		}
	}
	if l, err = lengthOf(h, ends[0], ends[1]); err != nil {
		return l, err
	}
	if e != nil {
		if b, err := json.Marshal(l); err == nil {
			_ = e.Save(levelLength, b) // It is read again the next time.
		}
	}
	return l, nil
}
