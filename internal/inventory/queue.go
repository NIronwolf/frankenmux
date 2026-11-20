// SPDX-License-Identifier: GPL-3.0-or-later

package inventory

import (
	"context"
	"fmt"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/store"
)

// Entry is one pair with the checked state of its files and its queue state.
type Entry struct {
	Pair  store.Pair
	A, B  SourceStatus
	State State
	// Verdict is what the Decider said. Its State can be NeedsReconsideration
	// while State is source missing: a missing file wins the queue state, and
	// the reconsideration flag is carried alongside it.
	Verdict Verdict
}

// Reconsider reports whether the pair carries the reconsideration flag, whatever
// its queue state is.
func (e Entry) Reconsider() bool { return e.Verdict.State == NeedsReconsideration }

// Queue is every pair, archived ones included, in the order they were added.
type Queue []Entry

// Build checks the files of every pair and works out each queue state. A source
// shared by several pairs is checked once. It reads file metadata only, and it
// checks ctx before every source, so a cancel stops it before the next stat
// (one already in flight is up to the operating system).
func Build(ctx context.Context, pairs []store.Pair, c Checker, d Decider) (Queue, error) {
	if d == nil {
		d = NoDecisions{}
	}
	seen := map[int64]SourceStatus{}
	check := func(s store.Source) (SourceStatus, error) {
		if st, ok := seen[s.ID]; ok {
			return st, nil
		}
		if err := ctx.Err(); err != nil {
			return SourceStatus{}, err
		}
		st := c.Check(s)
		seen[s.ID] = st
		return st, nil
	}
	q := make(Queue, 0, len(pairs))
	for _, p := range pairs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		a, err := check(p.A)
		if err != nil {
			return nil, err
		}
		b, err := check(p.B)
		if err != nil {
			return nil, err
		}
		var v Verdict
		if !p.Archived {
			var err error
			if v, err = d.Decide(ctx, p, a, b); err != nil {
				return nil, fmt.Errorf("pair %d: %w", p.ID, err)
			}
		}
		q = append(q, Entry{Pair: p, A: a, B: b, State: StateOf(p, a, b, v.State), Verdict: v})
	}
	return q, nil
}

// Progress counts the queue: Total pairs that are not archived, Decided of them
// decided. "12 of 40 decided" is Decided of Total.
type Progress struct {
	Decided, Total int
	// Reconsider counts the non-archived pairs that carry the reconsideration
	// flag, including those whose queue state is source missing.
	Reconsider int
	// ByState counts the non-archived pairs by state.
	ByState map[State]int
}

// Progress reports the queue's progress. Archived pairs are not counted.
func (q Queue) Progress() Progress {
	p := Progress{ByState: map[State]int{}}
	for _, e := range q {
		if e.State == StateArchived {
			continue
		}
		p.Total++
		p.ByState[e.State]++
		if e.Reconsider() {
			p.Reconsider++
		}
		if e.State == StateDecided {
			p.Decided++
		}
	}
	return p
}

// String is the progress line.
func (p Progress) String() string { return fmt.Sprintf("%d of %d decided", p.Decided, p.Total) }

// Filter selects the entries to show. Archived pairs are hidden unless
// includeArchived; with actionableOnly, decided pairs are hidden too (and
// archived pairs stay hidden whatever includeArchived says: they are never
// actionable).
func (q Queue) Filter(actionableOnly, includeArchived bool) Queue {
	out := Queue{}
	for _, e := range q {
		switch {
		case e.State == StateArchived && (actionableOnly || !includeArchived):
		case actionableOnly && !e.State.Actionable():
		default:
			out = append(out, e)
		}
	}
	return out
}

// Next picks the pair to review next: the first actionable pair after the one
// opened most recently, in the order pairs were added, wrapping to the start
// when there is none after it. With no pair ever opened it is the first
// actionable pair.
//
// A pair that cannot be opened because a source file is missing or unavailable
// is skipped, and counted in skipped: stopping on it would make "next" return
// the same pair forever, since a pair that cannot be opened is never marked
// opened. "Most recently" is by last_opened (whole seconds), with the later
// added pair winning a tie.
func (q Queue) Next() (e Entry, skipped int, ok bool) {
	last := -1
	for i, en := range q {
		if !en.Pair.Opened() {
			continue
		}
		if last < 0 || !en.Pair.LastOpened.Before(q[last].Pair.LastOpened) {
			last = i
		}
	}
	for _, en := range q {
		if en.State.Actionable() && !en.State.Openable() {
			skipped++
		}
	}
	for n := 1; n <= len(q); n++ {
		en := q[(last+n)%len(q)]
		if en.State.Openable() {
			return en, skipped, true
		}
	}
	return Entry{}, skipped, false
}
