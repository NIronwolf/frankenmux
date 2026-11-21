// SPDX-License-Identifier: GPL-3.0-or-later

package settings

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
	"testing"
)

func TestDefaultsAreTheBriefTable(t *testing.T) {
	d := DefaultPreservation()
	if !slices.Equal(d.MainAudioLanguages, []string{"eng", "original"}) {
		t.Errorf("main audio: %v", d.MainAudioLanguages)
	}
	if !slices.Equal(d.CommentaryLanguages, []string{"any"}) {
		t.Errorf("commentary in any language: %v", d.CommentaryLanguages)
	}
	if !slices.Equal(d.LosslessAudioLanguages, []string{"eng"}) || !d.ProposeLosslessMerge {
		t.Errorf("lossless English preserved, merge proposed: %v %v", d.LosslessAudioLanguages, d.ProposeLosslessMerge)
	}
	if !slices.Equal(d.SubtitleLanguages, []string{"eng"}) || !d.SubtitleForced || !d.SubtitleSDH {
		t.Errorf("English subtitles incl. forced and SDH: %+v", d)
	}
	if d.PreserveChapters {
		t.Error("chapters are not kept just because they exist")
	}
	if d.AlternateCuts != AlternateCutsKeepSeparate {
		t.Errorf("alternate cuts: %s", d.AlternateCuts)
	}
	if d.UnknownLanguageTracks != UnknownTracksHold {
		t.Errorf("unknown tracks: %s", d.UnknownLanguageTracks)
	}
}

func TestEveryKeyIsComplete(t *testing.T) {
	seen := map[string]bool{}
	s := newSettings(testEnv(t))
	for _, k := range Keys() {
		if seen[k.ID] {
			t.Errorf("duplicate key %s", k.ID)
		}
		seen[k.ID] = true
		if k.ID != k.Group+"."+k.Name || !slices.Contains(Groups, k.Group) {
			t.Errorf("%s: bad identity", k.ID)
		}
		if len(strings.TrimSpace(k.Help)) < 20 {
			t.Errorf("%s: no explanation", k.ID)
		}
		if k.norm == nil || k.ptr == nil || k.def == nil {
			t.Errorf("%s: missing validator, field or default", k.ID)
			continue
		}
		// The default passes its own validator unchanged, and is what a new
		// Settings holds.
		nv, err := k.norm(k.Default())
		if err != nil || !equalValue(nv, k.def) {
			t.Errorf("%s: default %v does not validate to itself: %v, %v", k.ID, k.def, nv, err)
		}
		if got, _ := s.Value(k.ID); !equalValue(got, k.def) || !s.IsDefault(k.ID) || s.IsExplicit(k.ID) {
			t.Errorf("%s: new settings hold %v, want the default %v", k.ID, got, k.def)
		}
		// Every key rejects a value of the wrong type with an error.
		if _, err := k.norm(struct{}{}); err == nil {
			t.Errorf("%s: accepted a value of the wrong type", k.ID)
		}
		if k.Kind == KindEnum && len(k.Values) < 2 {
			t.Errorf("%s: an enum needs choices", k.ID)
		}
	}
	if got := KeysIn("comparison"); len(got) != 1 || got[0].ID != "comparison.vsync" {
		t.Errorf("comparison keys: %v, want only comparison.vsync (#76)", got)
	}
	// The struct and the table agree: resetting everything changes nothing.
	c := s.clone()
	if _, err := c.Reset(""); err != nil {
		t.Fatal(err)
	}
	if c.Preservation.Hash() != s.Preservation.Hash() || c.Storage.StagingDir != "" || !c.Output.WriteManifest {
		t.Error("table defaults differ from the struct defaults")
	}
}

// pinnedDefaultHash is sha256 of the canonical JSON of the default
// preservation group, computed outside Go (printf | sha256sum).
const pinnedDefaultHash = "217ae7ecf6b327e9736971b2d35bd4f7e90d97e73356266d605b85f7a824a4ae"

func TestPinnedPreferencesHash(t *testing.T) {
	const canonical = `{"main_audio_languages":["eng","original"],"lossless_audio_languages":["eng"],"propose_lossless_merge":true,"commentary_languages":["any"],"subtitle_languages":["eng"],"subtitle_forced":true,"subtitle_sdh":true,"preserve_chapters":false,"alternate_cuts":"keep-separate","unknown_language_tracks":"hold-for-review"}`
	p := DefaultPreservation()
	if got := string(p.Canonical()); got != canonical {
		t.Fatalf("canonical form changed:\n got %s\nwant %s", got, canonical)
	}
	sum := sha256.Sum256([]byte(canonical))
	if got := p.Hash(); got != hex.EncodeToString(sum[:]) {
		t.Errorf("hash %s is not sha256 of the canonical JSON", got)
	}
	// Pinned: changing it means every stored preference version changes.
	if got := p.Hash(); got != pinnedDefaultHash {
		t.Errorf("default preferences hash changed: %s", got)
	}
	// An empty list is [] in the canonical form, never null.
	p.CommentaryLanguages = nil
	if !strings.Contains(string(p.Canonical()), `"commentary_languages":[]`) {
		t.Errorf("nil list: %s", p.Canonical())
	}
}

func TestSetNormalizesAndValidates(t *testing.T) {
	s := newSettings(testEnv(t))
	for _, tc := range []struct{ id, in, want string }{
		{"preservation.main_audio_languages", "English, fr ,Original,eng", "eng,fre,original"},
		{"preservation.main_audio_languages", `["de","Japanese"]`, "ger,jpn"},
		{"preservation.subtitle_languages", "", ""},
		{"preservation.commentary_languages", "ANY", "any"},
		{"preservation.preserve_chapters", "TRUE", "true"},
		{"preservation.alternate_cuts", " hold-for-review ", "hold-for-review"},
		{"preservation.unknown_language_tracks", "keep", "keep"},
		{"output.write_manifest", "false", "false"},
	} {
		if err := s.Set(tc.id, tc.in); err != nil {
			t.Errorf("Set(%s, %q): %v", tc.id, tc.in, err)
			continue
		}
		v, _ := s.Value(tc.id)
		if got := FormatValue(v); got != tc.want {
			t.Errorf("Set(%s, %q) stored %q, want %q", tc.id, tc.in, got, tc.want)
		}
		if !s.IsExplicit(tc.id) {
			t.Errorf("%s not marked as set", tc.id)
		}
	}
}

func TestSetRejectsAndNamesTheKey(t *testing.T) {
	s := newSettings(testEnv(t))
	before := s.Preservation.Hash()
	for _, tc := range []struct{ id, in, mention string }{
		{"preservation.main_audio_languages", "klingon", "unknown language"},
		{"preservation.main_audio_languages", "", "at least one"},
		{"preservation.main_audio_languages", "eng,,fre", "empty entry"},
		{"preservation.main_audio_languages", "und", "held for review"},
		{"preservation.subtitle_languages", "any,eng", "cannot be combined"},
		{"preservation.subtitle_languages", `["eng", 3]`, "JSON array"},
		{"preservation.subtitle_forced", "yes", "true or false"},
		{"preservation.alternate_cuts", "merge", "not one of"},
		{"preservation.unknown_language_tracks", "discard", "not one of"},
		{"storage.staging_dir", "relative/dir", "absolute"},
		{"storage.staging_dir", "~/staging", "absolute"},
		{"storage.cache_dir", absRoot(), "filesystem root"},
		{"storage.media_roots", absPath("a") + ",," + absPath("b"), "empty entry"},
		{"storage.media_roots", "rel", "absolute"},
		{"nope.key", "x", "unknown settings key"},
	} {
		err := s.Set(tc.id, tc.in)
		if err == nil {
			t.Errorf("Set(%s, %q) succeeded", tc.id, tc.in)
			continue
		}
		if !strings.Contains(err.Error(), tc.mention) {
			t.Errorf("Set(%s, %q): %v; want it to mention %q", tc.id, tc.in, err, tc.mention)
		}
		if tc.id != "nope.key" && !strings.Contains(err.Error(), tc.id) {
			t.Errorf("Set(%s, %q): error does not name the key: %v", tc.id, tc.in, err)
		}
	}
	if s.Preservation.Hash() != before || len(s.explicit) != 0 {
		t.Error("a failed Set changed the settings")
	}
}

func TestResetGroupAndKey(t *testing.T) {
	s := newSettings(testEnv(t))
	for id, v := range map[string]string{
		"preservation.preserve_chapters": "true", "preservation.subtitle_languages": "fre", "output.write_manifest": "false",
	} {
		if err := s.Set(id, v); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Reset("preservation.preserve_chapters"); err != nil || s.Preservation.PreserveChapters || s.IsExplicit("preservation.preserve_chapters") {
		t.Errorf("key reset: %v", err)
	}
	if !s.IsExplicit("preservation.subtitle_languages") {
		t.Error("resetting one key reset another")
	}
	if ids, err := s.Reset("preservation"); err != nil || len(ids) != len(KeysIn("preservation")) || !s.IsDefault("preservation.subtitle_languages") {
		t.Errorf("group reset: %v %v", ids, err)
	}
	if s.IsDefault("output.write_manifest") {
		t.Error("group reset touched another group")
	}
	if _, err := s.Reset("comparison"); err != nil {
		t.Errorf("resetting the comparison group: %v", err)
	}
	if _, err := s.Reset("nope"); err == nil {
		t.Error("unknown target accepted")
	}
	if _, err := s.Reset(""); err != nil || !s.IsDefault("output.write_manifest") || len(s.explicit) != 0 {
		t.Errorf("full reset: %v", err)
	}
}

func TestLanguageOrderDoesNotChangeTheHash(t *testing.T) {
	a, b := newSettings(testEnv(t)), newSettings(testEnv(t))
	if err := a.Set("preservation.main_audio_languages", "original,en"); err != nil {
		t.Fatal(err)
	}
	if a.Preservation.Hash() != b.Preservation.Hash() {
		t.Error("equal preferences hash differently")
	}
}
