// SPDX-License-Identifier: GPL-3.0-or-later

package decision

import (
	"encoding/json"
	"strings"
	"testing"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/buildinfo"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cache"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/recommend"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/settings"
)

// The evidence snapshot has every item the issue lists, and a cleared cache
// cannot remove any of it because none of it is read from the cache.
func TestEvidenceSnapshotIsComplete(t *testing.T) {
	w := newWorld(t)
	prefs := settings.New()
	prefs.Preservation.SubtitleLanguages = []string{"eng", "fre"}
	d := w.decide(t, prefs, Flags{Video: "A", Audio: "A:1,B:2", Subs: "B:3", Note: "n", OriginalLanguage: "English",
		Overrides: []string{"B:audio:2:language=spa"}})

	// Source identities and partial fingerprints of both sources.
	for i, side := range []string{"A", "B"} {
		src, row := d.Sources[i], [2]struct {
			path string
			size int64
		}{{w.files[0], 5000}, {w.files[1], 5001}}[i]
		id, _, err := cache.Stat(row.path)
		if err != nil {
			t.Fatal(err)
		}
		want, _, err := cache.ComputeFingerprint(ctx, row.path, cache.AlgoPartial)
		if err != nil {
			t.Fatal(err)
		}
		if src.Side != side || src.Path != row.path || src.Size != row.size ||
			src.Size != id.Size || src.MTimeSec != id.MTimeSec || src.MTimeNsec != id.MTimeNsec ||
			src.FingerprintAlgorithm != cache.AlgoPartial || src.Fingerprint != want || src.SourceID == 0 {
			t.Errorf("source %s: %+v (file identity %+v, fingerprint %s)", side, src, id, want)
		}
		// The probe facts used, as probed, with their tool and schema versions.
		var probe media.Source
		if err := json.Unmarshal(src.Probe, &probe); err != nil {
			t.Fatal(err)
		}
		if v, _ := probe.FFprobeVersion.Get(); v != "ffprobe version 7.1" || src.FFprobeVersion != v ||
			src.ProbeSchemaVersion != media.ProbeSchemaVersion || probe.SchemaVersion != media.ProbeSchemaVersion {
			t.Errorf("source %s: ffprobe %q / %q, probe schema %d / %d", side, src.FFprobeVersion, v, src.ProbeSchemaVersion, probe.SchemaVersion)
		}
		if len(probe.Audio) != 2 || len(probe.Video) == 0 || len(probe.Subtitles) != 1 {
			t.Errorf("source %s: the probe lost streams: %+v", side, probe)
		}
	}
	var pa media.Source
	json.Unmarshal(d.Sources[0].Probe, &pa)
	if c, ok := pa.Audio[1].Commentary.Get(); !ok || !c {
		t.Errorf("the probe round-trip lost a fact: %+v", pa.Audio[1].Commentary)
	}

	e := d.Evidence
	if e.SchemaVersion != EvidenceSchema || e.FrankenmuxVersion != buildinfo.Version || e.RecommendRulesVersion != recommend.RulesVersion {
		t.Errorf("versions: %+v", e)
	}
	// preferences_revision + hash + a snapshot of the preservation preferences.
	pv := prefs.Preferences()
	if e.PreferencesRevision != pv.Revision || e.PreferencesHash != pv.Hash || e.PreferencesHash != prefs.Preservation.Hash() {
		t.Errorf("preferences version: %+v vs %+v", e, pv)
	}
	var snap settings.Preservation
	if err := json.Unmarshal(e.Preservation, &snap); err != nil || snap.Hash() != pv.Hash || len(snap.SubtitleLanguages) != 2 {
		t.Errorf("preservation snapshot: %s (%v)", e.Preservation, err)
	}
	// The comparison profile.
	var prof ComparisonProfile
	if err := json.Unmarshal(e.ComparisonProfile, &prof); err != nil || prof.Version != ProfileVersion || prof.RecommendRules != recommend.RulesVersion {
		t.Errorf("comparison profile: %s (%v)", e.ComparisonProfile, err)
	}
	if e.OriginalLanguage != "eng" {
		t.Errorf("original language %q", e.OriginalLanguage)
	}
	// The proposal the user saw, as its digest.
	var dig recommend.Digest
	if err := json.Unmarshal(e.Recommendation, &dig); err != nil || len(dig.Components) == 0 {
		t.Errorf("recommendation digest: %s (%v)", e.Recommendation, err)
	}
	if d.Outcome != "merge" || d.Note != "n" || len(d.Selections) != 4 || len(d.Overrides) != 1 {
		t.Errorf("decision body: %+v", d)
	}
}

func TestBuildRefusesWhatItCannotRecord(t *testing.T) {
	w := newWorld(t)
	prefs := settings.New()
	good := w.facts(t, prefs)
	req, err := NewRequest(w.pair.ID, Flags{Outcome: "skip"}, good.A.Probe, good.B.Probe)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Build(req, good); err != nil {
		t.Fatal(err)
	}
	noFP := good
	noFP.B.Fingerprint.Value = ""
	if _, err := Build(req, noFP); err == nil || !strings.Contains(err.Error(), "no fingerprint") {
		t.Errorf("missing fingerprint: %v", err)
	}
	noPrefs := good
	noPrefs.Prefs = nil
	if _, err := Build(req, noPrefs); err == nil {
		t.Error("missing preferences")
	}
	// A request made against other probes cannot be saved with this evidence.
	other := req
	other.Outcome = Merge
	other.Selections = []Ref{{recommend.SideA, recommend.KindAudio, 9}}
	if _, err := Build(other, good); err == nil || !strings.Contains(err.Error(), "not in the probed components") {
		t.Errorf("stale selection: %v", err)
	}
	bad := req
	bad.OriginalLanguage = "Klingon"
	if _, err := Build(bad, good); err == nil {
		t.Error("an original language that is not a language")
	}
}
