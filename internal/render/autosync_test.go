// SPDX-License-Identifier: GPL-3.0-or-later

package render

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/quicksync"
	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
)

func TestPairSyncIsStored(t *testing.T) {
	ctx, store, paths := context.Background(), &memStore{}, [2]string{"a", "b"}
	if _, ok := LoadPairSync(ctx, store, paths); ok {
		t.Fatal("nothing is stored yet")
	}
	want := timeline.TimeMap{Scale: 24. / 25, Segments: []timeline.Segment{{From: 0, Shift: 1.5}, {From: 60, Shift: 2}}}
	if err := savePairSync(ctx, store, paths, want); err != nil {
		t.Fatal(err)
	}
	if got, ok := LoadPairSync(ctx, store, paths); !ok || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, %t", got, ok)
	}
	if got, ok := LoadPairSync(ctx, store, [2]string{"b", "a"}); !ok || !reflect.DeepEqual(got, want.Inverse()) {
		t.Errorf("the other way round: %+v, %t", got, ok)
	}
	// A stored answer is given without looking at the files (these do not exist).
	out, done := make(chan autoFound, 2), make(chan struct{})
	autoSync(ctx, &pairSync{store: store, paths: paths}, new(atomic.Int32), out, done)
	<-done
	if f := <-out; !f.final || !f.cached || f.err != nil || !reflect.DeepEqual(f.m, want) {
		t.Errorf("answer %+v", f)
	}
	// Damaged and foreign records read as absent.
	store = &memStore{}
	e, _ := store.Pair(ctx, paths)
	for _, b := range []string{`{"schema":2,"map":{"scale":0,"segments":[]}}`, `{"schema":1,"map":{"scale":1,"segments":[{"from":0,"shift":0}]}}`, `x`} {
		_ = e.Save(levelPair, []byte(b))
		if _, ok := LoadPairSync(ctx, store, paths); ok {
			t.Errorf("%s was used", b)
		}
	}
}

func TestAutoSyncNotices(t *testing.T) {
	one := func(scale float64, shifts ...float64) timeline.TimeMap {
		m := timeline.TimeMap{Scale: scale}
		for i, s := range shifts {
			m.Segments = append(m.Segments, timeline.Segment{From: float64(i), Shift: s})
		}
		return m
	}
	for want, f := range map[string]autoFound{
		"SYNCED - B 21.6 S LATER":                                    {m: one(1, 21.563), final: true},
		"SYNCED - B 0.537 S EARLIER":                                 {m: one(1, -.537), final: true},
		"SYNCED - NO OFFSET":                                         {m: one(1, 0), final: true},
		"SYNCED - B 5.4 S EARLIER AT 0.959X SPEED - CHANGES 2 TIMES": {m: one(.95904, -5.44, -5.36, -5.32), final: true},
		"SYNCED - B 21.6 S LATER - CHANGES ONCE":                     {m: one(1, 21.563, 22), final: true},
		"NOT SYNCED - THE TWO DO NOT LOOK LIKE THE SAME FILM":        {err: quicksync.ErrNoMatch},
		"NOT SYNCED - COULD NOT READ BOTH FILES":                     {err: errors.New("x")},
	} {
		got := ""
		if f.err != nil {
			got = notSyncedNotice(f.err)
		} else {
			got = syncedNotice(f)
		}
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
		if len(got) > noticeMax || strings.ToUpper(got) != got {
			t.Errorf("%q does not fit the strip", got)
		}
	}
	if next := modesAfter(syncAuto); !reflect.DeepEqual(next, []syncMode{syncTimestamp}) {
		t.Errorf("Shift+M leaves the automatic sync for %v", next)
	}
}
