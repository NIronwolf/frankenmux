// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"context"
	"fmt"
	gosync "sync"
	"sync/atomic"
	"time"

	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
)

// indexed is the full scan's result for the pair.
type indexed struct {
	sources [2]source
	grids   [2]timeline.Grid // Compact form of each source, from the full timelines.
	err     error
	elapsed time.Duration
}

// sampledMsg is one file's sampled result. A file read for both sides (the
// pair names one file twice) is sent once per side.
type sampledMsg struct {
	side int
	s    *sampledSource
	err  error
}

// timingJob runs the pair's timing work in the background: the sampled check on
// both files (each from the cache when it has a record), then, unless switched
// off, one full scan after another at low priority.
type timingJob struct {
	paths    [2]string
	store    TimingStore
	probe    ffprobeRunner
	playing  func() bool // True while the pair plays; the full scan yields then.
	noFull   bool
	side     *atomic.Int32   // The file the full scan is reading.
	throttle *throttleStatus // Whether low priority and pausing took effect; may be nil.
	samples  chan<- sampledMsg
	full     chan<- indexed
	scanned  *gosync.Map     // Full scans by path, so that a file is read once however often it changes sides; may be nil.
	after    <-chan struct{} // The full scan waits for this, so it does not slow the automatic sync down; may be nil.
}

// entries opens each file's cache handle once (a file named twice shares one).
func (j *timingJob) entries(ctx context.Context) (e [2]TimingEntry) {
	if j.store == nil {
		return
	}
	for i, p := range j.paths {
		if i == 1 && p == j.paths[0] {
			e[1] = e[0]
			continue
		}
		var err error
		if e[i], err = j.store.Entry(ctx, p); err != nil {
			fmt.Printf("timing-cache warning: %s: %v\n", string("AB"[i]), err)
			e[i] = nil
		}
	}
	return
}

// sample reads or loads one file's sampled grid.
func (j *timingJob) sample(ctx context.Context, path string, e TimingEntry) (*sampledSource, error) {
	t := time.Now()
	// A full-scan record is the better answer (exact count, every exception).
	for _, level := range []int{levelFull, levelSampled} {
		if r, ok := loadRecord(e, level); ok {
			return &sampledSource{Grid: r.Grid, Advertised: r.Advertised, HDR: r.HDR, Duration: r.Duration, Cached: true, Elapsed: time.Since(t)}, nil
		}
	}
	s, err := sampledProbe(ctx, path, j.probe)
	if err != nil {
		return nil, err
	}
	if err := saveRecord(e, levelSampled, timingRecord{Grid: s.Grid, Advertised: s.Advertised, HDR: s.HDR, Duration: s.Duration}); err != nil {
		fmt.Printf("timing-cache warning: not stored: %v\n", err)
	}
	return &s, nil
}

func (j *timingJob) run(ctx context.Context) {
	e := j.entries(ctx)
	var res [2]sampledMsg
	var wg gosync.WaitGroup
	for i := range res {
		if i == 1 && j.paths[1] == j.paths[0] {
			continue // Shares side 0's result.
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			s, err := j.sample(ctx, j.paths[i], e[i])
			res[i] = sampledMsg{side: i, s: s, err: err}
		}()
	}
	wg.Wait()
	if j.paths[1] == j.paths[0] {
		res[1] = res[0]
		res[1].side = 1
	}
	for _, m := range res {
		j.samples <- m
	}
	if j.noFull || ctx.Err() != nil {
		return
	}
	if j.after != nil {
		select {
		case <-j.after:
		case <-ctx.Done():
			return
		}
	}
	// Full scan, side by side (a pair that names one file reads it once).
	t := time.Now()
	var r indexed
	for i := range r.sources {
		if i == 1 && j.paths[1] == j.paths[0] {
			r.sources[1], r.grids[1] = r.sources[0], r.grids[0]
			break
		}
		j.side.Store(int32(i))
		if r.sources[i], r.err = j.scan(ctx, j.paths[i]); r.err != nil {
			break
		}
		r.grids[i] = timeline.Summarize(r.sources[i].Timeline)
		var adv float64
		var hdr bool
		var dur float64
		if m := res[i]; m.s != nil {
			adv, hdr, dur = m.s.Advertised, m.s.HDR, m.s.Duration
		}
		if err := saveRecord(e[i], levelFull, timingRecord{Grid: r.grids[i], Advertised: adv, HDR: hdr || r.sources[i].HDR, Duration: dur}); err != nil {
			fmt.Printf("timing-cache warning: not stored: %v\n", err)
		}
	}
	r.elapsed = time.Since(t)
	j.full <- r
}

// scan is the full scan of one file, from this session's memory if it was read before.
func (j *timingJob) scan(ctx context.Context, path string) (source, error) {
	if j.scanned != nil {
		if s, ok := j.scanned.Load(path); ok {
			return s.(source), nil
		}
	}
	s, err := probeBackground(ctx, path, j.playing, j.throttle)
	if err == nil && j.scanned != nil {
		j.scanned.Store(path, s)
	}
	return s, err
}
