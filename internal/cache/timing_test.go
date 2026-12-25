// SPDX-License-Identifier: GPL-3.0-or-later

package cache

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestTimingRoundTripAndSharing(t *testing.T) {
	dir := t.TempDir()
	c, _, _ := openTest(t, filepath.Join(dir, "cache"))
	ctx := context.Background()
	a := filepath.Join(dir, "a.mkv")
	writeFile(t, a, "some media bytes")
	key, err := c.TimingKey(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := c.GetTiming(ctx, key, TimingSampled, 1); ok || err != nil {
		t.Fatalf("empty cache: ok=%v err=%v", ok, err)
	}
	want := []byte(`{"rate":23.976}`)
	if err := c.PutTiming(ctx, key, TimingSampled, 1, want); err != nil {
		t.Fatal(err)
	}
	got, ok, err := c.GetTiming(ctx, key, TimingSampled, 1)
	if err != nil || !ok || !bytes.Equal(got, want) {
		t.Fatalf("got %q ok=%v err=%v", got, ok, err)
	}
	// Levels are separate records; a payload from another schema reads as absent.
	if _, ok, _ := c.GetTiming(ctx, key, TimingFull, 1); ok {
		t.Fatal("a sampled record is not a full one")
	}
	if _, ok, _ := c.GetTiming(ctx, key, TimingSampled, 2); ok {
		t.Fatal("another payload schema must not be served")
	}
	// A copy of the same file elsewhere, with the same modification time, shares
	// the record: it is keyed on fingerprint and identity, not the path.
	b := filepath.Join(dir, "elsewhere.mkv")
	writeFile(t, b, "some media bytes")
	st, _ := os.Stat(a)
	if err := os.Chtimes(b, st.ModTime(), st.ModTime()); err != nil {
		t.Fatal(err)
	}
	kb, err := c.TimingKey(ctx, b)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok, _ := c.GetTiming(ctx, kb, TimingSampled, 1); !ok || !bytes.Equal(got, want) {
		t.Fatal("a copy should share the record")
	}
	// A replaced file has a new fingerprint: the old record does not apply.
	writeFile(t, a, "different media bytes!")
	ka, err := c.TimingKey(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := c.GetTiming(ctx, ka, TimingSampled, 1); ok {
		t.Fatal("a changed file must not read the old record")
	}
}

// An in-place edit outside the three fingerprinted regions keeps the size and the
// partial fingerprint and changes only the modification time. The old record must
// not come back.
func TestTimingNotReusedAfterEditOutsideFingerprintedRegions(t *testing.T) {
	dir := t.TempDir()
	c, _, _ := openTest(t, filepath.Join(dir, "cache"))
	ctx := context.Background()
	const mib = 1 << 20
	a := filepath.Join(dir, "big.mkv")
	data := make([]byte, 8*mib) // Hashed: [0,1), [3.5,4.5), [7,8) MiB.
	if err := os.WriteFile(a, data, 0o600); err != nil {
		t.Fatal(err)
	}
	key, err := c.TimingKey(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.PutTiming(ctx, key, TimingSampled, 1, []byte(`{"rate":24}`)); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(a, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt([]byte{0xff}, 2*mib); err != nil { // Outside every hashed region.
		t.Fatal(err)
	}
	f.Close()
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(a, later, later); err != nil {
		t.Fatal(err)
	}
	k2, err := c.TimingKey(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	if k2.FP.Value != key.FP.Value {
		t.Fatal("premise: the partial fingerprint must not see an edit at 2 MiB")
	}
	if _, ok, _ := c.GetTiming(ctx, k2, TimingSampled, 1); ok {
		t.Fatal("a record from before the in-place edit was reused")
	}
	// The record for the edited file is its own.
	if err := c.PutTiming(ctx, k2, TimingSampled, 1, []byte(`{"rate":25}`)); err != nil {
		t.Fatal(err)
	}
	if got, ok, _ := c.GetTiming(ctx, k2, TimingSampled, 1); !ok || string(got) != `{"rate":25}` {
		t.Fatalf("%q %v", got, ok)
	}
	if got, ok, _ := c.GetTiming(ctx, key, TimingSampled, 1); !ok || string(got) != `{"rate":24}` {
		t.Fatalf("the old identity keeps its own record: %q %v", got, ok)
	}
}

func TestTimingRefusesFileChangedWhileMeasured(t *testing.T) {
	dir := t.TempDir()
	c, _, _ := openTest(t, filepath.Join(dir, "cache"))
	ctx := context.Background()
	a := filepath.Join(dir, "a.mkv")
	writeFile(t, a, "media")
	key, err := c.TimingKey(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(a, later, later); err != nil {
		t.Fatal(err)
	}
	if err := c.PutTiming(ctx, key, TimingFull, 1, []byte("{}")); !errors.Is(err, ErrChangedDuringRead) {
		t.Fatalf("got %v, want ErrChangedDuringRead", err)
	}
	if n := countRows(t, c.db, "timing"); n != 0 {
		t.Fatalf("%d rows written for a file that changed", n)
	}
}

func TestTimingRecordIsBounded(t *testing.T) {
	dir := t.TempDir()
	c, _, _ := openTest(t, filepath.Join(dir, "cache"))
	ctx := context.Background()
	a := filepath.Join(dir, "a.mkv")
	writeFile(t, a, "media")
	key, _ := c.TimingKey(ctx, a)
	if err := c.PutTiming(ctx, key, TimingFull, 1, make([]byte, maxTimingPayload+1)); err == nil {
		t.Fatal("an oversized record must be refused: this table is not a per-picture store")
	}
}

func TestTimingTableAddedToV1Database(t *testing.T) {
	// The v1 database of TestMigrationFromOldSchema gains the timing table and
	// keeps its rows.
	dir := t.TempDir()
	path := filepath.Join(dir, DBName)
	old, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(v1SQL); err != nil {
		t.Fatal(err)
	}
	old.Close()
	c, _, _ := openTest(t, dir)
	if n := countRows(t, c.db, "timing"); n != 0 {
		t.Fatalf("timing rows: %d", n)
	}
	if n := countRows(t, c.db, "probe"); n != 1 {
		t.Fatalf("the old probe row was lost: %d", n)
	}
}

func TestPairKeyNamesBothFiles(t *testing.T) {
	dir := t.TempDir()
	c, _, _ := openTest(t, filepath.Join(dir, "cache"))
	ctx := context.Background()
	paths := [2]string{filepath.Join(dir, "a.mkv"), filepath.Join(dir, "b.mkv")}
	keys := func() (k [2]TimingKey) {
		for i, p := range paths {
			var err error
			if k[i], err = c.TimingKey(ctx, p); err != nil {
				t.Fatal(err)
			}
		}
		return k
	}
	has := func(k TimingKey) bool {
		_, ok, err := c.GetTiming(ctx, k, TimingPair, 1)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	writeFile(t, paths[0], "one film")
	writeFile(t, paths[1], "another release")
	k := keys()
	if err := c.PutTiming(ctx, PairKey(k[0], k[1]), TimingPair, 1, []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	if !has(PairKey(k[0], k[1])) || has(PairKey(k[1], k[0])) || has(k[0]) {
		t.Error("the record belongs to this pair in this order only")
	}
	// Changing either file makes it read as absent.
	for i := range paths {
		writeFile(t, paths[i], "changed contents")
		if n := keys(); has(PairKey(n[0], n[1])) {
			t.Errorf("file %d changed, but the record is still used", i)
		}
		writeFile(t, paths[i], []string{"one film", "another release"}[i])
		k = keys()
		if err := c.PutTiming(ctx, PairKey(k[0], k[1]), TimingPair, 1, []byte(`{}`)); err != nil {
			t.Fatal(err)
		}
	}
}
