// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl

package render

/*
#include <stdlib.h>
#include "native.h"
*/
import "C"

import (
	"context"
	"os"
	"strings"
	gosync "sync"
	"time"
	"unsafe"
)

// The window with nothing open: the list of titles, or only a word about dropping files.

// session is one window and what it keeps from title to title.
type session struct {
	renderer *renderOwner
	releases []string // Those to open next.
	startup  time.Time
	notice   noticeBoard // To show over the picture when they open.
	shown    bool        // The window is on the screen.
	sized    bool        // It has the size for all titles, and keeps it.

	list bool // There is a list to go back to,
	back bool // and the last title ended with that.

	// As the person set them.
	volume               int
	muted, info, noPanel bool
}

// waitForFiles waits until files are dropped on the window. There are none if it was closed.
func (s *session) waitForFiles(o Options) error {
	ctx, cancel := context.WithCancel(context.Background())
	var jobs gosync.WaitGroup
	defer func() { cancel(); jobs.Wait() }()
	takeDrops, arrivals := dropReader(ctx, &jobs)
	onMain(func() {
		if o.Width == 0 {
			C.size_window(1280, 720, 1)
		}
		C.show_window()
	})
	s.shown = true
	s.renderer.call(func() { C.show_single(1); showBar(barState{empty: true}) })
	setTitle("frankenmux")
	for len(s.releases) == 0 {
		switch key, _ := decodeInput(nextInput()); key {
		case keyQuit:
			return nil
		case keyFullscreen:
			onMainTop(func() { C.fullscreen() })
		}
		if o.Duration > 0 && time.Since(s.startup).Seconds() > o.Duration {
			return nil
		}
		takeDrops(&s.notice)
		select {
		case a := <-arrivals:
			s.arrived(a)
		default:
		}
		picture := s.notice.active(time.Now())
		if picture == "" && !barBuilt {
			picture = "DROP FILES OR A FOLDER HERE"
		}
		if pictureHook != nil {
			pictureHook(picture)
		}
		s.draw(picture)
		time.Sleep(5 * time.Millisecond)
	}
	return nil
}

func (s *session) arrived(a arrived) {
	s.notice = noticeBoard{}
	s.notice.post(time.Now(), a.no)
	for _, f := range a.files {
		s.releases = append(s.releases, f.path)
	}
}

// draw draws the window with nothing open, with a line over it.
func (s *session) draw(picture string) {
	text := C.CString(picture)
	defer C.free(unsafe.Pointer(text))
	s.renderer.call(func() {
		C.picture_readout(text)
		C.composite(s.renderer.panels[0], s.renderer.panels[1])
	})
}

func setTitle(s string) {
	text := C.CString(s)
	defer C.free(unsafe.Pointer(text))
	onMain(func() { C.title(text) })
}

// typedText carries what is typed from the window thread to the list.
var typedText = make(chan rune, 256)

// browseHook receives what the list shows each time it changes. Internal GUI regression
// seam; nil in the executable.
var browseHook func(browseState)

// browse shows the list of titles until one is chosen or files are dropped. There are none
// if the window was closed.
func (s *session) browse(o *Options, b *browser) error {
	ctx, cancel := context.WithCancel(context.Background())
	var jobs gosync.WaitGroup
	defer func() { cancel(); jobs.Wait() }()
	arrivals := make(chan arrived)
	problems := make(chan string, 16)
	add := func(paths ...string) {
		jobs.Go(func() { // A share can take its time.
			for _, p := range paths {
				if err := b.lib.Add(p); err != nil {
					select {
					case problems <- "This folder cannot be added: " + err.Error():
					default:
					}
				}
			}
		})
	}
	if !s.sized {
		// Large enough for most videos at their full size, so that it need not change with
		// each title.
		onMain(func() {
			C.show_row()
			C.show_panel(1)
			if o.Width == 0 {
				var w, h C.int
				C.window_room(&w, &h)
				size := windowSize([2]int{1920, 1080}, 1, [2]int{int(w), int(h)}, int(C.strip_pixels(stripLines)+C.row_pixels()), int(C.panel_pixels()))
				center := C.int(1)
				if s.shown {
					center = 0
				}
				C.size_window(C.int(size[0]), C.int(size[1]), center)
			}
			C.show_window()
			if s.noPanel {
				C.show_panel(0)
			}
		})
		s.sized, s.shown = true, true
	}
	if o.Fullscreen {
		onMainTop(func() { C.fullscreen() })
		o.Fullscreen = false
	}
	b.lib.Start()
	b.lib.Pause(false)
	defer b.lib.Pause(true)
	defer onMain(func() { C.set_typing(0) })
	setTitle("frankenmux")
	var help peek
	bar := barState{browse: true}
	fresh, typing := true, typeNothing
	for {
		event := nextInput()
		if event == 0 {
			if k, _ := decodeInput(heldKey()); k == keyNextRelease || k == keyPrevRelease || k == keyPageDown || k == keyPageUp {
				event = k
			}
		}
		key, _ := decodeInput(event)
		switch key {
		case keyQuit:
			return nil
		case keyFullscreen:
			onMainTop(func() { C.fullscreen() })
		case keyHelp:
			help.press(time.Now())
		case keyHelpUp:
			help.release(time.Now())
		case keyPaste:
			var text string
			onMain(func() { text = C.GoString(C.clipboard()) })
			b.text(text)
		}
		if o.Duration > 0 && time.Since(s.startup).Seconds() > o.Duration {
			return nil
		}
		title, folder := b.key(key, titlesInPage(), clickedTitle())
		if folder != "" {
			add(folder)
		}
		for more := true; more; {
			select {
			case r := <-typedText:
				b.text(string(r))
				key = -1
			default:
				more = false
			}
		}
		select {
		case d := <-drops:
			key = -1
			if folders := onlyFolders(d.paths); folders {
				add(d.paths...)
			} else {
				b.say(time.Now(), "Reading the files...")
				jobs.Go(func() { sendDrop(ctx, d, arrivals) })
			}
		case a := <-arrivals:
			key = -1
			b.until = time.Time{}
			if len(a.files) == 0 {
				b.say(time.Now(), "No video in what was dropped")
				break
			}
			s.arrived(a)
		case p := <-problems:
			b.say(time.Now(), p)
		default:
		}
		if title != nil {
			s.releases = versionPaths(title)
			b.say(time.Now(), "Opening "+title.Name+"...")
		}
		if b.typing != typing {
			typing = b.typing
			on := C.int(0)
			if typing != typeNothing {
				on = 1
			}
			onMain(func() { C.set_typing(on) })
		}
		changed := b.refresh()
		changed = b.words(time.Now()) || changed || key != 0 || fresh
		if bar.help != help.on || fresh {
			bar.help = help.on
			s.renderer.call(func() { showBar(bar) })
		}
		if changed {
			state := b.browseState
			s.renderer.call(func() { showTitles(state) })
			if browseHook != nil {
				browseHook(state)
			}
			fresh = false
		}
		s.draw("")
		if len(s.releases) > 0 {
			b.until = time.Time{}
			// Keys that were pressed since were meant for the list.
			for k, _ := takeKey(); k != 0 && k != keyQuit; k, _ = takeKey() {
			}
			return nil
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func onlyFolders(paths []string) bool {
	for _, p := range paths {
		if s, err := os.Stat(strings.TrimSpace(p)); err != nil || !s.IsDir() {
			return false
		}
	}
	return len(paths) > 0
}
