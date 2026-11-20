// SPDX-License-Identifier: GPL-3.0-or-later

package decision

import (
	"encoding/json"
	"errors"
	"fmt"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/buildinfo"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cache"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/inventory"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/recommend"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/settings"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/store"
)

// EvidenceSchema is the version of the evidence snapshot a decision keeps (the
// layout of decision_evidence and of the JSON documents in it). Bump it when a
// snapshot's shape changes; old decisions keep the version they were saved with.
const EvidenceSchema = 1

// ProfileVersion is the version of the comparison profile document.
const ProfileVersion = 1

// ComparisonProfile is what the comparison depends on besides the preservation
// preferences and the probes: the comparison settings group, and the version of
// the rules that turn probes and preferences into a proposal. Schema 1 of
// settings.json has no comparison keys yet, so the group is empty; when keys
// appear they are recorded here from the first decision that sees them.
type ComparisonProfile struct {
	Version        int                 `json:"version"`
	Settings       settings.Comparison `json:"settings"`
	RecommendRules int                 `json:"recommend_rules"`
}

// Side is everything a decision records about one source: the row it is stored
// under, the identity and fingerprint of the file as it was read, and its probe.
type Side struct {
	Source      store.Source // the pair's row: the id and path
	Identity    cache.Identity
	Fingerprint inventory.Fingerprint
	Probe       media.Source
}

// Facts are the two sources and the preferences a decision is made under.
type Facts struct {
	A, B  Side
	Prefs *settings.Settings
}

// Build assembles the decision as it will be saved: the request, plus the
// evidence copied from the facts (docs/schema.md, version 2): the probe facts,
// the ffprobe, probe-schema, frankenmux, evidence-schema and rules versions, the
// preferences revision, hash and preservation snapshot, the comparison profile,
// the original language, the source identities, the fingerprints of both
// sources, and the digest of the proposal the user saw.
//
// It fails if a fingerprint is missing: a decision without one is not accepted
// (the caller computes it with inventory.EnsureFingerprints).
func Build(req Request, f Facts) (store.DecisionInput, error) {
	if f.Prefs == nil {
		return store.DecisionInput{}, errors.New("no preferences to record")
	}
	res, err := recommend.Propose(recommend.Input{A: f.A.Probe, B: f.B.Probe, Prefs: f.Prefs.Preservation, OriginalLanguage: req.OriginalLanguage})
	if err != nil {
		return store.DecisionInput{}, err
	}
	if err := checkRefs(req, [2]media.Source{f.A.Probe, f.B.Probe}); err != nil {
		return store.DecisionInput{}, err
	}
	rec, err := json.Marshal(res.Digest())
	if err != nil {
		return store.DecisionInput{}, err
	}
	prof, err := json.Marshal(ComparisonProfile{Version: ProfileVersion, Settings: f.Prefs.Comparison, RecommendRules: recommend.RulesVersion})
	if err != nil {
		return store.DecisionInput{}, err
	}
	pv := f.Prefs.Preferences()
	in := store.DecisionInput{
		PairID:  req.PairID,
		Outcome: string(req.Outcome),
		Target:  string(req.Target),
		Note:    req.Note,
		Evidence: store.DecisionEvidence{
			SchemaVersion:         EvidenceSchema,
			FrankenmuxVersion:     buildinfo.Version,
			RecommendRulesVersion: recommend.RulesVersion,
			PreferencesRevision:   pv.Revision,
			PreferencesHash:       pv.Hash,
			Preservation:          json.RawMessage(f.Prefs.Preservation.Canonical()),
			ComparisonProfile:     prof,
			OriginalLanguage:      res.OriginalLanguage.Code,
			Recommendation:        rec,
		},
	}
	for i, s := range [2]Side{f.A, f.B} {
		side := [2]string{"A", "B"}[i]
		if s.Fingerprint.Algorithm == "" || s.Fingerprint.Value == "" {
			return store.DecisionInput{}, fmt.Errorf("source %s has no fingerprint", side)
		}
		probe, err := json.Marshal(s.Probe)
		if err != nil {
			return store.DecisionInput{}, err
		}
		ver, _ := s.Probe.FFprobeVersion.Get()
		in.Sources[i] = store.DecisionSource{
			Side: side, SourceID: s.Source.ID, Path: s.Source.Path,
			Size: s.Identity.Size, MTimeSec: s.Identity.MTimeSec, MTimeNsec: s.Identity.MTimeNsec,
			FingerprintAlgorithm: s.Fingerprint.Algorithm, Fingerprint: s.Fingerprint.Value,
			FFprobeVersion: ver, ProbeSchemaVersion: s.Probe.SchemaVersion, Probe: probe,
		}
	}
	for _, r := range req.Selections {
		in.Selections = append(in.Selections, store.DecisionSelection{Kind: string(r.Kind), Side: string(r.Side), Index: r.Index})
	}
	for _, o := range req.Overrides {
		in.Overrides = append(in.Overrides, store.DecisionOverride{Kind: string(o.Kind), Side: string(o.Side), Index: o.Index, Field: o.Field, Value: o.Value})
	}
	return in, nil
}

// checkRefs re-validates the request's components against the probes the
// evidence is built from, so a request made against other probes cannot be
// saved with this evidence.
func checkRefs(req Request, srcs [2]media.Source) error {
	check := func(r Ref) error {
		if !has(streamIndexes(r.Kind, srcs[sideIndex(r.Side)]), r.Index) {
			return fmt.Errorf("%s is not in the probed components", r)
		}
		return nil
	}
	for _, r := range req.Selections {
		if err := check(r); err != nil {
			return err
		}
	}
	for _, o := range req.Overrides {
		if err := check(o.Ref); err != nil {
			return err
		}
	}
	return nil
}
