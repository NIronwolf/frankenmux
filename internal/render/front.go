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
	"fmt"
	"math"
	"os"
	"slices"
	"strings"
	gosync "sync"
	"time"
	"unsafe"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/building"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/chooser"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/radarr"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/reveal"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/titles"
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
	lib  *titles.Library
	back bool // and the last title ended with that.

	radarr      *radarr.Radarr  // nil if there is no such thing.
	queue       *building.Queue // The final files; nil if none can be built.
	watch       *buildWatch
	builds      buildList
	buildsShown buildList
	reel        *reelStills // For the film of the build page.
	reelShown   stills
	built       int // How many of the builds that have ended were told.
	originals   chan markedOriginal
	marking     markRun
	groups      int      // How many clicks on Mark all others there were.
	next        []string // Files to open instead of going back to the list.
	history     *history

	page   *onlyTitle // The page with the marked files is to be opened for this title,
	from   *comeBack  // from this comparison,
	resume *comeBack  // which is to be opened again.

	moved   int  // How many of the moves that have ended were told.
	guarded bool // Quitting asks first.

	// As the person set them.
	volume               int
	muted, info, noPanel bool
	loupe                bool
	panelOut             bool // The panel has a window of its own, if it is shown.
}

// rememberPanel has the panel where it was the last time. What it returns saves where it is.
func (s *session) rememberPanel(o Options) func() {
	if o.PanelFile == "" || o.Measure || !barBuilt {
		return func() {}
	}
	was, err := readPanelPlace(o.PanelFile)
	if err != nil {
		fmt.Fprintln(os.Stderr, "frankenmux: where the panel was:", err)
	}
	s.panelOut = was.Out
	popoutRemember(was)
	loupeNow.Store(&was.Loupe)
	return func() {
		now := popoutPlace(panelPlace{Out: s.panelOut})
		now.Loupe = *loupeNow.Load()
		if now == was {
			return
		}
		if err := now.write(o.PanelFile); err != nil {
			fmt.Fprintln(os.Stderr, "frankenmux: where the panel is, is not saved:", err)
		}
	}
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

// stripLines is the number of lines of the status strip in an ordinary run: none where the
// layer over the picture has that (I), so that the picture gets the room.
func stripLines() int {
	if barBuilt {
		return 0
	}
	return 4
}

func setTitle(s string) {
	text := C.CString(s)
	defer C.free(unsafe.Pointer(text))
	onMain(func() { C.title(text) })
}

// The system's choosers, which GUI tests replace.
var (
	chooseFolder = chooser.Folder
	chooseFiles  = chooser.Files
	revealFile   = reveal.File
)

// picked is what the person chose in one of them.
type picked struct {
	form  int // The one it is for, 0 for files to open.
	paths []string
	err   error
}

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
	open := func(d dropped) {
		b.say(time.Now(), "Reading the files...")
		jobs.Go(func() { sendDrop(ctx, d, arrivals) })
	}
	type checked struct {
		form int
		path string
		err  error
	}
	checks := make(chan checked, 1)
	check := func(form int, was string, to titles.Folder) {
		go func() { // Not waited for at the end: a share that is away can take its time.
			full, err := titles.CheckFolder(to.Path)
			if err == nil {
				to.Path = full
				err = s.lib.CheckPut(was, to)
			}
			select {
			case checks <- checked{form, full, err}:
			case <-ctx.Done():
			}
		}()
	}
	// One chooser at a time. It is closed with the list or its form.
	picks := make(chan picked, 1)
	closeChooser, chooserGone := func() {}, make(chan struct{})
	close(chooserGone)
	choose := func(form int, from string) {
		if b.choosing {
			return
		}
		b.choosing = true
		until, end := context.WithCancel(ctx)
		gone := make(chan struct{})
		closeChooser, chooserGone = end, gone
		var window uintptr
		onMain(func() { window = uintptr(C.window_handle()) })
		folder, files := chooseFolder, chooseFiles
		go func() {
			defer close(gone)
			defer end()
			p := picked{form: form}
			if form == 0 {
				p.paths, p.err = files(until, window)
			} else {
				var path string
				if path, p.err = folder(until, window, from); path != "" {
					p.paths = []string{path}
				}
			}
			if until.Err() != nil {
				p.paths, p.err = nil, nil
			}
			picks <- p
		}()
	}
	defer func() {
		cancel()
		select {
		case <-chooserGone:
		case <-time.After(time.Second):
		}
		b.choosing, b.form, b.waiting = false, folderForm{}, nil
	}()
	if !s.sized {
		// Large enough for most videos at their full size, so that it need not change with
		// each title.
		onMain(func() {
			C.show_row()
			if !s.panelOut {
				C.show_panel(1)
			}
			if o.Width == 0 {
				center := C.int(1)
				if s.shown {
					center = 0
				}
				sizeWindowFor([2]int{1920, 1080}, 1, center)
			}
			C.show_window()
			if s.noPanel {
				C.show_panel(0)
			}
		})
		s.sized, s.shown = true, true
		popoutShow(!s.noPanel && s.panelOut)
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
	// What is said about the selected title, and about the files of one.
	defer b.asides.end()
	var asked titles.Title
	filesDone := make(chan filesView)
	filesKnown, filesAsked, filesMoving := &gosync.Map{}, filesView{}, titles.Moving{}
	stopFiles := func() {}
	askFiles := func(v filesView) {
		stopFiles()
		until, stop := context.WithCancel(ctx)
		stopFiles = stop
		known := filesKnown
		jobs.Go(func() {
			defer stop()
			for _, read := range []func(titles.File) (media.Source, error){nil, func(f titles.File) (media.Source, error) { return b.lib.Probe(until, f.Path) }} {
				rows := readFiles(until, b.lib, v.title, known, read)
				select {
				case filesDone <- filesView{id: v.id, rows: rows}:
				case <-until.Done():
					return
				}
				if !slices.ContainsFunc(rows, func(r fileRow) bool { return !r.read }) {
					return
				}
			}
		})
	}
	reveals := make(chan error)
	showFile := func(path string) {
		go func() { // Not waited for at the end: another program may take its time.
			err := revealFile(ctx, path)
			select {
			case reveals <- err:
			case <-ctx.Done():
			}
		}()
	}
	// What is said about the marked files, and the deleting of them.
	type markEnd struct {
		on  bool
		err error
		markChange
	}
	unmarks := make(chan markEnd)
	gone := make(chan titles.Deleted)
	stopDeleting := func() {}
	marking := 0 // How many of them are under way.
	setMark := func(file titles.File, on bool) {
		marking++
		jobs.Go(func() {
			now, err := changeMark(b.lib, file, on)
			select {
			case unmarks <- markEnd{on, err, markChange{was: file, is: now}}:
			case <-ctx.Done():
			}
		})
	}
	unmark := func(path string) {
		if i := slices.IndexFunc(b.marks, func(m titles.Marked) bool { return m.Path == path }); i >= 0 {
			setMark(b.marks[i].File, false)
		}
	}
	remove := func(files []titles.Marked) {
		until, stop := context.WithCancel(ctx)
		stopDeleting = stop
		jobs.Go(func() {
			defer stop()
			for i := range files { // One by one, so that the progress can be seen.
				d := b.lib.Delete(until, files[i:i+1])[0]
				select {
				case gone <- d:
				case <-ctx.Done():
					return // It ended with the window, after a whole file.
				}
			}
		})
	}
	from := s.from
	s.from = nil
	openPage := func() {
		if s.page != nil {
			b.cleaning, b.only, s.page = true, *s.page, nil
		}
	}
	openPage()
	b.compared = from != nil
	defer func() {
		b.only, b.compared = onlyTitle{}, false
		b.cleaning, b.deletion, b.asking, b.building, b.connect = false, deletion{}, false, false, connectForm{}
		b.group, b.files = groupForm{}, filesView{}
	}()
	b.settable = s.radarr != nil
	s.history.wanted = nil
	tests := make(chan connectTest)
	var help peek
	bar := barState{browse: true}
	fresh := true
	opening := time.Time{} // When a title was chosen.
	noted := s.history.since
	for {
		event := 0
		// A title that is about to open gets the keys that follow, as long as that does not take too long.
		if !s.history.holds() && (len(s.releases) == 0 || time.Since(opening) > patience) {
			event = nextInput()
		}
		if event == 0 {
			if k, _ := decodeInput(heldKey()); k == keyNextRelease || k == keyPrevRelease || k == keyPageDown || k == keyPageUp {
				event = k
			}
		}
		key, _ := decodeInput(event)
		modal := b.dialog()
		if modal && (key == keySearched || key == keyOpenFiles || key == keyBrowseFolder || key == keyFormAdd) {
			key = 0 // It came before the dialog.
		}
		switch key {
		case keyQuit:
			s.releases = nil
			return nil
		case keyFullscreen:
			onMainTop(func() { C.fullscreen() })
		case keyPutPanel:
			s.panelOut = false
			placePanel(!s.noPanel, false)
		case keyHelp:
			help.press(time.Now())
		case keyHelpUp:
			help.release(time.Now())
		case keySearched:
			b.find(searchText())
		case keyOpenFiles:
			choose(0, "")
		case keyBrowseFolder:
			if f := b.form; f.id != 0 {
				choose(f.id, enteredForm().Path)
			}
		case keyFormAdd:
			if b.enter(enteredForm()) {
				check(b.form.id, b.form.was, b.form.Folder)
			}
		case keyFormCancel, keyFormRemove:
			closeChooser()
		case keyGroupSave:
			b.saveGroup(enteredGroup())
		case keyFileReveal:
			showFile(clickedOn())
		case keyFileMove:
			if r := b.files.row(clickedOn()); r != nil && r.moveOff() == "" {
				b.lib.Move(r.File)
			}
		case keyFileMark:
			if r := b.files.row(clickedOn()); r != nil && r.markOff() == "" {
				setMark(r.File, !r.marked)
			}
		case keyTakeBack, keyDoAgain:
			if (!modal || b.files.id != 0 || b.building) && b.form.id == 0 && b.group.id == 0 {
				s.wish(key == keyTakeBack)
			}
		case keyUnmarkFile:
			if !modal {
				unmark(clickedOn())
			}
		case keyDeleteAsk:
			if !modal {
				b.askDelete(drawnMarks())
			}
		case keyDeleteYes:
			if d := &b.deletion; d.id != 0 && !d.running && !d.ended {
				d.running = true
				remove(d.files)
			}
		case keyDeleteStop:
			b.deletion.stopping = true
			stopDeleting()
		case keyDeleteNo:
			if !b.deletion.running {
				b.deletion = deletion{}
			}
		case keySettings:
			if !modal && b.settable {
				b.openConnect(s.radarr.Config())
			}
		case keySettingsTest:
			if c, ok := b.testConnect(enteredConnect()); ok {
				id := b.connect.id
				jobs.Go(func() {
					said, err := radarr.Test(ctx, c)
					select {
					case tests <- connectTest{id, said, err}:
					case <-ctx.Done():
					}
				})
			}
		case keySettingsSave:
			if b.connect.id != 0 {
				b.saveSettings(enteredConnect(), enteredLook(), s.radarr.Save)
			}
		case keySettingsCancel:
			b.connect = connectForm{}
		case keyAskQuit, keyCancelMove, keyGoOn, keyStopQuit:
			if key == keyAskQuit {
				b.connect = connectForm{}
			}
			s.askQuit(key, &b.asking)
		}
		if isBuildKey(key) && (!modal || b.building) {
			if play := s.buildKey(key); play != nil {
				s.next = play
			}
			openPage()
			key = -1
		}
		if o.Duration > 0 && time.Since(s.startup).Seconds() > o.Duration {
			return nil
		}
		cleaning := b.cleaning
		title := b.key(key, titlesInPage(), clickedOn())
		if cleaning && !b.cleaning && from != nil {
			if now := from.now(); len(now.releases) > 0 {
				s.releases, s.resume = now.releases, &now
			}
			from, b.compared = nil, false
		}
		opened := arrivals
		if b.deletion.running {
			opened = nil // After it.
		}
		select {
		case t := <-s.history.ended:
			key = -1
			s.history.finish(t)
			s.history.line, noted = t.said(true), s.history.since
			b.say(time.Now(), s.history.line)
			asked, filesAsked.title = titles.Title{}, titles.Title{} // What is chosen can be another now.
		case m := <-unmarks:
			key = -1
			marking--
			if m.err == nil {
				s.history.noteMark(s.lib, m.markChange, 0)
			}
			switch {
			case m.err != nil && m.on:
				b.say(time.Now(), "Not marked. "+sentence(m.err))
			case m.err != nil:
				b.say(time.Now(), "The mark stays. "+sentence(m.err))
			case m.on:
				b.say(time.Now(), "Marked for deletion. Nothing is deleted yet.")
			}
		case a := <-b.asides.found:
			key = -1
			if a.key == b.selected().Key {
				b.aside = a
			}
		case v := <-filesDone:
			key = -1
			if v.id == b.files.id {
				b.files.rows = v.rows
			}
		case err := <-reveals:
			key = -1
			if err != nil {
				b.say(time.Now(), sentence(err))
			}
		case t := <-tests:
			key = -1
			b.testedConnect(t)
		case d := <-gone:
			key = -1
			b.deleted(d)
			if d.Err == nil {
				s.history.forget(d.Path)
			}
		case d := <-drops:
			key = -1
			if b.dialog() {
				break // The dialog comes first.
			}
			if onlyFolders(d.paths) {
				b.dropFolders(d.paths...)
			} else {
				open(d)
			}
		case p := <-picks:
			key = -1
			b.choosing = false
			switch {
			case p.err != nil && p.form == 0:
				b.say(time.Now(), "Cannot choose files: "+p.err.Error()+". You can drop them on this window.")
			case p.form != b.form.id && p.form != 0:
			case p.err != nil:
				b.form.Folder = enteredForm()
				b.form.problem = "Cannot browse: " + p.err.Error() + ". You can type the path."
			case p.form == 0 && len(p.paths) > 0:
				open(dropped{p.paths, -1})
			case len(p.paths) > 0:
				b.givePath(p.paths[0])
			}
		case c := <-checks:
			key = -1
			b.checked(c.form, c.path, c.err)
		case a := <-opened:
			key = -1
			b.until = time.Time{}
			if len(a.files) == 0 {
				b.say(time.Now(), "There is no video in that")
				break
			}
			s.arrived(a)
		default:
		}
		if s.next != nil {
			s.releases, s.next = s.next, nil
		}
		if title != nil {
			s.releases = versionPaths(title)
			if sides, ok := sidesFor(s.releases, b.right); ok {
				s.resume = &comeBack{releases: s.releases, sides: sides, at: math.NaN(), paused: true}
			}
			b.right = ""
			b.say(time.Now(), "Opening "+title.Name+"...")
		}
		now := b.lib.Moving()
		builds := s.building()
		running := now.File.Path != "" || builds
		s.guard(running)
		if asking := b.asking && running; asking != b.asking || builds != b.builds || s.builds.open != b.building {
			b.asking, b.builds, b.building, key = asking, builds, s.builds.open, -1
		}
		s.markNext(nil)
		undone := ""
		if b.message == s.history.line && time.Now().Before(b.until) {
			undone = b.message
		}
		s.pollBuilds(undone, false)
		s.pollReel("")
		if h := s.history; len(h.wanted) > 0 && h.busy == nil && marking == 0 && !s.marking.busy() {
			w := h.wanted[0]
			h.wanted = h.wanted[1:]
			if st := h.find(w, nil); st != nil {
				if st.done != nil { // It stays in the list, whatever is to be shown.
					b.keep[st.done.key] = true
				}
				t := h.begin(st, w.back)
				jobs.Go(func() { t.run(b.lib, false); h.ended <- t })
			}
		}
		if o := s.history.offers(nil); o != b.offers {
			b.offers, key = o, -1
		}
		if text := movingText(now); text != b.moving {
			b.moving, key = text, -1
		}
		for _, m := range s.ended(now) {
			b.message, b.until = moveEnded(m), time.Now().Add(3*noticeDuration)
		}
		for _, e := range s.endedBuilds() {
			asked = titles.Title{} // What is chosen can be another now.
			b.message, b.until = buildEnded(e), time.Now().Add(3*noticeDuration)
		}
		if s.radarr != nil && time.Now().After(b.until) {
			if text := s.radarr.Failure(); text != "" {
				b.message, b.until = text, time.Now().Add(3*noticeDuration)
			}
		}
		if h := s.history; h.since != noted {
			if noted = h.since; b.message == h.line {
				b.until = time.Time{}
			}
		}
		changed := b.refresh()
		if now := b.selected(); !sameFiles(now, asked) {
			if asked = now; b.aside.key != now.Key {
				b.aside, key = aside{}, -1
			}
			b.asides.ask(now)
		}
		if v, moves := b.files, (titles.Moving{File: now.File, Waiting: now.Waiting, Ended: now.Ended}); v.id != filesAsked.id || v.id != 0 && (!sameFiles(v.title, filesAsked.title) || moves != filesMoving) {
			if v.id != filesAsked.id {
				filesKnown = &gosync.Map{}
			}
			if filesAsked, filesMoving = v, moves; v.id != 0 {
				askFiles(v)
			}
		}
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
		if len(s.releases) == 0 {
			opening = time.Now()
		} else if marking == 0 && !s.history.pending() { // Else a mark or its undoing would be lost with the list.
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
