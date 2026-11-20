// SPDX-License-Identifier: GPL-3.0-or-later

package inventory

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cache"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/store"
)

func TestEnsureFingerprintsComputesOnlyWhatIsMissing(t *testing.T) {
	s, _ := newStore(t)
	dir := workDir(t)
	a, b := write(t, dir, "a.mkv", 4000), write(t, dir, "b.mkv", 5000)
	p, _, err := Add(ctx, s, a, b, "")
	if err != nil {
		t.Fatal(err)
	}
	var hashed atomic.Int64
	counting := func(ctx context.Context, c *cache.Cache, path string) (Fingerprint, cache.Identity, error, error) {
		hashed.Add(1)
		fp, id, w, err := DefaultHash(ctx, c, path)
		return fp, id, w, err
	}
	srcs, err := CheckPair(Checker{}, p)
	if err != nil {
		t.Fatal(err)
	}
	// Nothing is recorded yet: both sides are hashed now, through the existing
	// fingerprint code, and recorded.
	got, err := EnsureFingerprints(ctx, s, nil, counting, srcs)
	if err != nil || hashed.Load() != 2 || !got[0].Computed || !got[1].Computed {
		t.Fatalf("first run: %+v hashed %d err %v", got, hashed.Load(), err)
	}
	for i, path := range []string{a, b} {
		want, id, err := cache.ComputeFingerprint(ctx, path, cache.AlgoPartial)
		if err != nil || got[i].Fingerprint.Value != want || got[i].Fingerprint.Algorithm != cache.AlgoPartial || got[i].Identity != id {
			t.Errorf("side %d: %+v want %s %+v (%v)", i, got[i], want, id, err)
		}
	}
	re, _ := s.GetPair(ctx, p.ID)
	if re.A.Fingerprint != got[0].Fingerprint.Value || re.B.Fingerprint != got[1].Fingerprint.Value {
		t.Fatalf("the fingerprints were not recorded: %+v", re)
	}
	// Now frankenmux.db has them for the unchanged identity: nothing is read.
	srcs, _ = CheckPair(Checker{}, re)
	hashed.Store(0)
	again, err := EnsureFingerprints(ctx, s, nil, counting, srcs)
	if err != nil || hashed.Load() != 0 || again[0].Computed || again[1].Computed ||
		again[0].Fingerprint != got[0].Fingerprint || again[1].Identity != got[1].Identity {
		t.Fatalf("second run: %+v hashed %d err %v", again, hashed.Load(), err)
	}
}

func TestEnsureFingerprintsRefusesAFileThatChangedUnderIt(t *testing.T) {
	s, _ := newStore(t)
	dir := workDir(t)
	a, b := write(t, dir, "a.mkv", 4000), write(t, dir, "b.mkv", 5000)
	p, _, _ := Add(ctx, s, a, b, "")
	srcs, _ := CheckPair(Checker{}, p)
	racing := func(ctx context.Context, c *cache.Cache, path string) (Fingerprint, cache.Identity, error, error) {
		fp, id, w, err := DefaultHash(ctx, c, path)
		id.Size++ // the file is not the one that was checked
		return fp, id, w, err
	}
	if _, err := EnsureFingerprints(ctx, s, nil, racing, srcs); err == nil || !errors.Is(err, cache.ErrChangedDuringRead) {
		t.Fatalf("got %v, want a changed-during-read error", err)
	}
	failing := func(context.Context, *cache.Cache, string) (Fingerprint, cache.Identity, error, error) {
		return Fingerprint{}, cache.Identity{}, nil, errors.New("read error")
	}
	if _, err := EnsureFingerprints(ctx, s, nil, failing, srcs); err == nil || !strings.Contains(err.Error(), "read error") {
		t.Fatalf("got %v", err)
	}
	if re, _ := s.GetPair(ctx, p.ID); re.A.Fingerprint != "" || re.B.Fingerprint != "" {
		t.Fatalf("a failed fingerprint was recorded: %+v", re)
	}
}

func TestEnsureFingerprintsRehashesAChangedFileAtItsCurrentIdentity(t *testing.T) {
	s, _ := newStore(t)
	dir := workDir(t)
	a, b := write(t, dir, "a.mkv", 4000), write(t, dir, "b.mkv", 5000)
	p, _, _ := Add(ctx, s, a, b, "")
	srcs, _ := CheckPair(Checker{}, p)
	if _, err := EnsureFingerprints(ctx, s, nil, nil, srcs); err != nil {
		t.Fatal(err)
	}
	// The file changes: the row's fingerprint belongs to the old identity, so it
	// must not be reused for the new one.
	write(t, dir, "a.mkv", 4100)
	re, _ := s.GetPair(ctx, p.ID)
	srcs, err := CheckPair(Checker{}, re)
	if err != nil || srcs[0].File != FileChanged {
		t.Fatalf("setup: %+v %v", srcs[0].File, err)
	}
	got, err := EnsureFingerprints(ctx, s, nil, nil, srcs)
	if err != nil || !got[0].Computed || got[1].Computed || got[0].Identity.Size != 4100 {
		t.Fatalf("%+v %v", got, err)
	}
	want, _, _ := cache.ComputeFingerprint(ctx, a, cache.AlgoPartial)
	if got[0].Fingerprint.Value != want {
		t.Fatalf("fingerprint %s, want %s", got[0].Fingerprint.Value, want)
	}
}

func TestVerdictReachesTheQueueAndItsJSON(t *testing.T) {
	f := newFixture(t, 3)
	d := verdictByID{
		f.ids[0]: {State: Decided, DecisionID: 7, Seq: 2, Outcome: "keep-both"},
		f.ids[1]: {State: NeedsReconsideration, DecisionID: 8, Seq: 1, Outcome: "removal-candidate", Target: "B", Reasons: []string{"source A changed"}},
	}
	q := f.build(t, d)
	if q[0].State != StateDecided || q[1].State != StateNeedsReconsideration || q[2].State != StateNew || q[2].Verdict.DecisionID != 0 {
		t.Fatalf("states: %v %v %v", q[0].State, q[1].State, q[2].State)
	}
	if p := q.Progress(); p.Reconsider != 1 || p.Decided != 1 || p.Total != 3 || p.JSON().NeedsReconsideration != 1 {
		t.Fatalf("progress: %+v", p)
	}
	j0, j1, j2 := q[0].JSON(), q[1].JSON(), q[2].JSON()
	if j0.Decision == nil || j0.Decision.ID != 7 || j0.Decision.Outcome != "keep-both" || j0.Decision.NeedsReconsideration {
		t.Errorf("decided: %+v", j0.Decision)
	}
	if j1.Decision == nil || !j1.Decision.NeedsReconsideration || j1.Decision.Target != "B" || len(j1.Decision.Reasons) != 1 {
		t.Errorf("flagged: %+v", j1.Decision)
	}
	if j2.Decision != nil {
		t.Errorf("undecided pair has a decision object: %+v", j2.Decision)
	}
	out, err := jsonOf(j1)
	if err != nil || !contains(out, `"reconsideration_reasons"`) || !contains(out, `"needs_reconsideration": true`) {
		t.Fatalf("%s %v", out, err)
	}
	if out, _ := jsonOf(j2); contains(out, `"decision"`) {
		t.Errorf("undecided pair's JSON mentions a decision: %s", out)
	}
}

// verdictByID is a Decider that returns a fixed Verdict per pair.
type verdictByID map[int64]Verdict

func (d verdictByID) Decide(_ context.Context, p store.Pair, _, _ SourceStatus) (Verdict, error) {
	return d[p.ID], nil
}
