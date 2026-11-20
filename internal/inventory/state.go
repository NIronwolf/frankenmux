// SPDX-License-Identifier: GPL-3.0-or-later

package inventory

import (
	"context"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/store"
)

// State is a pair's place in the review queue. The strings are the user-visible
// words and the values of "state" in --json output.
type State string

const (
	// StateNew: never opened.
	StateNew State = "new"
	// StateOpened: opened at least once, no decision yet.
	StateOpened State = "opened"
	// StateDecided: a decision was saved and still holds.
	StateDecided State = "decided"
	// StateNeedsReconsideration: a decision was saved but its sources or the
	// preferences it relied on changed since. (A pair whose source file is gone
	// shows StateSourceMissing instead, and carries the same flag: see
	// Entry.Verdict.)
	StateNeedsReconsideration State = "needs reconsideration"
	// StateSourceMissing: a source file is gone.
	StateSourceMissing State = "source missing"
	// StateSourceUnavailable: a source file cannot be checked right now.
	StateSourceUnavailable State = "source unavailable"
	// StateArchived: hidden from the queue by the user; its files are untouched.
	StateArchived State = "archived"
)

// DecisionState is what the decisions work tells the queue about one pair.
type DecisionState int

const (
	// NoDecision: nothing was decided for the pair.
	NoDecision DecisionState = iota
	// Decided: a decision was saved and still holds.
	Decided
	// NeedsReconsideration: a decision was saved, but its evidence is out of date.
	NeedsReconsideration
)

// Verdict is what a Decider says about one pair.
type Verdict struct {
	// State is NoDecision, Decided or NeedsReconsideration.
	State DecisionState
	// DecisionID and Seq name the pair's current saved decision; zero when there
	// is none. Outcome and Target are its outcome and, for restore-candidate and
	// removal-candidate, the side the label is about ("A" or "B"). They are set
	// even when State is NoDecision, for a decision that leaves the pair open
	// (an unresolved one), so the queue can still show it.
	DecisionID int64
	Seq        int
	Outcome    string
	Target     string
	// Reasons say why State is NeedsReconsideration, in plain words, one per
	// cause. They are worked out on every run and never stored.
	Reasons []string
}

// Decider says whether a pair has a decision. internal/decision implements it
// over frankenmux.db; it is given the already-checked sources so it can compare
// a decision's recorded evidence with what is on disk now. It is a flag only: a
// Decider never changes a decision, a pair or a file.
type Decider interface {
	Decide(ctx context.Context, p store.Pair, a, b SourceStatus) (Verdict, error)
}

// NoDecisions is the Decider for callers that do not read decisions: nothing is
// decided.
type NoDecisions struct{}

// Decide implements Decider.
func (NoDecisions) Decide(context.Context, store.Pair, SourceStatus, SourceStatus) (Verdict, error) {
	return Verdict{}, nil
}

// StateOf is the queue state of one pair. Precedence, highest first:
// archived; a missing source; an unavailable source; needs reconsideration;
// decided; opened; new. A pair whose file is gone shows that, even if it was
// decided, because that is what needs the user's attention.
func StateOf(p store.Pair, a, b SourceStatus, d DecisionState) State {
	switch {
	case p.Archived:
		return StateArchived
	case a.File == FileMissing || b.File == FileMissing:
		return StateSourceMissing
	case a.File == FileUnavailable || b.File == FileUnavailable:
		return StateSourceUnavailable
	case d == NeedsReconsideration:
		return StateNeedsReconsideration
	case d == Decided:
		return StateDecided
	case p.Opened():
		return StateOpened
	}
	return StateNew
}

// Actionable reports whether the user still has something to do with a pair in
// this state: everything except decided and archived pairs.
func (s State) Actionable() bool { return s != StateDecided && s != StateArchived }

// Openable reports whether a pair in this state can be opened in the comparator
// now: its files are there.
func (s State) Openable() bool {
	return s == StateNew || s == StateOpened || s == StateNeedsReconsideration
}
