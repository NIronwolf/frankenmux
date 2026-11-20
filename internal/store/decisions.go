// SPDX-License-Identifier: GPL-3.0-or-later

package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/sqlitex"
)

// Decisions are append-only (docs/schema.md, version 2). A new decision for a
// pair does not change the old one: it takes the next sequence number and names
// the one before it in supersedes. The current decision of a pair is the one
// with the highest seq. Triggers in the database abort every UPDATE and DELETE
// on the decision tables, so the rule holds for any program that opens the
// file, not only this code.
//
// The store keeps the evidence as the caller gave it: the probe documents and
// the preference and recommendation snapshots are JSON the store checks is
// valid and otherwise never interprets. What they mean is internal/decision's.

// Outcome strings, as stored.
const (
	OutcomeMerge            = "merge"
	OutcomeKeepBoth         = "keep-both"
	OutcomeRestoreCandidate = "restore-candidate"
	OutcomeRemovalCandidate = "removal-candidate"
	OutcomeUnresolved       = "unresolved"
	OutcomeSkip             = "skip"
)

// DecisionSource is one side of a decision: the identity of the file the
// decision was made on, its fingerprint and the probe it relied on. The path is
// a copy, so the decision stays readable whatever later happens to the sources
// row.
type DecisionSource struct {
	Side                 string // "A" or "B"
	SourceID             int64
	Path                 string
	Size                 int64
	MTimeSec, MTimeNsec  int64
	FingerprintAlgorithm string
	Fingerprint          string
	FFprobeVersion       string // "" when the probe did not say
	ProbeSchemaVersion   int
	Probe                json.RawMessage // the media.Source document
}

// DecisionSelection is one component chosen for the merged file: kind is
// video, audio, subtitle or chapters; side A or B; index ffprobe's stream index
// (-1 for chapters). The selections of a decision keep the order they were given.
type DecisionSelection struct {
	Kind  string
	Side  string
	Index int
}

// DecisionOverride is a user judgment about one stream: its language or role.
type DecisionOverride struct {
	Kind  string // audio or subtitle
	Side  string
	Index int
	Field string // language or role
	Value string
}

// DecisionEvidence is what the decision relied on besides the files.
type DecisionEvidence struct {
	SchemaVersion         int
	FrankenmuxVersion     string
	RecommendRulesVersion int
	PreferencesRevision   int
	PreferencesHash       string
	Preservation          json.RawMessage // snapshot of the preservation group
	ComparisonProfile     json.RawMessage
	OriginalLanguage      string          // normalized code, "" when none was given
	Recommendation        json.RawMessage // the digest of the proposal it was made under
}

// DecisionInput is a decision to save.
type DecisionInput struct {
	PairID     int64
	Outcome    string
	Target     string // "A" or "B"; required for restore-candidate and removal-candidate, else empty
	Note       string
	Sources    [2]DecisionSource // A, then B
	Selections []DecisionSelection
	Overrides  []DecisionOverride
	Evidence   DecisionEvidence
}

// Decision is a saved decision with everything it recorded.
type Decision struct {
	ID         int64
	PairID     int64
	Seq        int   // 1 for a pair's first decision
	Supersedes int64 // id of the decision before it, 0 for the first
	Created    time.Time
	Outcome    string
	Target     string
	Note       string
	Sources    [2]DecisionSource
	Selections []DecisionSelection
	Overrides  []DecisionOverride
	Evidence   DecisionEvidence
	// Current is true for the pair's latest decision. It is worked out when the
	// decision is read, never stored: a later decision does not touch this one.
	Current bool
}

// DecisionSummary is what the queue needs from a pair's current decision,
// without the probes and snapshots.
type DecisionSummary struct {
	ID, PairID          int64
	Seq                 int
	Outcome, Target     string
	Created             time.Time
	Sources             [2]DecisionSource // Probe is nil
	PreferencesRevision int
	PreferencesHash     string
}

// ErrDecisionInvalid is wrapped by AddDecision for a decision that is not
// complete or not consistent. Nothing was written.
var ErrDecisionInvalid = errors.New("invalid decision")

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrDecisionInvalid, fmt.Sprintf(format, a...))
}

func (in DecisionInput) check() error {
	switch in.Outcome {
	case OutcomeMerge, OutcomeKeepBoth, OutcomeUnresolved, OutcomeSkip:
		if in.Target != "" {
			return invalid("outcome %s takes no target", in.Outcome)
		}
	case OutcomeRestoreCandidate, OutcomeRemovalCandidate:
		if in.Target != "A" && in.Target != "B" {
			return invalid("outcome %s needs a target, A or B", in.Outcome)
		}
	default:
		return invalid("unknown outcome %q", in.Outcome)
	}
	if in.Outcome != OutcomeMerge && len(in.Selections) > 0 {
		return invalid("only a merge has component selections")
	}
	for i, s := range in.Sources {
		side := [2]string{"A", "B"}[i]
		switch {
		case s.Side != side:
			return invalid("source %d is side %q, want %q", i, s.Side, side)
		case s.SourceID < 1 || s.Path == "":
			return invalid("source %s has no identity", side)
		case s.FingerprintAlgorithm == "" || s.Fingerprint == "":
			return invalid("source %s has no fingerprint", side)
		case !json.Valid(s.Probe):
			return invalid("source %s has no probe document", side)
		}
	}
	e := in.Evidence
	switch {
	case e.SchemaVersion < 1 || e.FrankenmuxVersion == "" || e.PreferencesHash == "":
		return invalid("the evidence is incomplete")
	case !json.Valid(e.Preservation) || !json.Valid(e.ComparisonProfile) || !json.Valid(e.Recommendation):
		return invalid("the evidence snapshots are not JSON")
	}
	return nil
}

// AddDecision saves a decision for a pair and returns it, as read back. It is
// one write transaction: the next sequence number is taken under the write
// lock, so two instances deciding the same pair at once get seq n and n+1, never
// the same one, and the later one supersedes the earlier. It fails with
// ErrNotFound if the pair does not exist and with ErrDecisionInvalid if the
// decision is incomplete.
func (s *Store) AddDecision(ctx context.Context, in DecisionInput) (Decision, error) {
	if err := in.check(); err != nil {
		return Decision{}, err
	}
	now := s.now().Unix()
	var id int64
	err := s.x.Write(ctx, func(tx *sql.Tx) error {
		var exists int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM pairs WHERE id = ?`, in.PairID).Scan(&exists); err != nil {
			return err
		}
		if exists == 0 {
			return ErrNotFound
		}
		var prev sql.NullInt64
		var seq int
		err := tx.QueryRowContext(ctx,
			`SELECT id, seq FROM decisions WHERE pair_id = ? ORDER BY seq DESC LIMIT 1`, in.PairID).Scan(&prev, &seq)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		var target any
		if in.Target != "" {
			target = in.Target
		}
		if err := tx.QueryRowContext(ctx, `
			INSERT INTO decisions(pair_id, seq, supersedes, created, outcome, target, note)
			VALUES(?, ?, ?, ?, ?, ?, ?) RETURNING id`,
			in.PairID, seq+1, prev, now, in.Outcome, target, in.Note).Scan(&id); err != nil {
			return err
		}
		for _, src := range in.Sources {
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO decision_sources(decision_id, side, source_id, path, size, mtime_sec, mtime_nsec,
					fingerprint_algorithm, fingerprint, ffprobe_version, probe_schema_version, probe_json)
				VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				id, src.Side, src.SourceID, src.Path, src.Size, src.MTimeSec, src.MTimeNsec,
				src.FingerprintAlgorithm, src.Fingerprint, src.FFprobeVersion, src.ProbeSchemaVersion, string(src.Probe)); err != nil {
				return err
			}
		}
		e := in.Evidence
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO decision_evidence(decision_id, evidence_schema, frankenmux_version, recommend_rules_version,
				preferences_revision, preferences_hash, preservation_json, comparison_profile_json, original_language, recommendation_json)
			VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			id, e.SchemaVersion, e.FrankenmuxVersion, e.RecommendRulesVersion, e.PreferencesRevision, e.PreferencesHash,
			string(e.Preservation), string(e.ComparisonProfile), e.OriginalLanguage, string(e.Recommendation)); err != nil {
			return err
		}
		for i, sel := range in.Selections {
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO decision_selections(decision_id, position, kind, side, stream_index) VALUES(?, ?, ?, ?, ?)`,
				id, i, sel.Kind, sel.Side, sel.Index); err != nil {
				return err
			}
		}
		for i, o := range in.Overrides {
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO decision_overrides(decision_id, position, kind, side, stream_index, field, value) VALUES(?, ?, ?, ?, ?, ?, ?)`,
				id, i, o.Kind, o.Side, o.Index, o.Field, o.Value); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		if strings.Contains(err.Error(), "FOREIGN KEY") {
			return Decision{}, invalid("%v", err)
		}
		return Decision{}, err
	}
	return s.GetDecision(ctx, id)
}

const decisionSelect = `
	SELECT d.id, d.pair_id, d.seq, coalesce(d.supersedes, 0), d.created, d.outcome, coalesce(d.target, ''), d.note,
	       d.seq = (SELECT max(seq) FROM decisions WHERE pair_id = d.pair_id)
	FROM decisions d`

func scanDecisionRow(r scanner) (Decision, error) {
	var d Decision
	var created int64
	err := r.Scan(&d.ID, &d.PairID, &d.Seq, &d.Supersedes, &created, &d.Outcome, &d.Target, &d.Note, &d.Current)
	d.Created = time.Unix(created, 0).UTC()
	return d, err
}

// loadDecisionParts fills in a decision's sources, evidence, selections and
// overrides. It runs inside the caller's read transaction.
func loadDecisionParts(ctx context.Context, q sqlitex.Querier, d *Decision) error {
	rows, err := q.QueryContext(ctx, `
		SELECT side, source_id, path, size, mtime_sec, mtime_nsec, fingerprint_algorithm, fingerprint,
		       ffprobe_version, probe_schema_version, probe_json
		FROM decision_sources WHERE decision_id = ? ORDER BY side`, d.ID)
	if err != nil {
		return err
	}
	n := 0
	for rows.Next() {
		var s DecisionSource
		var probe string
		if err := rows.Scan(&s.Side, &s.SourceID, &s.Path, &s.Size, &s.MTimeSec, &s.MTimeNsec, &s.FingerprintAlgorithm,
			&s.Fingerprint, &s.FFprobeVersion, &s.ProbeSchemaVersion, &probe); err != nil {
			rows.Close()
			return err
		}
		s.Probe = json.RawMessage(probe)
		if n < 2 {
			d.Sources[n] = s
		}
		n++
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if n != 2 {
		return fmt.Errorf("decision %d has %d sources, want 2", d.ID, n)
	}
	var pres, cmp, rec string
	e := &d.Evidence
	if err := q.QueryRowContext(ctx, `
		SELECT evidence_schema, frankenmux_version, recommend_rules_version, preferences_revision, preferences_hash,
		       preservation_json, comparison_profile_json, original_language, recommendation_json
		FROM decision_evidence WHERE decision_id = ?`, d.ID).Scan(&e.SchemaVersion, &e.FrankenmuxVersion,
		&e.RecommendRulesVersion, &e.PreferencesRevision, &e.PreferencesHash, &pres, &cmp, &e.OriginalLanguage, &rec); err != nil {
		return fmt.Errorf("decision %d evidence: %w", d.ID, err)
	}
	e.Preservation, e.ComparisonProfile, e.Recommendation = json.RawMessage(pres), json.RawMessage(cmp), json.RawMessage(rec)

	rows, err = q.QueryContext(ctx,
		`SELECT kind, side, stream_index FROM decision_selections WHERE decision_id = ? ORDER BY position`, d.ID)
	if err != nil {
		return err
	}
	for rows.Next() {
		var s DecisionSelection
		if err := rows.Scan(&s.Kind, &s.Side, &s.Index); err != nil {
			rows.Close()
			return err
		}
		d.Selections = append(d.Selections, s)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	rows, err = q.QueryContext(ctx,
		`SELECT kind, side, stream_index, field, value FROM decision_overrides WHERE decision_id = ? ORDER BY position`, d.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var o DecisionOverride
		if err := rows.Scan(&o.Kind, &o.Side, &o.Index, &o.Field, &o.Value); err != nil {
			return err
		}
		d.Overrides = append(d.Overrides, o)
	}
	return rows.Err()
}

// GetDecision returns one decision by its id, or ErrNotFound.
func (s *Store) GetDecision(ctx context.Context, id int64) (Decision, error) {
	var d Decision
	err := s.read(ctx, func(q sqlitex.Querier) error {
		d = Decision{}
		var err error
		d, err = scanDecisionRow(q.QueryRowContext(ctx, decisionSelect+` WHERE d.id = ?`, id))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return loadDecisionParts(ctx, q, &d)
	})
	return d, err
}

// DecisionHistory returns every decision of a pair, oldest first, from one
// consistent snapshot. A pair that has none gets an empty list; a pair that does
// not exist gets ErrNotFound.
func (s *Store) DecisionHistory(ctx context.Context, pairID int64) ([]Decision, error) {
	var out []Decision
	err := s.read(ctx, func(q sqlitex.Querier) error {
		out = out[:0]
		var n int
		if err := q.QueryRowContext(ctx, `SELECT count(*) FROM pairs WHERE id = ?`, pairID).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return ErrNotFound
		}
		rows, err := q.QueryContext(ctx, decisionSelect+` WHERE d.pair_id = ? ORDER BY d.seq`, pairID)
		if err != nil {
			return err
		}
		for rows.Next() {
			d, err := scanDecisionRow(rows)
			if err != nil {
				rows.Close()
				return err
			}
			out = append(out, d)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for i := range out {
			if err := loadDecisionParts(ctx, q, &out[i]); err != nil {
				return err
			}
		}
		return nil
	})
	return out, err
}

// CurrentDecision returns the pair's latest decision; ok is false if it has none.
func (s *Store) CurrentDecision(ctx context.Context, pairID int64) (d Decision, ok bool, err error) {
	err = s.read(ctx, func(q sqlitex.Querier) error {
		d, ok = Decision{}, false
		var err error
		d, err = scanDecisionRow(q.QueryRowContext(ctx, decisionSelect+` WHERE d.pair_id = ? ORDER BY d.seq DESC LIMIT 1`, pairID))
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		ok = true
		return loadDecisionParts(ctx, q, &d)
	})
	return d, ok, err
}

// CurrentDecisionSummaries returns the current decision of every pair that has
// one, keyed by pair id, without the probes and snapshots: it is what the queue
// reads on every run.
func (s *Store) CurrentDecisionSummaries(ctx context.Context) (map[int64]DecisionSummary, error) {
	out := map[int64]DecisionSummary{}
	err := s.read(ctx, func(q sqlitex.Querier) error {
		clear(out)
		rows, err := q.QueryContext(ctx, `
			SELECT d.id, d.pair_id, d.seq, d.created, d.outcome, coalesce(d.target, ''),
			       e.preferences_revision, e.preferences_hash,
			       s.side, s.source_id, s.size, s.mtime_sec, s.mtime_nsec, s.fingerprint_algorithm, s.fingerprint
			FROM decisions d
			JOIN decision_evidence e ON e.decision_id = d.id
			JOIN decision_sources s ON s.decision_id = d.id
			WHERE d.seq = (SELECT max(seq) FROM decisions WHERE pair_id = d.pair_id)
			ORDER BY d.pair_id, s.side`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var sum DecisionSummary
			var created int64
			var src DecisionSource
			if err := rows.Scan(&sum.ID, &sum.PairID, &sum.Seq, &created, &sum.Outcome, &sum.Target,
				&sum.PreferencesRevision, &sum.PreferencesHash,
				&src.Side, &src.SourceID, &src.Size, &src.MTimeSec, &src.MTimeNsec, &src.FingerprintAlgorithm, &src.Fingerprint); err != nil {
				return err
			}
			if cur, ok := out[sum.PairID]; ok {
				sum = cur
			}
			sum.Created = time.Unix(created, 0).UTC()
			if src.Side == "A" {
				sum.Sources[0] = src
			} else {
				sum.Sources[1] = src
			}
			out[sum.PairID] = sum
		}
		return rows.Err()
	})
	return out, err
}
