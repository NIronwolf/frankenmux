// SPDX-License-Identifier: GPL-3.0-or-later

package settings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
)

const helperEnv = "FRANKENMUX_SETTINGS_TEST_HELPER"

// TestMain does two things. It points FRANKENMUX_CONFIG_DIR at a throwaway
// directory, so nothing here can touch the real per-user config. And it lets the
// test binary act as a second process for the concurrent-writer test: when
// helperEnv is set it runs one writer and exits.
func TestMain(m *testing.M) {
	if spec := os.Getenv(helperEnv); spec != "" {
		os.Exit(helperWriter(os.Getenv(EnvDir), spec))
	}
	dir, err := os.MkdirTemp("", "frankenmux-settings-test-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	os.Setenv(EnvDir, dir)
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// absRoot is the root of the native file system, the base of fixture paths that
// need not exist: "/" here, the temp directory's drive root on Windows (a path
// such as "/m/a" is not absolute there).
func absRoot() string {
	if runtime.GOOS == "windows" {
		return filepath.VolumeName(os.TempDir()) + `\`
	}
	return "/"
}

// absPath joins parts under absRoot: an absolute native path for a fixture.
func absPath(parts ...string) string {
	return filepath.Join(append([]string{absRoot()}, parts...)...)
}

// jq returns v as JSON text, so a Windows path's backslashes are escaped.
func jq(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

// symlinkOrSkip creates a symbolic link, or skips the test where the account may
// not create one.
func symlinkOrSkip(t *testing.T, target, link string) {
	t.Helper()
	if !trySymlink(t, target, link) {
		t.Skip("cannot create symbolic links here")
	}
}

// trySymlink creates a symbolic link and reports whether it could. It fails the
// test for any error except the one Windows gives an account without the
// privilege (Developer Mode or an administrator).
func trySymlink(t *testing.T, target, link string) bool {
	t.Helper()
	err := os.Symlink(target, link)
	if err == nil {
		return true
	}
	var errno syscall.Errno
	const errorPrivilegeNotHeld = 1314 // Windows ERROR_PRIVILEGE_NOT_HELD
	if runtime.GOOS == "windows" && (errors.Is(err, os.ErrPermission) || (errors.As(err, &errno) && errno == errorPrivilegeNotHeld)) {
		t.Logf("cannot create symbolic links here: %v", err)
		return false
	}
	t.Fatal(err)
	return false
}

// testEnv is a Linux environment rooted in a temp dir, so default paths are
// deterministic and never the real ones.
func testEnv(t *testing.T) pathEnv {
	t.Helper()
	root := t.TempDir()
	vars := map[string]string{}
	return pathEnv{goos: "linux", getenv: func(k string) string { return vars[k] }, home: filepath.Join(root, "home")}
}

// testStore is a store in a fresh temp directory with a deterministic
// environment.
func testStore(t *testing.T) Store {
	t.Helper()
	return Store{Dir: filepath.Join(t.TempDir(), "config"), env: testEnv(t)}
}

func mustSet(t *testing.T, st Store, id, text string) SaveInfo {
	t.Helper()
	info, err := st.Modify(context.Background(), func(s *Settings) error { return s.Set(id, text) })
	if err != nil {
		t.Fatalf("set %s %q: %v", id, text, err)
	}
	return info
}

func writeRaw(t *testing.T, st Store, content string) {
	t.Helper()
	if err := os.MkdirAll(st.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(st.Path(), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readRaw(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// helperWriter is one writer process of TestConcurrentProcesses. spec is
// "KEY=a,b,c": it sets KEY to each value in turn.
func helperWriter(dir, spec string) int {
	if dir == "" {
		fmt.Fprintln(os.Stderr, "helper: no config directory given")
		return 1
	}
	var id, list string
	for i := 0; i < len(spec); i++ {
		if spec[i] == '=' {
			id, list = spec[:i], spec[i+1:]
			break
		}
	}
	st := NewStore(dir)
	start := 0
	for i := 0; i <= len(list); i++ {
		if i == len(list) || list[i] == ',' {
			v := list[start:i]
			start = i + 1
			if _, err := st.Modify(context.Background(), func(s *Settings) error { return s.Set(id, v) }); err != nil {
				fmt.Fprintln(os.Stderr, "helper:", err)
				return 1
			}
		}
	}
	return 0
}

func TestConcurrentProcessesKeepEveryWrite(t *testing.T) {
	st := NewStore(filepath.Join(t.TempDir(), "config"))
	// Four processes, each repeatedly changing its own key and ending on a
	// non-default value. A lost update would leave some key at an earlier value.
	specs := []string{
		"preservation.preserve_chapters=true,false,true,false,true",
		"output.write_manifest=false,true,false,true,false",
		"preservation.alternate_cuts=hold-for-review,keep-separate,hold-for-review",
		"preservation.subtitle_languages=fre,ger,spa,eng,ita",
	}
	cmds := make([]*exec.Cmd, len(specs))
	for i, spec := range specs {
		cmd := exec.Command(os.Args[0], "-test.run=^$")
		cmd.Env = append(os.Environ(), helperEnv+"="+spec, EnvDir+"="+st.Dir)
		cmd.Stderr = os.Stderr
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		cmds[i] = cmd
	}
	for i, cmd := range cmds {
		if err := cmd.Wait(); err != nil {
			t.Fatalf("writer %q: %v", specs[i], err)
		}
	}
	res := st.Load()
	if res.State != StateOK {
		t.Fatalf("state %s: %v", res.State, res.Problems)
	}
	p := res.Settings.Preservation
	if !p.PreserveChapters || res.Settings.Output.WriteManifest || p.AlternateCuts != "hold-for-review" || len(p.SubtitleLanguages) != 1 || p.SubtitleLanguages[0] != "ita" {
		t.Fatalf("a write was lost: %+v %+v", p, res.Settings.Output)
	}
}

func TestConcurrentGoroutinesKeepEveryWrite(t *testing.T) {
	st := testStore(t)
	type job struct{ id, final string }
	jobs := []job{
		{"preservation.preserve_chapters", "true"},
		{"preservation.subtitle_sdh", "false"},
		{"preservation.subtitle_forced", "false"},
		{"output.write_manifest", "false"},
		{"output.write_container_tags", "false"},
		{"preservation.propose_lossless_merge", "false"},
		{"preservation.alternate_cuts", "hold-for-review"},
		{"preservation.unknown_language_tracks", "keep"},
	}
	errs := make(chan error, len(jobs))
	for _, j := range jobs {
		go func() {
			var err error
			// Several saves each, so the writers interleave.
			for range 5 {
				if _, err = st.Modify(context.Background(), func(s *Settings) error { return s.Set(j.id, j.final) }); err != nil {
					break
				}
			}
			errs <- err
		}()
	}
	for range jobs {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	res := st.Load()
	if res.State != StateOK {
		t.Fatalf("state %s: %v", res.State, res.Problems)
	}
	for _, j := range jobs {
		got, _ := res.Settings.Value(j.id)
		k, _ := LookupKey(j.id)
		if FormatValue(got) != j.final {
			t.Errorf("%s = %v, want %s (a write was lost; kind %s)", j.id, got, j.final, k.Kind)
		}
	}
	// Four preservation keys changed and each save was a change at most once.
	if r := res.Settings.PreferencesRevision(); r < 1 || r > len(jobs) {
		t.Errorf("revision %d", r)
	}
	// No temp files are left behind.
	entries, _ := os.ReadDir(st.Dir)
	for _, e := range entries {
		switch e.Name() {
		case FileName, FileName + ".bak", LockName:
		default:
			t.Errorf("stray file %s", e.Name())
		}
	}
}
