// SPDX-License-Identifier: GPL-3.0-or-later

package settings

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A readable file with invalid values keeps every valid key and is never moved;
// a write keeps what the user typed for each invalid key. These tests pin that.

// validAndInvalid has valid preservation, output and media_roots choices, and two
// invalid values: an unknown language, and a staging directory inside a media
// root.
var (
	fxRoot  = absPath("m")
	fxOut   = absPath("m", "out")
	fxOther = absPath("m", "other")
)

var validAndInvalid = `{
  "schema": 1,
  "preservation": {
    "main_audio_languages": [ "eng", "klingon" ],
    "subtitle_languages": ["fre"],
    "preserve_chapters": true
  },
  "storage": {
    "media_roots": [` + jq(fxRoot) + `],
    "staging_dir": ` + jq(fxOut) + `
  },
  "output": {"write_manifest": false}
}`

func problemKeys(ps []Problem) []string {
	var out []string
	for _, p := range ps {
		out = append(out, p.Key)
	}
	return out
}

func noBrokenFiles(t *testing.T, st Store) {
	t.Helper()
	if left, _ := filepath.Glob(st.Path() + ".broken-*"); len(left) != 0 {
		t.Fatalf("a readable file was moved aside: %v", left)
	}
}

// fileValue decodes one key of the file on disk.
func fileValue(t *testing.T, st Store, group, name string) any {
	t.Helper()
	var top map[string]json.RawMessage
	if err := json.Unmarshal([]byte(readRaw(t, st.Path())), &top); err != nil {
		t.Fatalf("not JSON: %v", err)
	}
	var members map[string]any
	if err := json.Unmarshal(top[group], &members); err != nil {
		t.Fatalf("group %s: %v", group, err)
	}
	return members[name]
}

func TestLoadKeepsValidKeysAndDefaultsOnlyTheInvalidOnes(t *testing.T) {
	st := testStore(t)
	writeRaw(t, st, validAndInvalid)
	res := st.Load()
	if res.State != StatePartial || res.ContentDamaged() {
		t.Fatalf("state %s, problems %v", res.State, res.Problems)
	}
	if got := problemKeys(res.Problems); len(got) != 2 || got[0] != "preservation.main_audio_languages" || got[1] != "storage.staging_dir" {
		t.Fatalf("problems name %v", got)
	}
	if !strings.Contains(res.Problems[0].Message, "klingon") || !strings.Contains(res.Problems[1].Message, "overlaps the media root") {
		t.Errorf("messages %v", res.Problems)
	}
	s := res.Settings
	// Valid keys, including the media root the staging directory conflicts with,
	// are in use.
	if got := s.Preservation.SubtitleLanguages; len(got) != 1 || got[0] != "fre" {
		t.Errorf("subtitles %v", got)
	}
	if !s.Preservation.PreserveChapters || s.Output.WriteManifest || len(s.Storage.MediaRoots) != 1 || s.Storage.MediaRoots[0] != fxRoot {
		t.Errorf("valid keys were dropped: %+v %+v %+v", s.Preservation, s.Output, s.Storage)
	}
	// The invalid keys are at their defaults, and say so.
	if got := s.Preservation.MainAudioLanguages; len(got) != 2 || got[0] != "eng" || got[1] != "original" {
		t.Errorf("main audio %v", got)
	}
	if s.Storage.StagingDir != "" || !s.IsInvalid("storage.staging_dir") || s.IsExplicit("storage.staging_dir") || len(s.Invalid()) != 2 {
		t.Errorf("staging %q invalid %v", s.Storage.StagingDir, s.Invalid())
	}
	if readRaw(t, st.Path()) != validAndInvalid {
		t.Error("Load changed the file")
	}
	noBrokenFiles(t, st)
}

func TestWriteOfAnotherKeyKeepsInvalidValuesAsTyped(t *testing.T) {
	st := testStore(t)
	writeRaw(t, st, validAndInvalid)
	info := mustSet(t, st, "output.write_container_tags", "false")
	if !info.Wrote || info.MovedTo != "" {
		t.Fatalf("%+v", info)
	}
	noBrokenFiles(t, st)
	// The user is told which keys still hold invalid values.
	if got := problemKeys(info.Kept); len(got) != 2 || got[0] != "preservation.main_audio_languages" || got[1] != "storage.staging_dir" {
		t.Errorf("Kept %v", got)
	}
	raw := readRaw(t, st.Path())
	if !strings.Contains(raw, `["eng","klingon"]`) || !strings.Contains(raw, `"staging_dir": `+jq(fxOut)) {
		t.Errorf("an invalid value was dropped or rewritten:\n%s", raw)
	}
	// Every valid key survived the write, and the change is there.
	res := st.Load()
	if res.State != StatePartial || len(res.Problems) != 2 {
		t.Fatalf("reload: %s %v", res.State, res.Problems)
	}
	s := res.Settings
	if got := s.Preservation.SubtitleLanguages; len(got) != 1 || got[0] != "fre" || !s.Preservation.PreserveChapters ||
		s.Output.WriteManifest || s.Output.WriteContainerTags || s.Storage.MediaRoots[0] != fxRoot {
		t.Errorf("after the write: %+v %+v %+v", s.Preservation, s.Output, s.Storage)
	}
	// The backup holds the file as the user left it.
	if readRaw(t, st.BackupPath()) != validAndInvalid {
		t.Error(".bak differs from the previous file")
	}
	// A direct edit of another field is held to the same rule.
	edit(t, st, func(s *Settings) { s.Preservation.SubtitleSDH = false })
	if raw := readRaw(t, st.Path()); !strings.Contains(raw, `["eng","klingon"]`) || !strings.Contains(raw, jq(fxOut)) {
		t.Errorf("a struct edit dropped an invalid value:\n%s", raw)
	}
	// A reset of another key does too.
	if _, err := st.Modify(context.Background(), func(s *Settings) error { _, err := s.Reset("output.write_manifest"); return err }); err != nil {
		t.Fatal(err)
	}
	if raw := readRaw(t, st.Path()); !strings.Contains(raw, `"klingon"`) || !strings.Contains(raw, jq(fxOut)) {
		t.Errorf("a reset of another key dropped an invalid value:\n%s", raw)
	}
	noBrokenFiles(t, st)
}

func TestInvalidKeyIsFixedBySetOrReset(t *testing.T) {
	st := testStore(t)
	writeRaw(t, st, validAndInvalid)
	info := mustSet(t, st, "preservation.main_audio_languages", "eng,fre")
	if got := problemKeys(info.Kept); len(got) != 1 || got[0] != "storage.staging_dir" {
		t.Errorf("Kept %v", got)
	}
	if strings.Contains(readRaw(t, st.Path()), "klingon") {
		t.Error("the replaced invalid value is still in the file")
	}
	// A set that is itself invalid is refused and writes nothing.
	before := readRaw(t, st.Path())
	_, err := st.Modify(context.Background(), func(s *Settings) error { return s.Set("storage.staging_dir", fxOther) })
	if err == nil || !strings.Contains(err.Error(), "storage.staging_dir") || readRaw(t, st.Path()) != before {
		t.Errorf("err %v", err)
	}
	// Reset removes the invalid value.
	if _, err := st.Modify(context.Background(), func(s *Settings) error { _, err := s.Reset("storage.staging_dir"); return err }); err != nil {
		t.Fatal(err)
	}
	res := st.Load()
	if res.State != StateOK {
		t.Fatalf("%s %v", res.State, res.Problems)
	}
	s := res.Settings
	if got := s.Preservation.MainAudioLanguages; len(got) != 2 || got[0] != "eng" || got[1] != "fre" || s.IsInvalid("storage.staging_dir") ||
		!s.Preservation.PreserveChapters || s.Output.WriteManifest || s.Storage.MediaRoots[0] != fxRoot {
		t.Errorf("after the fixes: %+v", s)
	}
	noBrokenFiles(t, st)

	// A group reset clears the invalid values in the group.
	writeRaw(t, st, validAndInvalid)
	if _, err := st.Modify(context.Background(), func(s *Settings) error { _, err := s.Reset("storage"); return err }); err != nil {
		t.Fatal(err)
	}
	res = st.Load()
	if res.State != StatePartial || len(res.Problems) != 1 || res.Problems[0].Key != "preservation.main_audio_languages" {
		t.Errorf("after a storage reset: %s %v", res.State, res.Problems)
	}
	if len(res.Settings.Storage.MediaRoots) != 0 {
		t.Error("reset left the media roots")
	}
}

func TestUnresolvableMediaRootCanBeRemovedThroughTheStore(t *testing.T) {
	env := testEnv(t)
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	broken := filepath.Join(file, "sub") // a path through a regular file cannot be resolved
	content := `{
  "schema": 1,
  "preservation": {"preserve_chapters": true},
  "storage": {"media_roots": ["` + strings.ReplaceAll(broken, `\`, `\\`) + `"]}
}`
	fresh := func() Store {
		st := Store{Dir: filepath.Join(t.TempDir(), "config"), env: env}
		writeRaw(t, st, content)
		return st
	}

	st := fresh()
	res := st.Load()
	if res.State != StatePartial || len(res.Problems) != 1 || res.Problems[0].Key != "storage.media_roots" || !res.Problems[0].Environment {
		t.Fatalf("%s %v", res.State, res.Problems)
	}
	if !res.Settings.Preservation.PreserveChapters {
		t.Error("an unrelated key was lost")
	}
	// Another key can still be changed, and the root is kept as it was.
	info := mustSet(t, st, "output.write_manifest", "false")
	if len(info.Kept) != 1 || info.Kept[0].Key != "storage.media_roots" {
		t.Errorf("Kept %v", info.Kept)
	}
	if v, _ := fileValue(t, st, "storage", "media_roots").([]any); len(v) != 1 || v[0] != broken {
		t.Errorf("the unresolvable root was not kept: %v", v)
	}
	// set with an empty list removes it.
	mustSet(t, st, "storage.media_roots", "")
	if res := st.Load(); res.State != StateOK || len(res.Settings.Storage.MediaRoots) != 0 || !res.Settings.Preservation.PreserveChapters || res.Settings.Output.WriteManifest {
		t.Errorf("after set: %s %v", res.State, res.Problems)
	}
	noBrokenFiles(t, st)

	// reset does too.
	st = fresh()
	if _, err := st.Modify(context.Background(), func(s *Settings) error { _, err := s.Reset("storage.media_roots"); return err }); err != nil {
		t.Fatal(err)
	}
	if res := st.Load(); res.State != StateOK || len(res.Settings.Storage.MediaRoots) != 0 || !res.Settings.Preservation.PreserveChapters {
		t.Errorf("after reset: %s %v", res.State, res.Problems)
	}
	// So does replacing it with a root that resolves.
	st = fresh()
	good := filepath.Join(t.TempDir(), "media")
	mustSet(t, st, "storage.media_roots", good)
	if res := st.Load(); res.State != StateOK || res.Settings.Storage.MediaRoots[0] != good {
		t.Errorf("after replacing: %s %v", res.State, res.Problems)
	}
	noBrokenFiles(t, st)
}

func TestCrossRuleBlamesTheKeyFromTheFile(t *testing.T) {
	st := testStore(t)
	// The default staging and cache directories are inside this media root. No key
	// from the file is to blame, and the root is never given up for a default: it
	// stays in use and protected, the two defaults are unusable.
	writeRaw(t, st, `{"schema": 1, "storage": {"media_roots": [`+jq(st.env.home)+`]}, "output": {"write_manifest": false}}`)
	res := st.Load()
	if res.State != StatePartial || !slices.Equal(problemKeys(res.Problems), []string{"storage.cache_dir", "storage.staging_dir"}) {
		t.Fatalf("%s %v", res.State, res.Problems)
	}
	if res.Settings.Output.WriteManifest || !slices.Equal(res.Settings.Storage.MediaRoots, []string{st.env.home}) {
		t.Errorf("%+v", res.Settings)
	}
	// Staging inside the cache: the staging directory is given up, the cache stays.
	writeRaw(t, st, `{"schema": 1, "storage": {"cache_dir": `+jq(absPath("c"))+`, "staging_dir": `+jq(absPath("c", "s"))+`}}`)
	res = st.Load()
	if res.State != StatePartial || len(res.Problems) != 1 || res.Problems[0].Key != "storage.staging_dir" || res.Settings.Storage.CacheDir != absPath("c") {
		t.Fatalf("%s %v", res.State, res.Problems)
	}
	// One key that two rules name is set aside once, and nothing else with it.
	writeRaw(t, st, `{"schema": 1, "storage": {"media_roots": [`+jq(fxRoot)+`], "cache_dir": `+jq(absPath("m", "c"))+`, "staging_dir": `+jq(absPath("m", "c", "s"))+`}}`)
	res = st.Load()
	if res.State != StatePartial || len(res.Settings.Storage.MediaRoots) != 1 || res.Settings.Storage.StagingDir != "" || res.Settings.Storage.CacheDir != "" {
		t.Errorf("%s %v %+v", res.State, res.Problems, res.Settings.Storage)
	}
}

// What cannot be decoded is still kept as settings.json.broken-<time>.
func TestUndecodableFileIsStillQuarantined(t *testing.T) {
	for name, content := range map[string]string{
		"not json":         `{"schema": 1,`,
		"array":            `[1]`,
		"null":             `null`,
		"no schema":        `{"output": {"write_manifest": false}}`,
		"schema text":      `{"schema": "one"}`,
		"group not object": `{"schema": 1, "storage": []}`,
	} {
		t.Run(name, func(t *testing.T) {
			st := testStore(t)
			writeRaw(t, st, content)
			res := st.Load()
			if res.State != StateInvalid || !res.ContentDamaged() {
				t.Fatalf("%s %v", res.State, res.Problems)
			}
			info := mustSet(t, st, "preservation.preserve_chapters", "true")
			if info.MovedTo == "" || readRaw(t, info.MovedTo) != content {
				t.Fatalf("not kept intact: %+v", info)
			}
			if got := st.Load(); got.State != StateOK || !got.Settings.Preservation.PreserveChapters {
				t.Errorf("new file: %s %v", got.State, got.Problems)
			}
		})
	}
}

func TestUnrelatedInvalidKeyDoesNotChangeRevisionOrHash(t *testing.T) {
	st := testStore(t)
	mustSet(t, st, "preservation.subtitle_languages", "fre")
	info := mustSet(t, st, "preservation.preserve_chapters", "true")
	want := info.After
	if want.Revision != 2 {
		t.Fatalf("setup: %+v", want)
	}
	// Hand-edit: add an invalid storage key, and an invalid key in the
	// preservation group that is at its default in the file as written.
	var all map[string]any
	if err := json.Unmarshal([]byte(readRaw(t, st.Path())), &all); err != nil {
		t.Fatal(err)
	}
	all["storage"] = map[string]any{"media_roots": []string{fxRoot}, "staging_dir": fxOut}
	all["preservation"].(map[string]any)["main_audio_languages"] = []string{"klingon"}
	b, _ := json.Marshal(all)
	writeRaw(t, st, string(b))

	res := st.Load()
	if res.State != StatePartial || len(res.Problems) != 2 {
		t.Fatalf("%s %v", res.State, res.Problems)
	}
	if got := res.Settings.Preferences(); got != want {
		t.Errorf("load: %+v, want %+v", got, want)
	}
	// An unrelated write: no new revision, same hash, in the result and the file.
	info = mustSet(t, st, "output.write_manifest", "false")
	if info.Before != want || info.After != want {
		t.Errorf("write: before %+v after %+v, want %+v", info.Before, info.After, want)
	}
	res = st.Load()
	if res.State != StatePartial || res.Settings.Preferences() != want {
		t.Errorf("reload: %s %+v", res.State, res.Settings.Preferences())
	}
	var top map[string]any
	json.Unmarshal([]byte(readRaw(t, st.Path())), &top)
	if top["preferences_revision"] != float64(want.Revision) || top["preferences_hash"] != want.Hash {
		t.Errorf("file records %v %v", top["preferences_revision"], top["preferences_hash"])
	}
	// A no-op change writes nothing and leaves the version alone.
	if again := edit(t, st, func(*Settings) {}); again.Wrote || again.After != want {
		t.Errorf("no-op: %+v", again)
	}
	noBrokenFiles(t, st)
}
