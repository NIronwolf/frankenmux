// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl

package render

import (
	"context"
	"fmt"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/testmedia"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// The hold tests (TestForwardHold, TestObservedRate, TestChapterKeys and the
// tests after them) run the production path without Measure, which always maps
// the window and routes real key state. They stay visible: hiding would need
// Measure, which replaces that input path and would change what they test.
func TestForwardHold(t *testing.T) {
	if os.Getenv("FRANKENMUX_GUI_HOLD") != "1" {
		t.Skip("requires desktop")
	}
	path, err := testmedia.Generate(context.Background(), testmedia.Spec{Width: 640, Height: 360, FPSNum: 24, FPSDen: 1, Frames: 240, VisualSync: true}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, identity := range []bool{false, true} {
		controlExercise = func(cs *[2]core, dispatch func(int, int) error, service func() error, present func()) error {
			drive := func(d time.Duration) error {
				end := time.Now().Add(d)
				for time.Now().Before(end) {
					if e := service(); e != nil {
						return e
					}
					present()
					time.Sleep(time.Millisecond)
				}
				return nil
			}

			// A held press cannot start playback before its tap is dispatched, including
			// while the control owner is finishing a previous seek.
			if e := cs[0].request("seek", "1", "absolute+exact"); e != nil {
				return e
			}
			injectKey(46, 1, 0)
			if e := drive(220 * time.Millisecond); e != nil {
				return e
			}
			if cs[0].get("pause") != "yes" {
				return fmt.Errorf("hold overtook undispatched tap")
			}
			k, s := takeKey()
			if e := dispatch(k, s); e != nil {
				return e
			}
			if e := drive(100 * time.Millisecond); e != nil {
				return e
			}
			if cs[0].get("pause") != "no" {
				return fmt.Errorf("held tap failed after in-flight seek")
			}
			injectKey(46, 0, 0)
			if e := drive(50 * time.Millisecond); e != nil {
				return e
			}

			// A Shift-tap during shared playback steps B once and keeps playing,
			// adopting the stepped pair as the new alignment.
			if e := dispatch(32, 0); e != nil {
				return e
			}
			if e := drive(50 * time.Millisecond); e != nil {
				return e
			}
			offset := cs[1].offset
			injectKey(46, 1, 1)
			injectKey(46, 0, 0)
			k, s = takeKey()
			if e := dispatch(k, s); e != nil {
				return e
			}
			if e := drive(150 * time.Millisecond); e != nil {
				return e
			}
			if cs[0].get("pause") != "no" || cs[1].get("pause") != "no" {
				return fmt.Errorf("playing tap did not keep playing")
			}
			// The fixture is 24 fps: B one picture later means B's offset falls by 1/24 s.
			if d := cs[1].offset - offset; math.Abs(d+1.0/24) > .002 {
				return fmt.Errorf("playing tap did not step B once: offset moved %.6f s", d)
			}
			// A hold that starts during playback still plays only the selected side
			// and stays paused after release.
			if e := dispatch(32, 0); e != nil {
				return e
			}
			if e := drive(50 * time.Millisecond); e != nil {
				return e
			}
			injectKey(46, 1, 1)
			k, s = takeKey()
			if e := dispatch(k, s); e != nil {
				return e
			}
			if e := drive(300 * time.Millisecond); e != nil {
				return e
			}
			if cs[1].get("pause") != "no" || cs[0].get("pause") != "yes" {
				return fmt.Errorf("playing hold played wrong side")
			}
			injectKey(46, 0, 0)
			if e := drive(200 * time.Millisecond); e != nil {
				return e
			}
			if cs[0].get("pause") != "yes" || cs[1].get("pause") != "yes" {
				return fmt.Errorf("playing hold resumed after release")
			}
			// Two short taps before any dispatch must each survive release.
			before := cs[0].id
			for n := 0; n < 2; n++ {
				injectKey(46, 1, 0)
				injectKey(46, 0, 1)
			}
			for n := 0; n < 2; n++ {
				k, s := takeKey()
				if k != 46 || s != 0 {
					return fmt.Errorf("rapid taps coalesced")
				}
				if e := dispatch(k, s); e != nil {
					return e
				}
				present()
			}
			if identity && cs[0].id != before+2 {
				return fmt.Errorf("rapid taps lost decoded picture")
			}
			for _, side := range []int{0, 1} {
				fixed := cs[1-side].pts()
				before := cs[side].id
				injectKey(46, 1, side)
				injectKey(46, 0, 1-side)
				k, s := takeKey()
				if k != 46 || s != side {
					return fmt.Errorf("tap lost press-side")
				}
				if e := dispatch(k, s); e != nil {
					return e
				}
				present()
				if identity && cs[side].id != before+1 {
					return fmt.Errorf("tap didn't step once")
				}
				injectKey(46, 1, side)
				k, s = takeKey()
				if e := dispatch(k, s); e != nil {
					return e
				}
				if e := drive(350 * time.Millisecond); e != nil {
					return e
				}
				if cs[side].get("pause") != "no" || cs[1-side].get("pause") != "yes" {
					return fmt.Errorf("hold played wrong side")
				}
				// A saturated repeat queue and changed Shift cannot hide RELEASE.
				for n := 0; n < 1024; n++ {
					injectKey(263, 2, n%2)
					injectKey(46, 2, 1-side)
				}
				injectKey(46, 0, 1-side)
				if e := drive(80 * time.Millisecond); e != nil {
					return e
				}
				if cs[side].get("pause") != "yes" {
					return fmt.Errorf("release didn't pause")
				}
				if cs[1-side].pts() != fixed {
					return fmt.Errorf("fixed side advanced")
				}
				// Drain old backward repeats without dispatching them.
				for n := 0; n < 256; n++ {
					takeKey()
				}
				injectKey(46, 1, side)
				k, s = takeKey()
				if e := dispatch(k, s); e != nil {
					return e
				}
				if e := drive(220 * time.Millisecond); e != nil {
					return e
				}
				injectFocus(0)
				if e := drive(80 * time.Millisecond); e != nil {
					return e
				}
				if cs[side].get("pause") != "yes" {
					return fmt.Errorf("focus loss didn't stop hold")
				}
				// Release while a real exact seek is awaiting completion.
				injectKey(46, 0, 0)
				injectKey(46, 1, side)
				takeKey()
				if e := cs[side].request("seek", "1", "absolute+exact"); e != nil {
					return e
				}
				injectKey(46, 0, 0)
				if e := drive(250 * time.Millisecond); e != nil {
					return e
				}
				if cs[side].get("pause") != "yes" {
					return fmt.Errorf("stale play after released seek")
				}
			}

			// EOF cancels a held selected side without restarting it on later pumps.
			injectKey(46, 1, 1)
			k, s = takeKey()
			if e := dispatch(k, s); e != nil {
				return e
			}
			if e := drive(220 * time.Millisecond); e != nil {
				return e
			}
			if e := cs[1].request("seek", "1000", "absolute+exact"); e != nil {
				return e
			}
			if e := drive(300 * time.Millisecond); e != nil {
				return e
			}
			if cs[1].get("pause") != "yes" {
				return fmt.Errorf("EOF retained hold")
			}
			// Quit also bypasses the queue while the other core has an in-flight seek.
			if e := cs[0].request("seek", "1", "absolute+exact"); e != nil {
				return e
			}
			injectKey(81, 1, 0)
			key, _ := takeKey()
			if key != keyQuit {
				return fmt.Errorf("quit lost during seek")
			}
			return nil
		}
		// Scripted callbacks are explicitly enabled; production run disables pixel
		// readbacks independently, using the same owner/control paths.
		o := Options{Paths: [2]string{path, path}, Measure: identity, StartPaused: true, Width: 1280, Height: 720, CanvasWidth: 640, CanvasHeight: 360}
		// Enable injected-only events without enabling measurement readbacks.
		holdInject = true
		err = Run(o)
		holdInject = false
		controlExercise = nil
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestObservedRate(t *testing.T) {
	if os.Getenv("FRANKENMUX_GUI_HOLD") != "1" {
		t.Skip("requires desktop")
	}
	path, err := testmedia.Generate(context.Background(), testmedia.Spec{Width: 160, Height: 80, FPSNum: 24, FPSDen: 1, Frames: 120, AudioTracks: 1}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	controlExercise = func(cs *[2]core, dispatch func(int, int) error, service func() error, present func()) error {
		for _, rate := range []string{"0.9590409590409591", "1"} {
			if err := cs[1].set("speed", rate, false); err != nil {
				return err
			}
			want := 0.9590409590409591
			if rate == "1" {
				want = 1
			}
			deadline := time.Now().Add(time.Second)
			for !cs[1].speedKnown || math.Abs(cs[1].speed-want) > 1e-9 {
				if time.Now().After(deadline) {
					return fmt.Errorf("speed observation timed out")
				}
				if err := service(); err != nil {
					return err
				}
			}
			injectKey(46, 1, 1)
			key, side := takeKey()
			if err := dispatch(key, side); err != nil {
				return err
			}
			until := time.Now().Add(300 * time.Millisecond)
			for time.Now().Before(until) {
				if err := service(); err != nil {
					return err
				}
				present()
				time.Sleep(time.Millisecond)
			}
			if cs[1].get("pause") != "no" || !cs[1].speedKnown || math.Abs(cs[1].speed-want) > 1e-9 {
				return fmt.Errorf("hold lost observed rate")
			}
			injectKey(46, 0, 0)
			until = time.Now().Add(80 * time.Millisecond)
			for time.Now().Before(until) {
				if err := service(); err != nil {
					return err
				}
				time.Sleep(time.Millisecond)
			}
			if cs[1].get("pause") != "yes" || math.Abs(cs[1].speed-want) > 1e-9 {
				return fmt.Errorf("release lost observed rate")
			}
			for _, event := range [][2]int{{46, 1}, {32, 0}, {32, 0}} {
				if err := dispatch(event[0], event[1]); err != nil {
					return err
				}
				if err := service(); err != nil {
					return err
				}
				present()
				if !cs[1].speedKnown || math.Abs(cs[1].speed-want) > 1e-9 {
					return fmt.Errorf("control reset observed rate")
				}
			}
		}
		return nil
	}
	holdInject = true
	defer func() { controlExercise = nil; holdInject = false }()
	if err := Run(Options{Paths: [2]string{path, path}, Width: 640, Height: 360, CanvasWidth: 160, CanvasHeight: 80}); err != nil {
		t.Fatal(err)
	}
}

func TestChapterKeys(t *testing.T) {
	if os.Getenv("FRANKENMUX_GUI_HOLD") != "1" {
		t.Skip("requires desktop")
	}
	dir := t.TempDir()
	plain, err := testmedia.Generate(context.Background(), testmedia.Spec{Width: 320, Height: 180, FPSNum: 24, FPSDen: 1, Frames: 240, AudioTracks: 1}, dir)
	if err != nil {
		t.Fatal(err)
	}
	meta := filepath.Join(dir, "chapters.txt")
	chapters := ";FFMETADATA1\n"
	for _, c := range [][2]int{{0, 1500}, {1500, 3000}, {3000, 10000}} {
		chapters += fmt.Sprintf("[CHAPTER]\nTIMEBASE=1/1000\nSTART=%d\nEND=%d\n", c[0], c[1])
	}
	if err := os.WriteFile(meta, []byte(chapters), 0o644); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "chapters.mkv")
	if out, err := exec.Command("ffmpeg", "-v", "error", "-y", "-i", plain, "-i", meta, "-map", "0", "-map_chapters", "1", "-c", "copy", path).CombinedOutput(); err != nil {
		t.Fatalf("chapter mux: %v %s", err, out)
	}
	controlExercise = func(cs *[2]core, dispatch func(int, int) error, service func() error, present func()) error {
		check := func(step string, want float64) error {
			a, b := cs[0].pts(), cs[1].pts()
			if math.Abs(a-want) > 1.0/24+1e-3 || math.Abs(b-a) > 1.0/48 {
				return fmt.Errorf("%s: A=%.3f B=%.3f want %.3f", step, a, b, want)
			}
			return nil
		}
		for _, c := range []struct {
			key  int
			want float64
			name string
		}{
			{267, 1.5, "next from start"},
			{267, 3, "next"},
			{267, 3, "next after last chapter is a no-op"},
			{57, 9, "digit 9"},
			{266, 3, "previous more than 5 s in returns to chapter start"},
			{266, 1.5, "previous at chapter start"},
			{266, 0, "previous to first chapter"},
		} {
			if err := dispatch(c.key, 0); err != nil {
				return err
			}
			present()
			if err := check(c.name, c.want); err != nil {
				return err
			}
		}
		// During playback the chapter seek keeps playing.
		if err := dispatch(32, 0); err != nil {
			return err
		}
		if err := dispatch(267, 0); err != nil {
			return err
		}
		if cs[0].get("pause") != "no" || cs[1].get("pause") != "no" {
			return fmt.Errorf("chapter seek stopped playback")
		}
		if a := cs[0].pts(); a < 1.5-1e-3 || a > 2.5 {
			return fmt.Errorf("playing chapter seek landed at %.3f", a)
		}
		return nil
	}
	holdInject = true
	defer func() { controlExercise = nil; holdInject = false }()
	if err := Run(Options{Paths: [2]string{path, path}, StartPaused: true, Width: 640, Height: 360, CanvasWidth: 320, CanvasHeight: 180}); err != nil {
		t.Fatal(err)
	}
}
