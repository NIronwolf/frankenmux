// SPDX-License-Identifier: GPL-3.0-or-later

package settings

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestOSDefaultDirs(t *testing.T) {
	mk := func(goos, home string, vars map[string]string) pathEnv {
		return pathEnv{goos: goos, getenv: func(k string) string { return vars[k] }, home: home}
	}
	j := filepath.Join
	for _, tc := range []struct {
		name                 string
		env                  pathEnv
		config, staging, cch string
	}{
		{"linux default", mk("linux", "/h", nil), "/h/.config/frankenmux", "/h/.local/share/frankenmux/staging", "/h/.cache/frankenmux"},
		{"linux xdg", mk("linux", "/h", map[string]string{"XDG_CONFIG_HOME": "/x/c", "XDG_DATA_HOME": "/x/d", "XDG_CACHE_HOME": "/x/k"}),
			"/x/c/frankenmux", "/x/d/frankenmux/staging", "/x/k/frankenmux"},
		{"linux relative xdg ignored", mk("linux", "/h", map[string]string{"XDG_CONFIG_HOME": "rel", "XDG_DATA_HOME": "rel", "XDG_CACHE_HOME": "rel"}),
			"/h/.config/frankenmux", "/h/.local/share/frankenmux/staging", "/h/.cache/frankenmux"},
		{"windows", mk("windows", "", map[string]string{"LOCALAPPDATA": `C:\Users\u\AppData\Local`}),
			j(`C:\Users\u\AppData\Local`, "frankenmux", "config"), j(`C:\Users\u\AppData\Local`, "frankenmux", "data", "staging"), j(`C:\Users\u\AppData\Local`, "frankenmux", "cache")},
		{"darwin", mk("darwin", "/Users/u", nil),
			"/Users/u/Library/Application Support/frankenmux", "/Users/u/Library/Application Support/frankenmux/staging", "/Users/u/Library/Caches/frankenmux"},
	} {
		if runtime.GOOS == "windows" && tc.env.goos != "windows" {
			// filepath.IsAbs and Join follow the host, so POSIX paths are not
			// absolute (or not joined as written) here.
			continue
		}
		c, err1 := tc.env.configDir()
		s, err2 := tc.env.stagingDir()
		k, err3 := tc.env.cacheDir()
		if err1 != nil || err2 != nil || err3 != nil {
			t.Errorf("%s: %v %v %v", tc.name, err1, err2, err3)
			continue
		}
		if c != filepath.FromSlash(tc.config) || s != filepath.FromSlash(tc.staging) || k != filepath.FromSlash(tc.cch) {
			t.Errorf("%s:\n config  %s\n staging %s\n cache   %s", tc.name, c, s, k)
		}
	}
	for _, env := range []pathEnv{mk("linux", "", nil), mk("darwin", "", nil), mk("windows", "", nil)} {
		if _, err := env.configDir(); err == nil {
			t.Errorf("%s: no home, no error", env.goos)
		}
		if _, err := env.stagingDir(); err == nil {
			t.Errorf("%s: staging with no home, no error", env.goos)
		}
	}
}

func TestResolveDirPrecedence(t *testing.T) {
	t.Setenv(EnvDir, filepath.Join(t.TempDir(), "env"))
	flagDir := filepath.Join(t.TempDir(), "flag")
	if got, err := ResolveDir(flagDir); err != nil || got != flagDir {
		t.Errorf("flag: %q, %v", got, err)
	}
	if got, err := ResolveDir(""); err != nil || got != os.Getenv(EnvDir) {
		t.Errorf("env: %q, %v", got, err)
	}
	t.Setenv(EnvDir, "")
	want, wantErr := DefaultDir()
	if got, err := ResolveDir(""); got != want || (err == nil) != (wantErr == nil) {
		t.Errorf("default: %q, %v", got, err)
	}
	if got, err := ResolveDir("rel"); err != nil || !filepath.IsAbs(got) {
		t.Errorf("relative flag not made absolute: %q, %v", got, err)
	}
}

func TestOverlaps(t *testing.T) {
	root := t.TempDir()
	a := filepath.Join(root, "media")
	cases := []struct {
		goos, x, y string
		want       bool
	}{
		{"linux", a, a, true},
		{"linux", filepath.Join(a, "stage"), a, true},
		{"linux", a, filepath.Join(a, "sub", "deeper"), true},
		{"linux", filepath.Join(root, "other"), a, false},
		{"linux", a + "-2", a, false}, // a sibling with a shared prefix is not inside
	}
	if runtime.GOOS != "windows" {
		// filepath.Rel folds case on Windows whatever "goos" says, so a
		// case-sensitive answer can only be tested elsewhere.
		cases = append(cases, struct {
			goos, x, y string
			want       bool
		}{"linux", filepath.Join(root, "Media"), a, false})
	}
	for _, tc := range cases {
		if got, err := overlaps(tc.goos, tc.x, tc.y); err != nil || got != tc.want {
			t.Errorf("overlaps(%s, %s, %s) = %v, %v", tc.goos, tc.x, tc.y, got, err)
		}
	}
	// Windows and macOS volumes fold case.
	w, _ := overlaps("windows", filepath.Join(root, "Media", "x"), a)
	d, _ := overlaps("darwin", filepath.Join(root, "MEDIA"), a)
	if !w || !d {
		t.Error("case-insensitive systems must treat Media and media as one directory")
	}
}

func TestOverlapsFollowsSymlinks(t *testing.T) {
	root := t.TempDir()
	media := filepath.Join(root, "media")
	if err := os.Mkdir(media, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "innocent")
	symlinkOrSkip(t, media, link)
	// Staging reached through a link into the media root, in a part that does
	// not exist yet.
	if got, err := overlaps("linux", filepath.Join(link, "staging"), media); err != nil || !got {
		t.Error("a symlink into the media root hid the overlap")
	}
}

func TestStagingMustStayOutOfMediaRoots(t *testing.T) {
	env := testEnv(t)
	s := newSettings(env)
	root := filepath.Join(t.TempDir(), "media")
	if err := s.Set("storage.media_roots", root); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{root, filepath.Join(root, "stage")} {
		if err := s.Set("storage.staging_dir", bad); err == nil {
			t.Errorf("staging %s accepted inside the media root", bad)
		} else if p, ok := err.(Problem); !ok || p.Key != "storage.staging_dir" {
			t.Errorf("error does not name the key: %v", err)
		}
	}
	if err := s.Set("storage.staging_dir", filepath.Join(filepath.Dir(root), "staging")); err != nil {
		t.Errorf("staging beside the root rejected: %v", err)
	}
	// The other direction: a root that contains the staging directory.
	if err := s.Set("storage.media_roots", filepath.Dir(root)); err == nil {
		t.Error("a media root above the staging directory was accepted")
	}
	// The OS default staging directory is checked too.
	s = newSettings(env)
	home := env.home
	if err := s.Set("storage.media_roots", home); err == nil {
		t.Error("a media root containing the default staging directory was accepted")
	}
	// And cache and staging must not overlap.
	s = newSettings(env)
	if err := s.Set("storage.cache_dir", filepath.Join(home, ".local", "share", "frankenmux")); err == nil {
		t.Error("a cache directory containing the default staging directory was accepted")
	}
}
