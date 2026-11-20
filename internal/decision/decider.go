// SPDX-License-Identifier: GPL-3.0-or-later

package decision

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/inventory"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/recommend"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/settings"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/store"
)

// maxDiffs bounds how many differences a reconsideration reason spells out.
const maxDiffs = 4

// Decider implements inventory.Decider over the saved decisions. It reads
// frankenmux.db once, when it is made; it needs no cache, runs no ffprobe and
// reads no media file: the sources arrive already checked, by their metadata
// only. It writes nothing and flags only.
//
// A pair with a concluded decision is Decided, unless one of these holds, in
// which case it is NeedsReconsideration with the reasons:
//
//   - a source is missing;
//   - a source's identity (size or modification time) is not the one the
//     decision recorded, or, where the file matches the stored row, its
//     fingerprint differs from the decision's;
//   - the preservation preferences are not the ones the decision was made under
//     and the proposal for this pair would now be different. The two proposals
//     are both worked out now, with the current rules, from the probes the
//     decision saved: the one under the decision's preference snapshot and the
//     one under today's preferences. A preference change that leaves them equal
//     flags nothing.
//
// An unresolved decision does not settle the pair, so the pair stays open and is
// never flagged.
type Decider struct {
	s     *store.Store
	cur   settings.PreferencesVersion
	prefs settings.Preservation
	sums  map[int64]store.DecisionSummary
}

// NewDecider reads the current decision of every pair and keeps the preferences
// in use now.
func NewDecider(ctx context.Context, s *store.Store, cur *settings.Settings) (*Decider, error) {
	sums, err := s.CurrentDecisionSummaries(ctx)
	if err != nil {
		return nil, fmt.Errorf("read decisions: %w", err)
	}
	return &Decider{s: s, cur: cur.Preferences(), prefs: cur.Preservation, sums: sums}, nil
}

// Decide implements inventory.Decider.
func (d *Decider) Decide(ctx context.Context, p store.Pair, a, b inventory.SourceStatus) (inventory.Verdict, error) {
	sum, ok := d.sums[p.ID]
	if !ok {
		return inventory.Verdict{}, nil
	}
	v := inventory.Verdict{DecisionID: sum.ID, Seq: sum.Seq, Outcome: sum.Outcome, Target: sum.Target}
	if Outcome(sum.Outcome) == Unresolved {
		return v, nil
	}
	reasons := SourceReasons(sum, [2]inventory.SourceStatus{a, b})
	if sum.PreferencesHash != d.cur.Hash {
		r, err := d.preferenceReason(ctx, sum)
		if err != nil {
			return inventory.Verdict{}, fmt.Errorf("decision %d: %w", sum.ID, err)
		}
		if r != "" {
			reasons = append(reasons, r)
		}
	}
	v.State, v.Reasons = inventory.Decided, reasons
	if len(reasons) > 0 {
		v.State = inventory.NeedsReconsideration
	}
	return v, nil
}

// SourceReasons says what is wrong with the sources of a decision, comparing
// each file's identity now with the identity the decision recorded: a missing
// file, a changed size or modification time, or a fingerprint that differs. A
// file that cannot be checked right now (an unmounted share) is not a reason:
// nothing is known. It uses file metadata only.
func SourceReasons(sum store.DecisionSummary, now [2]inventory.SourceStatus) []string {
	var out []string
	for i, st := range now {
		side := [2]string{"A", "B"}[i]
		rec := sum.Sources[i]
		switch st.File {
		case inventory.FileMissing:
			out = append(out, fmt.Sprintf("source %s is missing", side))
		case inventory.FileOK, inventory.FileChanged:
			var diff []string
			if st.Current.Size != rec.Size {
				diff = append(diff, "size")
			}
			if st.Current.MTimeSec != rec.MTimeSec || st.Current.MTimeNsec != rec.MTimeNsec {
				diff = append(diff, "modification time")
			}
			switch {
			case len(diff) > 0:
				verb := "differs"
				if len(diff) > 1 {
					verb = "differ"
				}
				out = append(out, fmt.Sprintf("source %s changed since the decision (%s %s)", side, strings.Join(diff, " and "), verb))
			case st.File == inventory.FileOK && st.Source.Fingerprint != "" &&
				st.Source.FingerprintAlgorithm == rec.FingerprintAlgorithm && st.Source.Fingerprint != rec.Fingerprint:
				out = append(out, fmt.Sprintf("source %s has a different content fingerprint than the decision recorded", side))
			}
		}
	}
	return out
}

// preferenceReason works out whether today's preferences make a different
// proposal for the decided pair. It returns "" when they do not.
func (d *Decider) preferenceReason(ctx context.Context, sum store.DecisionSummary) (string, error) {
	dec, err := d.s.GetDecision(ctx, sum.ID)
	if err != nil {
		return "", err
	}
	then, now, err := Recompute(dec, d.prefs)
	if err != nil {
		return fmt.Sprintf("the preferences changed and the decision's saved evidence could not be re-evaluated (%v)", err), nil
	}
	diffs := then.Diff(now)
	if len(diffs) == 0 {
		return "", nil
	}
	more := ""
	if len(diffs) > maxDiffs {
		more = fmt.Sprintf("; and %d more", len(diffs)-maxDiffs)
		diffs = diffs[:maxDiffs]
	}
	return fmt.Sprintf("the preferences changed (revision %d → %d) and the recommendation for this pair now differs: %s%s",
		sum.PreferencesRevision, d.cur.Revision, strings.Join(diffs, "; "), more), nil
}

// Recompute works out the proposal the decision was made under and the proposal
// for the same two probed sources under the preferences given now. Both come
// from the probes the decision saved, with the current rules, so a change of
// preferences is the only difference between them. The original language is the
// one the decision recorded.
func Recompute(dec store.Decision, now settings.Preservation) (then, current recommend.Digest, err error) {
	var snap settings.Preservation
	if err := json.Unmarshal(dec.Evidence.Preservation, &snap); err != nil {
		return then, current, fmt.Errorf("saved preferences: %w", err)
	}
	var srcs [2]media.Source
	for i := range srcs {
		if err := json.Unmarshal(dec.Sources[i].Probe, &srcs[i]); err != nil {
			return then, current, fmt.Errorf("saved probe of %s: %w", dec.Sources[i].Side, err)
		}
	}
	propose := func(p settings.Preservation) (recommend.Digest, error) {
		r, err := recommend.Propose(recommend.Input{A: srcs[0], B: srcs[1], Prefs: p, OriginalLanguage: dec.Evidence.OriginalLanguage})
		if err != nil {
			return recommend.Digest{}, err
		}
		return r.Digest(), nil
	}
	if then, err = propose(snap); err != nil {
		return then, current, err
	}
	current, err = propose(now)
	return then, current, err
}
