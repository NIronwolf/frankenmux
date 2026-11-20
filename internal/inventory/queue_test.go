// SPDX-License-Identifier: GPL-3.0-or-later

package inventory

import (
	"context"
	"errors"
	"os"
	"reflect"
	"testing"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cache"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/store"
)

func TestCheckerStates(t *testing.T) {
	dir := workDir(t)
	p := write(t, dir, "a.mkv", 100)
	id, _, _ := cache.Stat(p)
	src := store.Source{ID: 1, Path: p, Size: id.Size, MTimeSec: id.MTimeSec, MTimeNsec: id.MTimeNsec}
	var chk Checker
	if st := chk.Check(src); st.File != FileOK || st.Current != id || len(st.ChangedBy) != 0 {
		t.Fatalf("ok: %+v", st)
	}

	// mtime only
	later := time.Unix(id.MTimeSec+60, 0)
	if err := os.Chtimes(p, later, later); err != nil {
		t.Fatal(err)
	}
	if st := chk.Check(src); st.File != FileChanged || !reflect.DeepEqual(st.ChangedBy, []string{"mtime"}) {
		t.Fatalf("mtime: %+v", st)
	}
	// size and mtime
	// (the mtime is set, not left to the rewrite: a rewrite inside the same
	// timestamp tick would leave it where it was)
	if err := os.WriteFile(p, make([]byte, 101), 0o644); err != nil {
		t.Fatal(err)
	}
	later = time.Unix(id.MTimeSec+120, 0)
	if err := os.Chtimes(p, later, later); err != nil {
		t.Fatal(err)
	}
	if st := chk.Check(src); st.File != FileChanged || !reflect.DeepEqual(st.ChangedBy, []string{"size", "mtime"}) {
		t.Fatalf("size: %+v", st)
	}
	// nanoseconds count
	src2 := src
	src2.MTimeNsec = 1
	if err := os.Chtimes(p, time.Unix(src2.MTimeSec, 2), time.Unix(src2.MTimeSec, 2)); err != nil {
		t.Fatal(err)
	}
	src2.Size = 101
	if st := chk.Check(src2); st.File != FileChanged {
		t.Fatalf("nsec: %+v", st)
	}

	// gone
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if st := chk.Check(src); st.File != FileMissing || st.Why == "" {
		t.Fatalf("missing: %+v", st)
	}
	// a directory where the file was
	if err := os.Mkdir(p, 0o755); err != nil {
		t.Fatal(err)
	}
	if st := chk.Check(src); st.File != FileUnavailable {
		t.Fatalf("directory: %+v", st)
	}
	// stat says unreachable
	unreachable := Checker{Stat: func(string) (cache.Identity, cache.Availability, error) {
		return cache.Identity{}, cache.Unreachable, errors.New("share not mounted")
	}}
	if st := unreachable.Check(src); st.File != FileUnavailable || st.Why != "share not mounted" {
		t.Fatalf("unreachable: %+v", st)
	}
}

func st(f FileState) SourceStatus { return SourceStatus{File: f} }

func TestStateOfPrecedence(t *testing.T) {
	opened := store.Pair{LastOpened: time.Unix(5, 0)}
	fresh := store.Pair{}
	archived := store.Pair{Archived: true, LastOpened: time.Unix(5, 0)}
	cases := []struct {
		name string
		p    store.Pair
		a, b SourceStatus
		d    DecisionState
		want State
	}{
		{"new", fresh, st(FileOK), st(FileOK), NoDecision, StateNew},
		{"changed file alone does not change the state", fresh, st(FileChanged), st(FileOK), NoDecision, StateNew},
		{"opened", opened, st(FileOK), st(FileOK), NoDecision, StateOpened},
		{"decided", opened, st(FileOK), st(FileOK), Decided, StateDecided},
		{"needs reconsideration", opened, st(FileOK), st(FileOK), NeedsReconsideration, StateNeedsReconsideration},
		{"missing beats decided", opened, st(FileMissing), st(FileOK), Decided, StateSourceMissing},
		{"unavailable beats decided", opened, st(FileOK), st(FileUnavailable), Decided, StateSourceUnavailable},
		{"missing beats unavailable", opened, st(FileUnavailable), st(FileMissing), NoDecision, StateSourceMissing},
		{"archived beats everything", archived, st(FileMissing), st(FileMissing), Decided, StateArchived},
	}
	for _, c := range cases {
		if got := StateOf(c.p, c.a, c.b, c.d); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	for s, want := range map[State][2]bool{
		StateNew: {true, true}, StateOpened: {true, true}, StateNeedsReconsideration: {true, true},
		StateDecided: {false, false}, StateArchived: {false, false},
		StateSourceMissing: {true, false}, StateSourceUnavailable: {true, false},
	} {
		if s.Actionable() != want[0] || s.Openable() != want[1] {
			t.Errorf("%s: actionable %v openable %v", s, s.Actionable(), s.Openable())
		}
	}
}

// decideByID is a Decider standing in for the decisions work.
type decideByID map[int64]DecisionState

func (d decideByID) Decide(_ context.Context, p store.Pair, _, _ SourceStatus) (Verdict, error) {
	return Verdict{State: d[p.ID]}, nil
}

type failingDecider struct{}

func (failingDecider) Decide(context.Context, store.Pair, SourceStatus, SourceStatus) (Verdict, error) {
	return Verdict{}, errors.New("boom")
}

// fixture makes n pairs of two real files each, 10 files shared nowhere.
type fixture struct {
	s     *store.Store
	ck    *clock
	files [][2]string
	ids   []int64
}

func newFixture(t *testing.T, n int) *fixture {
	s, ck := newStore(t)
	dir := workDir(t)
	f := &fixture{s: s, ck: ck}
	for i := range n {
		a := write(t, dir, "a"+string(rune('0'+i))+".mkv", 10+i)
		b := write(t, dir, "b"+string(rune('0'+i))+".mkv", 20+i)
		p, _, err := Add(ctx, s, a, b, "")
		if err != nil {
			t.Fatal(err)
		}
		f.files = append(f.files, [2]string{a, b})
		f.ids = append(f.ids, p.ID)
	}
	return f
}

func (f *fixture) build(t *testing.T, d Decider) Queue {
	t.Helper()
	pairs, err := f.s.ListPairs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	q, err := Build(ctx, pairs, Checker{}, d)
	if err != nil {
		t.Fatal(err)
	}
	return q
}

func (f *fixture) open(t *testing.T, i int) {
	t.Helper()
	f.ck.tick()
	if err := f.s.MarkPairOpened(ctx, f.ids[i]); err != nil {
		t.Fatal(err)
	}
}

func states(q Queue) []State {
	var out []State
	for _, e := range q {
		out = append(out, e.State)
	}
	return out
}

func ids(q Queue) []int64 {
	out := []int64{}
	for _, e := range q {
		out = append(out, e.Pair.ID)
	}
	return out
}

func TestBuildStatesProgressAndFilters(t *testing.T) {
	f := newFixture(t, 6)
	f.open(t, 1)             // opened
	f.open(t, 2)             // opened, then decided
	f.open(t, 3)             // opened, needs reconsideration
	os.Remove(f.files[4][1]) // source missing
	if err := f.s.SetPairArchived(ctx, f.ids[5], true); err != nil {
		t.Fatal(err)
	}
	d := decideByID{f.ids[2]: Decided, f.ids[3]: NeedsReconsideration}
	q := f.build(t, d)
	want := []State{StateNew, StateOpened, StateDecided, StateNeedsReconsideration, StateSourceMissing, StateArchived}
	if got := states(q); !reflect.DeepEqual(got, want) {
		t.Fatalf("states %v", got)
	}
	if p := q.Progress(); p.Decided != 1 || p.Total != 5 || p.String() != "1 of 5 decided" || p.ByState[StateNew] != 1 || p.ByState[StateArchived] != 0 {
		t.Fatalf("progress %+v", p)
	}
	if got := ids(q.Filter(false, false)); !reflect.DeepEqual(got, f.ids[:5]) {
		t.Fatalf("default view %v", got)
	}
	if got := ids(q.Filter(false, true)); !reflect.DeepEqual(got, f.ids) {
		t.Fatalf("--all view %v", got)
	}
	if got := ids(q.Filter(true, false)); !reflect.DeepEqual(got, []int64{f.ids[0], f.ids[1], f.ids[3], f.ids[4]}) {
		t.Fatalf("--actionable view %v", got)
	}
	if got := ids(q.Filter(true, true)); !reflect.DeepEqual(got, []int64{f.ids[0], f.ids[1], f.ids[3], f.ids[4]}) {
		t.Fatalf("--actionable --all must still hide archived: %v", got)
	}
	// The JSON view carries the whole-queue progress and the selected pairs.
	j := q.JSON(q.Filter(true, false))
	if j.Progress.Line != "1 of 5 decided" || len(j.Pairs) != 4 || j.Pairs[3].State != StateSourceMissing || j.Pairs[3].B.File != FileMissing {
		t.Fatalf("json %+v", j)
	}
}

func TestBuildPropagatesDeciderErrorsAndCancellation(t *testing.T) {
	f := newFixture(t, 2)
	pairs, _ := f.s.ListPairs(ctx)
	if _, err := Build(ctx, pairs, Checker{}, failingDecider{}); err == nil {
		t.Fatal("decider error swallowed")
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := Build(cctx, pairs, Checker{}, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled: %v", err)
	}
}

func TestBuildChecksASharedSourceOnce(t *testing.T) {
	s, _ := newStore(t)
	dir := workDir(t)
	a, b, c := write(t, dir, "a", 10), write(t, dir, "b", 11), write(t, dir, "c", 12)
	for _, other := range []string{b, c} {
		if _, _, err := Add(ctx, s, a, other, ""); err != nil {
			t.Fatal(err)
		}
	}
	pairs, _ := s.ListPairs(ctx)
	calls := map[string]int{}
	chk := Checker{Stat: func(p string) (cache.Identity, cache.Availability, error) {
		calls[p]++
		id, av, err := cache.Stat(p)
		return id, av, err
	}}
	if _, err := Build(ctx, pairs, chk, nil); err != nil {
		t.Fatal(err)
	}
	if calls[a] != 1 || calls[b] != 1 || calls[c] != 1 {
		t.Fatalf("stat calls %v", calls)
	}
}

func TestNextResumesAfterTheLastOpenedAndWraps(t *testing.T) {
	f := newFixture(t, 5)
	next := func(d Decider) (int64, int, bool) {
		e, skipped, ok := f.build(t, d).Next()
		return e.Pair.ID, skipped, ok
	}
	// Nothing opened: the first pair.
	if id, _, ok := next(nil); !ok || id != f.ids[0] {
		t.Fatalf("fresh: %d %v", id, ok)
	}
	// Open pair 3 (index 2): the next one is index 3.
	f.open(t, 2)
	if id, _, _ := next(nil); id != f.ids[3] {
		t.Fatalf("after 3rd: %d", id)
	}
	// Open index 3 and then index 1: "after the last opened" follows the most
	// recent open, not the highest id.
	f.open(t, 3)
	f.open(t, 1)
	if id, _, _ := next(nil); id != f.ids[2] {
		t.Fatalf("most recent open wins: %d", id)
	}
	// Open the last one: wraps to the first.
	f.open(t, 4)
	if id, _, _ := next(nil); id != f.ids[0] {
		t.Fatalf("wrap: %d", id)
	}
	// Decided pairs are passed over.
	d := decideByID{f.ids[0]: Decided, f.ids[1]: Decided}
	if id, _, _ := next(d); id != f.ids[2] {
		t.Fatalf("skip decided: %d", id)
	}
	// So are archived ones, even right after the last opened.
	f.open(t, 2)
	if err := f.s.SetPairArchived(ctx, f.ids[3], true); err != nil {
		t.Fatal(err)
	}
	if id, _, _ := next(nil); id != f.ids[4] {
		t.Fatalf("skip archived: %d", id)
	}
	// Everything decided: nothing.
	all := decideByID{}
	for _, id := range f.ids {
		all[id] = Decided
	}
	if _, _, ok := next(all); ok {
		t.Fatal("nothing is actionable but Next found a pair")
	}
}

func TestNextSkipsPairsThatCannotBeOpened(t *testing.T) {
	f := newFixture(t, 4)
	f.open(t, 0)
	os.Remove(f.files[1][0]) // pair 2: missing
	chkUnavailable := Checker{Stat: func(p string) (cache.Identity, cache.Availability, error) {
		if p == f.files[2][1] {
			return cache.Identity{}, cache.Unreachable, errors.New("share not mounted")
		}
		return cache.Stat(p)
	}}
	pairs, _ := f.s.ListPairs(ctx)
	q, err := Build(ctx, pairs, chkUnavailable, nil)
	if err != nil {
		t.Fatal(err)
	}
	e, skipped, ok := q.Next()
	if !ok || e.Pair.ID != f.ids[3] || skipped != 2 {
		t.Fatalf("next %d skipped %d ok %v", e.Pair.ID, skipped, ok)
	}
	// Everything left is unopenable: nothing to review, and no panic.
	f.open(t, 3)
	os.Remove(f.files[3][0])
	os.Remove(f.files[0][0])
	pairs, _ = f.s.ListPairs(ctx)
	q, _ = Build(ctx, pairs, chkUnavailable, nil)
	if _, skipped, ok := q.Next(); ok || skipped != 4 {
		t.Fatalf("all unopenable: skipped %d ok %v", skipped, ok)
	}
	if _, _, ok := (Queue{}).Next(); ok {
		t.Fatal("empty queue")
	}
}

func TestNextTieOnLastOpenedGoesToTheLaterPair(t *testing.T) {
	f := newFixture(t, 3)
	// Two opens within the same second: the later-added pair counts as the last.
	if err := f.s.MarkPairOpened(ctx, f.ids[0]); err != nil {
		t.Fatal(err)
	}
	if err := f.s.MarkPairOpened(ctx, f.ids[1]); err != nil {
		t.Fatal(err)
	}
	if e, _, _ := f.build(t, nil).Next(); e.Pair.ID != f.ids[2] {
		t.Fatalf("tie: %d", e.Pair.ID)
	}
}

func TestJSONFieldNamesAreStable(t *testing.T) {
	f := newFixture(t, 1)
	f.open(t, 0)
	q := f.build(t, nil)
	b, err := jsonOf(q.JSON(q))
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"progress"`, `"decided"`, `"total"`, `"line"`, `"by_state"`, `"pairs"`, `"id"`, `"title"`, `"created"`,
		`"last_opened"`, `"archived"`, `"state": "opened"`, `"actionable": true`, `"a"`, `"b"`, `"source_id"`, `"path"`, `"size"`,
		`"mtime_sec"`, `"mtime_nsec"`, `"file": "ok"`} {
		if !contains(b, key) {
			t.Errorf("JSON lacks %s:\n%s", key, b)
		}
	}
	// ls output has no file checks and no state.
	pairs, _ := f.s.ListPairs(ctx)
	lb, _ := jsonOf(ListJSON(pairs[0]))
	for _, key := range []string{`"state"`, `"file"`, `"actionable"`} {
		if contains(lb, key) {
			t.Errorf("ls JSON must not have %s:\n%s", key, lb)
		}
	}
}

func TestBuildStopsBeforeTheNextSourceWhenCancelled(t *testing.T) {
	f := newFixture(t, 4)
	pairs, _ := f.s.ListPairs(ctx)
	cctx, cancel := context.WithCancel(ctx)
	calls := 0
	chk := Checker{Stat: func(p string) (cache.Identity, cache.Availability, error) {
		calls++
		if calls == 3 {
			cancel() // Ctrl-C during the third stat
		}
		return cache.Stat(p)
	}}
	if _, err := Build(cctx, pairs, chk, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("%v", err)
	}
	if calls != 3 {
		t.Fatalf("%d stats: Build went on to the next source after the cancel", calls)
	}
}
