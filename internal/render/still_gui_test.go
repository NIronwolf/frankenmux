// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui && !imguispike

package render

import (
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/titles"
)

// Nothing in the comparison moves or changes its size because a state has changed: everything that can be pressed
// and every card, on each page and with the panel in each place. FRANKENMUX_GUI_SIDE has only that place tried.
//
//	FRANKENMUX_GUI_SYNC=smoke go test -tags 'mpvgl imgui' ./internal/render -run TestNothingMoves -v -count=1
func TestNothingMoves(t *testing.T) {
	guiSampledEnabled(t)
	library, other, state := t.TempDir(), t.TempDir(), t.TempDir()
	lookFilms(t, other, library)
	lib := onlyTemporary(t, titles.Options{Config: state, Data: state, Cache: filepath.Join(state, "cache")}, titles.Folder{Path: library, Kind: titles.Movies, Main: true}, titles.Folder{Path: other, Kind: titles.Movies})
	defer lib.Close()
	r := &panelRun{t: t, done: make(chan error, 1), places: map[string]barRect{}}
	var panel panelState
	browseHook = func(s browseState) { r.mu.Lock(); defer r.mu.Unlock(); r.shown = s }
	placeHook = func(n string, at barRect) {
		r.mu.Lock()
		defer r.mu.Unlock()
		if !strings.HasPrefix(n, "info ") && !strings.HasPrefix(n, "bar ") && !strings.HasPrefix(n, "loupe") {
			r.places[n] = at
		}
		panel = ov.panel
	}
	rowHook = func(i int, at, _ barRect) { r.mu.Lock(); defer r.mu.Unlock(); r.places[fmt.Sprint("card ", i)] = at }
	statusHook, holdInject = r.status.add, true
	defer func() {
		statusHook, browseHook, placeHook, rowHook, holdInject = nil, nil, nil, nil, false
		loupeNow.Store(&loupeLook{})
	}()
	go func() { r.done <- Run(Options{Titles: lib, Duration: 600, StartPaused: true}) }()
	now := func() panelState { r.mu.Lock(); defer r.mu.Unlock(); return panel }

	r.until("the titles", func() bool {
		s := r.list()
		return len(s.titles) == 2 && len(s.titles[0].Versions) == 8 && !s.folders[0].Looking && !s.folders[1].Looking && lib.View().Reading == 0
	})
	onMain(maximizeMain)
	time.Sleep(time.Second)
	injectKey(keyEnter, 1, 0)
	r.until("the title", func() bool {
		p := now()
		return len(p.rows) == 8 && !slices.ContainsFunc(p.rows, func(r panelRow) bool { return !r.care.shown || r.facts == "" })
	})
	time.Sleep(time.Second)

	// read is where everything is now, with the picture.
	read := func() map[string]barRect {
		time.Sleep(300 * time.Millisecond)
		currentRenderer.call(func() {
			r.mu.Lock()
			defer r.mu.Unlock()
			clear(r.places)
			ov.settle = 4
			forceRedraw()
		})
		time.Sleep(200 * time.Millisecond)
		l := layoutNow()
		_, _, percent, _ := windowState()
		r.mu.Lock()
		defer r.mu.Unlock()
		out := maps.Clone(r.places)
		out["the picture's room"] = barRect{float64(l.room.x), float64(l.room.y), float64(l.room.x + l.room.w), float64(l.room.y + l.room.h)}
		out["the picture's size"] = barRect{x1: percent}
		return out
	}
	key := func(k, mods int) { injectKey(k, 1, mods); injectKey(k, 0, mods) }
	middle := func(m map[string]barRect, name string) {
		at, ok := m[name]
		if !ok {
			t.Fatalf("no %s in %v", name, slices.Sorted(maps.Keys(m)))
		}
		injectMove((at.x0+at.x1)/2, (at.y0+at.y1)/2)
	}
	type step struct {
		name string
		do   func()
		some string // Only what begins with one of these is there to compare; "" for all.
	}
	sides := panelNames[1:]
	if s := os.Getenv("FRANKENMUX_GUI_SIDE"); s != "" {
		sides = []string{s}
	}
	for _, side := range sides {
		click(keyPanelBelow + slices.Index(panelNames[1:], side))
		time.Sleep(700 * time.Millisecond)
		var kept map[string]barRect // What is the same on all pages.
		for page, name := range []string{"picture", "sound", "subtitles"} {
			if page > 0 {
				key(keyTab, 0)
				r.until(name, func() bool { p := now(); return p.sound == (page == 1) && p.subtitles == (page == 2) })
			}
			injectMove(-500, -500)
			base := read()
			if len(base) < 25 {
				t.Fatalf("%s, %s: only %d things", side, name, len(base))
			}
			same := func(what string, want, got map[string]barRect, all bool) {
				t.Helper()
				for n, a := range want {
					b, ok := got[n]
					if !ok && all {
						t.Errorf("%s, %s, %s: %s has gone", side, name, what, n)
					} else if ok && (math.Abs(a.x0-b.x0) > .6 || math.Abs(a.y0-b.y0) > .6 || math.Abs(a.x1-b.x1) > .6 || math.Abs(a.y1-b.y1) > .6) {
						t.Errorf("%s, %s, %s: %s went from %.1f to %.1f", side, name, what, n, a, b)
					}
				}
			}
			if kept == nil {
				kept = map[string]barRect{}
				for n, at := range base {
					if n == "chosen" || n == "film" || n == "time" || n == "panel" || strings.HasPrefix(n, "the picture's") || n == "Builds" || n == "Build" || n == "Pick the best" || n == "Space" || n == "I" || n == "F11" {
						kept[n] = at
					}
				}
			} else {
				same("another page", kept, base, true)
			}
			mark := func(k, mods int) func() { return func() { key(k, mods) } }
			steps := []step{
				{"playing", mark(32, 0), ""},
				{"the mouse on the panel", func() { middle(base, "chosen") }, ""},
				{"the mouse on a button", func() { middle(base, "Build") }, ""},
				{"paused", func() { key(32, 0); injectMove(-500, -500) }, ""},
				{"sound off", mark(keyMute, 0), ""},
				{"sound on", mark(keyMute, 0), ""},
				{"louder", mark(keyLouder, 0), ""},
				{"info", mark(keyInfo, 0), ""},
				{"no info", mark(keyInfo, 0), ""},
				{"shortcuts", func() { injectKey(47, 1, 1); injectKey(47, 0, 1) }, "controls"},
				{"no shortcuts", func() { injectKey(47, 1, 1); injectKey(47, 0, 1) }, ""},
			}
			if page == 0 {
				p := now()
				right := p.sides[1]
				// Marking the one on the right shows the next version, so another one.
				spare := slices.IndexFunc(p.rows, func(r panelRow) bool {
					return !r.care.main && r.number != p.rows[p.sides[0]].number && r.number != p.rows[right].number
				})
				marks := func(n int) func() {
					return func() {
						click(keyMarkFile + spare)
						r.until("the mark", func() bool { return now().marks.n == n })
					}
				}
				steps = append(steps, []step{
					{"the mouse on a card", func() { middle(base, fmt.Sprint("card ", right)) }, ""},
					{"right one picked", mark(keyKeep, 0), ""},
					{"left one picked", mark(keyKeep, 1), ""},
					{"none picked", mark(keyKeep, 1), ""},
					{"the best picked", mark(keyPickBest, 0), ""},
					{"that undone", mark(90, 2), ""},
					{"marked", marks(1), ""},
					{"not marked", marks(0), ""},
					{"the loupe", mark(keyLoupe, 0), ""},
					{"no loupe", mark(keyLoupe, 0), ""},
					{"sync by hand", mark(keyManualSync, 0), ""},
					{"moved by hand", mark(68, 0), ""},
					{"left it", mark(keyEscape, 0), ""},
				}...)
			} else {
				steps = append(steps, []step{
					{"the mouse on a track", func() { middle(base, "track 1") }, ""},
					{"kept", mark(keyKeep, 0), ""},
					{"default", mark(keyKeep, 1), ""},
					{"not kept", mark(keyKeep, 0), ""},
					{"nudged", mark(72, 0), ""},
					{"nudged a lot", func() {
						for range 12 {
							key(72, 1)
						}
					}, ""},
					{"not nudged", mark(keyUndo, 0), ""},
					{"another track", mark(keyNextRelease, 0), ""},
					{"back", mark(keyPrevRelease, 0), ""},
				}...)
			}
			for _, s := range steps {
				s.do()
				got := read()
				all := s.some == ""
				same(s.name, base, got, all)
			}
		}
		key(keyTab, 0)
		r.until("the picture again", func() bool { p := now(); return !p.sound && !p.subtitles })
	}
	r.quit()
}
