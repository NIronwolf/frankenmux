// SPDX-License-Identifier: GPL-3.0-or-later

package render

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/quicksync"
	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
)

// Automatic sync (issue 103): when a pair is opened, internal/quicksync finds how
// the two files line up while playback and controls already work, and the player
// takes the answer over. This file has the background job and its words;
// render.go has what the answer does to the players.

// autoFound is one answer of the job. The last one has final set.
type autoFound struct {
	m       timeline.TimeMap
	final   bool
	cached  bool
	err     error
	rateOfB bool // As in syncRelation; only a stored sync can have it.
}

// pairRecord is the stored answer for a pair. Raise pairSchema when finding or
// reading it changes enough that old answers should not be used.
type pairRecord struct {
	Schema  int              `json:"schema"`
	Map     timeline.TimeMap `json:"map"`
	RateOfB bool             `json:"rate_of_b,omitempty"` // Play both at B's picture rate.
}

const pairSchema = 2

// LoadPairSync reads the stored sync of a pair, if it has one: how B's time
// follows from A's over the whole film. It is there for other code too, such as
// placing an audio or subtitle track of one file on the pictures of the other.
func LoadPairSync(ctx context.Context, store TimingStore, paths [2]string) (timeline.TimeMap, bool) {
	r, ok := loadPair(ctx, store, paths)
	return r.Map, ok
}

func loadPair(ctx context.Context, store TimingStore, paths [2]string) (pairRecord, bool) {
	if store == nil {
		return pairRecord{}, false
	}
	e, err := store.Pair(ctx, paths)
	if err != nil {
		return pairRecord{}, false
	}
	b, ok := e.Load(levelPair)
	var r pairRecord
	if !ok || json.Unmarshal(b, &r) != nil || r.Schema != pairSchema || r.Map.Validate() != nil {
		return pairRecord{}, false
	}
	return r, true
}

func savePairSync(ctx context.Context, store TimingStore, paths [2]string, m timeline.TimeMap) error {
	return savePair(ctx, store, paths, pairRecord{Schema: pairSchema, Map: m})
}

func savePair(ctx context.Context, store TimingStore, paths [2]string, r pairRecord) error {
	if store == nil {
		return nil
	}
	e, err := store.Pair(ctx, paths)
	if err != nil {
		return err
	}
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return e.Save(levelPair, b)
}

// pairSync is the stored sync of the open pair. A sync locked by hand is not
// overwritten by an automatic one that is found later.
type pairSync struct {
	store  TimingStore
	paths  [2]string
	mu     sync.Mutex
	locked bool
	under  pairRecord // What unlock stores again; the zero record reads as absent.
}

// found stores an automatic sync.
func (p *pairSync) found(ctx context.Context, m timeline.TimeMap) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.locked {
		p.under = pairRecord{Schema: pairSchema, Map: m}
		return nil
	}
	return savePairSync(ctx, p.store, p.paths, m)
}

// lock stores a sync set by hand.
func (p *pairSync) lock(ctx context.Context, m timeline.TimeMap, rateOfB bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.locked = true
	p.under, _ = loadPair(ctx, p.store, p.paths)
	return savePair(ctx, p.store, p.paths, pairRecord{pairSchema, m, rateOfB})
}

// unlock stores again what was there before lock, if that was the last thing stored.
func (p *pairSync) unlock(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.locked {
		return nil
	}
	p.locked = false
	return savePair(ctx, p.store, p.paths, p.under)
}

// autoSync answers on out, and closes done when it no longer reads the files.
// percent follows the places compared; it stays as it is for a stored answer.
func autoSync(ctx context.Context, pair *pairSync, percent *atomic.Int32, out chan<- autoFound, done chan<- struct{}) {
	defer close(done)
	if r, ok := loadPair(ctx, pair.store, pair.paths); ok {
		out <- autoFound{m: r.Map, rateOfB: r.RateOfB, final: true, cached: true}
		return
	}
	t := time.Now()
	r, err := quicksync.Find(ctx, pair.paths, quicksync.Options{
		Started: func(p *os.Process) {
			j := newBackgroundJob(p)
			_ = j.lowerPriority() // Playback comes first; without it, it only competes more.
			j.close()
		},
		Progress: func(done, total int) { percent.Store(int32(100 * done / total)) },
		Early: func(m timeline.TimeMap) {
			fmt.Printf("auto-sync first answer: %s elapsed_ms=%.0f\n", mapText(m), time.Since(t).Seconds()*1000)
			out <- autoFound{m: m}
		},
	})
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		fmt.Printf("auto-sync: not synced: %v (elapsed_ms=%.0f)\n", err, time.Since(t).Seconds()*1000)
	} else {
		fmt.Printf("auto-sync: %s, %d places agree, elapsed_ms=%.0f\n", mapText(r.Map), len(r.Spots), time.Since(t).Seconds()*1000)
		if err := pair.found(ctx, r.Map); err != nil {
			fmt.Printf("auto-sync warning: not stored: %v\n", err)
		}
	}
	out <- autoFound{m: r.Map, final: true, err: err}
}

func mapText(m timeline.TimeMap) string {
	s := fmt.Sprintf("speed %.6f", m.Scale)
	for _, v := range m.Segments {
		s += fmt.Sprintf(", from A %.3f shift %+.4f", v.From, v.Shift)
	}
	return s
}

// shiftText says where B is, in the strip's glyphs, with digits decimals.
func shiftText(shift, scale float64, digits int) string {
	text := "NO OFFSET"
	switch {
	case shift >= .0005:
		text = fmt.Sprintf("B %.*f S LATER", digits, shift)
	case shift <= -.0005:
		text = fmt.Sprintf("B %.*f S EARLIER", digits, -shift)
	}
	if scale != 1 {
		text += fmt.Sprintf(" AT %.3fx SPEED", scale)
	}
	return text
}

// syncedNotice announces the sync of the whole film.
func syncedNotice(f autoFound) string { return mapNotice("SYNCED", f.m) }

// mapNotice is word followed by how B lies to A.
func mapNotice(word string, m timeline.TimeMap) string {
	digits := 1
	if math.Abs(m.Segments[0].Shift) < 1 {
		digits = 3
	}
	text := word + " - " + shiftText(m.Segments[0].Shift, m.Scale, digits)
	switch n := len(m.Segments) - 1; {
	case n == 1:
		text += " - CHANGES ONCE"
	case n > 1:
		text += fmt.Sprintf(" - CHANGES %d TIMES", n)
	}
	return fitNotice(text, noticeMax)
}

// notSyncedNotice says why nothing was applied.
func notSyncedNotice(err error) string {
	if errors.Is(err, quicksync.ErrNoMatch) {
		return "NOT SYNCED - THE TWO DO NOT LOOK LIKE THE SAME FILM"
	}
	return "NOT SYNCED - COULD NOT READ BOTH FILES"
}
