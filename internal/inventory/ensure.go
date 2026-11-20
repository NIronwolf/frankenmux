// SPDX-License-Identifier: GPL-3.0-or-later

package inventory

import (
	"context"
	"fmt"
	"sync"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cache"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/store"
)

// Fingerprinted is a source with the identity and partial fingerprint a
// decision records.
type Fingerprinted struct {
	// Identity is the file's identity the fingerprint belongs to.
	Identity cache.Identity
	// Fingerprint is the partial fingerprint of the file at Identity.
	Fingerprint Fingerprint
	// Computed is true when the file was read for it now; false when the
	// fingerprint recorded in frankenmux.db for this very identity was used.
	Computed bool
}

// EnsureFingerprints returns the identity and partial fingerprint of both files
// of a pair for a decision to record (ADR 0003 decision 9: saving a decision
// about a file is a moment to fingerprint it). srcs come from CheckPair, so both
// files exist.
//
// A side whose file still has the identity frankenmux.db recorded and has a
// fingerprint stored for it uses that one: nothing is read. Any other side is
// hashed now with hash (nil means DefaultHash, through the cache c if there is
// one) and its identity and fingerprint are recorded in frankenmux.db, exactly
// as `pair open` does. The file's identity when it was hashed must be the one
// CheckPair saw; if the file changed in between, that is an error and the
// decision must not be saved on it. This is for the decide command, never for
// the playback path.
func EnsureFingerprints(ctx context.Context, s *store.Store, c *cache.Cache, hash HashFunc, srcs [2]SourceStatus) ([2]Fingerprinted, error) {
	if hash == nil {
		hash = DefaultHash
	}
	var out [2]Fingerprinted
	var errs [2]error
	var wg sync.WaitGroup
	for i := range srcs {
		st := srcs[i]
		if st.File == FileOK && st.Source.Fingerprint != "" {
			out[i] = Fingerprinted{Identity: st.Current, Fingerprint: Fingerprint{
				Algorithm: st.Source.FingerprintAlgorithm, Value: st.Source.Fingerprint}}
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			fp, id, _, err := hash(ctx, c, st.Source.Path)
			if err != nil {
				errs[i] = fmt.Errorf("fingerprint %s: %w", st.Source.Path, err)
				return
			}
			if id != st.Current {
				errs[i] = fmt.Errorf("%s changed after it was checked (%w)", st.Source.Path, cache.ErrChangedDuringRead)
				return
			}
			in := store.SourceInput{
				Path: st.Source.Path, Size: id.Size, MTimeSec: id.MTimeSec, MTimeNsec: id.MTimeNsec,
				FingerprintAlgorithm: fp.Algorithm, Fingerprint: fp.Value,
			}
			if _, err := s.UpsertSource(ctx, in); err != nil {
				errs[i] = fmt.Errorf("record %s: %w", st.Source.Path, err)
				return
			}
			out[i] = Fingerprinted{Identity: id, Fingerprint: fp, Computed: true}
		}()
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return out, err
		}
	}
	return out, nil
}
