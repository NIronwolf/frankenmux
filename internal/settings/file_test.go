// SPDX-License-Identifier: GPL-3.0-or-later

package settings

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestMissingFileIsDefaultsNotAnError(t *testing.T) {
	st := testStore(t)
	res := st.Load()
	if res.State != StateMissing || len(res.Problems) != 0 {
		t.Fatalf("%+v", res)
	}
	if res.Settings.PreferencesRevision() != 0 || res.Settings.PreferencesHash() != pinnedDefaultHash {
		t.Errorf("defaults carry revision %d hash %s", res.Settings.PreferencesRevision(), res.Settings.PreferencesHash())
	}
	if _, err := os.Stat(st.Dir); err == nil {
		t.Error("Load created the config directory")
	}
	// A reset of nothing does not create a file of defaults.
	if _, err := st.Modify(context.Background(), func(s *Settings) error { _, err := s.Reset(""); return err }); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(st.Path()); err == nil {
		t.Error("a no-op change created settings.json")
	}
}

func TestSaveWritesOnlyChosenKeysAndRoundTrips(t *testing.T) {
	st := testStore(t)
	mustSet(t, st, "preservation.subtitle_languages", "fre,eng")
	mustSet(t, st, "preservation.preserve_chapters", "false") // equal to the default, but chosen
	mustSet(t, st, "storage.media_roots", "/m/a,/m/b")
	raw := readRaw(t, st.Path())
	var top map[string]any
	if err := json.Unmarshal([]byte(raw), &top); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, raw)
	}
	if top["schema_version"] != float64(1) {
		t.Errorf("schema_version: %v", top["schema_version"])
	}
	pres := top["preservation"].(map[string]any)
	if len(pres) != 2 || pres["preserve_chapters"] != false {
		t.Errorf("preservation entries: %v", pres)
	}
	if _, ok := top["output"]; ok {
		t.Errorf("a group with no chosen keys was written: %s", raw)
	}
	if !strings.HasSuffix(raw, "}\n") {
		t.Error("no trailing newline")
	}
	res := st.Load()
	if res.State != StateOK {
		t.Fatalf("%v", res.Problems)
	}
	s := res.Settings
	if got := s.Preservation.SubtitleLanguages; len(got) != 2 || got[0] != "eng" || got[1] != "fre" {
		t.Errorf("subtitles: %v", got)
	}
	if !s.IsExplicit("preservation.preserve_chapters") || !s.IsDefault("preservation.preserve_chapters") {
		t.Error("a key chosen at its default must stay in the file")
	}
	if got := s.Storage.MediaRoots; len(got) != 2 || got[0] != "/m/a" {
		t.Errorf("roots: %v", got)
	}
	// Loading and saving again changes nothing.
	info, err := st.Modify(context.Background(), func(*Settings) error { return nil })
	if err != nil || info.Wrote {
		t.Errorf("a no-op save rewrote the file: %v %v", info.Wrote, err)
	}
}

func TestUnknownKeysArePreserved(t *testing.T) {
	st := testStore(t)
	writeRaw(t, st, `{
  "schema_version": 1,
  "future_top": {"nested": [1, 2, {"a": "b & <c>"}]},
  "preservation": {"subtitle_languages": ["eng"], "future_pref": 42},
  "integrations": {"radarr": {"url": "http://example.invalid"}},
  "storage": {"future_path": "/x"}
}`)
	res := st.Load()
	if res.State != StateOK || len(res.Notes) != 4 {
		t.Fatalf("state %s problems %v notes %v", res.State, res.Problems, res.Notes)
	}
	mustSet(t, st, "preservation.preserve_chapters", "true")
	var top map[string]json.RawMessage
	if err := json.Unmarshal([]byte(readRaw(t, st.Path())), &top); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"future_top", "integrations"} {
		if _, ok := top[key]; !ok {
			t.Errorf("unknown top-level %q lost", key)
		}
	}
	if got := string(top["future_top"]); got != `{"nested":[1,2,{"a":"b & <c>"}]}` {
		t.Errorf("unknown value changed: %s", got)
	}
	var pres, stor map[string]any
	json.Unmarshal(top["preservation"], &pres)
	json.Unmarshal(top["storage"], &stor)
	if pres["future_pref"] != float64(42) || pres["preserve_chapters"] != true || pres["subtitle_languages"] == nil {
		t.Errorf("preservation: %v", pres)
	}
	if stor["future_path"] != "/x" {
		t.Errorf("storage: %v", stor)
	}
	// A reset of the group keeps what this version does not know.
	if _, err := st.Modify(context.Background(), func(s *Settings) error { _, err := s.Reset("preservation"); return err }); err != nil {
		t.Fatal(err)
	}
	top, pres = nil, nil
	json.Unmarshal([]byte(readRaw(t, st.Path())), &top)
	json.Unmarshal(top["preservation"], &pres)
	if pres["future_pref"] != float64(42) || pres["preserve_chapters"] != nil {
		t.Errorf("after reset: %v", pres)
	}
}

func TestBackupOfPreviousFileOnEverySave(t *testing.T) {
	st := testStore(t)
	mustSet(t, st, "output.write_manifest", "false")
	if _, err := os.Stat(st.BackupPath()); err == nil {
		t.Error("a .bak exists after the first save, when there was no previous file")
	}
	first := readRaw(t, st.Path())
	mustSet(t, st, "output.write_container_tags", "false")
	if got := readRaw(t, st.BackupPath()); got != first {
		t.Errorf(".bak is not the previous file:\n%s\nvs\n%s", got, first)
	}
	second := readRaw(t, st.Path())
	mustSet(t, st, "preservation.preserve_chapters", "true")
	if got := readRaw(t, st.BackupPath()); got != second {
		t.Error(".bak is not the previous file after the third save")
	}
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(st.Path())
		if err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("mode %v, %v", fi.Mode(), err)
		}
	}
}

func TestPreferencesRevision(t *testing.T) {
	st := testStore(t)
	info := mustSet(t, st, "preservation.preserve_chapters", "true")
	if info.Before.Revision != 0 || info.After.Revision != 1 || info.After.Hash == info.Before.Hash {
		t.Fatalf("first change: %+v", info)
	}
	if info = mustSet(t, st, "preservation.preserve_chapters", "true"); info.After.Revision != 1 || info.Wrote {
		t.Errorf("setting the same value again: %+v", info)
	}
	if info = mustSet(t, st, "output.write_manifest", "false"); info.After.Revision != 1 || !info.Wrote {
		t.Errorf("a change outside the preservation group must not bump: %+v", info)
	}
	if info = mustSet(t, st, "preservation.subtitle_languages", "eng,fre"); info.After.Revision != 2 {
		t.Errorf("second change: %+v", info)
	}
	if info = mustSet(t, st, "preservation.subtitle_languages", "fre, eng"); info.After.Revision != 2 {
		t.Errorf("same set in another order is not a change: %+v", info)
	}
	// Choosing a key's default value explicitly is not a change of preferences.
	if info = mustSet(t, st, "preservation.alternate_cuts", "keep-separate"); info.After.Revision != 2 || !info.Wrote {
		t.Errorf("explicit default: %+v", info)
	}
	// Reset is a change, and returns to the original content and hash.
	info, err := st.Modify(context.Background(), func(s *Settings) error { _, err := s.Reset("preservation"); return err })
	if err != nil || info.After.Revision != 3 || info.After.Hash != pinnedDefaultHash {
		t.Errorf("reset: %+v %v", info, err)
	}
	// The revision is in the file and survives a reload.
	if res := st.Load(); res.Settings.PreferencesRevision() != 3 || res.Settings.PreferencesHash() != pinnedDefaultHash {
		t.Errorf("reloaded: %d %s", res.Settings.PreferencesRevision(), res.Settings.PreferencesHash())
	}
}

func TestHandEditCountsAsAChange(t *testing.T) {
	st := testStore(t)
	mustSet(t, st, "preservation.preserve_chapters", "true")
	mustSet(t, st, "preservation.preserve_chapters", "false") // revision 2, defaults content
	raw := readRaw(t, st.Path())
	// The user edits subtitle_languages in an editor; revision and hash stay.
	edited := strings.Replace(raw, `"preserve_chapters": false`, `"preserve_chapters": false, "subtitle_languages": ["fre"]`, 1)
	if edited == raw {
		t.Fatalf("test edit did not apply:\n%s", raw)
	}
	writeRaw(t, st, edited)
	res := st.Load()
	if res.State != StateOK {
		t.Fatal(res.Problems)
	}
	if res.Settings.PreferencesRevision() != 3 {
		t.Errorf("hand edit: revision %d, want 3", res.Settings.PreferencesRevision())
	}
	// The next save writes the bumped revision, and does not bump twice.
	info := mustSet(t, st, "output.write_manifest", "false")
	if info.After.Revision != 3 {
		t.Errorf("after save: %+v", info)
	}
	if st.Load().Settings.PreferencesRevision() != 3 {
		t.Error("revision changed on reload")
	}
}

func TestFileWithoutRevisionOrHash(t *testing.T) {
	st := testStore(t)
	writeRaw(t, st, `{"schema_version": 1, "output": {"write_manifest": false}}`)
	if r := st.Load().Settings.PreferencesRevision(); r != 0 {
		t.Errorf("default preservation, hand-written file: revision %d", r)
	}
	writeRaw(t, st, `{"schema_version": 1, "preservation": {"subtitle_languages": ["fre"]}}`)
	if r := st.Load().Settings.PreferencesRevision(); r != 1 {
		t.Errorf("changed preservation, hand-written file: revision %d", r)
	}
}

func TestInvalidValuesNameTheKeyAndNothingIsOverwritten(t *testing.T) {
	st := testStore(t)
	content := `{
  "schema_version": 1,
  "preservation": {"main_audio_languages": ["eng", "klingon"], "subtitle_forced": "yes", "alternate_cuts": "merge"},
  "storage": {"staging_dir": "relative"}
}`
	writeRaw(t, st, content)
	res := st.Load()
	if res.State != StateInvalid || len(res.Problems) != 4 {
		t.Fatalf("state %s problems %v", res.State, res.Problems)
	}
	want := map[string]string{
		"preservation.main_audio_languages": "klingon",
		"preservation.subtitle_forced":      "true or false",
		"preservation.alternate_cuts":       "not one of",
		"storage.staging_dir":               "absolute",
	}
	for _, p := range res.Problems {
		if m, ok := want[p.Key]; !ok || !strings.Contains(p.Message, m) {
			t.Errorf("problem %+v", p)
		}
	}
	// The app runs on defaults.
	if res.Settings.PreferencesHash() != pinnedDefaultHash || res.Settings.Storage.StagingDir != "" {
		t.Error("an invalid file leaked values into the settings in use")
	}
	// Writes are refused and leave the file byte for byte as it was.
	_, err := st.Modify(context.Background(), func(s *Settings) error { return s.Set("output.write_manifest", "false") })
	var inv *InvalidError
	if !errors.As(err, &inv) || !strings.Contains(err.Error(), "preservation.main_audio_languages") {
		t.Fatalf("err %v", err)
	}
	if readRaw(t, st.Path()) != content {
		t.Error("the invalid file was modified")
	}
	if _, err := os.Stat(st.BackupPath()); err == nil {
		t.Error("a .bak was made of a file that was not replaced")
	}
}

func TestStructuralProblems(t *testing.T) {
	for name, tc := range map[string]struct{ content, key, mention string }{
		"not json":           {`{"schema_version": 1,`, "", "not a valid JSON object"},
		"empty file":         {``, "", "not a valid JSON object"},
		"array":              {`[1]`, "", "not a valid JSON object"},
		"null":               {`null`, "", "not a JSON object"},
		"no schema":          {`{}`, "schema_version", "missing"},
		"schema string":      {`{"schema_version": "1"}`, "schema_version", "whole number"},
		"schema zero":        {`{"schema_version": 0}`, "schema_version", "whole number"},
		"schema fraction":    {`{"schema_version": 1.5}`, "schema_version", "whole number"},
		"group not object":   {`{"schema_version": 1, "storage": []}`, "storage", "object"},
		"null value":         {`{"schema_version": 1, "output": {"write_manifest": null}}`, "output.write_manifest", "true or false"},
		"list not strings":   {`{"schema_version": 1, "preservation": {"subtitle_languages": [1]}}`, "preservation.subtitle_languages", "list of strings"},
		"revision negative":  {`{"schema_version": 1, "preferences_revision": -1}`, "preferences_revision", "0 or more"},
		"hash malformed":     {`{"schema_version": 1, "preferences_hash": "abc"}`, "preferences_hash", "hex"},
		"und in rule":        {`{"schema_version": 1, "preservation": {"subtitle_languages": ["und"]}}`, "preservation.subtitle_languages", "held for review"},
		"empty main audio":   {`{"schema_version": 1, "preservation": {"main_audio_languages": []}}`, "preservation.main_audio_languages", "at least one"},
		"staging in root":    {`{"schema_version": 1, "storage": {"media_roots": ["/m"], "staging_dir": "/m/out"}}`, "storage.staging_dir", "overlaps the media root"},
		"cache in root":      {`{"schema_version": 1, "storage": {"media_roots": ["/m"], "cache_dir": "/m"}}`, "storage.cache_dir", "overlaps the media root"},
		"huge schema number": {`{"schema_version": 99999999999999999999}`, "schema_version", "whole number"},
	} {
		t.Run(name, func(t *testing.T) {
			st := testStore(t)
			writeRaw(t, st, tc.content)
			res := st.Load()
			if res.State != StateInvalid || len(res.Problems) == 0 {
				t.Fatalf("state %s, problems %v", res.State, res.Problems)
			}
			p := res.Problems[0]
			if p.Key != tc.key || !strings.Contains(p.Message, tc.mention) {
				t.Errorf("problem %+v; want key %q mentioning %q", p, tc.key, tc.mention)
			}
			if readRaw(t, st.Path()) != tc.content {
				t.Error("Load changed the file")
			}
		})
	}
}

func TestNewerSchemaIsReadOnly(t *testing.T) {
	st := testStore(t)
	// The rest of the file is in a future format and is not judged by today's rules.
	content := `{"schema_version": 2, "preservation": {"subtitle_languages": "fr-FR"}, "something_new": {}}`
	writeRaw(t, st, content)
	res := st.Load()
	if res.State != StateNewer || res.FileSchema != 2 || len(res.Problems) != 0 {
		t.Fatalf("%+v", res)
	}
	if res.Settings.PreferencesHash() != pinnedDefaultHash {
		t.Error("a newer file leaked values into the settings in use")
	}
	ctx := context.Background()
	_, err := st.Modify(ctx, func(s *Settings) error { return s.Set("output.write_manifest", "false") })
	var ro *ReadOnlyError
	if !errors.As(err, &ro) || ro.FileSchema != 2 {
		t.Fatalf("Modify: %v", err)
	}
	if _, err := st.Recover(ctx); !errors.As(err, &ro) {
		t.Errorf("Recover on a newer file: %v", err)
	}
	if readRaw(t, st.Path()) != content {
		t.Error("the newer file was modified")
	}
	entries, _ := os.ReadDir(st.Dir)
	for _, e := range entries {
		if e.Name() != FileName && e.Name() != LockName {
			t.Errorf("unexpected file %s", e.Name())
		}
	}
}

func TestRecoverMovesAsideAndStartsFresh(t *testing.T) {
	st := testStore(t)
	ctx := context.Background()
	// Nothing to recover from a good or a missing file.
	if moved, err := st.Recover(ctx); err != nil || moved != "" {
		t.Fatalf("missing: %q %v", moved, err)
	}
	mustSet(t, st, "preservation.preserve_chapters", "true")
	mustSet(t, st, "preservation.subtitle_languages", "fre") // revision 2
	if moved, err := st.Recover(ctx); err != nil || moved != "" {
		t.Fatalf("valid file: %q %v", moved, err)
	}
	// Invalid values, valid JSON: the old revision is still readable.
	bad := strings.Replace(readRaw(t, st.Path()), `"fre"`, `"klingon"`, 1)
	writeRaw(t, st, bad)
	moved, err := st.Recover(ctx)
	if err != nil || !strings.Contains(filepath.Base(moved), "settings.json.broken-") {
		t.Fatalf("%q %v", moved, err)
	}
	if readRaw(t, moved) != bad {
		t.Error("the damaged file was not kept intact")
	}
	res := st.Load()
	if res.State != StateOK || res.Settings.PreferencesRevision() != 3 || res.Settings.PreferencesHash() != pinnedDefaultHash {
		t.Errorf("fresh file: %s rev %d", res.State, res.Settings.PreferencesRevision())
	}
	// Not JSON at all: restarts at 1, and a second recovery within the same
	// second does not overwrite the first broken file.
	writeRaw(t, st, "{{{")
	moved2, err := st.Recover(ctx)
	if err != nil || moved2 == moved {
		t.Fatalf("%q %v", moved2, err)
	}
	if readRaw(t, moved2) != "{{{" || readRaw(t, moved) != bad {
		t.Error("a broken file was overwritten")
	}
	if st.Load().Settings.PreferencesRevision() != 1 {
		t.Error("revision after a non-JSON file")
	}
}

func TestSetAfterRecoverWorks(t *testing.T) {
	st := testStore(t)
	writeRaw(t, st, "garbage")
	if _, err := st.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	mustSet(t, st, "preservation.preserve_chapters", "true")
}

func TestOversizeFileIsInvalid(t *testing.T) {
	st := testStore(t)
	writeRaw(t, st, `{"schema_version": 1, "pad": "`+strings.Repeat("x", maxFileSize)+`"}`)
	res := st.Load()
	if res.State != StateInvalid || !strings.Contains(res.Problems[0].Message, "larger than") {
		t.Errorf("%+v", res)
	}
}

func TestSaveFailureLeavesFileAlone(t *testing.T) {
	st := testStore(t)
	mustSet(t, st, "output.write_manifest", "false")
	before := readRaw(t, st.Path())
	// A change that fails validation writes nothing.
	_, err := st.Modify(context.Background(), func(s *Settings) error {
		if err := s.Set("preservation.preserve_chapters", "true"); err != nil {
			return err
		}
		return s.Set("preservation.alternate_cuts", "bogus")
	})
	if err == nil {
		t.Fatal("want an error")
	}
	if readRaw(t, st.Path()) != before {
		t.Error("a failed change was partly written")
	}
	// Direct edits of the group structs are validated before they are saved.
	_, err = st.Modify(context.Background(), func(s *Settings) error {
		s.Preservation.AlternateCuts = "bogus"
		return nil
	})
	if err == nil || readRaw(t, st.Path()) != before {
		t.Errorf("invalid struct edit was saved: %v", err)
	}
}

func TestLockTimeoutIsReported(t *testing.T) {
	st := testStore(t)
	ctx, cancel := context.WithCancel(context.Background())
	lock, err := st.lock(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	cancel()
	_, err = st.Modify(ctx, func(*Settings) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "settings.lock") {
		t.Errorf("err %v", err)
	}
}
