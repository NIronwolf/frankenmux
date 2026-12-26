// SPDX-License-Identifier: GPL-3.0-or-later

package merge

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cleanup"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/settings"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/testmedia"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/titles"
)

// withDolbyVision puts a configuration record into an MP4 file with HEVC, as ffmpeg can only copy
// one. It goes to the end of the description of the picture, and every box around that grows.
func withDolbyVision(t *testing.T, path string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	record := make([]byte, 32)
	binary.BigEndian.PutUint32(record, 32)
	copy(record[4:], "dvvC")
	copy(record[8:], []byte{1, 0, 8 << 1, 6<<3 | 1<<2 | 1, 1 << 4}) // Profile 8.1, level 6, with RPU and base layer.
	from, end := 0, len(b)
	for _, box := range []struct {
		name string
		skip int // Of its own fields, before the boxes in it.
	}{{"moov", 0}, {"trak", 0}, {"mdia", 0}, {"minf", 0}, {"stbl", 0}, {"stsd", 8}, {"hvc1", 78}} {
		for at := from; ; {
			if at+8 > end {
				t.Fatalf("no %s in the file", box.name)
			}
			size := int(binary.BigEndian.Uint32(b[at:]))
			if string(b[at+4:at+8]) == box.name {
				binary.BigEndian.PutUint32(b[at:], uint32(size+len(record)))
				from, end = at+8+box.skip, at+size
				break
			}
			at += size
		}
	}
	if err := os.WriteFile(path, slices.Insert(b, end, record...), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestHDR(t *testing.T) {
	b := newBench(t)
	for _, c := range []struct {
		variant, word string
		vision        bool
	}{{"hdr10", "[HDR10]", false}, {"hdr10plus", "[HDR10Plus]", false}, {"hdr10", "[DV HDR10]", true}} {
		spec := testmedia.Variants()[c.variant]
		made, err := testmedia.Generate(context.Background(), spec, b.dir)
		if errors.Is(err, testmedia.ErrUnsupported) {
			t.Logf("%s was not tried: %v", c.variant, err)
			continue
		} else if err != nil {
			t.Fatal(err)
		}
		a := made
		if c.vision {
			a = b.make("vision.mp4", "-i", made, "-map", "0:v", "-c", "copy", "-tag:v", "hvc1")
			withDolbyVision(t, a)
		}
		plan, out := b.build(Job{Picture: a})
		b.same(c.word, out, "0", a, "0", moved(0, -1, plan))
		// At another speed nothing of it may change either, which the check looks at.
		sound := b.make("sound.mkv", join(soundOf(12, 300), []string{"-c:a", "ac3"})...)
		slow, slowed := b.build(Job{Picture: a, Sound: []Track{{File: sound, Sync: at(1.001, 0)}}})
		b.same(c.word+" slower", slowed, "0", a, "0", func(t float64) (float64, bool) { return t * 1.001, true })
		if now, err := media.Probe(context.Background(), slowed); err != nil || math.Abs(slow.pace-1.001) > 1e-12 || samePicture(slow.files[0].media.Video[0], now.Video[0]) != nil {
			t.Errorf("%s: slower, the colors are %+v, %v", c.word, now.Video[0].Color, err)
		}
		if !strings.Contains(plan.Name, c.word) || !strings.Contains(plan.Name, "[x265]") {
			t.Errorf("%s: %s", c.word, plan.Name)
		}
		s, err := media.Probe(context.Background(), out)
		if err != nil {
			t.Fatal(err)
		}
		color := s.Video[0].Color
		if !color.Mastering.Known() || !color.ContentLight.Known() || color.HDR10Plus.Value != (c.variant == "hdr10plus") || color.DolbyVision.Known() != c.vision {
			t.Errorf("%s: %+v", c.word, color)
		}
		if v := color.DolbyVision.Value; c.vision && (v.Profile.Or(0) != 8 || v.Level.Or(0) != 6 || v.BLCompatibilityID.Or(0) != 1) {
			t.Errorf("Dolby Vision is %+v", v)
		}
		// The check would see it if this got lost.
		for _, lose := range []func(*media.Color){
			func(c *media.Color) { c.Mastering = media.Fact[media.MasteringDisplay]{} },
			func(c *media.Color) { c.ContentLight = media.Fact[media.ContentLight]{} },
			func(c *media.Color) { c.Transfer.Value = "bt709" },
		} {
			less := s.Video[0]
			lose(&less.Color)
			if samePicture(plan.files[0].media.Video[0], less) == nil {
				t.Errorf("%s: a loss is not noticed", c.word)
			}
		}
	}
}

// A merged file gives its tracks to another one. Its tags say who made each, whatever its name is.
func TestMergeAgain(t *testing.T) {
	b := newBench(t)
	a := b.make("Title (2001) [Bluray-1080p][x264]-GroupA.mkv", join(pictureOf(4), soundOf(4, 200), []string{"-map", "0", "-map", "1"}, x264, []string{"-c:a", "ac3"})...)
	c := b.make("Title (2001) [Bluray-1080p][x264]-GroupB.mkv", join(pictureOf(4), soundOf(4, 300), []string{"-map", "0", "-map", "1"}, x264, []string{"-c:a", "aac"})...)
	d := b.make("Title (2001) [Bluray-1080p][x264].mkv", join(soundOf(4, 400), []string{"-c:a", "flac"})...)
	_, out := b.build(Job{Picture: a, Sound: []Track{{File: c}, {File: a}, {File: d}}})
	merged := filepath.Join(b.dir, "Title (2001) [Bluray-1080p][AAC 2.0][x264][GroupX+GroupY]-MERGED.mkv") // Not what the tags say.
	if err := os.Rename(out, merged); err != nil {
		t.Fatal(err)
	}
	e := b.make("Title (2001) [WEBDL-1080p][h264]-GroupE.mkv", join(pictureOf(4), x264)...)
	plan, out := b.build(Job{Picture: e, Sound: []Track{{File: merged}, {File: merged, Index: 2}}})
	if want := "Title (2001) [WEBDL-480p][AAC 2.0][x264][GroupE+GroupB]-MERGED.mkv"; plan.Name != want {
		t.Errorf("%s, want %s", plan.Name, want)
	}
	got, err := probe(context.Background(), out)
	if err != nil {
		t.Fatal(err)
	}
	if s := got.Streams; s[1].Tags[fileTag] != filepath.Base(c) || s[1].Tags[groupTag] != "GroupB" || s[2].Tags[fileTag] != filepath.Base(d) || s[2].Tags[groupTag] != "" {
		t.Errorf("%+v, %+v", s[1].Tags, s[2].Tags)
	}
}

// From two versions that are kept to a file in the main library, after which both can be marked.
func TestPlace(t *testing.T) {
	b := newBench(t)
	lib, recycle := t.TempDir(), t.TempDir()
	home := filepath.Join(lib, "Title (2001)")
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatal(err)
	}
	b.dir = home
	a := b.make("Title (2001) [Bluray-1080p][x264]-GroupA.mkv", join(pictureOf(4), x264)...)
	b.dir = recycle
	c := b.make("Title.2001.1080p.BluRay.x264-GroupB.mkv", join(pictureOf(4), soundOf(4, 300), []string{"-map", "0", "-map", "1"}, x264, []string{"-c:a", "aac"})...)

	data := t.TempDir()
	l := titles.Open(titles.Options{Config: t.TempDir(), Data: data, Cache: t.TempDir(), Look: func(context.Context, string) (string, error) { return "", nil },
		Warn: func(m string) { t.Error(m) }, Probe: media.Probe})
	defer l.Close()
	l.Start()
	for _, f := range []titles.Folder{{Path: lib, Kind: titles.Movies, Main: true}, {Path: recycle, Kind: titles.Movies}} {
		if err := l.Put("", f); err != nil {
			t.Fatal(err)
		}
	}
	version := func(path string) (f titles.File, ok bool) {
		places, _ := l.Places([]string{path})
		return places[0].File, places[0].File.Path != ""
	}
	for range 200 {
		_, one := version(a)
		if _, two := version(c); one && two {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	l.SetKept(map[string]titles.Keep{a: {Picture: true}, c: {Sounds: []titles.Sound{{Default: true}}}})

	plan := b.plan(Job{Picture: a, Sound: []Track{{File: c, Default: true}}})
	built, err := plan.Build(context.Background(), b.staging, nil)
	if err != nil {
		t.Fatal(err)
	}
	cleaner := &cleanup.Cleaner{Dir: data, Warn: func(m string) { t.Error(m) }}
	content, _ := os.ReadFile(built.File.Path)
	refuse := func(dir, name, want string) {
		t.Helper()
		if f, err := built.Place(context.Background(), cleaner, dir, name, nil); err == nil || !strings.Contains(err.Error(), want) || f.Path != "" {
			t.Errorf("%v, want %q", err, want)
		}
		b.onlyInStaging(built.File.Path)
	}
	refuse(home, filepath.Base(a), cleanup.ErrTaken.Error())
	refuse(home, "a/b.mkv", "cannot have / in it")
	refuse(filepath.Join(home, "none"), plan.Name, "is not there")

	// Kept versions cannot be marked before.
	fa, _ := version(a)
	if _, err := l.Mark(fa); err == nil || !strings.Contains(err.Error(), "kept for the final file") {
		t.Error(err)
	}
	placed, err := built.Place(context.Background(), cleaner, home, plan.Name, nil)
	if now, _ := os.ReadFile(placed.Path); err != nil || placed.Path != filepath.Join(home, plan.Name) || !bytes.Equal(now, content) {
		t.Fatalf("%v, %+v", err, placed)
	}
	b.onlyInStaging()

	// What part 2 does then.
	l.Check([]string{placed.Path})
	release := map[string]titles.Keep{}
	for _, f := range plan.Versions() {
		release[f.Path] = titles.Keep{}
	}
	l.SetKept(release)
	for _, path := range []string{a, c} {
		f, _ := version(path)
		if _, err := l.Mark(f); err != nil {
			t.Errorf("%s: %v", filepath.Base(path), err)
		}
	}
	f, ok := version(placed.Path)
	if _, err := l.Mark(f); !ok || !errors.Is(err, cleanup.ErrLast) {
		t.Errorf("the new file is not the one that stays: %v", err)
	}
}

func TestPlaceOnAnotherDisk(t *testing.T) {
	b := newBench(t)
	a := b.make("a.mkv", join(pictureOf(4), x264)...)
	plan := b.plan(Job{Picture: a})
	built, err := plan.Build(context.Background(), b.staging, nil)
	if err != nil {
		t.Fatal(err)
	}
	content, _ := os.ReadFile(built.File.Path)
	to, bg := t.TempDir(), context.Background()
	cleaner := &cleanup.Cleaner{Dir: t.TempDir(), Warn: func(m string) { t.Error(m) }, Rename: cleanup.Apart}
	empty := func() {
		t.Helper()
		if e, _ := os.ReadDir(to); len(e) != 0 {
			t.Errorf("left behind: %v", e)
		}
	}
	ctx, cancel := context.WithCancel(bg)
	if _, err := built.Place(ctx, cleaner, to, "x.mkv", func(p cleanup.Progress) {
		if p.Comparing {
			cancel()
		}
	}); !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
	empty()
	// Somebody puts a file there while it is copied.
	if _, err := built.Place(bg, cleaner, to, "x.mkv", func(p cleanup.Progress) {
		os.WriteFile(filepath.Join(to, "x.mkv"), []byte("theirs"), 0o600)
	}); err != cleanup.ErrTaken {
		t.Error(err)
	}
	if theirs, _ := os.ReadFile(filepath.Join(to, "x.mkv")); string(theirs) != "theirs" {
		t.Error("it was written over")
	}
	os.Remove(filepath.Join(to, "x.mkv"))
	empty()
	b.onlyInStaging(built.File.Path)
	if f, err := built.Place(bg, cleaner, to, "x.mkv", nil); err != nil {
		t.Error(err)
	} else if now, _ := os.ReadFile(f.Path); !bytes.Equal(now, content) {
		t.Error("the copy is not the same")
	}
	b.onlyInStaging()
}

func TestStagingDir(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_DATA_HOME", root)
	t.Setenv("LOCALAPPDATA", root)
	t.Setenv("HOME", root)
	s := settings.New()
	dir, err := StagingDir(s)
	if i, e := os.Stat(dir); err != nil || e != nil || !i.IsDir() || !strings.HasPrefix(dir, root) {
		t.Errorf("%s, %v, %v", dir, err, e)
	}
	// One that the person chose is used as it is. Whether it is there is for Build to say.
	s.Storage.StagingDir = filepath.Join(root, "mine")
	if dir, err := StagingDir(s); err != nil || dir != s.Storage.StagingDir {
		t.Errorf("%s, %v", dir, err)
	}
	if _, err := os.Stat(s.Storage.StagingDir); err == nil {
		t.Error("it was made")
	}
	s.Storage.MediaRoots = []string{root}
	if dir, err := StagingDir(s); err == nil {
		t.Errorf("%s is among the media", dir)
	}
}
