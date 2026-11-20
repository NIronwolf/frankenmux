// SPDX-License-Identifier: GPL-3.0-or-later

package recommend_test

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cache"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/recommend"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/settings"
)

// TestPreferenceChangeDoesNotReprobe reads both sources through the cache once,
// then recomputes the proposal under changed preferences from the values it
// already holds, and from the cache again. The probe is counted: it must not
// run again.
func TestPreferenceChangeDoesNotReprobe(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	paths := [2]string{filepath.Join(dir, "a.mkv"), filepath.Join(dir, "b.mkv")}
	for i, p := range paths {
		if err := os.WriteFile(p, []byte{byte('a' + i)}, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var calls atomic.Int64
	c, err := cache.Open(ctx, filepath.Join(dir, "cache"), cache.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.Version = func(context.Context) (string, error) { return "test", nil }
	c.Probe = func(_ context.Context, path string) (media.Source, error) {
		calls.Add(1)
		a := media.AudioStream{}
		a.Index, a.Codec, a.Language, a.Channels = 1, media.Some("ac3"), media.Some("spa"), media.Some(6)
		if filepath.Base(path) == "a.mkv" {
			a.Language = media.Some("eng")
		}
		return media.Source{SchemaVersion: media.ProbeSchemaVersion, Path: path, FFprobeVersion: media.Some("test"), Audio: []media.AudioStream{a}}, nil
	}

	load := func() [2]media.Source {
		var out [2]media.Source
		for i, p := range paths {
			r, err := c.Get(ctx, p, cache.UseCache)
			if err != nil {
				t.Fatal(err)
			}
			out[i] = r.Source
		}
		return out
	}
	srcs := load()
	if calls.Load() != 2 {
		t.Fatalf("first read probed %d times, want 2", calls.Load())
	}

	p := settings.DefaultPreservation()
	first, err := recommend.Propose(recommend.Input{A: srcs[0], B: srcs[1], Prefs: p, OriginalLanguage: "eng"})
	if err != nil {
		t.Fatal(err)
	}
	p.MainAudioLanguages = []string{"spa"}
	srcs = load() // from the cache
	second, err := recommend.Propose(recommend.Input{A: srcs[0], B: srcs[1], Prefs: p, OriginalLanguage: "eng"})
	if err != nil {
		t.Fatal(err)
	}
	if n := calls.Load(); n != 2 {
		t.Errorf("ffprobe ran %d times, want 2: changing preferences must not re-probe", n)
	}
	if first.PreferencesHash == second.PreferencesHash {
		t.Error("preferences hash unchanged")
	}
	dispo := func(r recommend.Result, side recommend.Side) recommend.Disposition {
		for _, comp := range r.Components {
			if comp.Side == side && comp.Kind == recommend.KindAudio {
				return comp.Disposition
			}
		}
		t.Fatal("no audio component")
		return ""
	}
	if dispo(first, recommend.SideB) != recommend.NotNeeded || dispo(second, recommend.SideB) != recommend.Keep {
		t.Errorf("B's Spanish track: first %q, second %q", dispo(first, recommend.SideB), dispo(second, recommend.SideB))
	}
}
