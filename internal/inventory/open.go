// SPDX-License-Identifier: GPL-3.0-or-later

package inventory

import (
	"context"
	"errors"
	"fmt"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cache"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/store"
)

// ErrSourceNotUsable is returned by Prepare when a source file is missing or
// cannot be checked: there is nothing to open.
var ErrSourceNotUsable = errors.New("a source file cannot be opened")

// Prepared is what fingerprinting a pair's files did.
type Prepared struct {
	// Sources is the state of A and B found before anything was recorded.
	Sources [2]SourceStatus
	// Fingerprint is the partial fingerprint of each side; Algorithm is empty
	// when it could not be computed (see FingerprintErr).
	Fingerprint    [2]Fingerprint
	FingerprintErr [2]error
	// Recorded is true for a side whose identity and fingerprint were stored in
	// frankenmux.db. A side whose fingerprint failed, or whose file changed
	// while it was read, is never recorded.
	Recorded [2]bool
	// Warnings are non-fatal problems, such as a cache that could not store a
	// fingerprint.
	Warnings []string
}

// Fingerprint is a content fingerprint of a file.
type Fingerprint struct {
	Algorithm string
	Value     string
	// FromCache: the cache already held it for this file identity, so no file
	// content was read.
	FromCache bool
}

// HashFunc computes (or, through the cache, recalls) the fingerprint of path
// and the file identity it is valid for. warn is a non-fatal cache failure. The
// default is DefaultHash; tests replace it.
type HashFunc func(ctx context.Context, c *cache.Cache, path string) (fp Fingerprint, id cache.Identity, warn, err error)

// CheckPair checks both files of a pair (metadata only). If either is missing or
// unavailable it returns ErrSourceNotUsable: there is nothing to open. Nothing
// is recorded.
func CheckPair(chk Checker, p store.Pair) ([2]SourceStatus, error) {
	srcs := [2]SourceStatus{chk.Check(p.A), chk.Check(p.B)}
	for _, st := range srcs {
		if !st.File.Usable() {
			return srcs, fmt.Errorf("%w: %s is %s (%s)", ErrSourceNotUsable, st.Source.Path, st.File, st.Why)
		}
	}
	return srcs, nil
}

// Fingerprinting is the background job that fingerprints a pair's two files and
// records each file's identity and fingerprint in frankenmux.db (ADR 0003
// decision 9: acting on a file fingerprints it, and never delays playback). The
// files are opened read-only.
type Fingerprinting struct {
	done chan struct{}
	res  Prepared
}

// StartFingerprinting begins fingerprinting srcs (from CheckPair) and returns
// at once. Both files are hashed concurrently; each side is recorded as soon as
// its own hash finishes, with the identity the hash was computed at, so a
// fingerprint is never stored against an identity it does not belong to. c may
// be nil (the fingerprints are then only stored in frankenmux.db); hash may be
// nil (DefaultHash).
//
// A fingerprint that cannot be computed (the file changed while it was read, a
// read error) is reported in the result and nothing is recorded for that side.
// If ctx is cancelled the job stops waiting for the files, records nothing more
// and finishes; a read stuck in the operating system is abandoned, not waited for.
func StartFingerprinting(ctx context.Context, s *store.Store, c *cache.Cache, hash HashFunc, srcs [2]SourceStatus) *Fingerprinting {
	if hash == nil {
		hash = DefaultHash
	}
	f := &Fingerprinting{done: make(chan struct{})}
	f.res.Sources = srcs
	type hashed struct {
		side int
		fp   Fingerprint
		id   cache.Identity
		warn error
		err  error
	}
	results := make(chan hashed, 2) // buffered: an abandoned worker never blocks
	for i := range srcs {
		go func() {
			fp, id, warn, err := hash(ctx, c, srcs[i].Source.Path)
			results <- hashed{i, fp, id, warn, err}
		}()
	}
	go func() {
		defer close(f.done)
		for n := 0; n < 2; n++ {
			var h hashed
			select {
			case h = <-results:
			case <-ctx.Done():
				for i := range srcs {
					if f.res.FingerprintErr[i] == nil && !f.res.Recorded[i] {
						f.res.FingerprintErr[i] = ctx.Err()
					}
				}
				return
			}
			path := srcs[h.side].Source.Path
			if h.warn != nil {
				f.res.Warnings = append(f.res.Warnings, fmt.Sprintf("cache fingerprint for %q: %v", path, h.warn))
			}
			if h.err != nil {
				f.res.FingerprintErr[h.side] = h.err
				continue
			}
			in := store.SourceInput{
				Path: path, Size: h.id.Size, MTimeSec: h.id.MTimeSec, MTimeNsec: h.id.MTimeNsec,
				FingerprintAlgorithm: h.fp.Algorithm, Fingerprint: h.fp.Value,
			}
			if _, err := s.UpsertSource(ctx, in); err != nil {
				f.res.FingerprintErr[h.side] = fmt.Errorf("record %s: %w", path, err)
				continue
			}
			f.res.Fingerprint[h.side] = h.fp
			f.res.Recorded[h.side] = true
		}
	}()
	return f
}

// Wait returns when the job has finished (every side hashed and recorded, failed,
// or ctx given to StartFingerprinting was cancelled) and returns its result.
func (f *Fingerprinting) Wait() Prepared {
	<-f.done
	return f.res
}

// Prepare checks a pair's files and fingerprints and records them before it
// returns. It is for callers that do not launch anything; `pair open` starts the
// comparator first (CheckPair, then StartFingerprinting). If either file is
// missing or unavailable it returns ErrSourceNotUsable and records nothing; if
// ctx is cancelled it returns ctx's error.
func Prepare(ctx context.Context, s *store.Store, c *cache.Cache, chk Checker, p store.Pair) (Prepared, error) {
	srcs, err := CheckPair(chk, p)
	if err != nil {
		return Prepared{Sources: srcs}, err
	}
	pr := StartFingerprinting(ctx, s, c, nil, srcs).Wait()
	return pr, ctx.Err()
}

// DefaultHash is the HashFunc `pair open` uses: the partial fingerprint, through
// the cache when there is one.
func DefaultHash(ctx context.Context, c *cache.Cache, path string) (fp Fingerprint, id cache.Identity, warn, err error) {
	if c != nil {
		r, err := c.Fingerprint(ctx, path, cache.AlgoPartial)
		if err != nil {
			return Fingerprint{}, cache.Identity{}, nil, err
		}
		return Fingerprint{Algorithm: r.Algorithm, Value: r.Value, FromCache: r.FromCache}, r.Identity, r.CacheErr, nil
	}
	v, id, err := cache.ComputeFingerprint(ctx, path, cache.AlgoPartial)
	if err != nil {
		return Fingerprint{}, cache.Identity{}, nil, err
	}
	return Fingerprint{Algorithm: cache.AlgoPartial, Value: v}, id, nil, nil
}
