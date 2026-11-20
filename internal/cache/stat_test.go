// SPDX-License-Identifier: GPL-3.0-or-later

package cache

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestStatClassifiesPaths(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "a b.mkv")
	if err := os.WriteFile(f, make([]byte, 12), 0o644); err != nil {
		t.Fatal(err)
	}
	id, av, err := Stat(f)
	if av != Present || err != nil || id.Size != 12 || id.MTimeSec == 0 {
		t.Fatalf("present: %+v %v %v", id, av, err)
	}
	if _, av, err := Stat(filepath.Join(dir, "nope")); av != Gone || err == nil {
		t.Fatalf("gone: %v %v", av, err)
	}
	if _, av, err := Stat(dir); av != Unreachable || err == nil {
		t.Fatalf("directory: %v %v", av, err)
	}
}

func TestFingerprintReportsTheIdentityItIsValidFor(t *testing.T) {
	c, _, _ := openTest(t, t.TempDir())
	f := filepath.Join(t.TempDir(), "x.bin")
	if err := os.WriteFile(f, make([]byte, 5000), 0o644); err != nil {
		t.Fatal(err)
	}
	want, _, _ := Stat(f)
	first, err := c.Fingerprint(context.Background(), f, AlgoPartial)
	if err != nil || first.FromCache || first.Identity != want {
		t.Fatalf("computed: %+v %v (want identity %+v)", first, err, want)
	}
	again, err := c.Fingerprint(context.Background(), f, AlgoPartial)
	if err != nil || !again.FromCache || again.Identity != want || again.Value != first.Value {
		t.Fatalf("stored: %+v %v", again, err)
	}
}
