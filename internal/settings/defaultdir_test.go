// SPDX-License-Identifier: GPL-3.0-or-later

package settings

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A staging or cache directory at the OS default that overlaps a media root
// never costs the media root its protection. The default is reported as
// needing an explicit safe setting and is unusable for writes; readable
// preferences, unrelated saves and repairs keep working.

// mediaEnv is a Linux environment whose default cache directory is
// <root>/media/frankenmux (XDG_CACHE_HOME=<root>/media) and whose default
// staging directory is <root>/media/data/frankenmux/staging (XDG_DATA_HOME), so
// the one media root that matters is also the parent of both defaults.
func mediaEnv(t *testing.T) (st Store, media string) {
	t.Helper()
	root := t.TempDir()
	media = filepath.Join(root, "media")
	if err := os.MkdirAll(media, 0o755); err != nil {
		t.Fatal(err)
	}
	vars := map[string]string{"XDG_CACHE_HOME": media, "XDG_DATA_HOME": filepath.Join(media, "data")}
	env := pathEnv{goos: "linux", getenv: func(k string) string { return vars[k] }, home: filepath.Join(root, "home")}
	return Store{Dir: filepath.Join(root, "config"), env: env}, media
}

func wantUnusable(t *testing.T, s *Settings, ids ...string) {
	t.Helper()
	for _, id := range ids {
		var err error
		switch id {
		case "storage.staging_dir":
			_, err = s.StagingDir()
		case "storage.cache_dir":
			_, err = s.CacheDir()
		}
		var p Problem
		if !errors.As(err, &p) || p.Key != id || !strings.Contains(p.Message, "overlaps the media root") || !strings.Contains(p.Message, "set "+id) {
			t.Errorf("%s: want an error naming the setting to change, got %v", id, err)
		}
	}
	var got []string
	for _, p := range s.UnusableDirs() {
		got = append(got, p.Key)
	}
	slices.Sort(got)
	if want := slices.Sorted(slices.Values(ids)); !slices.Equal(got, want) {
		t.Errorf("UnusableDirs %v, want %v", got, want)
	}
	if ps := s.Validate(); len(ps) == 0 {
		t.Error("Validate certifies a state with an unusable default directory")
	}
}

// The isolated public-API reproduction of the review finding.
func TestDefaultCacheInsideRootKeepsTheRootProtected(t *testing.T) {
	st, media := mediaEnv(t)
	writeRaw(t, st, `{"schema":1,"storage":{"media_roots":[`+jsonText(t, media)+`]}}`)
	res := st.Load()
	if res.State != StatePartial {
		t.Fatalf("%s %v", res.State, res.Problems)
	}
	s := res.Settings
	if !slices.Equal(s.Storage.MediaRoots, []string{media}) {
		t.Fatalf("the media root was dropped: %v", s.Storage.MediaRoots)
	}
	wantUnusable(t, s, "storage.cache_dir", "storage.staging_dir")
	// Protection did not disappear: another directory in the root is refused.
	if err := s.Set("storage.cache_dir", filepath.Join(media, "other")); err == nil {
		t.Error("a cache directory inside the root was accepted")
	}
	if err := s.CheckWritableDir(filepath.Join(media, "frankenmux")); err == nil {
		t.Error("CheckWritableDir allows the default cache directory")
	}
	if _, err := st.Modify(context.Background(), func(s *Settings) error { return s.Set("storage.cache_dir", filepath.Join(media, "other")) }); err == nil {
		t.Error("Modify accepted a cache directory inside the root")
	}
	noBrokenFiles(t, st)
}

func TestUnsafeDefaultDirsAcrossDirValuesAndRootLists(t *testing.T) {
	dirValues := map[string]struct {
		json string
		want []string // directories that end up unusable
	}{
		"absent":  {``, []string{"storage.cache_dir", "storage.staging_dir"}},
		"empty":   {`"cache_dir": "", "staging_dir": ""`, []string{"storage.cache_dir", "storage.staging_dir"}},
		"invalid": {`"cache_dir": 5, "staging_dir": "relative/dir"`, []string{"storage.cache_dir", "storage.staging_dir"}},
		// An explicit directory inside the root is set aside, and the default it
		// falls back to is inside the root too.
		"cross-rule invalid": {`"cache_dir": "@media/c", "staging_dir": "@media/s"`, []string{"storage.cache_dir", "storage.staging_dir"}},
		// A safe explicit directory is used; the other falls back.
		"one explicit and safe": {`"cache_dir": "@safe"`, []string{"storage.staging_dir"}},
	}
	rootLists := map[string]string{
		"valid":          `["@media"]`,
		"partly invalid": `["relative/x", "@media", 7]`,
		"invalid first":  `[" @media", "@media"]`,
	}
	for dn, dv := range dirValues {
		for rn, rl := range rootLists {
			t.Run(dn+"/"+rn, func(t *testing.T) {
				st, media := mediaEnv(t)
				safe := filepath.Join(t.TempDir(), "safe")
				// Paths go into JSON text, so escape them (Windows backslashes).
				esc := func(p string) string { j := jq(p); return j[1 : len(j)-1] }
				fill := func(x string) string {
					x = strings.ReplaceAll(x, "@media", esc(media))
					return strings.ReplaceAll(x, "@safe", esc(safe))
				}
				storage := `"media_roots": ` + fill(rl)
				if dv.json != "" {
					storage += ", " + fill(dv.json)
				}
				writeRaw(t, st, `{"schema":1,"preservation":{"preserve_chapters":true},"storage":{`+storage+`}}`)
				res := st.Load()
				if res.State != StatePartial || res.ContentDamaged() {
					t.Fatalf("%s %v", res.State, res.Problems)
				}
				s := res.Settings
				if !slices.Contains(s.Storage.MediaRoots, media) {
					t.Fatalf("the media root was dropped: %v", s.Storage.MediaRoots)
				}
				if !s.Preservation.PreserveChapters {
					t.Error("readable preferences were lost")
				}
				wantUnusable(t, s, dv.want...)
				if dn == "one explicit and safe" {
					if got, err := s.CacheDir(); err != nil || got != safe {
						t.Errorf("the safe explicit cache directory: %q %v", got, err)
					}
				}
				// Protection is intact: nothing inside the root can be set.
				for _, id := range []string{"storage.cache_dir", "storage.staging_dir"} {
					if err := s.Set(id, filepath.Join(media, "x")); err == nil {
						t.Errorf("%s inside the root was accepted", id)
					}
				}

				// An unrelated save works, and keeps the root and every raw value as typed.
				before := readRaw(t, st.Path())
				info, err := st.Modify(context.Background(), func(s *Settings) error { return s.Set("output.write_manifest", "false") })
				if err != nil {
					t.Fatalf("an unrelated save was blocked: %v", err)
				}
				if len(info.Unusable) != len(dv.want) {
					t.Errorf("SaveInfo.Unusable %v", info.Unusable)
				}
				after := readRaw(t, st.Path())
				if !strings.Contains(after, `"write_manifest": false`) || !strings.Contains(after, "media_roots") {
					t.Errorf("after:\n%s\nbefore:\n%s", after, before)
				}
				again := st.Load()
				if !slices.Contains(again.Settings.Storage.MediaRoots, media) || again.Settings.Output.WriteManifest {
					t.Errorf("reload: %+v", again.Settings.Storage)
				}
				wantUnusable(t, again.Settings, dv.want...)
				noBrokenFiles(t, st)

				// Repair: safe explicit directories make both usable, with no problem left.
				for _, id := range []string{"storage.cache_dir", "storage.staging_dir"} {
					p := filepath.Join(t.TempDir(), "d")
					if id == "storage.cache_dir" && dn == "one explicit and safe" {
						continue
					}
					mustSet(t, st, id, p)
				}
				fixed := st.Load().Settings
				if _, err := fixed.StagingDir(); err != nil {
					t.Errorf("staging after repair: %v", err)
				}
				if _, err := fixed.CacheDir(); err != nil {
					t.Errorf("cache after repair: %v", err)
				}
				if !slices.Contains(fixed.Storage.MediaRoots, media) {
					t.Error("the repair lost the media root")
				}
				if ps := fixed.UnusableDirs(); len(ps) != 0 {
					t.Errorf("%v", ps)
				}
			})
		}
	}
}

// An unrelated Reset and Modify of a conflicted state work; one that would
// introduce a new default overlap is refused.
func TestOnlyNewDefaultOverlapsAreRefused(t *testing.T) {
	st, media := mediaEnv(t)
	other := filepath.Join(filepath.Dir(media), "other")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	// Adding a root that contains the default cache directory is refused.
	if _, err := st.Modify(context.Background(), func(s *Settings) error { return s.Set("storage.media_roots", media) }); err == nil {
		t.Fatal("a root that makes the default cache directory unusable was accepted")
	}
	// With an explicit safe cache directory it is allowed.
	mustSet(t, st, "storage.cache_dir", filepath.Join(other, "c"))
	mustSet(t, st, "storage.staging_dir", filepath.Join(other, "s"))
	mustSet(t, st, "storage.media_roots", media)
	// Going back to the default cache directory would overlap the root now.
	if _, err := st.Modify(context.Background(), func(s *Settings) error { _, err := s.Reset("storage.cache_dir"); return err }); err == nil {
		t.Error("reset to a default inside a root was accepted")
	}
	if _, err := st.Modify(context.Background(), func(s *Settings) error { return s.Set("storage.cache_dir", "") }); err == nil {
		t.Error("set to the default inside a root was accepted")
	}
	if _, err := st.Modify(context.Background(), func(s *Settings) error { s.Storage.CacheDir = ""; return nil }); err == nil {
		t.Error("a direct edit to the default inside a root was accepted")
	}
	// Removing the root lifts it.
	mustSet(t, st, "storage.media_roots", "")
	mustSet(t, st, "storage.cache_dir", "")
	if res := st.Load(); res.State != StateOK {
		t.Errorf("%s %v", res.State, res.Problems)
	}
}

func TestCheckWritableDir(t *testing.T) {
	st, media := mediaEnv(t)
	root2, _ := brokenRoot(t) // a root that cannot be resolved: protected lexically
	writeRaw(t, st, `{"schema":1,"storage":{"media_roots":[`+jsonText(t, media)+`,`+jsonText(t, root2)+`, "relative/x"]}}`)
	s := st.Load().Settings
	outside := t.TempDir()
	link := filepath.Join(outside, "link")
	// The symlink case needs a privilege on Windows; the others do not.
	haveLink := trySymlink(t, media, link)
	cases := map[string]struct {
		dir     string
		allowed bool
	}{
		"outside":             {filepath.Join(outside, "cache"), true},
		"the root":            {media, false},
		"inside the root":     {filepath.Join(media, "a", "b"), false},
		"around the root":     {filepath.Dir(media), false},
		"inside a bad root":   {filepath.Join(root2, "c"), false},
		"around a bad root":   {filepath.Dir(root2), false},
		"sibling of the root": {media + "-other", true},
	}
	if haveLink {
		cases["through a symlink"] = struct {
			dir     string
			allowed bool
		}{filepath.Join(link, "c"), false}
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			err := s.CheckWritableDir(c.dir)
			if (err == nil) != c.allowed {
				t.Errorf("CheckWritableDir(%q) = %v, allowed %v", c.dir, err, c.allowed)
			}
			if err != nil && !strings.Contains(err.Error(), "cannot resolve") && !strings.Contains(err.Error(), "storage.media_roots") {
				t.Errorf("the error does not name the setting: %v", err)
			}
		})
	}
	// A directory whose location cannot be resolved is not certified.
	if err := s.CheckWritableDir(filepath.Join(root2, "x")); err == nil {
		t.Error("an unresolvable directory was accepted")
	}
	// No roots: everything is allowed.
	if err := New().CheckWritableDir(outside); err != nil {
		t.Errorf("%v", err)
	}
}
