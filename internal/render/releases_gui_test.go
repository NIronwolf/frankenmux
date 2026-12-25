// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl

package render

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/testmedia"
)

// readersOf counts this program's ffmpeg and ffprobe jobs on a file. Linux only.
func readersOf(path string) (n int) {
	stats, _ := filepath.Glob("/proc/[0-9]*/stat")
	for _, f := range stats {
		b, _ := os.ReadFile(f)
		var state string
		var parent int
		if i := bytes.LastIndexByte(b, ')'); i >= 0 {
			fmt.Sscanf(string(b[i+1:]), "%s %d", &state, &parent)
		}
		if parent != os.Getpid() || state == "Z" {
			continue
		}
		if args, _ := os.ReadFile(filepath.Join(filepath.Dir(f), "cmdline")); bytes.Contains(args, []byte(path)) {
			n++
		}
	}
	return
}

// stallReading keeps the sync of a pair from being over before a side is changed: ffmpeg
// waits before it reads path for as long as the returned file exists.
// Linux only.
func stallReading(t *testing.T, path string) string {
	stall := filepath.Join(t.TempDir(), "stall")
	if runtime.GOOS == "linux" {
		real, err := exec.LookPath("ffmpeg")
		if err != nil {
			t.Fatal(err)
		}
		bin := t.TempDir()
		script := "#!/bin/sh\ncase \"$*\" in *'" + path + "'*) while [ -e '" + stall + "' ]; do sleep .05; done;; esac\nexec '" + real + "' \"$@\"\n"
		if err := errFirst(os.WriteFile(filepath.Join(bin, "ffmpeg"), []byte(script), 0o700), os.WriteFile(stall, nil, 0o600)); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	return stall
}

// Swapping turns the sync round; nothing is found anew. The automatic sync of the first
// order goes on and is applied the right way round, and so is one set by hand and not
// stored. Hidden window, about ten seconds.
func TestReleasesSwap(t *testing.T) {
	guiSampledEnabled(t)
	if runtime.GOOS != "linux" {
		t.Skip("needs a sync that can be kept from ending")
	}
	var files [2]string
	for i, v := range []testmedia.Variant{testmedia.VariantA, testmedia.VariantB} {
		var err error
		if files[i], _, err = testmedia.GenerateShots(context.Background(), autoSyncShots(), v, guiMediaDir(t)); err != nil {
			t.Fatal(err)
		}
	}
	stall, store := stallReading(t, files[1]), &memStore{}
	holdInject = true
	defer func() { holdInject = false }()
	runAnchorExercise(t, Options{Paths: files, AutoSync: true, Timings: store}, func(r anchorRig) error {
		if _, e := r.jump(3); e != nil {
			return e
		}
		if e := r.waitFor(20*time.Second, "work on the pair", func() bool { return readersOf(files[1]) > 0 }); e != nil {
			return e
		}
		swap := func(when string) error {
			at := r.ids()
			if e := errFirst(r.press(keySwapSides, 0), r.drive(150*time.Millisecond)); e != nil {
				return e
			}
			if got := r.ids(); got != [2]int{at[1], at[0]} {
				return fmt.Errorf("%s: pictures %v became %v", when, at, got)
			}
			return nil
		}
		if e := swap("swapped while syncing"); e != nil {
			return e
		}
		if readersOf(files[1]) == 0 {
			return fmt.Errorf("the swap ended the sync")
		}
		_ = os.Remove(stall)
		synced := func() bool { _, ok := LoadPairSync(context.Background(), store, files); return ok }
		if e := errFirst(r.waitFor(60*time.Second, "the sync", synced), r.drive(300*time.Millisecond)); e != nil {
			return e
		}
		for _, d := range []int{1, 8, 5} {
			if got, e := r.jump(d); e != nil || got[0] != got[1] || got[0] < 0 {
				return fmt.Errorf("synced after a swap, key %d: pictures %v (%v)", d, got, e)
			}
		}
		// A sync by hand, two pictures off, that is not stored: gone from the store.
		if e := errFirst(r.press(keyManualSync, 0), r.press(keyRightForward, 0), r.press(keyRightForward, 0), r.press(keySetAnchor, 0), r.drive(150*time.Millisecond)); e != nil {
			return e
		}
		store.mu.Lock()
		clear(store.records)
		store.mu.Unlock()
		if e := swap("swapped with a hand sync"); e != nil {
			return e
		}
		got, e := r.jump(8)
		if e != nil || got[0]-got[1] != 2 {
			return fmt.Errorf("a hand sync after a swap: pictures %v (%v), want the left one 2 ahead", got, e)
		}
		// Undone: the automatic sync, the right way round.
		if e := errFirst(r.press(keyUndo, 0), r.drive(150*time.Millisecond)); e != nil {
			return e
		}
		if got := r.ids(); got[0] != got[1] {
			return fmt.Errorf("after Backspace: pictures %v", got)
		}
		return nil
	})
}

// Changing a side while the window runs, by the picture numbers on both sides: the
// side that stays keeps its picture, and the other one comes to the same picture once
// the new pair is synced. Right, left and swapped, while the first pair is still being
// synced, in manual sync mode, paused and playing. Three edits of one film with
// different openings. Hidden window, about half a minute.
//
//	FRANKENMUX_GUI_SYNC=smoke go test -tags 'mpvgl imgui' ./internal/render -run TestReleases -v -count=1
func TestReleasesInApp(t *testing.T) {
	guiSampledEnabled(t)
	l := autoSyncShots()
	l.Shots[len(l.Shots)/2].TrimB = 1.5
	var files [3]string
	for i, v := range []testmedia.Variant{testmedia.VariantA, testmedia.VariantB} {
		var err error
		if files[i], _, err = testmedia.GenerateShots(context.Background(), l, v, guiMediaDir(t)); err != nil {
			t.Fatal(err)
		}
	}
	// With its sound: a film without any starts sooner than one with it, and the pair is
	// then repaired in playback, which is not looked at here.
	files[2] = guiFixture(t, "releases-c", func(dir string) (string, error) {
		out := filepath.Join(dir, "releases-c.mkv")
		b, err := exec.Command("ffmpeg", "-v", "error", "-y", "-ss", "2", "-i", files[0], "-map", "0", "-c:v", "libx264", "-preset", "ultrafast", "-crf", "12", "-g", "48", out).CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("%w: %s", err, b)
		}
		return out, nil
	})
	stall := stallReading(t, files[1])
	store := &memStore{}
	stored := func(a, b int) func() bool {
		return func() bool {
			_, ok := LoadPairSync(context.Background(), store, [2]string{files[a], files[b]})
			return ok
		}
	}
	holdInject = true
	defer func() { holdInject = false }()
	const shift = 1
	o := Options{Paths: [2]string{files[0], files[1]}, More: files[2:], AutoSync: true, Timings: store, ContentOffsets: [2]float64{0, 1}}
	runAnchorExercise(t, o, func(r anchorRig) error {
		press := func(key, mods int) error {
			return errFirst(r.press(key, mods), r.drive(150*time.Millisecond))
		}
		together := func(when string) error {
			if got := r.ids(); got[0] != got[1] || got[0] < 0 {
				return fmt.Errorf("%s: pictures %v", when, got)
			}
			return nil
		}
		// The whole film: a map of the pair before would show at some of these.
		whole := func(when string) error {
			for _, d := range []int{1, 4, 8, 5} {
				if _, e := r.jump(d); e != nil {
					return e
				}
				if e := together(fmt.Sprintf("%s, key %d", when, d)); e != nil {
					return e
				}
			}
			return nil
		}

		// The right side, while the first pair is being synced.
		if _, e := r.jump(3); e != nil {
			return e
		}
		if runtime.GOOS == "linux" {
			if e := r.waitFor(20*time.Second, "work on the first pair", func() bool { return readersOf(files[1]) > 0 }); e != nil {
				return e
			}
		}
		at := r.ids()
		if e := r.press(keyNextRelease, 0); e != nil {
			return e
		}
		if got := r.ids(); got[0] != at[0] {
			return fmt.Errorf("a new right side moved the left picture from %d to %d", at[0], got[0])
		}
		if n := readersOf(files[1]); n > 0 {
			return fmt.Errorf("%d jobs still read the file that left", n)
		}
		_ = os.Remove(stall)
		if r.cs[1].offset != 0 {
			return fmt.Errorf("the offset given for the first pair is still %g", r.cs[1].offset)
		}
		if e := errFirst(r.waitFor(60*time.Second, "the sync of the second pair", stored(0, 2)), r.drive(200*time.Millisecond)); e != nil {
			return e
		}
		if stored(0, 1)() {
			return fmt.Errorf("the first pair's sync went on")
		}
		if got := r.ids(); got[0] != at[0] {
			return fmt.Errorf("the sync moved the left picture from %d to %d", at[0], got[0])
		}
		if e := errFirst(together("the right side changed"), whole("the right side changed")); e != nil {
			return e
		}

		// The left side: the right picture stays, also when the sync is found.
		at = r.ids()
		if e := r.press(keyNextRelease, shift); e != nil {
			return e
		}
		if got := r.ids(); got[1] != at[1] {
			return fmt.Errorf("a new left side moved the right picture from %d to %d", at[1], got[1])
		}
		if e := errFirst(r.waitFor(60*time.Second, "the sync of the third pair", stored(1, 2)), r.drive(200*time.Millisecond)); e != nil {
			return e
		}
		if got := r.ids(); got[0] != got[1] || got[1] != at[1] {
			return fmt.Errorf("the left side changed: pictures %v, the right one was %d", got, at[1])
		}

		// Swapped: in sync at once, by the stored sync the other way round.
		at = r.ids()
		if e := r.press(keySwapSides, 0); e != nil {
			return e
		}
		if got := r.ids(); got != at || r.cs[0].duration >= r.cs[1].duration {
			return fmt.Errorf("swapped: pictures %v, were %v; lengths %g and %g", got, at, r.cs[0].duration, r.cs[1].duration)
		}
		if e := whole("swapped"); e != nil {
			return e
		}

		// In manual sync mode with a step made: the mode ends, and nothing of it stays.
		// Release 1 comes back to the right side of 3: a stored sync, used at once.
		at = r.ids()
		if e := errFirst(press(keyManualSync, 0), press(keyRightForward, 0), r.press(keyNextRelease, 0)); e != nil {
			return e
		}
		if got := r.ids(); got != at {
			return fmt.Errorf("changed in manual sync mode: pictures %v, want %v", got, at)
		}
		if e := errFirst(press(keyRightForward, 0), press(keyEscape, 0), r.assertPaused("after manual sync mode")); e != nil {
			return e
		}
		if got := r.ids(); got != at {
			return fmt.Errorf("manual sync mode is still on: pictures %v, want %v", got, at)
		}
		// Backspace goes back to this pair unsynced, not to a sync of another pair.
		if e := press(keyUndo, 0); e != nil {
			return e
		}
		// The same time in both is 48 pictures apart, or 49 where the two files round it
		// to another millisecond.
		if got := r.ids(); got[0] != at[0] || got[0]-got[1] < 48 || got[0]-got[1] > 49 {
			return fmt.Errorf("after Backspace: pictures %v, want %d and 48 before it", got, at[0])
		}

		// Playing goes on.
		if e := errFirst(press(keyNextRelease, 0), r.dispatch(32, 0), r.drive(500*time.Millisecond)); e != nil {
			return e
		}
		at = r.ids()
		if e := errFirst(r.press(keyPrevRelease, 0), r.drive(1500*time.Millisecond)); e != nil {
			return e
		}
		if got := r.ids(); r.cs[0].get("pause") != "no" || r.cs[1].get("pause") != "no" || got[0] < at[0]+12 || got[0] > at[0]+120 {
			return fmt.Errorf("changed while playing: pictures %v from %v, pause=%s/%s", got, at, r.cs[0].get("pause"), r.cs[1].get("pause"))
		}
		if e := errFirst(r.dispatch(32, 0), r.drive(200*time.Millisecond), together("after playing")); e != nil {
			return e
		}
		for i := range r.cs {
			if s := r.playerSpeed(i); s != 1 {
				return fmt.Errorf("player %d runs at %g", i, s)
			}
		}
		return nil
	})
}

// A sync given for the first pair is not used for the next one.
func TestReleasesDeclaredSync(t *testing.T) {
	guiSampledEnabled(t)
	a := syncGenerate(t, "base-"+specKey(syncBaseSpec()), syncBaseSpec())
	b := guiFixture(t, "releases-25", func(dir string) (string, error) {
		return testmedia.CadenceVariant(context.Background(), a, dir, true)
	})
	c := syncTranscode(t, "releases-copy", "-i", a, "-c", "copy")
	const ntsc = 24000. / 1001
	o := Options{Paths: [2]string{a, b}, More: []string{c}, FrameAlignment: &timeline.FrameAlignment{Cadences: [2]float64{ntsc, 25}}}
	holdInject = true
	defer func() { holdInject = false }()
	runAnchorExercise(t, o, func(r anchorRig) error {
		if e := errFirst(r.waitSpeed(1, ntsc/25), r.press(keyNextRelease, 0), r.waitSpeed(1, 1)); e != nil {
			return e
		}
		if got, e := r.jump(5); e != nil || got[0] != got[1] || got[0] < 0 {
			return fmt.Errorf("pictures %v (%v)", got, e)
		}
		return nil
	})
}
