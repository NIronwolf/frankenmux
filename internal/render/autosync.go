// SPDX-License-Identifier: GPL-3.0-or-later

package render

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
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
	m      timeline.TimeMap
	final  bool
	cached bool
	err    error
}

// pairRecord is the stored answer for a pair. Raise pairSchema when finding or
// reading it changes enough that old answers should not be used.
type pairRecord struct {
	Schema int              `json:"schema"`
	Map    timeline.TimeMap `json:"map"`
}

const pairSchema = 2

// LoadPairSync reads the stored sync of a pair, if it has one: how B's time
// follows from A's over the whole film. It is there for other code too, such as
// placing an audio or subtitle track of one file on the pictures of the other.
func LoadPairSync(ctx context.Context, store TimingStore, paths [2]string) (timeline.TimeMap, bool) {
	if store == nil {
		return timeline.TimeMap{}, false
	}
	e, err := store.Pair(ctx, paths)
	if err != nil {
		return timeline.TimeMap{}, false
	}
	b, ok := e.Load(levelPair)
	var r pairRecord
	if !ok || json.Unmarshal(b, &r) != nil || r.Schema != pairSchema || r.Map.Validate() != nil {
		return timeline.TimeMap{}, false
	}
	return r.Map, true
}

func savePairSync(ctx context.Context, store TimingStore, paths [2]string, m timeline.TimeMap) error {
	if store == nil {
		return nil
	}
	e, err := store.Pair(ctx, paths)
	if err != nil {
		return err
	}
	b, err := json.Marshal(pairRecord{pairSchema, m})
	if err != nil {
		return err
	}
	return e.Save(levelPair, b)
}

// autoSync answers on out, and closes done when it no longer reads the files.
// percent follows the places compared; it stays as it is for a stored answer.
func autoSync(ctx context.Context, paths [2]string, store TimingStore, percent *atomic.Int32, out chan<- autoFound, done chan<- struct{}) {
	defer close(done)
	if m, ok := LoadPairSync(ctx, store, paths); ok {
		out <- autoFound{m: m, final: true, cached: true}
		return
	}
	t := time.Now()
	r, err := quicksync.Find(ctx, paths, quicksync.Options{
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
		if err := savePairSync(ctx, store, paths, r.Map); err != nil {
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
func syncedNotice(f autoFound) string {
	digits := 1
	if math.Abs(f.m.Segments[0].Shift) < 1 {
		digits = 3
	}
	text := "SYNCED - " + shiftText(f.m.Segments[0].Shift, f.m.Scale, digits)
	switch n := len(f.m.Segments) - 1; {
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
