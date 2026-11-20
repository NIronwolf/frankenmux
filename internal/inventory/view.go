// SPDX-License-Identifier: GPL-3.0-or-later

package inventory

import (
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/store"
)

// The types below are the --json output of `pair ls`, `pair show` and `queue`.
// Their field names are a stable interface: add fields, never rename or remove
// one. Times are RFC 3339 UTC; a file's mtime is also given as exact integers.

// FingerprintJSON is a content fingerprint.
type FingerprintJSON struct {
	Algorithm string `json:"algorithm"`
	Value     string `json:"value"`
}

// SourceJSON is one side of a pair. File, Changed and Why appear only where the
// file was checked (not in `pair ls`).
type SourceJSON struct {
	SourceID    int64            `json:"source_id"`
	Path        string           `json:"path"`
	Size        int64            `json:"size"`
	MTimeSec    int64            `json:"mtime_sec"`
	MTimeNsec   int64            `json:"mtime_nsec"`
	Fingerprint *FingerprintJSON `json:"fingerprint,omitempty"`
	File        FileState        `json:"file,omitempty"`
	ChangedBy   []string         `json:"changed_by,omitempty"`
	Why         string           `json:"why,omitempty"`
}

// DecisionJSON is a pair's current saved decision as the queue sees it.
// NeedsReconsideration and Reasons are the flag: it is worked out on every run
// from the files and the preferences, never stored, and it changes nothing.
type DecisionJSON struct {
	ID                   int64    `json:"id"`
	Seq                  int      `json:"seq"`
	Outcome              string   `json:"outcome"`
	Target               string   `json:"target,omitempty"`
	NeedsReconsideration bool     `json:"needs_reconsideration"`
	Reasons              []string `json:"reconsideration_reasons,omitempty"`
}

// PairJSON is one pair. State, Actionable and Decision appear only where states
// were worked out (not in `pair ls`); Decision only when the pair has a saved
// decision.
type PairJSON struct {
	ID         int64         `json:"id"`
	Title      string        `json:"title"`
	Created    string        `json:"created"`
	LastOpened string        `json:"last_opened,omitempty"`
	Archived   bool          `json:"archived"`
	State      State         `json:"state,omitempty"`
	Actionable *bool         `json:"actionable,omitempty"`
	Decision   *DecisionJSON `json:"decision,omitempty"`
	A          SourceJSON    `json:"a"`
	B          SourceJSON    `json:"b"`
}

// ProgressJSON is the queue's progress line as numbers.
type ProgressJSON struct {
	Decided int `json:"decided"`
	Total   int `json:"total"`
	// NeedsReconsideration counts the pairs that carry the flag, whatever their
	// queue state.
	NeedsReconsideration int           `json:"needs_reconsideration"`
	Line                 string        `json:"line"`
	ByState              map[State]int `json:"by_state"`
}

// QueueJSON is the --json output of `queue`. Pairs is ordered as the pairs were
// added; it holds only what the filters selected, Progress counts the whole
// queue (archived pairs excluded).
type QueueJSON struct {
	Progress ProgressJSON `json:"progress"`
	Pairs    []PairJSON   `json:"pairs"`
}

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func sourceJSON(s store.Source) SourceJSON {
	j := SourceJSON{SourceID: s.ID, Path: s.Path, Size: s.Size, MTimeSec: s.MTimeSec, MTimeNsec: s.MTimeNsec}
	if s.Fingerprint != "" {
		j.Fingerprint = &FingerprintJSON{Algorithm: s.FingerprintAlgorithm, Value: s.Fingerprint}
	}
	return j
}

func pairJSON(p store.Pair) PairJSON {
	j := PairJSON{ID: p.ID, Title: p.Title, Created: stamp(p.Created), Archived: p.Archived, A: sourceJSON(p.A), B: sourceJSON(p.B)}
	if p.Opened() {
		j.LastOpened = stamp(p.LastOpened)
	}
	return j
}

// ListJSON is the view of a pair in `pair ls`: no file checks.
func ListJSON(p store.Pair) PairJSON { return pairJSON(p) }

func (st SourceStatus) json() SourceJSON {
	j := sourceJSON(st.Source)
	j.File, j.ChangedBy, j.Why = st.File, st.ChangedBy, st.Why
	return j
}

// JSON is the view of an entry with its states.
func (e Entry) JSON() PairJSON {
	j := pairJSON(e.Pair)
	act := e.State.Actionable()
	j.State, j.Actionable = e.State, &act
	if v := e.Verdict; v.DecisionID != 0 {
		j.Decision = &DecisionJSON{ID: v.DecisionID, Seq: v.Seq, Outcome: v.Outcome, Target: v.Target,
			NeedsReconsideration: v.State == NeedsReconsideration, Reasons: v.Reasons}
	}
	j.A, j.B = e.A.json(), e.B.json()
	return j
}

// JSON is the view of a progress count.
func (p Progress) JSON() ProgressJSON {
	return ProgressJSON{Decided: p.Decided, Total: p.Total, NeedsReconsideration: p.Reconsider, Line: p.String(), ByState: p.ByState}
}

// JSON is the --json document of a queue view: the progress of the whole queue
// and the entries selected.
func (q Queue) JSON(shown Queue) QueueJSON {
	out := QueueJSON{Progress: q.Progress().JSON(), Pairs: make([]PairJSON, 0, len(shown))}
	for _, e := range shown {
		out.Pairs = append(out.Pairs, e.JSON())
	}
	return out
}
