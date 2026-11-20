// SPDX-License-Identifier: GPL-3.0-or-later

package inventory

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestAddStoresAbsoluteCleanedPathsAndDedupes(t *testing.T) {
	s, _ := newStore(t)
	dir := workDir(t)
	a := write(t, dir, "a one.mkv", 100)
	b := write(t, dir, "b 二.mkv", 200)
	before := [2]snapshot{snap(t, a), snap(t, b)}

	// A messy spelling of a's path: a dot segment and a double separator.
	messy := dir + string(filepath.Separator) + "." + string(filepath.Separator) + "a one.mkv"
	p, created, err := Add(ctx, s, messy, b, "  Title 映画  ")
	if err != nil || !created {
		t.Fatalf("%v %v", created, err)
	}
	if p.A.Path != a || p.B.Path != b || p.Title != "Title 映画" {
		t.Fatalf("stored %+v", p)
	}
	if !filepath.IsAbs(p.A.Path) || p.A.Size != 100 || p.B.Size != 200 {
		t.Fatalf("identity: %+v", p)
	}

	// Reverse order, other spelling: the same pair.
	p2, created, err := Add(ctx, s, b, a, "other")
	if err != nil || created || p2.ID != p.ID || p2.Title != "Title 映画" {
		t.Fatalf("duplicate: %+v %v %v", p2, created, err)
	}
	// Relative paths are made absolute.
	wd, _ := os.Getwd()
	defer os.Chdir(wd)
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	p3, created, err := Add(ctx, s, "a one.mkv", "../Ünïcödé dir 映画/b 二.mkv", "")
	if err != nil || created || p3.ID != p.ID {
		t.Fatalf("relative duplicate: %+v %v %v", p3, created, err)
	}
	if after := [2]snapshot{snap(t, a), snap(t, b)}; after != before {
		t.Fatal("pair add changed a media file")
	}
}

func TestAddRejectsBadFiles(t *testing.T) {
	s, _ := newStore(t)
	dir := workDir(t)
	a := write(t, dir, "a.mkv", 10)
	b := write(t, dir, "b.mkv", 10)
	cases := []struct {
		name, a, b, want string
	}{
		{"missing A", filepath.Join(dir, "nope.mkv"), b, "A: "},
		{"missing B", a, filepath.Join(dir, "nope.mkv"), "B: "},
		{"directory", dir, b, "not a regular file"},
		{"same path", a, a, "same file"},
		{"same path spelled twice", a, filepath.Join(dir, ".", "a.mkv"), "same file"},
		{"empty", "", b, "empty"},
	}
	link := filepath.Join(dir, "link.mkv")
	if err := os.Link(a, link); err == nil {
		cases = append(cases, struct{ name, a, b, want string }{"hard link to the same file", a, link, "same file"})
	}
	if runtime.GOOS != "windows" {
		sym := filepath.Join(dir, "sym.mkv")
		if err := os.Symlink(a, sym); err == nil {
			cases = append(cases, struct{ name, a, b, want string }{"symlink to the same file", a, sym, "same file"})
		}
	}
	for _, c := range cases {
		_, _, err := Add(ctx, s, c.a, c.b, "")
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v (want %q)", c.name, err, c.want)
		}
	}
	if pairs, _ := s.ListPairs(ctx); len(pairs) != 0 {
		t.Fatalf("rejected adds left pairs: %d", len(pairs))
	}
}

// Two distinct files whose names differ only in case can exist on Linux, which
// lets the case-insensitive matching be tested here with an injected policy.
func TestAddMatchesCaseVariantsOfKnownSources(t *testing.T) {
	dir := workDir(t)
	lower := write(t, dir, "a one.mkv", 10)
	upper := write(t, dir, "A ONE.MKV", 10)
	b := write(t, dir, "b.mkv", 20)
	c := write(t, dir, "c.mkv", 30)
	skipIfSameFile(t, lower, upper)
	always := func(a, b os.FileInfo) bool { return true }
	never := func(a, b os.FileInfo) bool { return false }

	cases := []struct {
		name   string
		policy matchPolicy
		reuse  bool
	}{
		{"fold and same file", matchPolicy{foldCase: true, sameFile: always}, true},
		{"fold but different files", matchPolicy{foldCase: true, sameFile: never}, false},
		{"no folding (Linux rule)", matchPolicy{foldCase: false, sameFile: always}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := newStore(t)
			p1, created, err := add(ctx, s, lower, b, "", tc.policy)
			if err != nil || !created {
				t.Fatalf("first add: %v %v", created, err)
			}
			// The upper-case spelling, then the pair in reverse order.
			p2, created, err := add(ctx, s, b, upper, "", tc.policy)
			if err != nil {
				t.Fatal(err)
			}
			if tc.reuse {
				if created || p2.ID != p1.ID || p2.A.Path != lower {
					t.Fatalf("not deduped to the stored spelling: %+v created=%v", p2, created)
				}
			} else if !created || p2.ID == p1.ID {
				t.Fatalf("exact spelling must stay distinct: %+v created=%v", p2, created)
			}
			// A new pair with the variant shares the one source row.
			p3, created, err := add(ctx, s, upper, c, "", tc.policy)
			if err != nil || !created {
				t.Fatalf("new pair: %v %v", created, err)
			}
			wantA := upper
			if tc.reuse {
				wantA = lower
			}
			if p3.A.Path != wantA || (tc.reuse && p3.A.ID != p1.A.ID) {
				t.Fatalf("source row: %+v (first pair's %+v)", p3.A, p1.A)
			}
			pairs, _ := s.ListPairs(ctx)
			rows := map[int64]bool{}
			for _, p := range pairs {
				rows[p.A.ID], rows[p.B.ID] = true, true
			}
			wantRows := 4 // lower, upper, b, c
			if tc.reuse {
				wantRows = 3
			}
			if len(rows) != wantRows {
				t.Fatalf("%d source rows, want %d", len(rows), wantRows)
			}
		})
	}
}

// skipIfSameFile skips when two spellings name one file, as on a case-insensitive
// volume; comparing the path strings cannot tell.
func skipIfSameFile(t *testing.T, a, b string) {
	t.Helper()
	fa, errA := os.Stat(a)
	fb, errB := os.Stat(b)
	if errA != nil || errB != nil {
		t.Fatalf("stat: %v %v", errA, errB)
	}
	if os.SameFile(fa, fb) {
		t.Skip("file system is case-insensitive: both spellings name one file")
	}
}

// A candidate that is gone, or only looks like the file, is never reused.
func TestAddCaseFoldIgnoresMissingCandidate(t *testing.T) {
	s, _ := newStore(t)
	dir := workDir(t)
	lower := write(t, dir, "m one.mkv", 10)
	upper := write(t, dir, "M ONE.MKV", 10)
	b := write(t, dir, "b.mkv", 20)
	skipIfSameFile(t, lower, upper)
	pol := matchPolicy{foldCase: true, sameFile: func(a, b os.FileInfo) bool { return true }}
	if _, _, err := add(ctx, s, lower, b, "", pol); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(lower); err != nil {
		t.Fatal(err)
	}
	p, created, err := add(ctx, s, upper, b, "", pol)
	if err != nil || !created || p.A.Path != upper {
		t.Fatalf("%+v %v %v", p, created, err)
	}
}

// On Windows and macOS the real policy finds an upper-cased spelling of a file
// that is already known.
func TestAddRealCaseInsensitiveVolume(t *testing.T) {
	if runtime.GOOS != "windows" && runtime.GOOS != "darwin" {
		t.Skip("exact spelling on this OS")
	}
	s, _ := newStore(t)
	dir := workDir(t)
	a := write(t, dir, "a one.mkv", 10)
	b := write(t, dir, "b.mkv", 20)
	loud := filepath.Join(filepath.Dir(a), strings.ToUpper(filepath.Base(a)))
	if _, err := os.Stat(loud); err != nil {
		t.Skip("volume is case-sensitive")
	}
	p1, _, err := Add(ctx, s, a, b, "")
	if err != nil {
		t.Fatal(err)
	}
	p2, created, err := Add(ctx, s, loud, b, "")
	if err != nil || created || p2.ID != p1.ID || p2.A.Path != a {
		t.Fatalf("%+v %v %v", p2, created, err)
	}
	if _, _, err := Add(ctx, s, a, loud, ""); err == nil {
		t.Fatal("case variants of one file must be refused as the same file")
	}
}
