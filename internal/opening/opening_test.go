// SPDX-License-Identifier: GPL-3.0-or-later
package opening

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestExpand(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "Été [1978] '映画'")
	if err := os.MkdirAll(filepath.Join(dir, "extras.mkv"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"b film.MKV", "a [x].mp4", "notes.txt", ".hidden.mkv", "extras.mkv/inner.mkv"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	other := filepath.Join(dir, "notes.txt")
	want := []string{other, filepath.Join(dir, "a [x].mp4"), filepath.Join(dir, "b film.MKV"), "gone.mkv"}
	if got := Expand([]string{other, dir, "gone.mkv"}); !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestGather(t *testing.T) {
	const quiet = 300 * time.Millisecond
	dir := filepath.Join(t.TempDir(), "a [b]")
	// What an earlier process left: an old note, half a note, and the lock's file.
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(dir, "1-1.json")
	for _, p := range []string{old, filepath.Join(dir, "2-2.json.part"), filepath.Join(dir, "lock")} {
		if err := os.WriteFile(p, []byte(`["/old.mkv"]`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(old, past, past); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	path := func(name string) string { return filepath.Join(root, name) }

	files := []string{path("a b.mkv"), path(`c "d" [e].mkv`), path("映画.mkv"), path("é.mkv")}
	var mu sync.Mutex
	var windows [][]string
	var wg sync.WaitGroup
	for i, f := range files {
		wg.Go(func() {
			time.Sleep(time.Duration(i) * quiet / 3)
			all, mine, err := Gather(dir, []string{f}, quiet)
			if err != nil {
				t.Error(err)
			}
			if mine {
				mu.Lock()
				windows = append(windows, all)
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	want := slices.Sorted(slices.Values(files))
	if len(windows) != 1 || !slices.Equal(windows[0], want) {
		t.Fatalf("got the windows %q, want one with %q", windows, want)
	}
	// Later ones are on their own.
	all, mine, err := Gather(dir, files[:1], quiet)
	if err != nil || !mine || !slices.Equal(all, files[:1]) {
		t.Errorf("a later file: %q, %t, %v", all, mine, err)
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".json") {
			t.Errorf("left behind: %s", e.Name())
		}
	}
	// Without a place for the notes the file still opens.
	if all, mine, err := Gather(old+"\x00", files[:1], quiet); err == nil || !mine || !slices.Equal(all, files[:1]) {
		t.Errorf("no directory: %q, %t, %v", all, mine, err)
	}
}
