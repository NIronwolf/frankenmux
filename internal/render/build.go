// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/building"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cleanup"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/merge"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/radarr"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/settings"
	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/titles"
)

// The build page: the form that builds the final file from what was kept (issue 150), and how
// each build of this session goes, up to the marking of the other versions. internal/merge plans
// and builds, and internal/building has it done in the background. This file has the words and
// decisions, build_window.go what the window does with them, and imgui_build.go the drawing.

// What the mouse asks for. To those of the second group the number of what was
// clicked is added. It is never used for something else, as a place in a list would be.
const (
	keyBuild         = 1430 // Open the form, also Ctrl+B: BUILD in input_queue.h. Its buttons:
	keyBuildGo       = 1431
	keyBuildCancel   = 1432
	keyBuildName     = 1433 // buildName has changed,
	keyBuildProposed = 1434
	keyBuildFolder   = 1435 // and buildFolder.
	keyBuildBrowse   = 1436
	keyBuildStaging  = 1437 // Browse for the staging folder.
	keyBuildPlaying  = 1438 // Add buildChoice.playing.
	keyBuildSubs     = 1439 // Close it and show the subtitles.

	keyBuilds       = 1440 // Open the page with the last build,
	keyBuildsClose  = 1441 // close it,
	keyBuildTitles  = 1442 // or go to the titles from it.
	keyBuildEarlier = 1443 // Another build of this session.
	keyBuildLater   = 1444
	keyBuildAskStop = 1445 // Ask whether to stop it.
	keyBuildGoOn    = 1446

	keyLeaveOut     = 12000 // buildPart.key
	keyStopBuild    = 13000 // Build.ID
	keyPlayBuild    = 14000 // Build.ID
	keyMarkOriginal = 15000 // original.id, or buildRow.all for all of them.
	keyStopFilm     = 60000 // Build.ID: Radarr is to leave its file alone.
	keyDeleteOf     = 61000 // Build.ID: the page with the marked files of its title.
	buildKeyEnd     = 62000
)

// isBuildKey reports whether a click is about the form or the list of builds.
func isBuildKey(key int) bool {
	return key >= keyBuild && key <= keyBuildGoOn || key >= keyLeaveOut && key < buildKeyEnd
}

// partID names a kept track. The picture has the zero one with noTrack.
type partID struct {
	subtitles bool
	trackID
}

// buildPart is a part of the final file as the form lists it.
type buildPart struct {
	id       partID
	key      int    // Of its button: keyLeaveOut and what the desk has numbered it.
	kind     string // Such as Sound.
	name     string // Language and title, or what the picture is like.
	code     string // The language in two letters,
	channels int    // and how many a sound track has.
	number   int    // Of the version.
	format   string
	group    string
	first    bool // The default track of its kind.
	nudge    string
	note     string // It waits for the sync.
	no       string // Why it cannot be used.
	out      bool   // Left out of this file.
}

// formatKind is the kind of the tag with its format.
func (p buildPart) formatKind() tagKind {
	switch p.kind {
	case "Picture":
		return tagCodec
	case "Subtitles":
		return tagSubtitles
	}
	return tagSound
}

// buildChoice is what is kept now, and what it needs.
type buildChoice struct {
	job   merge.Job
	parts []buildPart
	need  int                    // The version that is to be lined up next, -1 for none.
	wait  string                 // What has to end first.
	kept  map[string]titles.Keep // Every version that something is kept of, and what.

	noSound     string  // Why there must be a sound track in it: a version has one. "" if all is well.
	playing     trackID // The sound track that is heard and could be it, or noTrack,
	playingName string  // and what it is called.
	noSubtitles string  // That there are none in it, or none in the language of its sound, though a version has some.

	naming  merge.Job // As job, also with what is not lined up yet: enough for the name.
	seconds float64   // How long the film is.
}

// chosenParts reads that from the choices. line is how a version lies to the picked one, and
// how far the search for it is, or -1.
func chosenParts(releases []string, rows []panelRow, picked int, board, subs *soundBoard, out map[partID]bool, line func(release int) (lineup, int)) buildChoice {
	c := buildChoice{need: -1, kept: map[string]titles.Keep{}, playing: noTrack}
	facts, _, _ := strings.Cut(rows[picked].facts, "\n")
	c.job.Picture, c.naming.Picture, c.seconds = releases[picked], releases[picked], rows[picked].is.seconds
	c.parts = []buildPart{{id: partID{trackID: noTrack}, kind: "Picture", name: facts, number: rows[picked].number}}
	used := []int{picked}
	wait := map[string]bool{}
	add := func(b *soundBoard, id trackID, kind string, first bool) (t merge.Track, ok, named bool) {
		p := buildPart{id: partID{b.subtitles, id}, kind: kind, number: rows[id.release].number, first: first, nudge: nudgeText(b.nudge[id])}
		p.name = "Track " + fmt.Sprint(id.n+1)
		t = merge.Track{File: releases[id.release], Index: id.n, Nudge: b.nudge[id], Default: first}
		if b.subtitles {
			s := b.saved(id)
			t.Separate, t.Index = s.File, s.Index
		}
		if i := b.at(id); i >= 0 {
			p.name, p.code, p.channels = b.tracks[i].name, b.tracks[i].code, b.tracks[i].channels
		}
		if !slices.Contains(used, id.release) {
			used = append(used, id.release)
		}
		ok = true
		if p.out = out[p.id]; p.out {
			ok = false
		} else if id.release != picked {
			l, percent := line(id.release)
			switch {
			case l.known:
				t.Sync = l.m
			case l.failed != "":
				p.no, ok = l.failed, false
			default:
				ok = false
				p.note = "Being lined up with the picture"
				if percent >= 0 {
					p.note += fmt.Sprintf(": %d%%", percent)
				}
				wait[fmt.Sprintf("Version %d is being lined up with the picture.", p.number)] = true
				if c.need < 0 {
					c.need = id.release
				}
			}
		}
		c.parts = append(c.parts, p)
		return t, ok, !p.out && p.no == ""
	}
	order := func(b *soundBoard, commentary bool, first trackID) []trackID {
		ids := slices.DeleteFunc(slices.Clone(b.kept), func(id trackID) bool {
			i := b.at(id)
			return (i >= 0 && b.isCommentary(b.tracks[i])) != commentary
		})
		slices.SortStableFunc(ids, func(x, y trackID) int {
			if (x == first) != (y == first) {
				if x == first {
					return -1
				}
				return 1
			}
			return cmp.Compare(b.at(x), b.at(y))
		})
		return ids
	}
	// The default comes first. If it is left out, the next sound track is it.
	first := board.defaultTrack()
	sounds := order(board, false, first)
	if out[partID{false, first}] {
		first = noTrack
		if i := slices.IndexFunc(sounds, func(id trackID) bool { return !out[partID{false, id}] }); i >= 0 {
			first = sounds[i]
		}
	}
	for _, id := range sounds {
		t, ok, named := add(board, id, "Sound", id == first)
		if ok {
			c.job.Sound = append(c.job.Sound, t)
		}
		if named {
			c.naming.Sound = append(c.naming.Sound, t)
		}
	}
	for _, id := range order(board, true, noTrack) {
		t, ok, named := add(board, id, "Commentary", false)
		if ok {
			c.job.Commentary = append(c.job.Commentary, t)
		}
		if named {
			c.naming.Commentary = append(c.naming.Commentary, t)
		}
	}
	first = subs.defaultTrack()
	for _, id := range order(subs, false, first) {
		t, ok, named := add(subs, id, "Subtitles", id == first)
		if ok {
			c.job.Subtitles = append(c.job.Subtitles, t)
		}
		if named {
			c.naming.Subtitles = append(c.naming.Subtitles, t)
		}
	}
	for _, i := range used {
		c.kept[releases[i]] = keepOf(i, picked, board, subs)
		switch r := rows[i]; {
		case r.facts == "":
			c.wait = "The files are still being read."
		case r.marked:
			c.wait = fmt.Sprintf("Version %d is marked for deletion.", r.number)
		case r.care.off != "" && r.care.off != addFolderFirst && r.care.shown:
			c.wait = fmt.Sprintf("Version %d: %s.", r.number, r.care.off)
		}
	}
	if c.wait == "" {
		for s := range wait {
			c.wait = max(c.wait, s) // One of them is enough, and always the same.
		}
	}
	c.missing(rows, board, subs, out)
	return c
}

// missing says what the file would not have though a version has it.
func (c *buildChoice) missing(rows []panelRow, board, subs *soundBoard, out map[partID]bool) {
	in := func(kind string) bool {
		return slices.ContainsFunc(c.parts, func(p buildPart) bool { return p.kind == kind && !p.out })
	}
	if !in("Subtitles") && len(subs.tracks) > 0 {
		c.noSubtitles = "No subtitles are kept, but there are some."
	} else {
		c.noSubtitles = c.languageGap(rows, subs)
	}
	if in("Sound") {
		return
	}
	sound := func(t soundTrack) bool { return !board.isCommentary(t) }
	if !slices.ContainsFunc(board.tracks, sound) {
		if slices.ContainsFunc(rows, func(r panelRow) bool { return r.facts == "" }) { // One of those may have it.
			c.wait = "The files are still being read."
		}
		return
	}
	c.noSound = "The file would have no sound track. "
	if in("Commentary") {
		c.noSound = "The file would have no sound track besides the commentary. "
	}
	c.noSound += "Keep one in the Sound tab."
	// One that is left out cannot be used.
	if i := board.at(board.now); i >= 0 && sound(board.tracks[i]) && !out[partID{trackID: board.now}] {
		t := board.tracks[i]
		c.playing, c.playingName = t.id, fmt.Sprintf("Version %d: %s", rows[t.id.release].number, t.name)
		if f := t.format.card(); f != "" {
			c.playingName += ", " + f
		}
	}
}

// languageGap says that the file has sound in a language and no subtitles in it, though a version has
// them. "" if that is not so.
func (c *buildChoice) languageGap(rows []panelRow, subs *soundBoard) string {
	has := func(kind, code string) bool {
		return slices.ContainsFunc(c.parts, func(p buildPart) bool { return p.kind == kind && !p.out && p.code == code })
	}
	for _, p := range c.parts {
		if p.kind != "Sound" || p.out || p.code == "" || has("Subtitles", p.code) {
			continue
		}
		var numbers []int
		for _, t := range subs.tracks {
			if n := rows[t.id.release].number; t.code == p.code && !slices.Contains(numbers, n) {
				numbers = append(numbers, n)
			}
		}
		if len(numbers) == 0 {
			continue
		}
		slices.Sort(numbers)
		language, ok := settings.LanguageName(p.code)
		if !ok {
			language = p.code
		}
		who := fmt.Sprintf("Version %d has", numbers[0])
		if last := len(numbers) - 1; last > 0 {
			who = fmt.Sprintf(" and %d have", numbers[last])
			for i := last - 1; i >= 0; i-- {
				who = fmt.Sprint(numbers[i]) + who
				if i > 0 {
					who = ", " + who
				}
			}
			who = "Versions " + who
		}
		return fmt.Sprintf("%s sound, but no %s subtitles. %s them.", language, language, who)
	}
	return ""
}

// buildOffer is the button in the panel.
type buildOffer struct {
	shown bool
	off   string // Why it does nothing, "" if it does.
}

// buildForm is what the form shows.
type buildForm struct {
	id       int // 0 while there is none. Each time it opens it is another.
	title    string
	parts    []buildPart
	warnings []string

	noSound     string // As buildChoice has them.
	playing     string // The name of the track that can be added, "" for none.
	noSubtitles string

	name     string
	named    int    // The field takes over name whenever this has changed.
	nameNo   string // What is wrong with it.
	nameHint string // Why there is none yet.
	proposed bool   // It is the proposed one, or there is none.

	folder     string
	foldered   int // As named.
	folderNo   string
	folderNote string // Why it is not the title's in the main library.
	stagingNo  string // The staging folder cannot be used: the form asks for one.

	size     string
	space    []string // What is short of room.
	free     string
	state    string // What it waits for.
	problem  string // Why there is no plan.
	ready    bool   // It can be built.
	choosing bool   // The system's chooser is open.
}

// saying is what the form says in the one place that it has for that.
type saying struct {
	kind   sayKind
	text   string
	button barButton // What helps, if something does.
	more   []string  // What else there is.
}

type sayKind int

const (
	sayFine sayKind = iota
	sayNote         // It can be built as it is.
	sayWait
	sayStop
)

const nothingMissing, readingFiles = "Nothing is missing.", "Reading the files..."

// says is the most important thing first: what stops the build, then what it waits for, then what
// the person should know.
func (f *buildForm) says() saying {
	var all []saying
	add := func(kind sayKind, text string, b barButton) {
		if text != "" {
			all = append(all, saying{kind: kind, text: text, button: b})
		}
	}
	none := barButton{}
	add(sayStop, f.stagingNo, barButton{label: "Browse for another one...", key: keyBuildStaging, name: "Browse staging", dead: f.choosing})
	if f.playing != "" {
		add(sayStop, f.noSound, barButton{label: "Add playing track", key: keyBuildPlaying, name: "Add playing"})
	} else {
		add(sayStop, f.noSound, none)
	}
	add(sayStop, f.problem, none)
	add(sayStop, f.nameNo, none)
	add(sayStop, f.folderNo, none)
	add(sayWait, f.state, none)
	add(sayNote, f.noSubtitles, barButton{label: "Go to subtitles", key: keyBuildSubs, name: "Go to subtitles"})
	for _, list := range [][]string{f.space, f.warnings, {f.folderNote}} {
		for _, s := range list {
			add(sayNote, s, none)
		}
	}
	if len(all) == 0 {
		return saying{text: nothingMissing}
	}
	first := all[0]
	for _, s := range all[1:] {
		if s.kind != sayWait { // That ends by itself.
			first.more = append(first.more, s.text)
		}
	}
	return first
}

// buildDesk is the open form with what it finds out in the background. It belongs to the
// playback loop of a title.
type buildDesk struct {
	ctx   context.Context
	jobs  *sync.WaitGroup
	lib   *titles.Library
	queue *building.Queue
	store *settings.Store

	form  buildForm
	forms int
	out   map[partID]bool
	keys  []partID // The place of each is its number.

	job      merge.Job // That the plan is or will be for.
	planned  bool      // One was asked for.
	plan     *merge.Plan
	planErr  error
	plans    chan planAnswer
	endPlan  func()
	planning bool

	nameJob  merge.Job // That the proposed name is or will be for.
	proposal string    // "" until it is known.
	nameErr  error
	names    chan planAnswer
	naming   bool

	nameEdited, folderEdited bool
	staging                  string // The one that the person has just chosen, to be saved.
	serial                   int    // Raised to have everything looked at again.
	asked, answered          placeAsk
	places                   placeAnswer
	looking                  bool
	looks                    chan placeAnswer
}

type planAnswer struct {
	form int
	job  merge.Job
	plan *merge.Plan
	name string // Instead of the plan.
	err  error
}

func newBuildDesk(ctx context.Context, jobs *sync.WaitGroup, lib *titles.Library, queue *building.Queue, store *settings.Store) *buildDesk {
	return &buildDesk{ctx: ctx, jobs: jobs, lib: lib, queue: queue, store: store, endPlan: func() {}}
}

func (d *buildDesk) open(title string) {
	d.close()
	d.forms++
	*d = buildDesk{ctx: d.ctx, jobs: d.jobs, lib: d.lib, queue: d.queue, store: d.store, forms: d.forms, keys: d.keys, endPlan: func() {},
		form: buildForm{id: d.forms, title: title}, out: map[partID]bool{},
		plans: make(chan planAnswer, 1), names: make(chan planAnswer, 1), looks: make(chan placeAnswer, 1), serial: 1}
}

// close takes the form away. The choices stay as they are.
func (d *buildDesk) close() {
	d.endPlan()
	d.form = buildForm{}
}

func (d *buildDesk) isOpen() bool { return d.form.id != 0 }

// placeAsk is what the form wants to know about the folders, and placeAnswer what they are
// like. The disk can take its time, so that is asked in the background.
type placeAsk struct {
	picture string
	folder  string // "" for the one to propose.
	name    string
	staging string // To be saved in the settings first; "" for the one there.
	serial  int
}

type placeAnswer struct {
	placeAsk
	saved                 bool
	staging               string
	stagingNo             string
	stagingFree           int64
	folder                string
	folderNo, folderNote  string
	folderFree            int64
	taken                 bool
	knowStaging, knowFree bool
}

// lookAt runs in the background while the desk goes on, so it has nothing of it.
func lookAt(ctx context.Context, lib *titles.Library, store *settings.Store, a placeAsk) placeAnswer {
	out := placeAnswer{placeAsk: a, folder: a.folder}
	if a.staging != "" {
		_, err := store.Modify(ctx, func(s *settings.Settings) error { return s.SetValue("storage.staging_dir", a.staging) })
		if err != nil {
			out.stagingNo = "This folder cannot be used: " + sentence(err)
		}
		out.saved = err == nil
	}
	if out.stagingNo == "" {
		dir, err := merge.StagingDir(store.Load().Settings)
		if err == nil {
			err = canWrite(dir)
		}
		if err != nil {
			out.stagingNo = "The staging folder, where the file is built, cannot be used: " + sentence(err)
		} else {
			out.staging = dir
			out.stagingFree, err = merge.FreeSpace(dir)
			out.knowStaging = err == nil
		}
	}
	there := false
	if a.folder == "" {
		dir, _, err := lib.Folder(a.picture, false)
		if err != nil {
			dir = filepath.Dir(a.picture)
			out.folderNote = sentence(err) + " So this is the folder of the version with the picture."
		}
		out.folder = dir
		s, err := os.Stat(dir)
		there = err == nil && s.IsDir()
	} else if s, err := os.Stat(a.folder); !filepath.IsAbs(a.folder) || errors.Is(err, fs.ErrNotExist) {
		out.folderNo = "There is no folder with this path."
	} else if err != nil {
		out.folderNo = "This folder cannot be used: " + sentence(err)
	} else if !s.IsDir() {
		out.folderNo = "This is not a folder."
	} else {
		there = true
	}
	on := out.folder
	if !there { // The proposed one is made when the file goes there.
		on = filepath.Dir(on)
	}
	if out.folderNo == "" {
		free, err := merge.FreeSpace(on)
		out.folderFree, out.knowFree = free, err == nil
		if a.name != "" && merge.CheckName(a.name) == nil {
			_, err := os.Lstat(filepath.Join(out.folder, a.name))
			out.taken = err == nil
		}
	}
	return out
}

// canWrite tries it, with a file of the kind that is swept away should it stay.
func canWrite(dir string) error {
	s, err := os.Stat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s is not there. Its disk may not be connected", dir)
	}
	if err != nil {
		return err
	}
	if !s.IsDir() {
		return fmt.Errorf("%s is not a folder", dir)
	}
	f, err := os.CreateTemp(dir, fmt.Sprintf(".frankenmux-%d-*.part", os.Getpid()))
	if err != nil {
		return err
	}
	f.Close()
	return os.Remove(f.Name())
}

// update takes in what is kept now, and what was found out since. It reports whether the
// form shows something else than before.
func (d *buildDesk) update(c buildChoice) bool {
	if !d.isOpen() {
		return false
	}
	before := d.form
	select {
	case a := <-d.plans:
		d.planning = false
		if reflect.DeepEqual(a.job, d.job) {
			d.plan, d.planErr = a.plan, a.err
			if a.plan != nil {
				d.propose(a.plan.Name)
			}
		} else {
			d.planned = false
		}
	default:
	}
	select {
	case a := <-d.looks:
		d.looking, d.answered, d.places = false, a.placeAsk, a
		if a.saved {
			d.staging = ""
			d.answered.staging = ""
		}
		if !d.folderEdited && d.form.folder != a.folder {
			d.form.folder = a.folder
			d.form.foldered++
		}
	default:
	}
	if !reflect.DeepEqual(c.job, d.job) || !d.planned {
		if d.job = c.job; d.planning {
			d.endPlan() // The next one begins when it has ended.
		}
		d.plan, d.planErr, d.planned = nil, nil, false
		if c.wait == "" && !d.planning {
			d.planned, d.planning = true, true
			ctx, cancel := context.WithCancel(d.ctx)
			d.endPlan = cancel
			job, id, out := c.job, d.form.id, d.plans
			d.jobs.Go(func() {
				defer cancel()
				p, err := merge.Make(ctx, job)
				out <- planAnswer{form: id, job: job, plan: p, err: err}
			})
		}
	}
	d.nameEarly(c)
	ask := placeAsk{picture: c.job.Picture, name: strings.TrimSpace(d.form.name), staging: d.staging, serial: d.serial}
	if d.folderEdited {
		ask.folder = d.form.folder
		if ask.folder == "" {
			ask.folder = "?" // Not the proposed one.
		}
	}
	if d.asked = ask; ask != d.answered && !d.looking {
		d.looking = true
		ctx, lib, store, out := d.ctx, d.lib, d.store, d.looks
		d.jobs.Go(func() { out <- lookAt(ctx, lib, store, ask) })
	}
	d.show(c)
	return !reflect.DeepEqual(before, d.form)
}

// nameEarly has the name proposed also while a version is still being lined up: that has nothing to
// do with the name, and an empty field would look as if something were missing.
func (d *buildDesk) nameEarly(c buildChoice) {
	select {
	case a := <-d.names:
		if d.naming = false; reflect.DeepEqual(a.job, d.nameJob) && d.plan == nil {
			if d.nameErr = a.err; a.err == nil {
				d.propose(a.name)
			}
		}
	default:
	}
	job := c.naming
	for _, tracks := range []*[]merge.Track{&job.Sound, &job.Commentary, &job.Subtitles} {
		*tracks = slices.Clone(*tracks)
		for i := range *tracks {
			(*tracks)[i].Sync = timeline.TimeMap{} // The name does not go by it.
		}
	}
	if d.naming || reflect.DeepEqual(job, d.nameJob) {
		return
	}
	d.naming, d.nameJob, d.nameErr = true, job, nil
	ctx, id, out := d.ctx, d.form.id, d.names
	d.jobs.Go(func() {
		name, err := merge.Name(ctx, job)
		out <- planAnswer{form: id, job: job, name: name, err: err}
	})
}

// propose takes in the proposed name. The person's own stays.
func (d *buildDesk) propose(name string) {
	d.proposal, d.nameErr = name, nil
	if !d.nameEdited && d.form.name != name {
		d.form.name = name
		d.form.named++
	}
}

// show sets what the form says.
func (d *buildDesk) show(c buildChoice) {
	f, was := &d.form, d.form.parts
	f.parts, f.warnings, f.problem, f.state = c.parts, nil, "", c.wait
	f.size, f.free, f.space = "", "", nil
	f.noSound, f.playing, f.noSubtitles = c.noSound, c.playingName, c.noSubtitles
	for i := range f.parts {
		n := slices.Index(d.keys, f.parts[i].id)
		if n < 0 {
			n = len(d.keys)
			d.keys = append(d.keys, f.parts[i].id)
		}
		f.parts[i].key = keyLeaveOut + n
		// So that nothing flickers while it is planned anew.
		for _, p := range was {
			if p.id == f.parts[i].id {
				f.parts[i].format, f.parts[i].group = p.format, p.group
			}
		}
	}
	blocked := slices.ContainsFunc(c.parts, func(p buildPart) bool { return p.no != "" })
	switch {
	case c.wait != "":
	case d.planErr != nil:
		f.problem = sentence(d.planErr)
	case d.plan == nil:
		f.state = readingFiles
	default:
		f.warnings = d.plan.Warnings
		at := 0 // The tracks of the plan are those parts that are in the job, in the same order.
		for i := range f.parts {
			p := &f.parts[i]
			if p.out || p.no != "" || p.note != "" || at >= len(d.plan.Tracks) {
				continue
			}
			t := d.plan.Tracks[at]
			p.format, p.group, p.no = t.Format, t.Group, t.Refused
			blocked = blocked || p.no != ""
			at++
		}
		f.size = firstUpper(aboutText(spaceText(d.plan.Size)))
	}
	name := strings.TrimSpace(f.name)
	f.nameNo, f.nameHint = "", "The name is proposed as soon as the files are read."
	if d.nameErr != nil {
		f.nameHint = "There is no proposal for the name. Type one."
	}
	f.proposed = d.proposal == "" || name == d.proposal
	if d.proposal != "" || d.nameEdited {
		if err := merge.CheckName(name); err != nil {
			f.nameNo = sentence(err)
		}
	}
	a := d.places
	known := d.answered == d.asked
	f.folderNo, f.folderNote, f.stagingNo = a.folderNo, a.folderNote, a.stagingNo
	if a.taken && a.name == name && f.nameNo == "" {
		f.nameNo = "There is already a file with this name in the folder."
	}
	if a.knowStaging && a.knowFree {
		f.free = fmt.Sprintf("Free: %s where it is built, %s where it goes", spaceText(a.stagingFree), spaceText(a.folderFree))
	}
	if d.plan != nil {
		if a.knowStaging && a.stagingFree < d.plan.Size {
			f.space = append(f.space, "There may not be enough room in the staging folder, where the file is built.")
		}
		if a.knowFree && a.folderFree < d.plan.Size {
			f.space = append(f.space, "There may not be enough room in the folder where it goes.")
		}
	}
	if blocked && f.state == "" && f.problem == "" {
		f.problem = "What is red cannot be used. Leave it out to go on."
	}
	f.ready = known && d.plan != nil && !blocked && f.noSound == "" && f.state == "" && f.problem == "" && f.nameNo == "" && f.folderNo == "" && f.stagingNo == ""
}

// editName takes a name from the field. The form is not ready until update has looked at it:
// it would take an Enter that build then drops.
func (d *buildDesk) editName(s string) {
	if s != d.form.name {
		d.form.name, d.nameEdited, d.form.ready = s, true, false
	}
}

// proposed has the proposed name again.
func (d *buildDesk) proposed() {
	if d.proposal != "" {
		d.nameEdited, d.form.name = false, d.proposal
		d.form.named++
	}
}

func (d *buildDesk) editFolder(s string) {
	if s = strings.Trim(strings.TrimSpace(s), `"'`); s != d.form.folder {
		d.form.folder, d.folderEdited, d.form.ready = s, true, false
	}
}

// giveFolder is what the person chose in the system's chooser.
func (d *buildDesk) giveFolder(path string, staging bool) {
	if staging {
		d.staging = path
		d.serial++
		return
	}
	d.form.folder, d.folderEdited = path, true
	d.form.foldered++
}

// leaveOut is a click on the button of a part, which it has the key of.
func (d *buildDesk) leaveOut(key int) {
	if n := key - keyLeaveOut; n >= 0 && n < len(d.keys) && d.keys[n].trackID != noTrack {
		d.out[d.keys[n]] = !d.out[d.keys[n]]
	}
}

// aboutBuild is what the page shows of a build, besides what building.Build has.
type aboutBuild struct {
	parts   []buildPart
	seconds float64
}

func aboutOf(b building.Build) *aboutBuild {
	if a, ok := b.About.(*aboutBuild); ok {
		return a
	}
	return &aboutBuild{}
}

// build has the file built, and returns the number of the build. It is 0 if the form is not done with.
func (d *buildDesk) build(c buildChoice) int {
	if !d.form.ready || !reflect.DeepEqual(c.job, d.job) || c.wait != "" {
		return 0
	}
	id, err := d.queue.Add(building.Job{Title: d.form.title, Plan: d.plan, Staging: d.places.staging, Folder: d.places.folder,
		Proposed: !d.folderEdited, Name: strings.TrimSpace(d.form.name), Kept: c.kept,
		About: &aboutBuild{slices.Clone(d.form.parts), c.seconds}})
	if err != nil {
		d.planErr = err // Until something changes.
		return 0
	}
	d.close()
	return id
}

// original is a version that the final file of its title was not needed for before.
type original struct {
	titles.File
	id     int // The same for this path as long as the program runs.
	marked bool
	main   bool
}

// buildRow is a build in the list.
type buildRow struct {
	building.Build
	originals []original // Once it is done,
	all       int        // the number of exactly those that are not marked, as listed,
	listed    bool       // if the new file is in one of the person's folders,
	radarr    radarr.Answer
}

// buildList is the sign about the builds and the page that it opens.
type buildList struct {
	open     bool
	at       int  // The build that is shown, by its number.
	stopping bool // Whether to stop it is being asked.
	compared bool // The page is over a comparison,
	titles   bool // from which there is a way to the titles.
	sign     buildSign
	rows     []buildRow
	note     string // What became of the last click.
	undone   string // What Ctrl+Z or Ctrl+Y did a moment ago.
	busy     bool   // Files are being marked.
}

// row is the build that is shown, or nil.
func (l *buildList) row() *buildRow {
	for i := range l.rows {
		if l.rows[i].ID == l.at {
			return &l.rows[i]
		}
	}
	return nil
}

// shownFirst is the build that the page opens with: the one that is worked on, or the last one.
func shownFirst(builds []building.Build) int {
	for _, b := range builds {
		if !b.State.Ended() {
			return b.ID
		}
	}
	if len(builds) == 0 {
		return 0
	}
	return builds[len(builds)-1].ID
}

// The words about a build on its page.
func buildHeading(s building.State) string {
	switch s {
	case building.Waiting:
		return "Waiting to be built"
	case building.Done:
		return "Built and checked"
	case building.Failed:
		return "Not built"
	case building.Cancelled:
		return "Cancelled"
	}
	return "Building the final file"
}

func buildPhase(s building.State) string {
	switch s {
	case building.Building:
		return "Copying the parts"
	case building.Checking:
		return "Checking against the originals"
	case building.Placing:
		return "Moving to its folder"
	}
	return ""
}

// leftText is how long a build still takes. There is no number until it means something.
func leftText(done float64, left time.Duration) string {
	switch {
	case done >= .98:
		return "Almost done"
	case left <= 0:
		return "Working out the time left"
	case left >= 2*time.Hour:
		return fmt.Sprintf("About %d h %d min left", int(left.Hours()), int(left.Minutes())%60)
	case left > 90*time.Second:
		return fmt.Sprintf("About %d min left", int(math.Ceil(left.Minutes())))
	}
	return fmt.Sprintf("About %d s left", int(left.Seconds()))
}

func baseName(path string) string { return filepath.Base(cleanup.Original(path)) }

// buildSign is the two lines about the builds.
type buildSign struct {
	text    string // How it goes, "" for no builds.
	title   string // Of which title.
	percent int    // -1 if nothing runs.
	bad     bool
	clean   bool // It is built, and there are other versions to clean up.
}

func stateText(b building.Build) string {
	switch b.State {
	case building.Waiting:
		return "Waiting"
	case building.Building:
		return fmt.Sprintf("Building %d%%", b.Percent)
	case building.Checking:
		return fmt.Sprintf("Checking %d%%", b.Percent)
	case building.Placing:
		return fmt.Sprintf("Moving to its folder %d%%", b.Percent)
	case building.Done:
		return "Built"
	case building.Failed:
		return "Not built"
	}
	return "Cancelled"
}

// signOf needs the titles to tell whether there is something to clean up.
func signOf(builds []building.Build, view *titles.View) buildSign {
	var now *building.Build
	waiting := 0
	for i := range builds {
		if b := &builds[i]; b.State.Ended() {
			continue
		} else if now == nil {
			now = b
		} else {
			waiting++
		}
	}
	switch {
	case len(builds) == 0:
		return buildSign{percent: -1}
	case now == nil:
		last := builds[len(builds)-1]
		s := buildSign{text: stateText(last), title: last.Title, percent: -1, bad: last.State == building.Failed}
		if last.State == building.Done {
			if _, s.clean = view.Of(last.Path()); s.clean {
				s.text = "Built. Click to clean up"
			}
		}
		return s
	}
	word := stateText(*now)
	if now.State == building.Placing { // The panel is narrow.
		word = fmt.Sprintf("Moving %d%%", now.Percent)
	}
	s := buildSign{text: word, title: now.Title, percent: now.Percent}
	if waiting > 0 {
		s.text += fmt.Sprintf(" (%d more waiting)", waiting)
	}
	return s
}

// buildEnded says what became of a build.
func buildEnded(b building.Build) string {
	switch b.State {
	case building.Done:
		return "Built and checked: " + b.Name + ". " + whatNow(b)
	case building.Failed:
		return "Not built: " + b.Title + ". " + strings.TrimSuffix(b.Why, ".") + ". What you chose is still there."
	}
	return "Cancelled: " + b.Title + ". What you chose is still there."
}

func whatNow(b building.Build) string {
	if b.Changed {
		return "What you changed about its versions meanwhile is still kept."
	}
	return "Click \"Built\" at the bottom to mark the other versions for deletion."
}

// countOriginals is how many of them are marked or not, and their size.
func countOriginals(list []original, marked bool) (n int, size int64) {
	for _, f := range list {
		if f.marked == marked {
			n++
			size += f.Size
		}
	}
	return n, size
}

// allOf names exactly the files that a click on Mark all others is about, for original.id's
// numbers: if one more comes, or one changes, that is another button.
func allOf(b building.Build, list []original) string {
	s := fmt.Sprint("all of ", b.ID)
	for _, f := range list {
		if !f.marked {
			s += fmt.Sprintf("\n%s\n%d %d", f.Path, f.Size, f.Time)
		}
	}
	return s
}

// toMark is a version to be marked in favor of a final file.
type toMark struct {
	titles.File
	final string
	group int // The click, if that was for all.
}

// markRun is the versions that clicks in the list of builds want marked. They are marked one
// after another, so that one that cannot be is no matter for the others.
type markRun struct {
	rest []toMark
	at   string   // The one that is being marked now, "" for none.
	not  []string // Why some could not be.
}

func (m *markRun) busy() bool { return m.at != "" || len(m.rest) > 0 }

// add takes a click. A second one for the same files changes nothing.
func (m *markRun) add(files ...toMark) {
	if !m.busy() {
		m.not = nil
	}
	for _, f := range files {
		if f.Path != m.at && !slices.ContainsFunc(m.rest, func(r toMark) bool { return r.Path == f.Path }) {
			m.rest = append(m.rest, f)
		}
	}
}

func (m *markRun) ended(path string, err error) {
	m.at = ""
	if err != nil {
		m.not = append(m.not, "Not marked: "+filepath.Base(path)+". "+sentence(err))
	}
}

// next is the one to mark now. is says how the list has a file: one that has its mark since
// the click is passed over.
func (m *markRun) next(is func(path string) bool) (f toMark, ok bool) {
	for m.at == "" && len(m.rest) > 0 {
		f, m.rest = m.rest[0], m.rest[1:]
		if !is(f.Path) && is(f.Path+cleanup.Suffix) {
			continue
		}
		m.at = f.Path
		return f, true
	}
	return toMark{}, false
}

// originalsOf is the versions to mark now that a build is done. The new file itself is not
// among them, also where the list has its folder under a second path. It asks the disk.
func originalsOf(lib *titles.Library, b building.Build, id func(path string) int) (out []original, listed bool) {
	versions, marked, listed := lib.Beside(b.Path())
	final, err := os.Stat(b.Path())
	add := func(files []titles.File, isMarked bool) {
		paths := make([]string, len(files))
		for i, f := range files {
			paths[i] = f.Path
		}
		places := lib.Places(paths)
		for i, f := range files {
			if s, e := os.Stat(f.Path); err == nil && e == nil && os.SameFile(s, final) {
				continue
			}
			out = append(out, original{f, id(f.Path), isMarked, places[i].Main})
		}
	}
	add(versions, false)
	add(marked, true)
	slices.SortStableFunc(out, func(a, b original) int { return cmp.Compare(versionNumber(a.Path), versionNumber(b.Path)) })
	return out, listed
}

// release forgets what was kept of version i, which the final file has now.
func (b *soundBoard) release(i int) {
	b.kept = slices.DeleteFunc(b.kept, func(id trackID) bool { return id.release == i })
	b.unsettled = slices.DeleteFunc(b.unsettled, func(id trackID) bool { return id.release == i })
	if b.first.release == i {
		b.first = noTrack
	}
}
