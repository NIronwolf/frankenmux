// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl

package render

/*
#include "native.h"
*/
import "C"

import (
	"context"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/building"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cleanup"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/radarr"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/titles"
)

// buildWatch keeps the builds of this session for their page. It has a goroutine of its own, as
// libraryWatch has.
type buildWatch struct {
	open atomic.Bool // The page is shown, so the originals are needed.
	now  atomic.Pointer[buildList]
	wake chan struct{}
}

func (w *buildWatch) look() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

func (w *buildWatch) run(ctx context.Context, lib *titles.Library, queue *building.Queue, films *radarr.Radarr) {
	var view *titles.View
	var builds []building.Build
	had, done := false, map[int]buildRow{}
	var paths []string // What has a number: its place. Also what allOf returns.
	number := func(path string) int {
		if i := slices.Index(paths, path); i >= 0 {
			return i
		}
		paths = append(paths, path)
		return len(paths) - 1
	}
	for ctx.Err() == nil {
		now, open := queue.Builds(), w.open.Load()
		if v := lib.View(); v != view || !had {
			clear(done) // Progress alone is no reason to ask the disk again.
		}
		if v := lib.View(); !slices.Equal(now, builds) || v != view || open && !had {
			l := buildList{sign: signOf(now, v)}
			for _, b := range now {
				r := buildRow{Build: b}
				if open && b.State == building.Done {
					is, ok := done[b.ID]
					if !ok {
						is.originals, is.listed = originalsOf(lib, b, number)
						is.all = number(allOf(b, is.originals))
						done[b.ID] = is
					}
					r.originals, r.listed, r.all = is.originals, is.listed, is.all
				}
				l.rows = append(l.rows, r)
			}
			builds, view, had = now, v, open
			if open {
				w.askRadarr(&l, queue, films) // First, so that nothing that is shown goes away for a moment.
			}
			w.now.Store(&l)
		} else if l := w.now.Load(); open && l != nil {
			l := *l
			l.rows = slices.Clone(l.rows)
			if w.askRadarr(&l, queue, films) {
				w.now.Store(&l)
			}
		}
		had = had && open
		select {
		case <-ctx.Done():
		case <-w.wake:
		case <-time.After(150 * time.Millisecond):
		}
	}
}

// askRadarr puts into the list what Radarr would do with each new file. It is compared with
// the versions that were there before it, whether they still are or not.
func (w *buildWatch) askRadarr(l *buildList, queue *building.Queue, films *radarr.Radarr) (changed bool) {
	if films == nil {
		return false
	}
	for i := range l.rows {
		r := &l.rows[i]
		if r.State != building.Done {
			continue
		}
		var others []string
		for _, f := range r.originals {
			others = append(others, f.Path)
		}
		for path := range queue.Kept(r.ID) {
			others = append(others, path)
		}
		if a := films.Ask(r.Path(), others); !reflect.DeepEqual(a, r.radarr) {
			r.radarr, changed = a, true
		}
	}
	return changed
}

// startBuilds readies the queue, and clears away what a killed run has left.
func (s *session) startBuilds(o Options) (end func()) {
	if s.lib == nil || o.Settings == nil {
		return func() {}
	}
	s.queue = building.New(s.lib)
	s.watch = &buildWatch{wake: make(chan struct{}, 1)}
	s.originals = make(chan markedOriginal, 16)
	s.reel = newReelStills(media.Probe)
	ctx, cancel := context.WithCancel(context.Background())
	watching := make(chan struct{})
	go func() { defer close(watching); s.watch.run(ctx, s.lib, s.queue, s.radarr) }()
	go func() { // Not waited for: a disk that is away can take its time.
		if dir, err := o.Settings.Load().Settings.StagingDir(); err == nil {
			s.queue.Sweep(dir)
		}
	}()
	return func() {
		s.reel.end()
		s.queue.Close()
		cancel()
		<-watching
	}
}

// folderChannel is for what comes of session.choose.
func folderChannel() chan picked { return make(chan picked, 1) }

// markedOriginal is what became of a click on Mark for deletion in the list of builds.
type markedOriginal struct {
	path  string
	err   error
	group int         // toMark.group
	done  *markChange // It was no version of a title that is open.
}

func (s *session) building() bool {
	return s.queue != nil && slices.ContainsFunc(s.queue.Builds(), func(b building.Build) bool { return !b.State.Ended() })
}

// workGoes reports whether something runs that quitting would end.
func (s *session) workGoes() bool { return s.lib.Moving().File.Path != "" || s.building() }

// endedBuilds is the builds that have ended since the last call.
func (s *session) endedBuilds() []building.Build {
	if s.queue == nil {
		return nil
	}
	out := s.queue.Ended(s.built)
	s.built += len(out)
	for _, b := range out {
		if b.State == building.Done {
			s.history.built(slices.Collect(maps.Keys(s.queue.Kept(b.ID))))
		}
	}
	return out
}

// markNext goes on with what clicks in the list of builds want marked. open marks a version
// that is open and sends to s.originals what came of it, or reports false for others.
func (s *session) markNext(open func(f toMark) bool) {
	if s.queue == nil {
		return
	}
	m := &s.marking
	select {
	case d := <-s.originals:
		m.ended(d.path, d.err)
		if d.done != nil {
			s.history.noteMark(s.lib, *d.done, d.group)
		}
		s.watch.look()
	default:
	}
	f, ok := m.next(func(path string) bool {
		return s.lib.Places([]string{path})[0].File.Path != ""
	})
	if !ok || open != nil && open(f) {
		return
	}
	lib, out := s.lib, s.originals
	go func() {
		now, err := markBeside(lib, f)
		d := markedOriginal{path: f.Path, err: err, group: f.group}
		if err == nil {
			d.done = &markChange{f.File, now, f.final}
		}
		out <- d
	}()
}

// buildKey does what a click in the list of builds asks for. play is the files to open now,
// if any, and s.page the title whose marked files are to be shown.
func (s *session) buildKey(key int) (play []string) {
	if s.queue == nil {
		return nil
	}
	list := &s.builds
	builds := s.queue.Builds()
	switch {
	case key == keyBuilds:
		list.open, list.at, list.stopping = true, shownFirst(builds), false
	case (key == keyBuildEarlier || key == keyBuildLater) && list.open:
		if to := list.at - 1 + 2*(key-keyBuildEarlier); to >= 1 && to <= len(builds) {
			list.at, list.stopping = to, false
		}
	case key == keyBuildAskStop:
		list.stopping = list.open
	case key == keyBuildGoOn:
		list.stopping = false
	case key == keyBuildsClose || key == keyBuildTitles:
		list.open, list.stopping = false, false
		if !s.marking.busy() {
			s.marking.not = nil
		}
	case key >= keyDeleteOf && list.open:
		if i := slices.IndexFunc(builds, func(b building.Build) bool { return b.ID == key-keyDeleteOf && b.State == building.Done }); i >= 0 && !s.marking.busy() {
			if t, _ := s.lib.View().Of(builds[i].Path()); len(t.Marked) > 0 {
				list.open = false
				only := onlyOf(t)
				s.page = &only
			}
		}
	case key >= keyStopFilm && key < keyDeleteOf && list.open:
		for _, r := range list.rows {
			if r.ID == key-keyStopFilm && s.radarr != nil {
				s.radarr.Stop(r.radarr)
			}
		}
	case key >= keyMarkOriginal && key < keyStopFilm && list.open:
		for _, r := range list.rows {
			var files []toMark
			n, group := key-keyMarkOriginal, 0
			if r.all == n { // One click, so one step.
				s.groups++
				group = s.groups
			}
			for _, f := range r.originals {
				if !f.marked && (f.id == n || r.all == n) {
					files = append(files, toMark{f.File, r.Path(), group})
				}
			}
			if len(files) > 0 {
				s.marking.add(files...)
				break
			}
		}
	case key >= keyStopBuild && key < keyPlayBuild:
		s.queue.Cancel(key - keyStopBuild)
		list.stopping = false
	case key >= keyPlayBuild && key < keyMarkOriginal:
		i := slices.IndexFunc(builds, func(b building.Build) bool { return b.ID == key-keyPlayBuild && b.State == building.Done })
		if i < 0 || s.marking.busy() { // The files are about to get other names.
			return nil
		}
		// The new file on the left, and on the right the one that its picture is from.
		b := builds[i]
		versions, marked, listed := s.lib.Beside(b.Path())
		var rest []string
		for _, f := range slices.Concat(versions, marked) {
			if cleanup.Original(f.Path) == cleanup.Original(b.Picture) {
				rest = slices.Insert(rest, 0, f.Path)
			} else {
				rest = append(rest, f.Path)
			}
		}
		if !listed { // The list does not know what is beside it.
			if _, err := os.Stat(b.Picture); err == nil {
				rest = []string{b.Picture}
			}
		} // Else the others are deleted, and it is opened alone.
		list.open = false
		play = append([]string{b.Path()}, rest...)
	}
	s.watch.open.Store(list.open)
	s.watch.look()
	return play
}

// wish notes a key for undo or redo. On the build page it is for the marks that were made there, once the build is done.
func (s *session) wish(back bool) {
	w := wish{back: back}
	if s.builds.open {
		r := s.builds.row()
		if r == nil || r.State != building.Done {
			return
		}
		w.final = r.Path()
	}
	s.history.wanted = append(s.history.wanted, w)
}

// showBuild opens the page with a build that was just asked for.
func (s *session) showBuild(id int) {
	s.builds.open, s.builds.at, s.builds.stopping = true, id, false
	s.watch.open.Store(true)
	s.watch.look()
	s.pollBuilds("", true)
}

// pollBuilds shows the sign and the page as they are now. note is what to say on the page
// about a click, if there is something, and compared that a comparison is behind it.
func (s *session) pollBuilds(note string, compared bool) {
	if s.queue == nil {
		return
	}
	now := buildList{open: s.builds.open, at: s.builds.at, stopping: s.builds.stopping, compared: compared, titles: s.list, note: strings.Join(s.marking.not, "\n"), busy: s.marking.busy()}
	if l := s.watch.now.Load(); l != nil {
		now.sign, now.rows = l.sign, l.rows
	}
	if builds := s.queue.Builds(); now.open && len(now.rows) < len(builds) { // One was just asked for.
		now.rows = slices.Clone(now.rows)
		for _, b := range builds[len(now.rows):] {
			now.rows = append(now.rows, buildRow{Build: b})
		}
	}
	if r := now.row(); r == nil || r.State.Ended() {
		now.stopping = false
	}
	s.builds = now
	if note != "" && note == s.history.line {
		now.undone = note
	} else if note != "" {
		now.note = strings.TrimSpace(now.note + "\n" + note)
	}
	if !reflect.DeepEqual(now, s.buildsShown) {
		s.buildsShown = now
		s.renderer.call(func() { showBuilds(now) })
	}
}

// pollReel has the stills read for the film of the page that is open. picture is that of the form, ""
// if that is closed. The new file comes before the version that its picture is from: on Windows
// one that is being read cannot get the mark in its name.
func (s *session) pollReel(picture string) {
	if s.reel == nil {
		return
	}
	of, most, from := picture, reelShots, []string{picture}
	if r := s.builds.row(); of == "" && s.builds.open && r != nil {
		if !r.State.Ended() {
			most = 1 // Reading the others would take from the build. Mostly the form has read them all.
		}
		if of, from = r.Picture, []string{r.Picture}; r.State == building.Done {
			from = []string{r.Path(), r.Picture, r.Picture + cleanup.Suffix}
		}
	}
	if s.reel.want(of, most, from...); of == "" {
		return // The last ones stay with the drawing: the page may be opened again.
	}
	if now := s.reel.have(of); now != s.reelShown {
		s.reelShown = now
		s.renderer.call(func() { showReel(now) })
	}
}

// choose opens the system's chooser for a folder. What it returns closes it again.
func (s *session) choose(ctx context.Context, from string, out chan<- picked, form int) (end func()) {
	until, cancel := context.WithCancel(ctx)
	gone := make(chan struct{})
	var window uintptr
	onMain(func() { window = uintptr(C.window_handle()) })
	folder := chooseFolder
	go func() {
		defer close(gone)
		p := picked{form: form}
		var path string
		if path, p.err = folder(until, window, from); path != "" {
			p.paths = []string{path}
		}
		if until.Err() != nil {
			p.paths, p.err = nil, nil
		}
		out <- p
	}()
	return func() {
		cancel()
		select {
		case <-gone:
		case <-time.After(time.Second):
		}
	}
}
