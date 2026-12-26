// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl

package render

/*
#include "native.h"
*/
import "C"

import (
	"context"
	"errors"
	"maps"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cleanup"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/titles"
)

// libraryState is what the list of titles says about the files that are open.
type libraryState struct {
	places map[string]titles.Place
	main   bool
	moving titles.Moving
}

// heading is the title that is compared, as the list has it or by the names of the files.
func heading(paths []string, known *libraryState) string {
	files := make([]titles.File, len(paths))
	for i, p := range paths {
		if known != nil {
			files[i] = known.places[p].File
		}
		if files[i].Path == "" {
			files[i].Path = p
		}
	}
	return headingText(titles.Heading(files))
}

// libraryWatch asks the list of titles about the open files. It has a goroutine of its
// own: the list can be busy for a moment, and the playback loop must not wait for it.
type libraryWatch struct {
	paths atomic.Pointer[[]string]
	now   atomic.Pointer[libraryState]
	wake  chan struct{}
}

// open sets the files.
func (w *libraryWatch) open(paths []string) {
	w.paths.Store(&paths)
	w.look()
}

// look has it look again at once.
func (w *libraryWatch) look() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

func (w *libraryWatch) run(ctx context.Context, lib *titles.Library) {
	for ctx.Err() == nil {
		paths := *w.paths.Load()
		now := libraryState{places: map[string]titles.Place{}}
		var places []titles.Place
		places, now.main = lib.Places(paths)
		for i, p := range places {
			now.places[paths[i]] = p
		}
		now.moving = lib.Moving()
		if was := w.now.Load(); was == nil || was.main != now.main || was.moving != now.moving || !maps.Equal(was.places, now.places) {
			w.now.Store(&now)
		}
		select {
		case <-ctx.Done():
		case <-w.wake:
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// changeMark marks a version or takes the mark away.
func changeMark(lib *titles.Library, f titles.File, on bool) (titles.File, error) {
	do := lib.Unmark
	if on {
		do = lib.Mark
	}
	now, err := do(f)
	for range 30 { // On Windows, until what was reading the file has ended.
		if !errors.Is(err, cleanup.ErrInUse) {
			break
		}
		time.Sleep(100 * time.Millisecond)
		now, err = do(f)
	}
	return now, err
}

// readersBlock is that a file cannot be renamed while ffmpeg reads it. The players open
// theirs in a way that allows it.
const readersBlock = runtime.GOOS == "windows"

// guard has quitting ask first, or no longer.
func (s *session) guard(on bool) {
	if s.guarded == on {
		return
	}
	s.guarded = on
	ask := C.int(0)
	if on {
		ask = 1
	}
	onMain(func() { C.ask_before_quit(ask) })
}

// askQuit does what the keys about moves and quitting ask for. asking is whether the
// question is open.
func (s *session) askQuit(key int, asking *bool) {
	switch key {
	case keyCancelMove:
		s.lib.StopMove(false)
	case keyAskQuit:
		if *asking = s.lib.Moving().File.Path != ""; !*asking {
			s.quit()
		}
	case keyGoOn:
		*asking = false
	case keyStopQuit:
		s.lib.StopMove(true)
		s.quit()
	}
}

func (s *session) quit() {
	s.guarded = false
	onMain(func() { C.quit_now() })
}

// ended is the moves that have ended since the last call.
func (s *session) ended(now titles.Moving) []titles.Move {
	if now.Ended <= s.moved {
		return nil
	}
	out := s.lib.Moves(s.moved)
	s.moved += len(out)
	return out
}

// renamed goes on with a file that has another name now. What the player has open stays
// open; the name only counts for what it opens next.
func (c *core) renamed(from, to string) {
	s := &c.sound
	if ids, ok := s.files[from]; ok {
		delete(s.files, from)
		s.files[to] = ids
	}
	delete(s.failed, from) // It may have failed because of the renaming.
	if s.adding == from {
		s.adding = to
	}
}

// choiceSaver saves what is kept of the versions that are open: the latest only, and
// without the playback loop waiting for it. set and known are for that loop.
type choiceSaver struct {
	lib  *titles.Library
	last map[string]titles.Keep // As saved, or about to be.
	next atomic.Pointer[map[string]titles.Keep]
	mu   sync.Mutex // Held while saving.
}

// known notes what is saved already.
func (c *choiceSaver) known(path string, k titles.Keep) {
	c.last = maps.Clone(c.last)
	if c.last == nil {
		c.last = map[string]titles.Keep{}
	}
	c.last[path] = k
}

// set reports whether there is something to save, which flush does.
func (c *choiceSaver) set(now map[string]titles.Keep) bool {
	if maps.EqualFunc(c.last, now, func(a, b titles.Keep) bool {
		return a.Picture == b.Picture && slices.Equal(a.Sounds, b.Sounds)
	}) {
		return false
	}
	c.last = now
	c.next.Store(&now)
	return true
}

// flush saves it, and waits for a call that is doing so.
func (c *choiceSaver) flush() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if now := c.next.Swap(nil); now != nil {
		c.lib.SetKept(*now)
	}
}
