// SPDX-License-Identifier: GPL-3.0-or-later

package settings

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func edit(t *testing.T, st Store, f func(*Settings)) SaveInfo {
	t.Helper()
	info, err := st.Modify(context.Background(), func(s *Settings) error { f(s); return nil })
	if err != nil {
		t.Fatal(err)
	}
	return info
}

// sameAsReload checks that what Modify reported is what a fresh load sees, and
// that a no-op save afterwards neither writes nor changes the version.
func sameAsReload(t *testing.T, st Store, info SaveInfo) *Settings {
	t.Helper()
	res := st.Load()
	if res.State != StateOK {
		t.Fatalf("reload: %s %v", res.State, res.Problems)
	}
	if got := res.Settings.Preferences(); got != info.After {
		t.Errorf("reload version %+v, Modify reported %+v", got, info.After)
	}
	again := edit(t, st, func(*Settings) {})
	if again.Wrote || again.After != info.After {
		t.Errorf("a no-op save after reload: %+v", again)
	}
	return res.Settings
}

func TestDirectEditOnMissingFileIsPersisted(t *testing.T) {
	st := testStore(t)
	info := edit(t, st, func(s *Settings) { s.Preservation.PreserveChapters = true })
	if !info.Wrote || info.After.Revision != 1 || info.After.Hash == pinnedDefaultHash {
		t.Fatalf("%+v", info)
	}
	if _, err := os.Stat(st.Path()); err != nil {
		t.Fatalf("an acknowledged edit was not written: %v", err)
	}
	s := sameAsReload(t, st, info)
	if !s.Preservation.PreserveChapters || !s.IsExplicit("preservation.preserve_chapters") {
		t.Error("the edit was lost on reload")
	}
	// The same change through Set gives the same file content, version and hash.
	other := testStore(t)
	viaSet := mustSet(t, other, "preservation.preserve_chapters", "true")
	if viaSet.After != info.After || readRaw(t, other.Path()) != readRaw(t, st.Path()) {
		t.Errorf("direct edit and Set differ:\n%s\n%s", readRaw(t, st.Path()), readRaw(t, other.Path()))
	}
}

func TestDirectEditOnExistingFileIsPersisted(t *testing.T) {
	st := testStore(t)
	mustSet(t, st, "output.write_manifest", "false")
	info := edit(t, st, func(s *Settings) {
		s.Preservation.PreserveChapters = true
		s.Preservation.AlternateCuts = AlternateCutsHold
		s.Storage.MediaRoots = []string{absPath("m", "a")}
		s.Output.WriteContainerTags = false
	})
	if !info.Wrote || info.After.Revision != 1 {
		t.Fatalf("%+v", info)
	}
	s := sameAsReload(t, st, info)
	if !s.Preservation.PreserveChapters || s.Preservation.AlternateCuts != AlternateCutsHold ||
		len(s.Storage.MediaRoots) != 1 || s.Output.WriteContainerTags || s.Output.WriteManifest {
		t.Errorf("edits lost or other keys disturbed: %+v", s)
	}
	for _, id := range []string{"preservation.preserve_chapters", "preservation.alternate_cuts", "storage.media_roots", "output.write_container_tags", "output.write_manifest"} {
		if !s.IsExplicit(id) {
			t.Errorf("%s is not in the file", id)
		}
	}
	if s.IsExplicit("preservation.subtitle_languages") {
		t.Error("an untouched key was written")
	}
}

func TestDirectEditIsNormalized(t *testing.T) {
	st := testStore(t)
	info := edit(t, st, func(s *Settings) {
		s.Preservation.SubtitleLanguages = []string{"English", "en", "fra"}
		s.Preservation.MainAudioLanguages = []string{"original", "German"}
		s.Storage.StagingDir = absPath("stage", "x") + string(filepath.Separator) + ".." + string(filepath.Separator) + "y" + string(filepath.Separator)
	})
	s := sameAsReload(t, st, info)
	if got := strings.Join(s.Preservation.SubtitleLanguages, ","); got != "eng,fre" {
		t.Errorf("subtitles %q", got)
	}
	raw := readRaw(t, st.Path())
	for _, bad := range []string{"English", `"en"`, "fra", "German"} {
		if strings.Contains(raw, bad) {
			t.Errorf("non-canonical %q was stored:\n%s", bad, raw)
		}
	}
	if !strings.Contains(raw, `["eng","fre"]`) || !strings.Contains(raw, `["ger","original"]`) || s.Storage.StagingDir != absPath("stage", "y") {
		t.Errorf("not canonical:\n%s", raw)
	}
	// The hash is the hash of the canonical values: the same as setting them
	// through Set on another store.
	other := testStore(t)
	mustSet(t, other, "preservation.subtitle_languages", "English,en,fra")
	last := mustSet(t, other, "preservation.main_audio_languages", "original,German")
	if info.After.Hash != last.After.Hash {
		t.Errorf("hash of a direct edit %s, of Set %s", info.After.Hash, last.After.Hash)
	}
	// The values handed back are canonical too.
	if got := strings.Join(info.Settings.Preservation.SubtitleLanguages, ","); got != "eng,fre" {
		t.Errorf("returned settings: %q", got)
	}
}

func TestReorderingAListIsNotAChange(t *testing.T) {
	st := testStore(t)
	first := mustSet(t, st, "preservation.subtitle_languages", "eng,fre")
	raw := readRaw(t, st.Path())
	info := edit(t, st, func(s *Settings) { s.Preservation.SubtitleLanguages = []string{"fre", "eng"} })
	if info.Wrote || info.After != first.After || readRaw(t, st.Path()) != raw {
		t.Errorf("reordering changed the file or version: %+v", info)
	}
	// Nor does it on reload, and a duplicate is not a change either.
	info = edit(t, st, func(s *Settings) { s.Preservation.SubtitleLanguages = []string{"fre", "eng", "French"} })
	if info.Wrote || info.After != first.After {
		t.Errorf("%+v", info)
	}
	if s := sameAsReload(t, st, first); strings.Join(s.Preservation.SubtitleLanguages, ",") != "eng,fre" {
		t.Errorf("%v", s.Preservation.SubtitleLanguages)
	}
	// Reordering together with a real change counts once.
	info = edit(t, st, func(s *Settings) {
		s.Preservation.SubtitleLanguages = []string{"fre", "eng"}
		s.Preservation.PreserveChapters = true
	})
	if info.After.Revision != first.After.Revision+1 {
		t.Errorf("%+v", info)
	}
	sameAsReload(t, st, info)
}

func TestDirectEditThenResetStaysReset(t *testing.T) {
	st := testStore(t)
	mustSet(t, st, "preservation.preserve_chapters", "true")
	info, err := st.Modify(context.Background(), func(s *Settings) error {
		_, err := s.Reset("preservation.preserve_chapters")
		return err
	})
	if err != nil || s2(st).IsExplicit("preservation.preserve_chapters") {
		t.Fatalf("reset did not remove the key: %v", err)
	}
	sameAsReload(t, st, info)
}

func s2(st Store) *Settings { return st.Load().Settings }

func TestDirectEditInvalidIsRefusedAndNothingWritten(t *testing.T) {
	st := testStore(t)
	for name, f := range map[string]func(*Settings){
		"enum":     func(s *Settings) { s.Preservation.AlternateCuts = "merge" },
		"language": func(s *Settings) { s.Preservation.SubtitleLanguages = []string{"klingon"} },
		"empty":    func(s *Settings) { s.Preservation.MainAudioLanguages = nil },
		"path":     func(s *Settings) { s.Storage.StagingDir = "relative" },
		"overlap": func(s *Settings) {
			s.Storage.MediaRoots = []string{absPath("m")}
			s.Storage.StagingDir = absPath("m", "out")
		},
	} {
		if _, err := st.Modify(context.Background(), func(s *Settings) error { f(s); return nil }); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := os.Stat(st.Path()); err == nil {
		t.Error("a refused edit created a file")
	}
}

func TestResolveExistingDoesNotWalkPastOtherErrors(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// "does not exist" steps up to the parent; the missing part is kept.
	got, err := resolveExisting(filepath.Join(root, "a", "b"))
	want, _ := filepath.EvalSymlinks(root)
	if err != nil || got != filepath.Join(want, "a", "b") {
		t.Errorf("missing suffix: %q %v", got, err)
	}
	// A path through a file is not "does not exist": the location is unknown.
	// Not on Windows either, where the OS says "not found" for such a path: an
	// existing ancestor that is not a directory makes the location unresolvable.
	for _, through := range []string{filepath.Join(file, "sub"), filepath.Join(file, "a", "b", "c")} {
		if got, err := resolveExisting(through); err == nil {
			t.Errorf("resolved %q through a regular file", got)
		}
	}
	// The file itself resolves.
	if got, err := resolveExisting(file); err != nil || got == "" {
		t.Errorf("an existing file: %q %v", got, err)
	}
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		locked := filepath.Join(root, "locked")
		if err := os.Mkdir(locked, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(locked, 0); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(locked, 0o700)
		if got, err := resolveExisting(filepath.Join(locked, "x", "y")); err == nil {
			t.Errorf("walked up past a permission error to %q", got)
		}
	}
}

func TestUnresolvedPathIsNotCertified(t *testing.T) {
	env := testEnv(t)
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	broken := filepath.Join(file, "sub")

	// A staging directory that cannot be resolved is refused, with the key and a
	// clear message, even though no media root overlaps it as far as can be told.
	s := newSettings(env)
	if err := s.Set("storage.media_roots", filepath.Join(t.TempDir(), "media")); err != nil {
		t.Fatal(err)
	}
	err := s.Set("storage.staging_dir", broken)
	var p Problem
	if !errors.As(err, &p) || p.Key != "storage.staging_dir" || !p.Environment || !strings.Contains(p.Message, "cannot resolve") || !strings.Contains(p.Message, "not accepted") {
		t.Errorf("staging: %#v", err)
	}
	// Likewise a media root.
	s = newSettings(env)
	err = s.Set("storage.media_roots", broken)
	if !errors.As(err, &p) || p.Key != "storage.media_roots" || !p.Environment {
		t.Errorf("media root: %#v", err)
	}
	// A file that names such a path has an invalid value, not a damaged file: it
	// is reported and never moved (invalid_test.go covers the writes).
	st := Store{Dir: filepath.Join(t.TempDir(), "config"), env: env}
	content := `{"schema": 1, "storage": {"media_roots": [` + jsonText(t, broken) + `]}}`
	writeRaw(t, st, content)
	res := st.Load()
	if res.State != StatePartial || res.ContentDamaged() || !res.Problems[0].Environment || res.Problems[0].Key != "storage.media_roots" {
		t.Fatalf("%+v", res)
	}
	if readRaw(t, st.Path()) != content {
		t.Error("Load changed the file")
	}
}

// --- reset followed by a direct edit ---

// modifyWith runs change in Modify and fails the test on error.
func modifyWith(t *testing.T, st Store, change func(*Settings) error) SaveInfo {
	t.Helper()
	info, err := st.Modify(context.Background(), change)
	if err != nil {
		t.Fatal(err)
	}
	return info
}

// agrees checks that the file, a reload, and what Modify reported all say the
// same thing: the returned values are the reloaded values, the reported revision
// and hash are the reloaded ones, and a following no-op save changes nothing.
func agrees(t *testing.T, st Store, info SaveInfo) *Settings {
	t.Helper()
	got := sameAsReload(t, st, info)
	if info.Settings.Preservation.Hash() != got.Preservation.Hash() || info.After != got.Preferences() {
		t.Errorf("Modify returned %+v, a reload has %+v", info.After, got.Preferences())
	}
	for _, k := range Keys() {
		if !equalValue(k.get(info.Settings), k.get(got)) {
			t.Errorf("%s: Modify returned %v, a reload has %v", k.ID, k.get(info.Settings), k.get(got))
		}
	}
	return got
}

func TestResetThenEditToTheOriginalValueIsPersisted(t *testing.T) {
	st := testStore(t)
	first := mustSet(t, st, "preservation.preserve_chapters", "true")
	before := readRaw(t, st.Path())
	info := modifyWith(t, st, func(s *Settings) error {
		if _, err := s.Reset("preservation"); err != nil {
			return err
		}
		s.Preservation.PreserveChapters = true
		return nil
	})
	if info.After != first.After || info.Before != first.After {
		t.Errorf("the final preferences equal the original, so the version must not move: %+v then %+v", first.After, info)
	}
	if after := readRaw(t, st.Path()); after != before || !strings.Contains(after, `"preserve_chapters": true`) {
		t.Errorf("the value was acknowledged and must be in the file:\n%s\nwas:\n%s", after, before)
	}
	if got := agrees(t, st, info); !got.Preservation.PreserveChapters || !got.IsExplicit("preservation.preserve_chapters") || got.PreferencesRevision() != 1 {
		t.Errorf("reload: %+v revision %d", got.Preservation, got.PreferencesRevision())
	}
}

func TestResetThenEditToADifferentValueIsPersisted(t *testing.T) {
	st := testStore(t)
	mustSet(t, st, "preservation.subtitle_languages", "fre")
	info := modifyWith(t, st, func(s *Settings) error {
		if _, err := s.Reset("preservation.subtitle_languages"); err != nil {
			return err
		}
		s.Preservation.SubtitleLanguages = []string{"ger"}
		return nil
	})
	if info.After.Revision != 2 {
		t.Errorf("%+v", info)
	}
	if got := agrees(t, st, info); !slices.Equal(got.Preservation.SubtitleLanguages, []string{"ger"}) {
		t.Errorf("reload has %v", got.Preservation.SubtitleLanguages)
	}
	// The same change through Set gives the same file and version.
	other := testStore(t)
	mustSet(t, other, "preservation.subtitle_languages", "fre")
	viaSet := mustSet(t, other, "preservation.subtitle_languages", "ger")
	if viaSet.After != info.After || readRaw(t, other.Path()) != readRaw(t, st.Path()) {
		t.Errorf("direct edit and Set differ:\n%s\n%s", readRaw(t, st.Path()), readRaw(t, other.Path()))
	}
}

func TestResetThenEditBackToTheDefaultStaysReset(t *testing.T) {
	st := testStore(t)
	mustSet(t, st, "preservation.preserve_chapters", "true")
	info := modifyWith(t, st, func(s *Settings) error {
		if _, err := s.Reset("preservation.preserve_chapters"); err != nil {
			return err
		}
		s.Preservation.PreserveChapters = false // the default
		return nil
	})
	if info.After.Revision != 2 || info.After.Hash != pinnedDefaultHash {
		t.Errorf("%+v", info)
	}
	if strings.Contains(readRaw(t, st.Path()), "preserve_chapters") {
		t.Errorf("a key whose final value is the default and that was reset is not written:\n%s", readRaw(t, st.Path()))
	}
	if got := agrees(t, st, info); got.IsExplicit("preservation.preserve_chapters") {
		t.Error("reload has the key explicit")
	}
}

func TestResetThenEditOutsidePreservation(t *testing.T) {
	st := testStore(t)
	mustSet(t, st, "storage.cache_dir", absPath("c1"))
	mustSet(t, st, "output.write_manifest", "false")
	info := modifyWith(t, st, func(s *Settings) error {
		if _, err := s.Reset(""); err != nil {
			return err
		}
		s.Storage.CacheDir = absPath("c2")
		s.Output.WriteManifest = false // equal to the original, different from the default
		return nil
	})
	got := agrees(t, st, info)
	if got.Storage.CacheDir != absPath("c2") || got.Output.WriteManifest || !got.IsExplicit("storage.cache_dir") || !got.IsExplicit("output.write_manifest") {
		t.Errorf("reload: %+v %+v", got.Storage, got.Output)
	}
}

// A key whose file value is invalid is replaced by a reset followed by an edit,
// and kept as typed when nothing touches it.
func TestResetThenEditReplacesAnInvalidValue(t *testing.T) {
	st := testStore(t)
	writeRaw(t, st, `{"schema": 1, "preservation": {"preserve_chapters": "yes"}}`)
	info := modifyWith(t, st, func(s *Settings) error {
		if _, err := s.Reset("preservation.preserve_chapters"); err != nil {
			return err
		}
		s.Preservation.PreserveChapters = true
		return nil
	})
	if got := agrees(t, st, info); !got.Preservation.PreserveChapters || got.IsInvalid("preservation.preserve_chapters") {
		t.Errorf("reload: %+v", got.Preservation)
	}
}

func TestDirectEditKeepsInvalidAndPartialValuesItDidNotTouch(t *testing.T) {
	good := t.TempDir()
	st := testStore(t)
	writeRaw(t, st, `{"schema": 1, "preservation": {"subtitle_sdh": 3}, "storage": {"media_roots": [`+jsonText(t, good)+`, "relative/x"]}}`)
	info := modifyWith(t, st, func(s *Settings) error { s.Preservation.PreserveChapters = true; return nil })
	if len(info.Kept) != 2 {
		t.Errorf("Kept %v", info.Kept)
	}
	raw := readRaw(t, st.Path())
	for _, want := range []string{`"subtitle_sdh": 3`, `"relative/x"`, `"preserve_chapters": true`} {
		if !strings.Contains(raw, want) {
			t.Errorf("%q was lost:\n%s", want, raw)
		}
	}
}
