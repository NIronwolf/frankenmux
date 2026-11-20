// SPDX-License-Identifier: GPL-3.0-or-later

package settings

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// A JSON type error on one known key is an invalid value for that key, like an
// unknown language: the key alone falls back to its default.

func jsonText(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// canon re-encodes JSON text so that layout does not matter.
func canon(t *testing.T, text string) string {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(text), &v); err != nil {
		t.Fatalf("%q: %v", text, err)
	}
	return jsonText(t, v)
}

func TestTypeErrorIsAnInvalidValueForThatKeyOnly(t *testing.T) {
	for _, tc := range []struct{ key, raw, fix string }{
		{"output.write_manifest", `"yes"`, "false"},
		{"output.write_manifest", `1`, "false"},
		{"output.write_manifest", `null`, "false"},
		{"output.write_manifest", `["true"]`, "false"},
		{"preservation.subtitle_languages", `7`, "fre"},
		{"preservation.subtitle_languages", `[1]`, "fre"},
		{"preservation.subtitle_languages", `["eng", 2]`, "fre"},
		{"preservation.subtitle_languages", `"eng"`, "fre"},
		{"preservation.main_audio_languages", `{"a": 1}`, "eng,fre"},
		{"preservation.alternate_cuts", `5`, "hold-for-review"},
		{"storage.staging_dir", `5`, ""},
		{"storage.cache_dir", `["x"]`, ""},
		{"storage.media_roots", `5`, ""},
		{"storage.media_roots", `{"a": "x"}`, ""},
	} {
		t.Run(tc.key+"="+tc.raw, func(t *testing.T) {
			st := testStore(t)
			group, name, _ := strings.Cut(tc.key, ".")
			// Valid keys around the bad one, in its group and in others.
			build := func(withBad bool) string {
				groups := map[string]map[string]string{
					"preservation": {"preserve_chapters": "true", "subtitle_forced": "false"},
					"output":       {"write_container_tags": "false"},
				}
				if groups[group] == nil {
					groups[group] = map[string]string{}
				}
				if withBad {
					groups[group][name] = tc.raw
				}
				var parts []string
				for _, g := range Groups {
					if len(groups[g]) == 0 {
						continue
					}
					var members []string
					for _, n := range []string{"preserve_chapters", "subtitle_forced", "write_container_tags", name} {
						if v, ok := groups[g][n]; ok && !slices.Contains(members, jsonText(t, n)+": "+v) {
							members = append(members, jsonText(t, n)+": "+v)
						}
					}
					parts = append(parts, jsonText(t, g)+": {"+strings.Join(members, ", ")+"}")
				}
				return `{"schema": 1, ` + strings.Join(parts, ", ") + `}`
			}
			content := build(true)
			writeRaw(t, st, content)

			res := st.Load()
			if res.State != StatePartial || res.ContentDamaged() {
				t.Fatalf("state %s, problems %v", res.State, res.Problems)
			}
			if got := problemKeys(res.Problems); len(got) != 1 || got[0] != tc.key {
				t.Fatalf("problems name %v, want only %s", got, tc.key)
			}
			k, _ := LookupKey(tc.key)
			if v, _ := res.Settings.Value(tc.key); !equalValue(v, k.def) || !res.Settings.IsInvalid(tc.key) || res.Settings.IsExplicit(tc.key) {
				t.Errorf("%s = %v, invalid %v", tc.key, v, res.Settings.IsInvalid(tc.key))
			}
			// Every other key is as in the file.
			s := res.Settings
			if !s.Preservation.PreserveChapters || s.Preservation.SubtitleForced {
				t.Errorf("a valid preservation key was lost: %+v", s.Preservation)
			}
			if s.Output.WriteContainerTags {
				t.Errorf("a valid key of another group was lost: %+v", s.Output)
			}
			// The preferences version is that of the settings in use: the bad key counts as its default.
			clean := testStore(t)
			writeRaw(t, clean, build(false))
			if got, want := s.Preferences(), clean.Load().Settings.Preferences(); got != want {
				t.Errorf("preferences %+v, want %+v", got, want)
			}
			if readRaw(t, st.Path()) != content {
				t.Fatal("Load changed the file")
			}

			// A write of an unrelated key keeps the raw value, does not move the file, and warns (Kept).
			info := mustSet(t, st, "preservation.propose_lossless_merge", "false")
			if got := problemKeys(info.Kept); len(got) != 1 || got[0] != tc.key {
				t.Errorf("Kept %v", got)
			}
			noBrokenFiles(t, st)
			if got := canon(t, jsonText(t, fileValue(t, st, group, name))); got != canon(t, tc.raw) {
				t.Errorf("the raw value was not kept: %s, want %s", got, tc.raw)
			}
			if res := st.Load(); res.State != StatePartial || !res.Settings.Preservation.PreserveChapters || res.Settings.Preservation.SubtitleForced || res.Settings.Preservation.ProposeLosslessMerge {
				t.Errorf("reload: %s %v", res.State, res.Problems)
			}

			// set KEY fixes it, and so does reset KEY.
			info = mustSet(t, st, tc.key, tc.fix)
			if len(info.Kept) != 0 {
				t.Errorf("after set: Kept %v", info.Kept)
			}
			if res := st.Load(); res.State != StateOK || res.Settings.IsInvalid(tc.key) {
				t.Errorf("after set: %s %v", res.State, res.Problems)
			}
			writeRaw(t, st, content)
			if _, err := st.Modify(context.Background(), func(s *Settings) error { _, err := s.Reset(tc.key); return err }); err != nil {
				t.Fatal(err)
			}
			if res := st.Load(); res.State != StateOK || res.Settings.IsInvalid(tc.key) || res.Settings.IsExplicit(tc.key) || !res.Settings.Preservation.PreserveChapters {
				t.Errorf("after reset: %s %v", res.State, res.Problems)
			}
			noBrokenFiles(t, st)
		})
	}
}

// A direct edit of a field whose file value is invalid replaces it.
func TestDirectEditReplacesAnInvalidValue(t *testing.T) {
	st := testStore(t)
	writeRaw(t, st, `{"schema": 1, "output": {"write_manifest": "no"}}`)
	info := edit(t, st, func(s *Settings) { s.Output.WriteManifest = false })
	if len(info.Kept) != 0 {
		t.Errorf("Kept %v", info.Kept)
	}
	if res := st.Load(); res.State != StateOK || res.Settings.Output.WriteManifest {
		t.Errorf("%s %v", res.State, res.Problems)
	}
}

// Bookkeeping that cannot be read is not damage either: the preferences are in use.
func TestBadRevisionAndHashAreIgnored(t *testing.T) {
	st := testStore(t)
	writeRaw(t, st, `{"schema": 1, "preferences_revision": -1, "preferences_hash": "abc", "preservation": {"preserve_chapters": true}}`)
	res := st.Load()
	if res.State != StatePartial || res.ContentDamaged() || !res.Settings.Preservation.PreserveChapters {
		t.Fatalf("%s %v", res.State, res.Problems)
	}
	if got := problemKeys(res.Problems); !slices.Equal(got, []string{"preferences_hash", "preferences_revision"}) {
		t.Errorf("problems %v", got)
	}
	mustSet(t, st, "output.write_manifest", "false")
	noBrokenFiles(t, st)
	var top map[string]any
	if err := json.Unmarshal([]byte(readRaw(t, st.Path())), &top); err != nil {
		t.Fatal(err)
	}
	if h, _ := top["preferences_hash"].(string); !hashPattern.MatchString(h) || top["preferences_revision"].(float64) < 0 {
		t.Errorf("the next write did not record a valid version: %v", top)
	}
	if res := st.Load(); res.State != StateOK || !res.Settings.Preservation.PreserveChapters {
		t.Errorf("reload: %s %v", res.State, res.Problems)
	}
}

// --- an invalid media root is still protected ---

// brokenRoot returns a media root whose location cannot be resolved (a path
// through a regular file) and the directory that contains it.
func brokenRoot(t *testing.T) (root, parent string) {
	t.Helper()
	parent = t.TempDir()
	file := filepath.Join(parent, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(file, "media"), parent
}

func TestUnresolvableMediaRootStillProtectsItsLocation(t *testing.T) {
	root, parent := brokenRoot(t)
	elsewhere := filepath.Join(t.TempDir(), "elsewhere")
	for _, key := range []string{"storage.staging_dir", "storage.cache_dir"} {
		t.Run(key, func(t *testing.T) {
			st := testStore(t)
			// The directory from the file contains the root: it would hold the media inputs.
			writeRaw(t, st, `{"schema": 1, "storage": {"media_roots": [`+jsonText(t, root)+`], "`+strings.TrimPrefix(key, "storage.")+`": `+jsonText(t, parent)+`}}`)
			res := st.Load()
			if res.State != StatePartial {
				t.Fatalf("%s %v", res.State, res.Problems)
			}
			got := problemKeys(res.Problems)
			if !slices.Equal(got, []string{"storage.media_roots", key}) && !slices.Equal(got, []string{key, "storage.media_roots"}) {
				t.Fatalf("problems %v", got)
			}
			for _, p := range res.Problems {
				if p.Key == key && !strings.Contains(p.Message, "overlaps the media root") {
					t.Errorf("%+v", p)
				}
			}
			if len(res.Settings.Storage.MediaRoots) != 0 || res.Settings.Storage.StagingDir != "" || res.Settings.Storage.CacheDir != "" {
				t.Errorf("%+v", res.Settings.Storage)
			}
			// The same directory is refused when set while the root is still in the file.
			_, err := st.Modify(context.Background(), func(s *Settings) error { return s.Set(key, parent) })
			if err == nil || !strings.Contains(err.Error(), "overlaps the media root") {
				t.Errorf("set inside the protected location: %v", err)
			}
			// A directory elsewhere is fine, and the invalid root is kept as typed.
			mustSet(t, st, key, elsewhere)
			if v, _ := fileValue(t, st, "storage", "media_roots").([]any); len(v) != 1 || v[0] != root {
				t.Errorf("the root was not kept: %v", v)
			}
			noBrokenFiles(t, st)
			// Removing the root lifts the protection.
			mustSet(t, st, "storage.media_roots", "")
			mustSet(t, st, key, parent)
			if res := st.Load(); res.State != StateOK {
				t.Errorf("%s %v", res.State, res.Problems)
			}
		})
	}
}

func TestNonAbsoluteMediaRootStillProtectsItsLocation(t *testing.T) {
	dir := t.TempDir()
	media := filepath.Join(dir, "media")
	entry := " " + media // a stray space: not an absolute path
	for name, staging := range map[string]string{"inside": filepath.Join(media, "out"), "the root itself": media, "around it": dir} {
		t.Run(name, func(t *testing.T) {
			st := testStore(t)
			writeRaw(t, st, `{"schema": 1, "preservation": {"preserve_chapters": true}, "storage": {"media_roots": [`+jsonText(t, entry)+`], "staging_dir": `+jsonText(t, staging)+`}}`)
			res := st.Load()
			if res.State != StatePartial || !slices.Equal(problemKeys(res.Problems), []string{"storage.media_roots", "storage.staging_dir"}) {
				t.Fatalf("%s %v", res.State, res.Problems)
			}
			if !strings.Contains(res.Problems[0].Message, "not an absolute path") || !strings.Contains(res.Problems[1].Message, "overlaps the media root") {
				t.Errorf("%v", res.Problems)
			}
			if res.Settings.Storage.StagingDir != "" || !res.Settings.Preservation.PreserveChapters {
				t.Errorf("%+v", res.Settings)
			}
		})
	}
	// A staging directory elsewhere is untouched, and the entry is only reported.
	st := testStore(t)
	other := filepath.Join(t.TempDir(), "out")
	writeRaw(t, st, `{"schema": 1, "storage": {"media_roots": [`+jsonText(t, entry)+`, "relative/media"], "staging_dir": `+jsonText(t, other)+`}}`)
	res := st.Load()
	if res.State != StatePartial || !slices.Equal(problemKeys(res.Problems), []string{"storage.media_roots"}) || res.Settings.Storage.StagingDir != other {
		t.Fatalf("%s %v %+v", res.State, res.Problems, res.Settings.Storage)
	}
	// Setting staging into the protected location is refused.
	_, err := st.Modify(context.Background(), func(s *Settings) error { return s.Set("storage.staging_dir", filepath.Join(media, "x")) })
	if err == nil || !strings.Contains(err.Error(), "overlaps the media root") {
		t.Errorf("%v", err)
	}
}

// Text where a list of roots belongs is a type error for the key, but its path is still protected.
func TestMediaRootTextInsteadOfAListIsStillProtected(t *testing.T) {
	st := testStore(t)
	media := filepath.Join(t.TempDir(), "media")
	writeRaw(t, st, `{"schema": 1, "storage": {"media_roots": `+jsonText(t, media)+`, "staging_dir": `+jsonText(t, filepath.Join(media, "out"))+`}}`)
	res := st.Load()
	if res.State != StatePartial || !slices.Equal(problemKeys(res.Problems), []string{"storage.media_roots", "storage.staging_dir"}) {
		t.Fatalf("%s %v", res.State, res.Problems)
	}
	if len(res.Settings.Storage.MediaRoots) != 0 || res.Settings.Storage.StagingDir != "" {
		t.Errorf("%+v", res.Settings.Storage)
	}
}

// The comparison folds case where the volume usually does.
func TestLexicalRootComparisonFoldsCaseOnWindowsAndMac(t *testing.T) {
	dir := t.TempDir()
	entry := " " + filepath.Join(dir, "Media")
	staging := filepath.Join(dir, "media", "out")
	content := `{"schema": 1, "storage": {"media_roots": [` + jsonText(t, entry) + `], "staging_dir": ` + jsonText(t, staging) + `}}`
	for goos, folds := range map[string]bool{"linux": false, "darwin": true, "windows": true} {
		t.Run(goos, func(t *testing.T) {
			if runtime.GOOS == "windows" && !folds {
				t.Skip("filepath.Rel folds case on Windows whatever the simulated OS")
			}
			env := testEnv(t)
			env.goos = goos
			st := Store{Dir: filepath.Join(t.TempDir(), "config"), env: env}
			writeRaw(t, st, content)
			res := st.Load()
			asided := res.State == StatePartial && res.Settings.Storage.StagingDir == ""
			if asided != folds {
				t.Errorf("%s: staging set aside = %v, want %v (%s %v)", goos, asided, folds, res.State, res.Problems)
			}
		})
	}
}

// Valid, resolvable entries of a partly bad list stay in use and protect their
// location; only the bad entries are left out.
func TestPartlyBadMediaRootsKeepTheUsableEntries(t *testing.T) {
	good1, good2 := t.TempDir(), t.TempDir()
	broken, _ := brokenRoot(t)
	st := testStore(t)
	list := []any{good1, "relative/media", broken, 7, good2}
	content := `{
  "schema": 1,
  "preservation": {"preserve_chapters": true},
  "storage": {"media_roots": ` + jsonText(t, list) + `, "staging_dir": ` + jsonText(t, filepath.Join(good1, "out")) + `}
}`
	writeRaw(t, st, content)
	res := st.Load()
	if res.State != StatePartial || res.ContentDamaged() {
		t.Fatalf("%s %v", res.State, res.Problems)
	}
	if got := problemKeys(res.Problems); !slices.Equal(got, []string{"storage.media_roots", "storage.staging_dir"}) {
		t.Fatalf("problems %v", got)
	}
	s := res.Settings
	if got := s.Storage.MediaRoots; !slices.Equal(got, []string{good1, good2}) {
		t.Fatalf("roots in use %v", got)
	}
	msg := res.Problems[0].Message
	for _, want := range []string{"relative/media", "cannot resolve", "not text", "the others are in use"} {
		if !strings.Contains(msg, want) {
			t.Errorf("the problem lacks %q: %s", want, msg)
		}
	}
	if !s.Preservation.PreserveChapters || s.Storage.StagingDir != "" || !s.IsInvalid("storage.media_roots") || s.IsExplicit("storage.media_roots") {
		t.Errorf("%+v invalid %v", s.Storage, s.Invalid())
	}
	// The usable roots protect their location.
	if err := s.Set("storage.cache_dir", filepath.Join(good2, "c")); err == nil || !strings.Contains(err.Error(), "overlaps the media root") {
		t.Errorf("cache inside a usable root: %v", err)
	}

	// An unrelated write keeps the whole list as typed, and reports it.
	info := mustSet(t, st, "output.write_manifest", "false")
	if got := problemKeys(info.Kept); !slices.Equal(got, []string{"storage.staging_dir", "storage.media_roots"}) { // table order
		t.Errorf("Kept %v", got)
	}
	if got := canon(t, jsonText(t, fileValue(t, st, "storage", "media_roots"))); got != canon(t, jsonText(t, list)) {
		t.Errorf("the list was not kept as typed: %s", got)
	}
	noBrokenFiles(t, st)
	res = st.Load()
	if res.State != StatePartial || !slices.Equal(res.Settings.Storage.MediaRoots, []string{good1, good2}) {
		t.Errorf("reload: %s %v %v", res.State, res.Problems, res.Settings.Storage.MediaRoots)
	}
	// Set replaces the list; the protection of the bad entries goes with it.
	mustSet(t, st, "storage.media_roots", good1)
	if res := st.Load(); res.Settings.IsInvalid("storage.media_roots") || !slices.Equal(res.Settings.Storage.MediaRoots, []string{good1}) {
		t.Errorf("after set: %s %v", res.State, res.Problems)
	}
	// Reset clears it too.
	writeRaw(t, st, content)
	if _, err := st.Modify(context.Background(), func(s *Settings) error { _, err := s.Reset("storage.media_roots"); return err }); err != nil {
		t.Fatal(err)
	}
	if res := st.Load(); len(res.Settings.Storage.MediaRoots) != 0 || res.Settings.IsInvalid("storage.media_roots") {
		t.Errorf("after reset: %s %v", res.State, res.Problems)
	}
}

// A usable root that cannot be reached is left out like the other bad entries,
// and the rest stay in use.
func TestUnresolvableEntryOfAValidListIsTheOnlyOneLeftOut(t *testing.T) {
	good := t.TempDir()
	broken, parent := brokenRoot(t)
	st := testStore(t)
	writeRaw(t, st, `{"schema": 1, "storage": {"media_roots": [`+jsonText(t, good)+`, `+jsonText(t, broken)+`], "cache_dir": `+jsonText(t, parent)+`}}`)
	res := st.Load()
	if res.State != StatePartial || !slices.Equal(res.Settings.Storage.MediaRoots, []string{good}) {
		t.Fatalf("%s %v %v", res.State, res.Problems, res.Settings.Storage.MediaRoots)
	}
	if res.Settings.Storage.CacheDir != "" || !slices.Equal(problemKeys(res.Problems), []string{"storage.cache_dir", "storage.media_roots"}) {
		t.Errorf("%v %+v", res.Problems, res.Settings.Storage)
	}
	if !res.Problems[1].Environment {
		t.Errorf("not marked as a problem with the machine: %+v", res.Problems[1])
	}
}

// If a default path is the one in conflict with an invalid root, the root stays
// protected (see defaultdir_test.go): the file is still read, and only the
// default directories are unusable.
func TestInvalidRootThatContainsADefaultStaysProtected(t *testing.T) {
	st := testStore(t)
	writeRaw(t, st, `{"schema": 1, "preservation": {"preserve_chapters": true}, "storage": {"media_roots": [`+jsonText(t, " "+st.env.home)+`]}}`)
	res := st.Load()
	if res.State != StatePartial || !slices.Equal(problemKeys(res.Problems), []string{"storage.cache_dir", "storage.media_roots", "storage.staging_dir"}) || !res.Settings.Preservation.PreserveChapters {
		t.Fatalf("%s %v", res.State, res.Problems)
	}
	if !strings.Contains(res.Problems[1].Message, "not an absolute path") {
		t.Errorf("%s", res.Problems[1].Message)
	}
	for _, i := range []int{0, 2} {
		if !strings.Contains(res.Problems[i].Message, "overlaps the media root") {
			t.Errorf("%s", res.Problems[i].Message)
		}
	}
	if _, err := res.Settings.StagingDir(); err == nil {
		t.Error("the default staging directory is inside the protected root and must be unusable")
	}
	noBrokenFiles(t, st)
}
