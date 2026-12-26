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
	"strconv"
	"unsafe"
)

// What a player does for the subtitles. They are always tracks of small files that are
// opened besides the film: clips (subclip.go) and separate files. Showing one changes
// neither the picture nor the sound, so it takes no seek.
//
// mpv looks for lines at the place it has a track at when that is selected. So the delay is
// set first, and a track whose delay changes is selected again.

type coreSubs struct {
	sid    int // The track that is shown, 0 for none,
	delay  float64
	files  map[string][]int // The track numbers of each file that is open.
	adding string           // The file being opened,
	added  uint64           // and the number of its request.
	failed map[string]bool
}

const subReply = 1 << 40 // reply_userdata of sub-add requests: this plus their number.

// hideSubs shows none.
func (c *core) hideSubs() error {
	if c.subs.sid == 0 {
		return nil
	}
	c.subs.sid = 0
	return c.set("sid", "no", false)
}

func (c *core) showSubs(sid int, delay float64) error {
	c.subs.sid, c.subs.delay = sid, delay
	return errFirst(c.set("sid", "no", false), c.set("sub-delay", strconv.FormatFloat(delay, 'f', 6, 64), false), c.set("sid", strconv.Itoa(sid), false))
}

// lostSubs reports that the player gave up on the track.
func (c *core) lostSubs() bool { return c.subs.sid > 0 && c.get("sid") != strconv.Itoa(c.subs.sid) }

// forgetSubs comes before another film is loaded, which closes the files.
func (c *core) forgetSubs() error {
	e := c.hideSubs()
	c.subs = coreSubs{}
	return e
}

// subIDs are mpv's numbers for the tracks of a file, which is opened first, in the background.
func (c *core) subIDs(path string) (ids []int, failed bool) {
	if ids, ok := c.subs.files[path]; ok || c.subs.failed[path] {
		return ids, !ok
	}
	if c.subs.adding == "" {
		c.addSubs(path)
	}
	return nil, false
}

func (c *core) addSubs(path string) {
	if c.subs.files == nil {
		c.subs.files, c.subs.failed = map[string][]int{}, map[string]bool{}
	}
	c.soundRequests++
	c.subs.adding, c.subs.added = path, c.soundRequests
	args := []string{"sub-add", path, "auto"}
	a := make([]*C.char, len(args)+1)
	for i, v := range args {
		a[i] = C.CString(v)
		defer C.free(unsafe.Pointer(a[i]))
	}
	if e := C.mpv_command_async(c.p.mpv, C.uint64_t(subReply+c.subs.added), (**C.char)(unsafe.Pointer(&a[0]))); e < 0 {
		c.subsAdded(c.subs.added, result(e))
	}
}

func (c *core) subsAdded(request uint64, err error) {
	s := &c.subs
	if request != s.added || s.adding == "" {
		return // For the film this player had before.
	}
	path := s.adding
	s.adding = ""
	var ids []int
	n, _ := strconv.Atoi(c.get("track-list/count"))
	for i := range n {
		if at := fmt.Sprintf("track-list/%d/", i); c.get(at+"type") == "sub" && c.get(at+"external-filename") == path {
			id, _ := strconv.Atoi(c.get(at + "id"))
			ids = append(ids, id)
		}
	}
	if err == nil && len(ids) > 0 {
		s.files[path] = ids
		return
	}
	fmt.Printf("subtitles warning: %s: not opened: %v\n", path, err)
	s.failed[path] = true
}

// closeSubs closes a file.
func (c *core) closeSubs(path string) error {
	var e error
	for _, id := range c.subs.files[path] {
		e = errFirst(e, c.cmd("sub-remove", strconv.Itoa(id)))
	}
	delete(c.subs.files, path)
	return e
}
