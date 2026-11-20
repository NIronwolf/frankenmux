// SPDX-License-Identifier: GPL-3.0-or-later

package decision

import (
	"context"
	"crypto/sha256"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cache"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/inventory"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/settings"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/store"
)

var ctx = context.Background()

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "frankenmux-decision-test-")
	if err != nil {
		panic(err)
	}
	os.Setenv(store.EnvDir, filepath.Join(dir, "data"))
	os.Setenv(cache.EnvDir, filepath.Join(dir, "cache"))
	os.Setenv(settings.EnvDir, filepath.Join(dir, "config"))
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func fact(v bool) media.Fact[bool] { return media.Fact[bool]{Value: v, Basis: media.BasisDeclared} }

func audio(idx int, codec, lang string, ch int) media.AudioStream {
	a := media.AudioStream{}
	a.Index = idx
	a.Codec = media.Some(codec)
	if lang != "" {
		a.Language = media.Some(lang)
	}
	a.Channels = media.Some(ch)
	return a
}

func commentary(a media.AudioStream) media.AudioStream {
	a.Commentary = fact(true)
	return a
}

func subtitle(idx int, lang string) media.SubtitleStream {
	s := media.SubtitleStream{}
	s.Index = idx
	s.Codec = media.Some("subrip")
	if lang != "" {
		s.Language = media.Some(lang)
	}
	return s
}

func video(idx int) media.VideoStream {
	v := media.VideoStream{}
	v.Index = idx
	v.Codec = media.Some("h264")
	v.Width, v.Height = media.Some(1920), media.Some(1080)
	return v
}

// probeA and probeB are two releases of one film: A has the English main track
// and a commentary, B has an English main track, a Spanish dub and an English
// subtitle. Neither has chapters.
func probeA(path string) media.Source {
	return media.Source{
		SchemaVersion: media.ProbeSchemaVersion, Path: path, FFprobeVersion: media.Some("ffprobe version 7.1"),
		Video:    []media.VideoStream{video(0)},
		Audio:    []media.AudioStream{audio(1, "flac", "eng", 6), commentary(audio(2, "ac3", "eng", 2))},
		Chapters: []media.Chapter{}, Subtitles: []media.SubtitleStream{subtitle(3, "eng")},
		Other: []media.OtherStream{}, Warnings: []string{},
	}
}

func probeB(path string) media.Source {
	return media.Source{
		SchemaVersion: media.ProbeSchemaVersion, Path: path, FFprobeVersion: media.Some("ffprobe version 7.1"),
		Video:    []media.VideoStream{video(0), video(5)},
		Audio:    []media.AudioStream{audio(1, "ac3", "eng", 6), audio(2, "ac3", "spa", 6)},
		Chapters: []media.Chapter{{}}, Subtitles: []media.SubtitleStream{subtitle(3, "eng")},
		Other: []media.OtherStream{}, Warnings: []string{},
	}
}

// world is a store with one pair of two real (synthetic) files, and the facts
// to decide it.
type world struct {
	s     *store.Store
	pair  store.Pair
	files [2]string
	clock time.Time
}

func newWorld(t *testing.T) *world {
	t.Helper()
	w := &world{clock: time.Unix(1_700_000_000, 0)}
	s, err := store.Open(ctx, filepath.Join(t.TempDir(), "data"), store.Options{Now: func() time.Time { return w.clock }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	w.s = s
	dir := filepath.Join(t.TempDir(), "Mëdia dir 映画")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for i, n := range []string{"a.mkv", "b.mkv"} {
		w.files[i] = filepath.Join(dir, n)
		b := make([]byte, 5000+i)
		for j := range b {
			b[j] = byte(j*7 + i)
		}
		if err := os.WriteFile(w.files[i], b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	p, _, err := inventory.Add(ctx, s, w.files[0], w.files[1], "t")
	if err != nil {
		t.Fatal(err)
	}
	w.pair = p
	return w
}

// facts reads both files as `decide` would (identity, fingerprint) and pairs
// them with the canned probes.
func (w *world) facts(t *testing.T, prefs *settings.Settings) Facts {
	t.Helper()
	srcs, err := inventory.CheckPair(inventory.Checker{}, w.pair)
	if err != nil {
		t.Fatal(err)
	}
	fps, err := inventory.EnsureFingerprints(ctx, w.s, nil, nil, srcs)
	if err != nil {
		t.Fatal(err)
	}
	side := func(i int, probe media.Source) Side {
		return Side{Source: [2]store.Source{w.pair.A, w.pair.B}[i], Identity: fps[i].Identity, Fingerprint: fps[i].Fingerprint, Probe: probe}
	}
	return Facts{A: side(0, probeA(w.files[0])), B: side(1, probeB(w.files[1])), Prefs: prefs}
}

// decide saves a keep-both (or the given outcome) decision under prefs.
func (w *world) decide(t *testing.T, prefs *settings.Settings, f Flags) store.Decision {
	t.Helper()
	facts := w.facts(t, prefs)
	req, err := NewRequest(w.pair.ID, f, facts.A.Probe, facts.B.Probe)
	if err != nil {
		t.Fatal(err)
	}
	req.OriginalLanguage = f.OriginalLanguage
	in, err := Build(req, facts)
	if err != nil {
		t.Fatal(err)
	}
	w.clock = w.clock.Add(time.Second)
	d, err := w.s.AddDecision(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// verdict is what the queue says about the pair now, under prefs.
func (w *world) verdict(t *testing.T, prefs *settings.Settings, chk inventory.Checker) (inventory.Entry, error) {
	t.Helper()
	pairs, err := w.s.ListPairs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	dec, err := NewDecider(ctx, w.s, prefs)
	if err != nil {
		t.Fatal(err)
	}
	q, err := inventory.Build(ctx, pairs, chk, dec)
	if err != nil {
		return inventory.Entry{}, err
	}
	return q[0], nil
}

func sha(t *testing.T, path string) [32]byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return sha256.Sum256(b)
}

// sourceInput is the input that re-records source i (0 = A) with the identity
// it has now and the given fingerprint.
func sourceInput(w *world, i int, fingerprint string) store.SourceInput {
	id, _, err := cache.Stat(w.files[i])
	if err != nil {
		panic(err)
	}
	return store.SourceInput{Path: w.files[i], Size: id.Size, MTimeSec: id.MTimeSec, MTimeNsec: id.MTimeNsec,
		FingerprintAlgorithm: cache.AlgoPartial, Fingerprint: fingerprint}
}
