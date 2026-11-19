// SPDX-License-Identifier: GPL-3.0-or-later

package settings

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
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
		s.Storage.MediaRoots = []string{"/m/a"}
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
		s.Storage.StagingDir = "/stage/x/../y/"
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
	if !strings.Contains(raw, `["eng","fre"]`) || !strings.Contains(raw, `["ger","original"]`) || s.Storage.StagingDir != "/stage/y" {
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
			s.Storage.MediaRoots = []string{"/m"}
			s.Storage.StagingDir = "/m/out"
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
	if got, err := resolveExisting(filepath.Join(file, "sub")); err == nil {
		t.Errorf("resolved %q through a regular file", got)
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
	// A file that names such a path is invalid for the machine's sake, and is
	// reported without being moved by a write.
	st := Store{Dir: filepath.Join(t.TempDir(), "config"), env: env}
	content := `{"schema": 1, "storage": {"media_roots": ["` + strings.ReplaceAll(broken, `\`, `\\`) + `"]}}`
	writeRaw(t, st, content)
	res := st.Load()
	if res.State != StateInvalid || res.ContentDamaged() || !res.Problems[0].Environment {
		t.Fatalf("%+v", res)
	}
	_, err = st.Modify(context.Background(), func(s *Settings) error { return s.Set("output.write_manifest", "false") })
	var inv *InvalidError
	if !errors.As(err, &inv) {
		t.Fatalf("err %v", err)
	}
	if readRaw(t, st.Path()) != content {
		t.Error("the file was changed")
	}
	if left, _ := filepath.Glob(st.Path() + ".*"); len(left) != 0 {
		t.Errorf("stray %v", left)
	}
}
