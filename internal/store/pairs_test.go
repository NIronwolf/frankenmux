// SPDX-License-Identifier: GPL-3.0-or-later

package store

import (
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestAddPairDedupesInEitherOrderAndKeepsTheOriginal(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	s, err := Open(ctx, filepath.Join(t.TempDir(), "d"), Options{Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	a := SourceInput{Path: "/m/a.mkv", Size: 10, MTimeSec: 100, MTimeNsec: 5}
	b := SourceInput{Path: "/m/b.mkv", Size: 20, MTimeSec: 200}

	p1, created, err := s.AddPair(ctx, a, b, "first")
	if err != nil || !created || p1.ID == 0 || p1.Title != "first" {
		t.Fatalf("first add: %+v %v %v", p1, created, err)
	}
	if p1.A.Path != a.Path || p1.B.Path != b.Path || p1.A.MTimeNsec != 5 || p1.Opened() || p1.Archived {
		t.Fatalf("pair content: %+v", p1)
	}
	now = now.Add(time.Hour)
	// Same files, reversed, a different title and a different identity: the
	// existing pair comes back unchanged.
	b2 := SourceInput{Path: b.Path, Size: 999, MTimeSec: 999}
	p2, created, err := s.AddPair(ctx, b2, a, "second")
	if err != nil || created || p2.ID != p1.ID || p2.Title != "first" {
		t.Fatalf("reversed add: %+v %v %v", p2, created, err)
	}
	if p2.A != p1.A || p2.B != p1.B {
		t.Fatalf("an existing pair's sources must not change:\n%+v\n%+v", p1, p2)
	}
	// Archived pairs are still found.
	if err := s.SetPairArchived(ctx, p1.ID, true); err != nil {
		t.Fatal(err)
	}
	p3, created, err := s.AddPair(ctx, a, b, "")
	if err != nil || created || p3.ID != p1.ID || !p3.Archived {
		t.Fatalf("archived add: %+v %v %v", p3, created, err)
	}
	all, err := s.ListPairs(ctx)
	if err != nil || len(all) != 1 {
		t.Fatalf("list: %v %v", all, err)
	}
}

func TestAddPairReusesKnownSourcesWithoutRefreshingTheirIdentity(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "d"))
	a := SourceInput{Path: "/m/a.mkv", Size: 10, MTimeSec: 100}
	b := SourceInput{Path: "/m/b.mkv", Size: 20, MTimeSec: 200}
	c := SourceInput{Path: "/m/c.mkv", Size: 30, MTimeSec: 300}
	if _, _, err := s.AddPair(ctx, a, b, ""); err != nil {
		t.Fatal(err)
	}
	// a changed on disk since it was recorded; a new pair using it must not
	// make that change look like the recorded state.
	aNow := SourceInput{Path: a.Path, Size: 11, MTimeSec: 101}
	p, created, err := s.AddPair(ctx, aNow, c, "")
	if err != nil || !created {
		t.Fatal(created, err)
	}
	if p.A.Size != 10 || p.A.MTimeSec != 100 {
		t.Fatalf("known source identity was overwritten: %+v", p.A)
	}
	if p.B.Size != 30 {
		t.Fatalf("new source identity not recorded: %+v", p.B)
	}
	if p.A.ID == p.B.ID {
		t.Fatal("two sources")
	}
}

func TestAddPairRejectsBadInput(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "d"))
	for _, c := range []struct{ a, b string }{{"", "/x"}, {"/x", ""}, {"/x", "/x"}} {
		if _, _, err := s.AddPair(ctx, SourceInput{Path: c.a}, SourceInput{Path: c.b}, ""); err == nil {
			t.Errorf("%q %q accepted", c.a, c.b)
		}
	}
	if pairs, _ := s.ListPairs(ctx); len(pairs) != 0 {
		t.Fatalf("rejected adds left pairs: %v", pairs)
	}
}

func TestGetAndListPairs(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	s, err := Open(ctx, filepath.Join(t.TempDir(), "d"), Options{Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.GetPair(ctx, 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing pair: %v", err)
	}
	var ids []int64
	for _, n := range []string{"a", "b", "c"} {
		p, _, err := s.AddPair(ctx, SourceInput{Path: "/m/" + n + "1"}, SourceInput{Path: "/m/" + n + "2"}, n)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, p.ID)
	}
	now = now.Add(5 * time.Second)
	if err := s.MarkPairOpened(ctx, ids[1]); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpsertSource(ctx, SourceInput{Path: "/m/b1", Size: 7, FingerprintAlgorithm: "partial-sha256-v1", Fingerprint: "ab"}); err != nil {
		t.Fatal(err)
	}
	pairs, err := s.ListPairs(ctx)
	if err != nil || len(pairs) != 3 {
		t.Fatal(pairs, err)
	}
	for i, p := range pairs {
		if p.ID != ids[i] {
			t.Fatalf("order: %v", pairs)
		}
	}
	got, err := s.GetPair(ctx, ids[1])
	if err != nil {
		t.Fatal(err)
	}
	if !got.Opened() || !got.LastOpened.Equal(now) || got.Created.Equal(now) || got.A.Fingerprint != "ab" || got.A.FingerprintAlgorithm != "partial-sha256-v1" || got.B.Fingerprint != "" {
		t.Fatalf("pair: %+v", got)
	}
	if pairs[0].Opened() {
		t.Fatal("pair 0 was never opened")
	}
}

func TestAddPairConcurrentlyMakesOnePair(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "d")
	s := open(t, dir)
	other := open(t, dir) // a second instance on the same file
	a := SourceInput{Path: "/m/a.mkv", Size: 1}
	b := SourceInput{Path: "/m/b.mkv", Size: 2}
	var wg sync.WaitGroup
	var mu sync.Mutex
	made := 0
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			st := s
			x, y := a, b
			if i%2 == 1 {
				st, x, y = other, b, a
			}
			_, created, err := st.AddPair(ctx, x, y, "")
			if err != nil {
				t.Error(err)
				return
			}
			if created {
				mu.Lock()
				made++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if pairs, _ := s.ListPairs(ctx); len(pairs) != 1 || made != 1 {
		t.Fatalf("%d pairs, %d reported created", len(pairs), made)
	}
}
