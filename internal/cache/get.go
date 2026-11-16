// SPDX-License-Identifier: GPL-3.0-or-later

package cache

import (
	"context"
	"runtime"
	"sync"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
)

// Kind says where a probe result came from.
type Kind string

const (
	// Hit: served from a fresh cache entry; ffprobe did not run.
	Hit Kind = "hit"
	// Miss: probed because there was no fresh entry, then stored.
	Miss Kind = "miss"
	// Refreshed: probed and stored although a fresh entry may have existed.
	Refreshed Kind = "refreshed"
)

// Mode selects how Get uses the cache.
type Mode int

const (
	// UseCache serves a fresh entry and probes otherwise.
	UseCache Mode = iota
	// Refresh always probes and overwrites the entry.
	Refresh
)

// Result is the outcome of one Get.
type Result struct {
	Source media.Source
	Kind   Kind
	// Lookup is what the cache knew before this call (state, stale reasons).
	Lookup Lookup
	// CacheErr is a non-fatal cache failure: the probe result is still good,
	// but it could not be read from or written to the cache. A failed write is
	// reported here, never dropped silently.
	CacheErr error
}

// Get returns the probe of path, from the cache when it is fresh.
//
// The file is statted before and after probing; if it changed meanwhile the
// result is discarded, not cached, and Get returns ErrChangedDuringRead. A
// failure to read or write the cache does not fail the probe: it is reported in
// Result.CacheErr. When the probe itself fails, Result.Lookup still says what
// the cache knew (for example Missing or Unavailable).
func (c *Cache) Get(ctx context.Context, path string, mode Mode) (Result, error) {
	var res Result
	key, err := Key(path)
	if err != nil {
		return res, err
	}
	lk, lerr := c.Lookup(ctx, path)
	if lerr != nil {
		res.CacheErr = lerr
		lk = Lookup{State: Absent}
	}
	res.Lookup = lk
	if mode == UseCache && lk.State == Fresh {
		res.Source, res.Kind = lk.Entry.Source, Hit
		res.Source.Path = path
		return res, nil
	}

	before, regular, err := statIdentity(key)
	if err != nil {
		return res, err
	}
	src, err := c.Probe(ctx, path)
	if err != nil {
		return res, err
	}
	if !regular { // Probe should have refused it; never cache a non-file.
		return res, media.ErrNotRegular
	}
	after, _, err := statIdentity(key)
	if err != nil {
		return res, err
	}
	if after != before {
		return res, ErrChangedDuringRead
	}
	if err := ctx.Err(); err != nil {
		return res, err
	}
	res.Source = src
	res.Kind = Miss
	if mode == Refresh {
		res.Kind = Refreshed
	}
	if perr := c.putEntry(ctx, key, before, src); perr != nil {
		res.CacheErr = perr
	}
	return res, nil
}

// BatchOptions configure ProbeAll.
type BatchOptions struct {
	Mode Mode
	// Jobs bounds how many files are probed at once. Zero means min(4, NumCPU).
	Jobs int
	// Fingerprint, if set to AlgoPartial or AlgoFull, also fingerprints each
	// file that was probed successfully.
	Fingerprint string
	// Each, if set, is called once per path in input order, from a single
	// goroutine, as soon as that path and every one before it are done.
	Each func(i int, o Outcome)
}

// Outcome is the result for one path of a batch.
type Outcome struct {
	Path   string
	Result Result
	// Err is why the probe failed; a nil Err means Result.Source is valid.
	Err error
	// FP is set when a fingerprint was asked for and computed; FPErr when it
	// was asked for and failed.
	FP    *FP
	FPErr error
}

// DefaultJobs is the default batch concurrency.
func DefaultJobs() int { return min(4, runtime.NumCPU()) }

// ProbeAll probes paths with bounded concurrency and returns one Outcome per
// path, in order. Cancelling ctx stops starting new files and kills running
// ffprobes; the unfinished paths get ctx's error. Every cache write is one short
// transaction, so a cancelled batch leaves the store consistent, and running it
// again skips the entries that are already fresh.
func (c *Cache) ProbeAll(ctx context.Context, paths []string, opts BatchOptions) []Outcome {
	jobs := opts.Jobs
	if jobs <= 0 {
		jobs = DefaultJobs()
	}
	out := make([]Outcome, len(paths))
	done := make([]chan struct{}, len(paths))
	for i := range done {
		done[i] = make(chan struct{})
	}
	next := make(chan int)
	var wg sync.WaitGroup
	for range min(jobs, max(len(paths), 1)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range next {
				out[i] = c.one(ctx, paths[i], opts)
				close(done[i])
			}
		}()
	}
	go func() {
		defer close(next)
		for i := range paths {
			select {
			case next <- i:
			case <-ctx.Done():
				// Mark the rest cancelled; no worker will take them.
				for j := i; j < len(paths); j++ {
					out[j] = Outcome{Path: paths[j], Err: ctx.Err()}
					close(done[j])
				}
				return
			}
		}
	}()
	for i := range paths {
		<-done[i]
		if opts.Each != nil {
			opts.Each(i, out[i])
		}
	}
	wg.Wait()
	return out
}

func (c *Cache) one(ctx context.Context, path string, opts BatchOptions) Outcome {
	o := Outcome{Path: path}
	if err := ctx.Err(); err != nil {
		o.Err = err
		return o
	}
	o.Result, o.Err = c.Get(ctx, path, opts.Mode)
	if o.Err == nil && opts.Fingerprint != "" {
		fp, err := c.Fingerprint(ctx, path, opts.Fingerprint)
		if err != nil {
			o.FPErr = err
		} else {
			o.FP = &fp
		}
	}
	return o
}
