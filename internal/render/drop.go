// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl

package render

/*
#include "native.h"
*/
import "C"

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	gosync "sync"
	"unsafe"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/opening"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/subfiles"
)

// Files dropped on the window (issue 121). The window thread only notes them; the
// playback loop has them read in the background and then adds them to the list.

// dropped is what came in one drop.
type dropped struct {
	paths []string
	side  int // Of the film, -1 for neither.
}

var drops = make(chan dropped, 16)

//export frankenmuxDrop
func frankenmuxDrop(count C.int, paths **C.char, side C.int) {
	d := dropped{side: int(side)}
	for _, p := range unsafe.Slice(paths, int(count)) {
		d.paths = append(d.paths, C.GoString(p))
	}
	select {
	case drops <- d:
	default:
	}
}

// injectDrop drops files at x, y in window coordinates, for GUI tests.
func injectDrop(x, y float64, paths ...string) {
	var side int
	onMain(func() { side = int(C.film_side(C.double(x), C.double(y))) })
	drops <- dropped{paths, side}
}

// readRelease is what the list says about a file.
type readRelease struct {
	path  string
	facts string
	title string
	size  [2]int
	media media.Source

	separate []subfiles.Track // Next to it.
}

// unreadable is said of a file that could not be read.
const unreadable = "Could not be read"

func readFile(ctx context.Context, path string) (readRelease, error) {
	r := readRelease{path: path, facts: unreadable}
	s, err := media.Probe(ctx, path)
	if err == nil {
		r.facts, r.media, r.separate = releaseFacts(s), s, subfiles.Beside(path)
		r.size[0], r.size[1], r.title = displaySize(ctx, path)
	}
	return r, err
}

// arrived is a drop that has been read.
type arrived struct {
	files []readRelease // The largest first.
	side  int           // For a single file, else -1.
	no    string        // What to say about the files that are no videos, "" if all are.
}

// dropReader has the files that were dropped on the window read in the background, one
// drop at each call of take. A folder on a slow disk takes a while, so the board says so.
func dropReader(ctx context.Context, jobs *gosync.WaitGroup) (take func(*noticeBoard), arrivals chan arrived) {
	arrivals = make(chan arrived)
	return func(board *noticeBoard) {
		select {
		case d := <-drops:
			board.hold("READING THE FILES")
			jobs.Go(func() { sendDrop(ctx, d, arrivals) })
		default:
		}
	}, arrivals
}

func sendDrop(ctx context.Context, d dropped, arrivals chan<- arrived) {
	a := readDrop(ctx, d)
	select {
	case arrivals <- a:
	case <-ctx.Done():
	}
}

// readDrop finds the videos in a drop, up to eight at a time.
func readDrop(ctx context.Context, d dropped) arrived {
	paths := opening.Expand(d.paths)
	files, bad := make([]readRelease, len(paths)), make([]bool, len(paths))
	var wg gosync.WaitGroup
	room := make(chan struct{}, 8)
	for i, p := range paths {
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
		wg.Go(func() {
			room <- struct{}{}
			defer func() { <-room }()
			var err error
			files[i], err = readFile(ctx, p)
			bad[i] = err != nil || !isVideo(files[i].media)
		})
	}
	wg.Wait()
	a := arrived{side: -1}
	var no []string
	for i, f := range files {
		if bad[i] {
			no = append(no, filepath.Base(paths[i]))
		} else if !slices.ContainsFunc(a.files, func(g readRelease) bool { return g.path == f.path }) {
			a.files = append(a.files, f)
		}
	}
	slices.SortStableFunc(a.files, func(f, g readRelease) int { return largestFirst(weightOf(f.media), weightOf(g.media)) })
	if len(d.paths) == 1 && len(paths) == 1 && slices.Equal(d.paths, paths) {
		a.side = d.side
	}
	switch {
	case len(paths) == 0:
		a.no = "NO VIDEOS IN THIS FOLDER"
	case len(no) == 1:
		a.no = fitNotice("NOT A VIDEO: "+no[0], noticeMax)
	case len(no) > 1:
		a.no = fmt.Sprintf("%d FILES ARE NOT VIDEOS", len(no))
	}
	return a
}

// isVideo tells a film from a sound file and from a photo, which ffprobe takes for a
// film of one picture.
func isVideo(s media.Source) bool {
	format := s.Container.Format.Or("")
	return len(s.Video) > 0 && format != "image2" && !strings.HasSuffix(format, "_pipe") && format != "tty"
}
