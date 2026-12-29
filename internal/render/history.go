// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cleanup"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/titles"
)

// Undo and redo (issue 205): one history for the running program, in memory only. A step has
// what was there before and after for exactly the things that it changed. Taking it back
// first looks whether those are still as the step left them, here and in the list of titles, so
// that nothing newer is overwritten, and then makes the change as the person would: a mark goes through
// titles.Library with all its rules. A step that cannot be taken back is dropped with the reason,
// so it is not in the way of those before it.

// Keys, as input_queue.h passes them.
const (
	keyTakeBack = 1404 // Ctrl+Z, UNDO there,
	keyDoAgain  = 1405 // Ctrl+Y or Ctrl+Shift+Z, REDO.
)

const mostSteps = 100

var (
	errSince   = errors.New("It has changed since then")
	errNoFile  = errors.New("A file of it is not there any more")
	errMarked  = errors.New("The version is marked for deletion now")
	errNotOpen = errors.New("Not all of its versions are open here")
)

// factKind is a kind of what can be chosen.
type factKind int

const (
	factPicked     factKind = iota
	factSound               // A sound track is kept,
	factFirstSound          // and is the default.
	factSubtitle
	factFirstSubtitle
	factCommentary // The person said that a sound track is a commentary, or with no that it is none.
)

// fact is one thing that is chosen. The path is that of the version without a mark for deletion, so
// marking changes no fact.
type fact struct {
	kind factKind
	path string
	file string // The separate file of a subtitle track.
	n    int
	no   bool
}

// slot is what a fact fills: a new one there takes the place of the old one, or of several where
// none of them counts (titles.Unsettled).
func (f fact) slot() fact {
	switch f.kind {
	case factPicked, factFirstSound, factFirstSubtitle:
		return fact{kind: f.kind}
	}
	f.no = false
	return f
}

// factsOf is what is kept of the versions at paths. The tracks are in their order in keeps.
func factsOf(paths []string, keeps []titles.Keep) (facts []fact) {
	for i, k := range keeps {
		p := cleanup.Original(paths[i])
		if k.Picture {
			facts = append(facts, fact{kind: factPicked, path: p})
		}
		for _, s := range k.Sounds {
			f := fact{kind: factSound, path: p, n: s.Index}
			if facts = append(facts, f); s.Default {
				f.kind = factFirstSound
				facts = append(facts, f)
			}
		}
		for _, s := range k.Subtitles {
			f := fact{kind: factSubtitle, path: p, file: s.File, n: s.Index}
			if facts = append(facts, f); s.Default {
				f.kind = factFirstSubtitle
				facts = append(facts, f)
			}
		}
		for n, is := range k.Commentary {
			facts = append(facts, fact{kind: factCommentary, path: p, n: n, no: !is})
		}
	}
	return facts
}

// keepsOf is the other way round. The nudges are those in was, which is what is kept of the paths
// now, or else those in nudges.
func keepsOf(facts []fact, paths []string, was []titles.Keep, nudges map[fact]int) []titles.Keep {
	out := make([]titles.Keep, len(paths))
	several := func(kind factKind) bool {
		n := 0
		for _, f := range facts {
			if f.kind == kind {
				n++
			}
		}
		return n > 1
	}
	has := func(f fact, kind factKind) bool { f.kind = kind; return slices.Contains(facts, f) }
	for i, p := range paths {
		k := &out[i]
		for _, f := range facts {
			if f.path != cleanup.Original(p) {
				continue
			}
			switch f.kind {
			case factPicked:
				k.Picture = true
			case factSound:
				s := titles.Sound{Index: f.n, Nudge: nudges[f], Default: has(f, factFirstSound)}
				if at := slices.IndexFunc(was[i].Sounds, func(o titles.Sound) bool { return o.Index == f.n }); at >= 0 {
					s.Nudge = was[i].Sounds[at].Nudge
				}
				k.Sounds = append(k.Sounds, s)
			case factSubtitle:
				s := titles.Subtitle{Index: f.n, File: f.file, Nudge: nudges[f], Default: has(f, factFirstSubtitle)}
				if at := slices.IndexFunc(was[i].Subtitles, func(o titles.Subtitle) bool { return o.Index == f.n && o.File == f.file }); at >= 0 {
					s.Nudge = was[i].Subtitles[at].Nudge
				}
				k.Subtitles = append(k.Subtitles, s)
			case factCommentary:
				if k.Commentary == nil {
					k.Commentary = map[int]bool{}
				}
				k.Commentary[f.n] = !f.no
			}
		}
		k.Unsettled = titles.Unsettled{Picture: k.Picture && several(factPicked), Sound: several(factFirstSound), Subtitle: several(factFirstSubtitle)}
	}
	return out
}

// choice is what a step changed of what is kept: all that was in the slots it touched, before and after.
type choice struct {
	slots   []fact
	was, is []fact
	nudges  map[fact]int // Of the kept tracks among them,
	at      map[fact]int // and where they were in the list of kept ones.
}

func among(facts, slots []fact) (out []fact) {
	for _, f := range facts {
		if slices.Contains(slots, f.slot()) {
			out = append(out, f)
		}
	}
	return out
}

func without(facts, slots []fact) []fact {
	return slices.DeleteFunc(slices.Clone(facts), func(f fact) bool { return slices.Contains(slots, f.slot()) })
}

func sameFacts(a, b []fact) bool {
	return len(a) == len(b) && !slices.ContainsFunc(a, func(f fact) bool { return !slices.Contains(b, f) })
}

func changeOf(was, is []fact) (c choice) {
	for _, l := range [2][2][]fact{{was, is}, {is, was}} {
		for _, f := range l[0] {
			if s := f.slot(); !slices.Contains(l[1], f) && !slices.Contains(c.slots, s) {
				c.slots = append(c.slots, s)
			}
		}
	}
	c.was, c.is = among(was, c.slots), among(is, c.slots)
	return c
}

// ends is what is there now if the step can be taken back (or done again), and what is there then.
func (c choice) ends(back bool) (from, to []fact) {
	if back {
		return c.is, c.was
	}
	return c.was, c.is
}

// markChange is a file before and after it was marked, or the mark was taken away.
type markChange struct {
	was, is titles.File
	final   string // The final file that has to be there for the mark, if it came from the list of builds.
}

func (m markChange) ends(back bool) (from, to titles.File) {
	if back {
		return m.is, m.was
	}
	return m.was, m.is
}

// deed is what the person did with one key or click.
type deed struct {
	title string   // Of which title, for the line in the list.
	of    []string // The versions of that title, as facts have them.
	text  string   // What was done, as a sentence without its full stop.

	choice
	marks []markChange
	group int // The click that all these marks are from, 0 if it was for one only.
	// The versions on the left and right. Beside a mark they only follow it: they are put back if they
	// are as it left them, and left alone else.
	sides  *[2][2]string
	browse bool // They were gone through with Up and Down, and the next one belongs to this step too.
	done   *doneChange
}

type doneChange struct {
	key string
	is  bool
}

// about reports whether a file has anything to do with what the step changed.
func (st *deed) about(path string) bool {
	path = cleanup.Original(path)
	if st.sides != nil && (slices.Contains(st.sides[0][:], path) || slices.Contains(st.sides[1][:], path)) {
		return true
	}
	return st.keeps(path) || slices.ContainsFunc(st.marks, func(m markChange) bool { return cleanup.Original(m.was.Path) == path })
}

// keeps reports whether it changed what is kept of the file.
func (st *deed) keeps(path string) bool {
	path = cleanup.Original(path)
	return slices.ContainsFunc(slices.Concat(st.was, st.is), func(f fact) bool { return f.path == path })
}

// open reports whether all versions are open that it chose, or marked, or put on a side.
func (st *deed) open(paths []string) bool {
	open := originals(paths)
	gone := func(p string) bool { return !slices.Contains(open, p) }
	return !slices.ContainsFunc(slices.Concat(st.was, st.is), func(f fact) bool { return gone(f.path) }) &&
		!slices.ContainsFunc(st.marks, func(m markChange) bool { return gone(cleanup.Original(m.was.Path)) }) &&
		(st.sides == nil || !slices.ContainsFunc(slices.Concat(st.sides[0][:], st.sides[1][:]), gone))
}

// history is the steps that can be taken back, the newest last, and those that were, the last one last. It
// belongs to the loop of the window.
type history struct {
	done, undone []*deed

	wanted []wish // The keys that wait.
	busy   *travel
	ended  chan *travel
	since  int    // Counts the new steps.
	line   string // What was said of the last one that went back. After a new one that is not true any more.
}

// wish is a key for undo or redo.
type wish struct {
	back  bool
	final string // It was pressed on the page of this final file, so it is about the marks made there. "" for elsewhere.
}

// find is the step that a wish is about, nil if there is none.
func (h *history) find(w wish, open []string) *deed {
	if w.final == "" {
		return h.next(w.back, open)
	}
	from := h.undone
	if w.back {
		from = h.done
	}
	for _, st := range slices.Backward(from) {
		if len(st.marks) > 0 && st.marks[0].final == w.final {
			return st
		}
	}
	return nil
}

func newHistory() *history { return &history{ended: make(chan *travel, 1)} }

// add notes a step, after which nothing can be done again. It returns the one that has it now: marks that are from one
// click and versions gone through come together.
func (h *history) add(st *deed) *deed {
	h.undone = nil
	h.since++
	if n := len(h.done); st.group != 0 && n > 0 && h.done[n-1].group == st.group {
		last := h.done[n-1]
		last.marks = append(last.marks, st.marks...)
		last.text = fmt.Sprintf("Marked %d versions for deletion", len(last.marks))
		return last
	} else if st.browse && n > 0 && h.done[n-1].browse {
		last := h.done[n-1]
		if last.sides[1] == st.sides[0] {
			last.sides[1], last.text = st.sides[1], st.text
			if last.sides[0] == last.sides[1] {
				h.done = h.done[:n-1]
			}
			return last
		}
	}
	h.done = append(h.done, st)
	if n := len(h.done) - mostSteps; n > 0 {
		h.done = slices.Clone(h.done[n:])
	}
	return st
}

func (h *history) drop(gone func(*deed) bool) {
	if h.busy != nil && gone(h.busy.deed) {
		h.busy.gone = true
	}
	h.done, h.undone = slices.DeleteFunc(h.done, gone), slices.DeleteFunc(h.undone, gone)
}

// forget drops the steps about a file, which was moved or deleted.
func (h *history) forget(path string) {
	h.drop(func(st *deed) bool { return st.about(path) })
}

// built drops those about what was kept of files, which is in the final file now.
func (h *history) built(paths []string) {
	h.drop(func(st *deed) bool { return slices.ContainsFunc(paths, st.keeps) })
}

// closed drops what cannot be taken back once the comparison has ended: the sides, and the choices about files
// that the list of titles does not have, as nothing keeps those.
func (h *history) closed(listed func(path string) bool) {
	h.drop(func(st *deed) bool {
		st.browse = false
		if st.sides != nil && len(st.marks) == 0 {
			return true
		}
		st.sides = nil
		return slices.ContainsFunc(slices.Concat(st.was, st.is), func(f fact) bool { return !listed(f.path) })
	})
}

// next is the step that is taken back next, or done again: of the title with these versions open, or of any
// title with none. It is nil if there is none.
func (h *history) next(back bool, open []string) *deed {
	from := h.undone
	if back {
		from = h.done
	}
	for _, st := range slices.Backward(from) {
		if len(open) == 0 || slices.ContainsFunc(open, func(p string) bool { return slices.Contains(st.of, cleanup.Original(p)) }) {
			return st
		}
	}
	return nil
}

// offers is what the buttons say, for the open title or for all: "" for one that has nothing to do.
type offers struct{ back, again string }

func (h *history) offers(open []string) (o offers) {
	for i, s := range []*string{&o.back, &o.again} {
		if st := h.next(i == 0, open); st != nil {
			*s = st.named(len(open) == 0)
		}
	}
	return o
}

// named is what was done, with the title if that is not in sight.
func (st *deed) named(title bool) string {
	s := lowerFirst(st.text)
	if title && st.title != "" {
		s += ", in " + st.title
	}
	return s
}

func (o offers) buttons() (back, again barButton, backHelp, againHelp string) {
	back = barButton{label: "Undo", name: "Undo", glyph: glyphUndo, short: true, shortcut: "Ctrl+Z", key: keyTakeBack, dead: o.back == ""}
	again = barButton{label: "Redo", name: "Redo", glyph: glyphRedo, short: true, shortcut: "Ctrl+Y", key: keyDoAgain, dead: o.again == ""}
	backHelp, againHelp = "Nothing to undo. Picks, kept tracks, marks for deletion, sides and Done can be undone.", "Nothing to redo."
	if o.back != "" {
		backHelp = "Takes back: " + o.back + "."
	}
	if o.again != "" {
		againHelp = "Does again: " + o.again + ". Ctrl+Shift+Z does it too."
	}
	return
}

func lowerFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToLower(s[:1]) + s[1:]
}

// travel is one step on its way back, or forward again.
type travel struct {
	*deed
	back  bool
	since int
	at    time.Time     // When it began.
	after *deed         // The newest step then, nil if there was none.
	gone  bool          // It was forgotten meanwhile, as its file was moved for instance.
	now   []titles.File // The files of its marks, as they are now.
	err   error
}

func (h *history) begin(st *deed, back bool) *travel {
	for _, s := range h.done {
		s.browse = false
	}
	h.busy = &travel{deed: st, back: back, since: h.since, at: time.Now()}
	if n := len(h.done); n > 0 {
		h.busy.after = h.done[n-1]
	}
	return h.busy
}

// patience is for how long keys wait for a file that gets another name. A share that does not answer must not
// leave the window deaf.
const patience = time.Second

// holds reports whether keys are to wait, as they may mean what is on its way out.
func (h *history) holds() bool { return h.busy != nil && time.Since(h.busy.at) < patience }

// pending reports whether a step is on its way, or keys for one wait.
func (h *history) pending() bool { return h.busy != nil || len(h.wanted) > 0 }

// finish notes how it ended. A step that failed is gone.
func (h *history) finish(t *travel) {
	h.busy = nil
	is := func(st *deed) bool { return st == t.deed }
	h.drop(is)
	if t.err != nil || t.gone {
		return
	}
	for i := range t.now {
		m := &t.marks[i]
		if t.back {
			m.was = t.now[i]
		} else {
			m.is = t.now[i]
		}
	}
	switch {
	case !t.back: // What was done meanwhile is newer.
		h.done = slices.Insert(h.done, slices.Index(h.done, t.after)+1, t.deed)
	case t.since == h.since: // Else something new was done meanwhile.
		h.undone = append(h.undone, t.deed)
	}
}

// said is the line about it.
func (t *travel) said(title bool) string {
	word := [2]string{"Done again", "Not done again"}
	if t.back {
		word = [2]string{"Undone", "Not undone"}
	}
	if t.err != nil {
		return word[1] + ": " + t.named(title) + ". " + sentence(t.err)
	}
	return word[0] + ": " + t.named(title) + "."
}

// run makes the change in the list of titles and on the disk, for which it waits. If something is in
// the way it changes nothing. live is that the versions are open: what the list does not have of them is then
// for the caller to look after.
func (t *travel) run(lib *titles.Library, live bool) {
	if lib != nil {
		t.now, t.err = t.travel(lib, live)
	}
}

func (t *travel) travel(lib *titles.Library, live bool) (now []titles.File, err error) {
	if d := t.done; d != nil {
		if !lib.SetDone(d.key, d.is == t.back, d.is != t.back) {
			return nil, errSince
		}
		return nil, nil
	}
	putBack := func() {}
	if len(t.slots) > 0 {
		if putBack, err = t.choose(lib, live); err != nil {
			return nil, err
		}
	}
	for _, m := range t.marks {
		from, to := m.ends(t.back)
		_, gone := os.Lstat(from.Path)
		if _, e := os.Lstat(to.Path); errors.Is(gone, fs.ErrNotExist) && e == nil {
			err = errSince
		}
		f := titles.File{}
		if err == nil {
			if on := cleanup.IsMarked(to.Path); on && m.final != "" {
				f, err = markBeside(lib, toMark{File: from, final: m.final})
			} else {
				f, err = changeMark(lib, from, on)
			}
		}
		if err != nil {
			for j, f := range now {
				before, _ := t.marks[j].ends(t.back)
				if _, e := changeMark(lib, f, cleanup.IsMarked(before.Path)); e != nil {
					err = fmt.Errorf("%w. A mark could not be put back either: %w", err, e)
				}
			}
			putBack()
			return nil, err
		}
		now = append(now, f)
	}
	return now, nil
}

// choose changes what is kept, as far as the list has the files. putBack undoes that.
func (t *travel) choose(lib *titles.Library, live bool) (putBack func(), err error) {
	from, to := t.ends(t.back)
	var paths []string // All versions of the titles, under their names now.
	view := lib.View()
	for _, f := range slices.Concat(from, to) {
		for _, p := range []string{f.path, f.path + cleanup.Suffix} {
			if title, ok := view.Of(p); ok {
				for _, v := range title.Files() {
					if !slices.Contains(paths, v.Path) {
						paths = append(paths, v.Path)
					}
				}
			}
			if !slices.Contains(paths, p) {
				paths = append(paths, p)
			}
		}
	}
	places := lib.Places(paths)
	paths = nil
	for _, p := range places {
		if p.File.Path != "" {
			paths = append(paths, p.File.Path)
		}
	}
	at := func(path string) int {
		return slices.IndexFunc(paths, func(p string) bool { return cleanup.Original(p) == path })
	}
	listed := func(facts []fact) []fact {
		return slices.DeleteFunc(slices.Clone(facts), func(f fact) bool { return at(f.path) < 0 })
	}
	if !live && len(listed(slices.Concat(from, to))) < len(from)+len(to) {
		return nil, errNoFile
	}
	for _, f := range to {
		if slices.Contains(from, f) {
			continue
		}
		path := f.path
		if i := at(f.path); i >= 0 {
			path = paths[i]
		} else if _, err := os.Lstat(path); err != nil {
			path += cleanup.Suffix
		}
		for _, p := range []string{path, f.file} {
			if p == "" {
				continue
			}
			if _, err := os.Stat(p); err != nil {
				return nil, errNoFile
			}
		}
		if f.kind != factCommentary && cleanup.IsMarked(path) && !slices.ContainsFunc(t.marks, func(m markChange) bool { return cleanup.Original(m.was.Path) == f.path }) {
			return nil, errMarked
		}
	}
	keeps := lib.Kept(paths)
	facts := factsOf(paths, keeps)
	if !sameFacts(among(facts, t.slots), listed(from)) {
		return nil, errSince
	}
	set := func(keeps []titles.Keep) {
		files := map[string]titles.Keep{}
		for i, p := range paths {
			files[p] = keeps[i]
		}
		lib.SetKept(files)
	}
	set(keepsOf(append(without(facts, t.slots), listed(to)...), paths, keeps, t.nudges))
	return func() { set(keeps) }, nil
}

// adopt changes what is picked and kept of the open versions. It reports false, and changes
// nothing, if that is not as the step left it.
func (c choice) adopt(back bool, paths []string, picked *int, unsettled *[]int, board, subs *soundBoard) bool {
	from, to := c.ends(back)
	release := func(f fact) int {
		return slices.IndexFunc(paths, func(p string) bool { return cleanup.Original(p) == f.path })
	}
	if !c.fits(back, paths, *picked, *unsettled, board, subs) || slices.ContainsFunc(to, func(f fact) bool { return release(f) < 0 }) {
		return false
	}
	touched := func(kind factKind) bool { return slices.Contains(c.slots, fact{kind: kind}) }
	if touched(factPicked) {
		*picked, *unsettled = -1, nil
		for _, f := range to {
			if f.kind == factPicked {
				*unsettled = append(*unsettled, release(f))
			}
		}
		if len(*unsettled) == 1 {
			*picked, *unsettled = (*unsettled)[0], nil
		}
	}
	for _, b := range []struct {
		*soundBoard
		kept, first factKind
	}{{board, factSound, factFirstSound}, {subs, factSubtitle, factFirstSubtitle}} {
		id := func(f fact) trackID {
			if f.file != "" {
				return b.separateID(release(f), f.file, f.n)
			}
			return trackID{release(f), f.n}
		}
		for _, f := range from {
			if f.kind == b.kept && !slices.Contains(to, f) {
				b.soundBoard.kept = slices.DeleteFunc(b.soundBoard.kept, func(k trackID) bool { return k == id(f) })
			}
		}
		var add []fact
		for _, f := range to {
			if f.kind == b.kept && !slices.Contains(from, f) {
				add = append(add, f)
			}
		}
		slices.SortStableFunc(add, func(x, y fact) int { return c.at[x] - c.at[y] })
		for _, f := range add {
			t := id(f)
			b.soundBoard.kept = slices.Insert(b.soundBoard.kept, min(c.at[f], len(b.soundBoard.kept)), t)
			if _, ok := b.nudge[t]; !ok && c.nudges[f] != 0 {
				b.nudge[t] = c.nudges[f]
			}
		}
		if touched(b.first) {
			b.soundBoard.first, b.soundBoard.unsettled = noTrack, nil
			for _, f := range to {
				if f.kind == b.first {
					b.soundBoard.unsettled = append(b.soundBoard.unsettled, id(f))
				}
			}
			if u := b.soundBoard.unsettled; len(u) == 1 {
				b.soundBoard.first, b.soundBoard.unsettled = u[0], nil
			}
		}
	}
	for _, s := range c.slots {
		if s.kind == factCommentary {
			delete(board.said, trackID{release(s), s.n})
		}
	}
	for _, f := range to {
		if f.kind == factCommentary {
			board.said[trackID{release(f), f.n}] = !f.no
		}
	}
	board.sort()
	return true
}

// fits reports whether what is picked and kept of the open versions is as the step left it.
func (c choice) fits(back bool, paths []string, picked int, unsettled []int, board, subs *soundBoard) bool {
	from, _ := c.ends(back)
	return sameFacts(among(openFacts(paths, picked, unsettled, board, subs), c.slots), from)
}

// openFacts is what is picked and kept of the open versions.
func openFacts(paths []string, picked int, unsettled []int, board, subs *soundBoard) []fact {
	keeps := make([]titles.Keep, len(paths))
	for i := range paths {
		keeps[i] = keepWith(i, picked, unsettled, board, subs)
	}
	return factsOf(paths, keeps)
}

// choiceBetween is the change from was to what is chosen now, with where the kept tracks were in the
// lists and by how much they were moved. order is trackOrder before the change.
func choiceBetween(was []fact, order map[fact]trackPlace, is []fact, after map[fact]trackPlace) choice {
	c := changeOf(was, is)
	c.nudges, c.at = map[fact]int{}, map[fact]int{}
	for _, l := range []map[fact]trackPlace{order, after} {
		for f, p := range l {
			if slices.Contains(c.slots, f) {
				c.at[f], c.nudges[f] = p.at, p.nudge
			}
		}
	}
	return c
}

type trackPlace struct{ at, nudge int }

// trackOrder is where each kept track is in the list of kept ones.
func trackOrder(paths []string, board, subs *soundBoard) map[fact]trackPlace {
	out := map[fact]trackPlace{}
	for i, id := range board.kept {
		out[fact{kind: factSound, path: cleanup.Original(paths[id.release]), n: id.n}] = trackPlace{i, board.nudge[id]}
	}
	for i, id := range subs.kept {
		s := subs.saved(id)
		out[fact{kind: factSubtitle, path: cleanup.Original(paths[id.release]), n: s.Index, file: s.File}] = trackPlace{i, subs.nudge[id]}
	}
	return out
}

// noteMark notes a mark that was set or taken away where the title is not open.
func (h *history) noteMark(lib *titles.Library, m markChange, group int) {
	st := &deed{group: group, text: markText(cmp.Or(m.was.Number, versionNumber(m.was.Path)), cleanup.IsMarked(m.is.Path)), marks: []markChange{m}, of: originals([]string{m.is.Path})}
	if t, ok := lib.View().Of(m.is.Path); ok {
		st.title, st.of = headingText(t.Name, t.Year), originals(versionPaths(&t))
	}
	h.add(st)
}

// The words for what was done.

func versionText(number int) string {
	if number == 0 {
		return "a version"
	}
	return fmt.Sprintf("version %d", number)
}

func markText(number int, on bool) string {
	if on {
		return "Marked " + versionText(number) + " for deletion"
	}
	return "Took the mark off " + versionText(number)
}

func doneText(on bool) string {
	if on {
		return "Marked as done"
	}
	return "Marked as not done"
}

// trackSteps are what can be done with a track.
type trackSteps int

const (
	trackKept trackSteps = iota
	trackLetGo
	trackDefault
	trackNoDefault
	trackCommentary
	trackNoCommentary
)

func trackText(do trackSteps, t soundTrack, subtitles bool, number int) string {
	what := "a sound track of " + versionText(number)
	if subtitles {
		what = "subtitles of " + versionText(number)
	}
	what += " (" + t.name + ")"
	return [...]string{"Kept " + what, "Let go of " + what, "Made " + what + " the default", "Took the default off " + what, "Marked " + what + " as commentary", "Marked " + what + " as no commentary"}[do]
}

// originals are the paths as steps have them.
func originals(paths []string) []string {
	out := make([]string, len(paths))
	for i, p := range paths {
		out[i] = cleanup.Original(p)
	}
	return out
}
