// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl

package render

/*
#include <stdlib.h>
#include "native.h"
*/
import "C"

import (
	"fmt"
	"math"
	"strconv"
	"unsafe"
)

// What a player does for the sound. The heard track is always loaded into the player
// that shows the left picture, so that mpv keeps picture and sound on one clock. The other player stays muted.
//
// audio-delay moves a track, but mpv takes a new value or a new track over during
// playback only roughly: the sound is then up to 40 ms off and drifts into place within a
// second. A seek to where the player is makes both start together from the exact sample.
// So a track is always placed by three steps in this order, muted meanwhile:
// audio-delay, aid, exact seek.
//
// The tracks of the left release itself are opened as another file too. Selecting one in
// the file that the picture is read from makes mpv read that again from an earlier place,
// and a seek at the same time then lands up to a keyframe late, picture included. Only the
// track that mpv has selected at the start is heard from there.

// coreSound is the sound side of one player.
type coreSound struct {
	aid     int     // The track that was set; 0 for mpv's own choice.
	start   trackID // The track that is still the player's own first one, or noTrack.
	delay   float64
	silent  bool // Muted; the zero value stands for a player nothing was set on yet.
	set     bool // silent is what the player has.
	volume  int  // As set; 0 before.
	landing int  // restarts when the track was placed during playback, plus one; 0 at rest.

	own    int              // How many tracks the player's file has itself.
	files  map[string][]int // The track numbers of each file opened for its sound.
	adding string           // The file being opened,
	added  uint64           // and the number of its request.
	failed map[string]bool
}

const soundReply = 1000 // reply_userdata of audio-add requests: this plus their number.

func (c *core) mute(on bool) error {
	if c.sound.set && c.sound.silent == on {
		return nil
	}
	c.sound.set, c.sound.silent = true, on
	return c.set("mute", map[bool]string{true: "yes", false: "no"}[on], false)
}

// place sets the track and its delay. The caller mutes before it and seeks after it.
func (c *core) place(aid int, delay float64) error {
	c.sound.aid, c.sound.delay = aid, delay
	return errFirst(c.set("audio-delay", strconv.FormatFloat(delay, 'f', 6, 64), false), c.set("aid", strconv.Itoa(aid), false))
}

// quiet makes the player the muted one. It goes on with the track it has, for its clock.
func (c *core) quiet() error {
	c.sound.delay, c.sound.landing = 0, 0
	return errFirst(c.mute(true), c.set("audio-delay", "0", false))
}

// forgetSound comes before another file is loaded.
func (c *core) forgetSound() error {
	e := errFirst(c.quiet(), c.set("aid", "auto", false))
	c.sound = coreSound{}
	return e
}

// soundIDs are mpv's numbers for the sound tracks of a file, in the order of the file. The
// file is opened first, in the background.
func (c *core) soundIDs(path string) (ids []int, failed bool) {
	if ids, ok := c.sound.files[path]; ok || c.sound.failed[path] {
		return ids, !ok
	}
	if c.sound.adding == "" {
		c.addSound(path)
	}
	return nil, false
}

// audioTracks are the numbers of the audio tracks after the first skip.
func (c *core) audioTracks(skip int) (ids []int) {
	n, _ := strconv.Atoi(c.get("track-list/count"))
	for i := range n {
		if c.get(fmt.Sprintf("track-list/%d/type", i)) != "audio" {
			continue
		}
		if skip--; skip < 0 {
			id, _ := strconv.Atoi(c.get(fmt.Sprintf("track-list/%d/id", i)))
			ids = append(ids, id)
		}
	}
	return ids
}

// addSound opens the sound tracks of another file in this player without selecting any.
// Playback goes on; soundAdded takes the answer.
func (c *core) addSound(path string) {
	if c.sound.files == nil {
		c.sound.files, c.sound.failed = map[string][]int{}, map[string]bool{}
		c.sound.own = len(c.audioTracks(0))
	}
	c.sound.adding = path
	c.soundRequests++
	c.sound.added = c.soundRequests
	args := []string{"audio-add", path, "auto"}
	a := make([]*C.char, len(args)+1)
	for i, v := range args {
		a[i] = C.CString(v)
		defer C.free(unsafe.Pointer(a[i]))
	}
	if e := C.mpv_command_async(c.p.mpv, C.uint64_t(soundReply+c.sound.added), (**C.char)(unsafe.Pointer(&a[0]))); e < 0 {
		c.soundAdded(c.sound.added, result(e))
	}
}

func (c *core) soundAdded(request uint64, err error) {
	s := &c.sound
	if request != s.added || s.adding == "" {
		return // For the file this player had before.
	}
	path := s.adding
	s.adding = ""
	have := s.own
	for _, ids := range s.files {
		have += len(ids)
	}
	if ids := c.audioTracks(have); err == nil && len(ids) > 0 {
		s.files[path] = ids
		return
	}
	fmt.Printf("sound warning: %s: no sound opened: %v\n", path, err)
	s.failed[path] = true
}

// lost reports that the player gave up on the track it was told to play.
func (c *core) lost() bool { return c.sound.aid > 0 && c.get("aid") != strconv.Itoa(c.sound.aid) }

// placed reports whether the player has this track with this delay.
func (c *core) placed(aid int, delay float64) bool {
	return c.sound.aid == aid && math.Abs(c.sound.delay-delay) < 1e-6
}

func errFirst(errs ...error) error {
	for _, e := range errs {
		if e != nil {
			return e
		}
	}
	return nil
}
