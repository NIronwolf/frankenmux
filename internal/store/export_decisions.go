// SPDX-License-Identifier: GPL-3.0-or-later

package store

import (
	"context"
	"encoding/json"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/sqlitex"
)

// The types below are the JSON of a decision: one element of "decisions" in
// `frankenmux export`, and the "decision" of `frankenmux decision show --json`.
// Their field names are a stable interface: add fields, never rename or remove
// one.

// ExportDecision is a saved decision with its evidence. Current is true for a
// pair's latest decision. Supersedes is the id of the decision it replaced, or
// absent for a pair's first.
type ExportDecision struct {
	ID         int64                  `json:"id"`
	PairID     int64                  `json:"pair_id"`
	Seq        int                    `json:"seq"`
	Supersedes int64                  `json:"supersedes,omitempty"`
	Current    bool                   `json:"current"`
	Created    string                 `json:"created"`
	Outcome    string                 `json:"outcome"`
	Target     string                 `json:"target,omitempty"`
	Note       string                 `json:"note"`
	Selections []ExportSelection      `json:"selections"`
	Overrides  []ExportOverride       `json:"overrides"`
	Sources    []ExportDecisionSide   `json:"sources"`
	Evidence   ExportDecisionEvidence `json:"evidence"`
}

// ExportSelection is one component chosen for the merged file.
type ExportSelection struct {
	Kind  string `json:"kind"`
	Side  string `json:"side"`
	Index int    `json:"index"`
}

// ExportOverride is a user judgment about one stream.
type ExportOverride struct {
	Kind  string `json:"kind"`
	Side  string `json:"side"`
	Index int    `json:"index"`
	Field string `json:"field"`
	Value string `json:"value"`
	// Basis is always "judgment": an override is the user's word, not a fact
	// read from the file.
	Basis string `json:"basis"`
}

// ExportDecisionSide is the identity, fingerprint and probe of one source as
// the decision saw it. Probe is the full probe document; `decision history`
// leaves it out.
type ExportDecisionSide struct {
	Side                 string          `json:"side"`
	SourceID             int64           `json:"source_id"`
	Path                 string          `json:"path"`
	Size                 int64           `json:"size"`
	MTimeSec             int64           `json:"mtime_sec"`
	MTimeNsec            int64           `json:"mtime_nsec"`
	FingerprintAlgorithm string          `json:"fingerprint_algorithm"`
	Fingerprint          string          `json:"fingerprint"`
	FFprobeVersion       string          `json:"ffprobe_version,omitempty"`
	ProbeSchemaVersion   int             `json:"probe_schema_version"`
	Probe                json.RawMessage `json:"probe,omitempty"`
}

// ExportDecisionEvidence is what the decision relied on besides the files.
type ExportDecisionEvidence struct {
	SchemaVersion         int             `json:"schema_version"`
	FrankenmuxVersion     string          `json:"frankenmux_version"`
	RecommendRulesVersion int             `json:"recommend_rules_version"`
	PreferencesRevision   int             `json:"preferences_revision"`
	PreferencesHash       string          `json:"preferences_hash"`
	Preservation          json.RawMessage `json:"preservation"`
	ComparisonProfile     json.RawMessage `json:"comparison_profile"`
	OriginalLanguage      string          `json:"original_language,omitempty"`
	Recommendation        json.RawMessage `json:"recommendation"`
}

// Export returns the decision as its JSON document. With probes false the probe
// documents are left out (they are the bulk of it).
func (d Decision) Export(probes bool) ExportDecision {
	e := ExportDecision{
		ID: d.ID, PairID: d.PairID, Seq: d.Seq, Supersedes: d.Supersedes, Current: d.Current,
		Created: ts(d.Created.Unix()), Outcome: d.Outcome, Target: d.Target, Note: d.Note,
		Selections: []ExportSelection{}, Overrides: []ExportOverride{}, Sources: []ExportDecisionSide{},
		Evidence: ExportDecisionEvidence{
			SchemaVersion: d.Evidence.SchemaVersion, FrankenmuxVersion: d.Evidence.FrankenmuxVersion,
			RecommendRulesVersion: d.Evidence.RecommendRulesVersion,
			PreferencesRevision:   d.Evidence.PreferencesRevision, PreferencesHash: d.Evidence.PreferencesHash,
			Preservation: d.Evidence.Preservation, ComparisonProfile: d.Evidence.ComparisonProfile,
			OriginalLanguage: d.Evidence.OriginalLanguage, Recommendation: d.Evidence.Recommendation,
		},
	}
	for _, s := range d.Selections {
		e.Selections = append(e.Selections, ExportSelection(s))
	}
	for _, o := range d.Overrides {
		e.Overrides = append(e.Overrides, ExportOverride{Kind: o.Kind, Side: o.Side, Index: o.Index, Field: o.Field, Value: o.Value, Basis: "judgment"})
	}
	for _, s := range d.Sources {
		x := ExportDecisionSide{
			Side: s.Side, SourceID: s.SourceID, Path: s.Path, Size: s.Size, MTimeSec: s.MTimeSec, MTimeNsec: s.MTimeNsec,
			FingerprintAlgorithm: s.FingerprintAlgorithm, Fingerprint: s.Fingerprint,
			FFprobeVersion: s.FFprobeVersion, ProbeSchemaVersion: s.ProbeSchemaVersion,
		}
		if probes {
			x.Probe = s.Probe
		}
		e.Sources = append(e.Sources, x)
	}
	return e
}

// allDecisions reads every decision with its parts, ordered by id, inside the
// caller's read transaction.
func allDecisions(ctx context.Context, q sqlitex.Querier) ([]Decision, error) {
	rows, err := q.QueryContext(ctx, decisionSelect+` ORDER BY d.id`)
	if err != nil {
		return nil, err
	}
	var out []Decision
	for rows.Next() {
		d, err := scanDecisionRow(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, d)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		if err := loadDecisionParts(ctx, q, &out[i]); err != nil {
			return nil, err
		}
	}
	return out, nil
}
