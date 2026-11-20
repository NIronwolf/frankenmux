// SPDX-License-Identifier: GPL-3.0-or-later

package inventory

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cache"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/store"
)

var ctx = context.Background()

func TestMain(m *testing.M) {
	// No test may touch the real per-user directories.
	dir, err := os.MkdirTemp("", "frankenmux-inventory-test-")
	if err != nil {
		panic(err)
	}
	os.Setenv(store.EnvDir, filepath.Join(dir, "data"))
	os.Setenv(cache.EnvDir, filepath.Join(dir, "cache"))
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// clock is a settable clock for the store.
type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }
func (c *clock) tick()          { c.t = c.t.Add(time.Second) }

func newStore(t *testing.T) (*store.Store, *clock) {
	t.Helper()
	ck := &clock{t: time.Unix(1_700_000_000, 0)}
	s, err := store.Open(ctx, filepath.Join(t.TempDir(), "data"), store.Options{Now: ck.now})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, ck
}

func newCache(t *testing.T) *cache.Cache {
	t.Helper()
	c, err := cache.Open(ctx, filepath.Join(t.TempDir(), "cache"), cache.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

// write makes a file with n bytes of a repeating pattern, in a directory whose
// name has a space and non-ASCII characters.
func write(t *testing.T, dir, name string, n int) string {
	t.Helper()
	p := filepath.Join(dir, name)
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i*7 + len(name))
	}
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func workDir(t *testing.T) string {
	t.Helper()
	d := filepath.Join(t.TempDir(), "Ünïcödé dir 映画")
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	return d
}

// snapshot is a file's content hash and identity, to prove it was not written.
type snapshot struct {
	sum  [32]byte
	id   cache.Identity
	mode os.FileMode
}

func snap(t *testing.T, path string) snapshot {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	id, _, err := cache.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Stat(path)
	return snapshot{sum: sha256.Sum256(b), id: id, mode: fi.Mode()}
}

func jsonOf(v any) (string, error) {
	var sb strings.Builder
	enc := json.NewEncoder(&sb)
	enc.SetIndent("", "  ")
	err := enc.Encode(v)
	return sb.String(), err
}

func contains(s, sub string) bool { return strings.Contains(s, sub) }
