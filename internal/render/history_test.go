// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cleanup"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/titles"
)

// undoRun is a history over a real list of titles, in temporary folders.
type undoRun struct {
	*testing.T
	lib   *titles.Library
	h     *history
	dir   string
	state titles.Options
}

// Three versions of Amber Road, the largest first, and two of Cold River.
func newUndoRun(t *testing.T) *undoRun {
	t.Helper()
	r := &undoRun{T: t, h: newHistory(), dir: t.TempDir()}
	for n, size := range map[string]int{"Amber Road (1999) 1080p.mkv": 300, "Amber Road (1999) 720p.mkv": 200, "Amber Road (1999) 480p.mkv": 100, "Cold River (2001) 1080p.mkv": 320, "Cold River (2001) 720p.mkv": 220} {
		if err := os.WriteFile(filepath.Join(r.dir, n), []byte(strings.Repeat("x", size)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	state := t.TempDir()
	r.state = titles.Options{Config: state, Data: state, Cache: filepath.Join(state, "cache"),
		Probe: func(context.Context, string) (media.Source, error) { return media.Source{}, nil },
		Look:  func(_ context.Context, p string) (string, error) { return p, nil }}
	r.lib = titles.Open(r.state)
	t.Cleanup(r.lib.Close)
	r.lib.Start()
	if err := r.lib.Put("", titles.Folder{Path: r.dir, Kind: titles.Movies}); err != nil {
		t.Fatal(err)
	}
	r.until("the titles", func() bool {
		v := r.lib.View()
		return len(v.Titles) == 2 && len(v.Titles[0].Versions) == 3 && len(v.Titles[1].Versions) == 2 && !v.Folders[0].Looking
	})
	return r
}

func (r *undoRun) until(what string, cond func() bool) {
	r.Helper()
	for end := time.Now().Add(10 * time.Second); !cond(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			r.Fatalf("%s: %+v", what, r.lib.View())
		}
	}
}

// path is a version, "Amber 720p", with or without a mark for deletion.
func (r *undoRun) path(name string) string {
	title, size, _ := strings.Cut(name, " ")
	return filepath.Join(r.dir, map[string]string{"Amber": "Amber Road (1999) ", "Cold": "Cold River (2001) "}[title]+size+".mkv")
}

func (r *undoRun) file(name string) titles.File {
	r.Helper()
	for _, t := range r.lib.View().Titles {
		for _, f := range t.Files() {
			if cleanup.Original(f.Path) == r.path(name) {
				return f
			}
		}
	}
	r.Fatalf("%s is not in the list", name)
	return titles.File{}
}

func (r *undoRun) paths(title string) (out []string) {
	for _, t := range r.lib.View().Titles {
		if strings.HasPrefix(t.Name, title) {
			for _, f := range t.Files() {
				out = append(out, f.Path)
			}
		}
	}
	return out
}

// facts is what is kept of all.
func (r *undoRun) facts() []fact {
	p := append(r.paths("Amber"), r.paths("Cold")...)
	return factsOf(p, r.lib.Kept(p))
}

// keep saves something else for a version, which is a step.
func (r *undoRun) keep(text, name string, k titles.Keep) *deed {
	r.Helper()
	was, title := r.facts(), strings.Fields(name)[0]
	files := map[string]titles.Keep{}
	for i, k := range r.lib.Kept(r.paths(title)) {
		files[r.paths(title)[i]] = k
	}
	files[r.file(name).Path] = k
	r.lib.SetKept(files)
	st := &deed{title: title, text: text, of: originals(r.paths(title)), choice: changeOf(was, r.facts())}
	r.h.add(st)
	return st
}

func (r *undoRun) mark(name string, on bool) {
	r.Helper()
	was := r.file(name)
	now, err := changeMark(r.lib, was, on)
	if err != nil {
		r.Fatal(err)
	}
	r.h.noteMark(r.lib, markChange{was: was, is: now}, 0)
}

// travel takes the newest step back, or does it again, and returns the line about it.
func (r *undoRun) travel(back bool) string {
	r.Helper()
	st := r.h.next(back, nil)
	if st == nil {
		return ""
	}
	t := r.h.begin(st, back)
	t.run(r.lib, false)
	r.h.finish(t)
	return t.said(true)
}

func (r *undoRun) says(back bool, want string) {
	r.Helper()
	if got := r.travel(back); got != want {
		r.Errorf("said %q, want %q", got, want)
	}
}

func (r *undoRun) steps(done, undone int) {
	r.Helper()
	if len(r.h.done) != done || len(r.h.undone) != undone {
		r.Errorf("%d steps to undo and %d to redo, want %d and %d", len(r.h.done), len(r.h.undone), done, undone)
	}
}

func (r *undoRun) marked(name string, want bool) {
	r.Helper()
	_, plain := os.Lstat(r.path(name))
	_, mark := os.Lstat(r.path(name) + cleanup.Suffix)
	if (mark == nil) != want || (plain == nil) == want {
		r.Errorf("%s: with a mark %v, without %v; want marked %v", name, mark, plain, want)
	}
	if got := cleanup.IsMarked(r.file(name).Path); got != want {
		r.Errorf("%s: marked in the list is %v", name, got)
	}
}

// Every kind of choice goes back and comes again, exactly.
func TestUndoChoices(t *testing.T) {
	r := newUndoRun(t)
	states := [][]fact{r.facts()}
	for i, c := range []struct {
		name string
		keep titles.Keep
	}{
		{"Amber 720p", titles.Keep{Picture: true}},
		{"Amber 1080p", titles.Keep{Picture: true}}, // That one takes its place.
		{"Amber 480p", titles.Keep{Sounds: []titles.Sound{{Index: 1, Nudge: -40, Default: true}}}},
		{"Amber 480p", titles.Keep{Sounds: []titles.Sound{{Index: 1, Nudge: -40, Default: true}, {Index: 0}}}},
		{"Amber 720p", titles.Keep{Sounds: []titles.Sound{{Index: 0, Default: true}}}}, // The default goes over.
		{"Amber 720p", titles.Keep{Sounds: []titles.Sound{{Index: 0, Default: true}}, Commentary: map[int]bool{2: true}}},
		{"Amber 720p", titles.Keep{Sounds: []titles.Sound{{Index: 0, Default: true}}, Commentary: map[int]bool{2: false}}},
		{"Amber 480p", titles.Keep{Subtitles: []titles.Subtitle{{Index: 3, Default: true}}}},
		{"Amber 480p", titles.Keep{Subtitles: []titles.Subtitle{{Index: 3}}}},
		{"Amber 480p", titles.Keep{}},
		{"Cold 720p", titles.Keep{Picture: true}},
	} {
		if st := r.keep(fmt.Sprint("Step ", i), c.name, c.keep); len(st.slots) == 0 {
			t.Fatalf("step %d changed nothing", i)
		}
		states = append(states, r.facts())
	}
	n := len(states) - 1
	for i := n - 1; i >= 0; i-- {
		in := "Amber"
		if i == n-1 {
			in = "Cold"
		}
		r.says(true, fmt.Sprintf("Undone: step %d, in %s.", i, in))
		if !sameFacts(r.facts(), states[i]) {
			t.Fatalf("step %d taken back: %+v, want %+v", i, r.facts(), states[i])
		}
	}
	r.steps(0, n)
	r.says(true, "")
	for i := 1; i <= n; i++ {
		if got := r.travel(false); !strings.HasPrefix(got, "Done again: step ") || !sameFacts(r.facts(), states[i]) {
			t.Fatalf("step %d done again: %q, %+v, want %+v", i, got, r.facts(), states[i])
		}
	}
	r.steps(n, 0)
	// Something new, and there is nothing to do again.
	r.travel(true)
	r.keep("New", "Cold 1080p", titles.Keep{Picture: true})
	r.steps(n, 0)
	// A nudge since is no step, and stays through one about something else.
	r.keep("Kept", "Amber 1080p", titles.Keep{Picture: true, Sounds: []titles.Sound{{Index: 0}}})
	p := r.file("Amber 1080p").Path
	r.keep("Let go of the picture", "Amber 1080p", titles.Keep{Sounds: []titles.Sound{{Index: 0}}})
	r.lib.SetKept(map[string]titles.Keep{p: {Sounds: []titles.Sound{{Index: 0, Nudge: 15}}}})
	r.says(true, "Undone: let go of the picture, in Amber.")
	if k := r.lib.Kept([]string{p})[0]; !k.Picture || len(k.Sounds) != 1 || k.Sounds[0].Nudge != 15 {
		t.Errorf("%+v", k)
	}
}

// A mark is a renaming with all its rules, and a refusal changes nothing and is not in the way.
func TestUndoMarks(t *testing.T) {
	r := newUndoRun(t)
	r.mark("Amber 480p", true)
	r.mark("Amber 720p", true)
	if s := r.h.offers(nil); s.back != "marked version 2 for deletion, in Amber Road (1999)" || s.again != "" {
		t.Errorf("%+v", s)
	}
	r.says(true, "Undone: marked version 2 for deletion, in Amber Road (1999).")
	r.marked("Amber 720p", false)
	r.says(true, "Undone: marked version 3 for deletion, in Amber Road (1999).")
	r.marked("Amber 480p", false)
	r.says(false, "Done again: marked version 3 for deletion, in Amber Road (1999).")
	r.marked("Amber 480p", true)
	r.says(true, "Undone: marked version 3 for deletion, in Amber Road (1999).")
	r.steps(0, 2)

	// Another window has kept something of it since: it may not be marked.
	r.lib.SetKept(map[string]titles.Keep{r.path("Amber 480p"): {Picture: true}})
	r.says(false, "Not done again: marked version 3 for deletion, in Amber Road (1999). Its picture is kept for the final file. Take that back first, or build the file.")
	r.marked("Amber 480p", false)
	r.steps(0, 1)
	r.says(false, "Done again: marked version 2 for deletion, in Amber Road (1999).")
	r.marked("Amber 720p", true)
	r.says(true, "Undone: marked version 2 for deletion, in Amber Road (1999).")
	r.lib.SetKept(map[string]titles.Keep{r.path("Amber 480p"): {}})

	// The last version: the others were marked or deleted elsewhere.
	r.mark("Cold 720p", true)
	r.mark("Cold 720p", false)
	if _, err := r.lib.Mark(r.file("Cold 1080p")); err != nil {
		t.Fatal(err)
	}
	r.says(true, "Not undone: took the mark off version 2, in Cold River (2001). This is the last version left.")
	r.marked("Cold 720p", false)
	r.marked("Cold 1080p", true)
	// What is as it was before is not touched.
	r.says(true, "Not undone: marked version 2 for deletion, in Cold River (2001). It has changed since then.")
	r.marked("Cold 720p", false)
	r.steps(0, 0)

	// Deleted by another program, written to since, or a new file under the old name.
	r.mark("Amber 480p", true)
	if err := os.Remove(r.path("Amber 480p") + cleanup.Suffix); err != nil {
		t.Fatal(err)
	}
	if s := r.travel(true); !strings.HasPrefix(s, "Not undone: ") {
		t.Error(s)
	}
	r.mark("Amber 720p", true)
	marked := r.path("Amber 720p") + cleanup.Suffix
	if err := os.WriteFile(marked, []byte("other"), 0o600); err != nil {
		t.Fatal(err)
	}
	if s := r.travel(true); s != "Not undone: marked version 2 for deletion, in Amber Road (1999). The file has changed since it was listed." {
		t.Error(s)
	}
	if b, _ := os.ReadFile(marked); string(b) != "other" {
		t.Errorf("the file has %q", b)
	}
	r.steps(0, 0)
}

func TestUndoMarkBesideNewFile(t *testing.T) {
	r := newUndoRun(t)
	r.mark("Amber 720p", true)
	if err := os.WriteFile(r.path("Amber 720p"), []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	if s := r.travel(true); !strings.HasPrefix(s, "Not undone: ") {
		t.Error(s)
	}
	b, _ := os.ReadFile(r.path("Amber 720p"))
	if _, err := os.Lstat(r.path("Amber 720p") + cleanup.Suffix); string(b) != "new" || err != nil {
		t.Errorf("%q, %v", b, err)
	}
}

// One step can have many choices and marks (issue 206): they go back together or not at all.
func TestUndoGroup(t *testing.T) {
	r := newUndoRun(t)
	group := func() *deed {
		was := r.facts()
		r.lib.SetKept(map[string]titles.Keep{
			r.path("Amber 1080p"): {Picture: true}, r.path("Amber 720p"): {}, r.path("Amber 480p"): {},
			r.path("Cold 1080p"): {Picture: true, Sounds: []titles.Sound{{Index: 0, Default: true}}}, r.path("Cold 720p"): {}})
		st := &deed{text: "Picked the best"}
		for _, n := range []string{"Amber 720p", "Amber 480p", "Cold 720p"} {
			f := r.file(n)
			now, err := changeMark(r.lib, f, true)
			if err != nil {
				t.Fatal(err)
			}
			st.marks = append(st.marks, markChange{was: f, is: now})
		}
		st.choice = changeOf(was, r.facts())
		r.h.add(st)
		return st
	}
	group()
	after := r.facts()
	all := func(on bool) {
		t.Helper()
		for _, n := range []string{"Amber 720p", "Amber 480p", "Cold 720p"} {
			r.marked(n, on)
		}
	}
	all(true)
	r.says(true, "Undone: picked the best.")
	all(false)
	if f := r.facts(); len(f) != 0 {
		t.Errorf("%+v", f)
	}
	r.says(false, "Done again: picked the best.")
	all(true)
	if !sameFacts(r.facts(), after) {
		t.Errorf("%+v", r.facts())
	}
	// The last mark cannot be taken off, as its file has changed: the first ones are put back, and the choices.
	cold := r.path("Cold 720p") + cleanup.Suffix
	if err := os.WriteFile(cold, []byte("other"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.says(true, "Not undone: picked the best. The file has changed since it was listed.")
	all(true)
	if !sameFacts(r.facts(), after) {
		t.Errorf("%+v", r.facts())
	}
	r.steps(0, 0)
}

// Something was kept of a marked version, so its mark was taken off: that is one step.
func TestUndoKeepTakesMarkOff(t *testing.T) {
	r := newUndoRun(t)
	r.mark("Amber 720p", true)
	st := r.keep("Picked version 2", "Amber 720p", titles.Keep{Picture: true})
	f := r.file("Amber 720p")
	now, err := changeMark(r.lib, f, false)
	if err != nil {
		t.Fatal(err)
	}
	st.marks = append(st.marks, markChange{was: f, is: now})
	r.marked("Amber 720p", false)
	r.says(true, "Undone: picked version 2, in Amber.")
	r.marked("Amber 720p", true)
	if f := r.facts(); len(f) != 0 {
		t.Errorf("%+v", f)
	}
	r.says(false, "Done again: picked version 2, in Amber.")
	r.marked("Amber 720p", false)
	if f := r.facts(); len(f) != 1 {
		t.Errorf("%+v", f)
	}
	r.says(true, "Undone: picked version 2, in Amber.")
	r.says(true, "Undone: marked version 2 for deletion, in Amber Road (1999).")
	r.marked("Amber 720p", false)
}

// What another window has chosen since is never overwritten.
func TestUndoAfterAnotherWindow(t *testing.T) {
	r := newUndoRun(t)
	key := r.lib.View().Titles[1].Key
	r.lib.SetDone(key, false, true)
	r.h.add(&deed{title: "Cold River (2001)", text: doneText(true), done: &doneChange{key, true}})
	r.keep("Kept a sound track", "Amber 480p", titles.Keep{Sounds: []titles.Sound{{Index: 1}}})
	r.keep("Picked version 1", "Amber 1080p", titles.Keep{Picture: true})

	other := titles.Open(r.state)
	defer other.Close()
	other.Start()
	r.until("the other window", func() bool { v := other.View(); return len(v.Titles) == 2 && !v.Folders[0].Looking })
	other.SetKept(map[string]titles.Keep{r.path("Amber 1080p"): {}, r.path("Amber 720p"): {Picture: true}, r.path("Amber 480p"): {Sounds: []titles.Sound{{Index: 1}}}})
	was := r.facts()
	r.says(true, "Not undone: picked version 1, in Amber. It has changed since then.")
	if !sameFacts(r.facts(), was) {
		t.Errorf("%+v, want %+v", r.facts(), was)
	}
	// The one before it is about something else.
	r.says(true, "Undone: kept a sound track, in Amber.")
	if f := r.facts(); len(f) != 1 || f[0].kind != factPicked || f[0].path != r.path("Amber 720p") {
		t.Errorf("%+v", f)
	}
	if !other.SetDone(key, true, false) {
		t.Fatal("the other window does not know that it is done")
	}
	r.says(true, "Not undone: marked as done, in Cold River (2001). It has changed since then.")
	r.steps(0, 1)
}

func TestUndoDone(t *testing.T) {
	r := newUndoRun(t)
	b := newBrowser(r.lib)
	b.key(keyDone, 10, "")
	key, done := b.history.done[0].done.key, func() bool {
		for _, f := range r.lib.View().Titles {
			if f.Key == b.history.done[0].done.key {
				return f.Done
			}
		}
		t.Fatal("no title")
		return false
	}
	r.h = b.history
	if !done() {
		t.Fatal("not done")
	}
	st := r.h.done[0]
	r.says(true, "Undone: marked as done, in Amber Road (1999).")
	if r.lib.SetDone(key, true, true) {
		t.Error("it is still done")
	}
	r.says(false, "Done again: marked as done, in Amber Road (1999).")
	if !done() || r.h.done[0] != st {
		t.Error("not done again")
	}
	if r.lib.SetDone("no such title", false, true) {
		t.Error("a title that is not there is done")
	}
}

// A file that was moved, deleted or gone takes the steps about it with it, and no others.
func TestUndoForgets(t *testing.T) {
	r := newUndoRun(t)
	fill := func() {
		r.h.done, r.h.undone = nil, nil
		r.keep("Picked", "Amber 1080p", titles.Keep{Picture: true})
		r.keep("Kept", "Cold 1080p", titles.Keep{Sounds: []titles.Sound{{Index: 0}}})
		r.mark("Amber 480p", true)
		r.mark("Amber 480p", false)
	}
	clean := func() {
		r.lib.SetKept(map[string]titles.Keep{r.path("Amber 1080p"): {}, r.path("Cold 1080p"): {}})
	}
	fill()
	r.h.forget(r.path("Amber 480p") + cleanup.Suffix)
	r.steps(2, 0)
	r.h.forget(r.path("Cold 720p"))
	r.steps(2, 0)
	r.travel(true)
	r.h.forget(r.path("Cold 1080p"))
	r.steps(1, 0)
	clean()
	fill()
	r.h.built([]string{r.path("Amber 1080p"), r.path("Amber 480p")}) // Its mark can still be undone.
	r.steps(3, 0)
	clean()
	fill()
	r.h.add(&deed{text: "Put", sides: &[2][2]string{{"a", "b"}, {"c", "b"}}})
	r.h.done[2].sides = &[2][2]string{{"a", "b"}, {"c", "b"}}
	r.h.closed(func(p string) bool { return p != r.path("Cold 1080p") })
	r.steps(3, 0)
	if r.h.done[1].sides != nil {
		t.Error("a mark has its sides after the title was closed")
	}
	// The picked file is gone from the disk.
	r.h.done = r.h.done[:1]
	r.lib.SetKept(map[string]titles.Keep{r.path("Amber 1080p"): {}})
	r.h.done[0].was, r.h.done[0].is = r.h.done[0].is, r.h.done[0].was // It was let go of then.
	if err := os.Remove(r.path("Amber 1080p")); err != nil {
		t.Fatal(err)
	}
	r.says(true, "Not undone: picked, in Amber. A file of it is not there any more.")
	if f := r.facts(); slices.ContainsFunc(f, func(f fact) bool { return f.kind == factPicked }) {
		t.Errorf("%+v", f)
	}
	// Nor is something kept of a version that was marked since.
	r.lib.SetKept(map[string]titles.Keep{r.path("Amber 720p"): {Picture: true}})
	r.keep("Took back the pick", "Amber 720p", titles.Keep{})
	if _, err := r.lib.Mark(r.file("Amber 720p")); err != nil {
		t.Fatal(err)
	}
	r.says(true, "Not undone: took back the pick, in Amber. The version is marked for deletion now.")
}

// Which steps there are: of the open title or of all, up to a number, and going through versions is one.
func TestHistorySteps(t *testing.T) {
	h := newHistory()
	h.add(&deed{text: "One", title: "A", of: []string{"a", "b"}})
	h.add(&deed{text: "Two", title: "C", of: []string{"c"}})
	if a, all := h.offers([]string{"b" + cleanup.Suffix}), h.offers(nil); a != (offers{back: "one"}) || all != (offers{back: "two, in C"}) {
		t.Errorf("%+v, %+v", a, all)
	}
	if o := h.offers([]string{"d"}); o != (offers{}) {
		t.Errorf("%+v", o)
	}
	// Up and down.
	browse := func(from, to string) {
		h.add(&deed{text: "Went to " + to, of: []string{"a"}, browse: true, sides: &[2][2]string{{"l", from}, {"l", to}}})
	}
	browse("a", "b")
	browse("b", "c")
	browse("c", "d")
	if st := h.done[2]; len(h.done) != 3 || st.text != "Went to d" || *st.sides != [2][2]string{{"l", "a"}, {"l", "d"}} {
		t.Fatalf("%d steps, %+v", len(h.done), st)
	}
	h.add(&deed{text: "Picked", of: []string{"a"}})
	browse("d", "c")
	browse("c", "d") // And back where it was: nothing to undo.
	if len(h.done) != 4 {
		t.Errorf("%d steps", len(h.done))
	}
	browse("d", "a")
	h.finish(h.begin(h.next(true, nil), true))
	h.finish(h.begin(h.next(false, nil), false))
	if browse("a", "b"); len(h.done) != 6 {
		t.Errorf("%d steps: one that was done again goes on", len(h.done))
	}
	for range 2 * mostSteps {
		h.add(&deed{text: "x"})
	}
	if len(h.done) != mostSteps {
		t.Errorf("%d steps", len(h.done))
	}
	// Something new while a step is on its way back: it cannot be done again.
	tr := h.begin(h.next(true, nil), true)
	h.add(&deed{text: "new"})
	h.finish(tr)
	if len(h.undone) != 0 || h.next(true, nil).text != "new" {
		t.Errorf("%d to do again", len(h.undone))
	}
	// Its file was moved meanwhile.
	tr = h.begin(h.next(true, nil), true)
	h.drop(func(st *deed) bool { return st == tr.deed })
	if h.finish(tr); len(h.undone) != 0 {
		t.Error("a forgotten step is there again")
	}
}

// The open comparison takes over what was kept, with its order and its nudges.
func TestAdopt(t *testing.T) {
	paths := []string{filepath.Join("d", "a.mkv"), filepath.Join("d", "b.mkv")}
	srt := filepath.Join("d", "b.en.srt")
	a0, b0, b1 := trackID{0, 0}, trackID{1, 0}, trackID{1, 1}
	board, subs := soundBoardOf(a0, b0, b1), newSubtitleBoard()
	file := subs.separateID(1, srt, 0)
	subs.add([]soundTrack{{id: trackID{0, 2}}, {id: file}})
	picked, unsettled := -1, []int{0, 1}
	type state struct {
		picked    int
		unsettled []int
		kept      [2][]trackID
		first     [2]trackID
		nudge     map[trackID]int
		facts     []fact
	}
	now := func() state {
		return state{picked, slices.Clone(unsettled), [2][]trackID{slices.Clone(board.kept), slices.Clone(subs.kept)}, [2]trackID{board.defaultTrack(), subs.defaultTrack()}, map[trackID]int{b1: board.nudge[b1]}, openFacts(paths, picked, unsettled, &board, &subs)}
	}
	same := func(a, b state) bool {
		ok := sameFacts(a.facts, b.facts)
		a.facts, b.facts = nil, nil
		return ok && fmt.Sprint(a) == fmt.Sprint(b)
	}
	board.keep(b1)
	board.keep(a0)
	board.nudge[b1] = -30
	was := []state{now()}
	var all []choice
	for _, do := range []func(){
		func() { picked, unsettled = 1, nil },
		func() { board.keep(b0) },
		func() { board.keep(b1) }, // The first of the list goes, and the default with it.
		func() { board.makeFirst(b0) },
		func() { subs.keep(file) },
		func() { subs.makeFirst(file) },
		func() { subs.keep(file) },
		func() { board.changeCommentary(a0) },
		func() { picked = -1 },
	} {
		facts, order := openFacts(paths, picked, unsettled, &board, &subs), trackOrder(paths, &board, &subs)
		do()
		all = append(all, choiceBetween(facts, order, openFacts(paths, picked, unsettled, &board, &subs), trackOrder(paths, &board, &subs)))
		was = append(was, now())
	}
	adopt := func(i int, back bool) bool { return all[i].adopt(back, paths, &picked, &unsettled, &board, &subs) }
	for range 2 {
		for i := len(all) - 1; i >= 0; i-- {
			if !adopt(i, true) || !same(now(), was[i]) {
				t.Fatalf("%d taken back: %+v, want %+v", i, now(), was[i])
			}
		}
		for i := range all {
			if !adopt(i, false) || !same(now(), was[i+1]) {
				t.Fatalf("%d done again: %+v, want %+v", i, now(), was[i+1])
			}
		}
	}
	// The person has picked another since, or the version is not open.
	picked = 0
	before := now()
	if adopt(len(all)-1, true) || !same(now(), before) {
		t.Error("a newer pick was overwritten")
	}
	picked = -1
	if paths = paths[:1]; adopt(len(all)-1, true) {
		t.Error("a version is picked that is not open")
	}
}

// keepsOf and factsOf are the same thing in two forms.
func TestFacts(t *testing.T) {
	paths := []string{"a", "b"}
	keeps := []titles.Keep{
		{Picture: true, Unsettled: titles.Unsettled{Picture: true, Sound: true}, Sounds: []titles.Sound{{Index: 1, Nudge: 5, Default: true}, {Index: 0}}, Commentary: map[int]bool{0: true, 4: false}},
		{Picture: true, Unsettled: titles.Unsettled{Picture: true, Sound: true}, Sounds: []titles.Sound{{Index: 0, Default: true}}, Subtitles: []titles.Subtitle{{Index: 0, File: "b.srt", Nudge: 7, Default: true}, {Index: 0}}},
	}
	if got := keepsOf(factsOf(paths, keeps), paths, keeps, nil); !reflect.DeepEqual(got, keeps) {
		t.Errorf("%+v, want %+v", got, keeps)
	}
}

// A mark that came from the list of builds is only made again while the final file is there.
func TestRedoMarkBesideFinal(t *testing.T) {
	r := newUndoRun(t)
	final := filepath.Join(t.TempDir(), "final.mkv")
	if err := os.WriteFile(final, []byte("final"), 0o600); err != nil {
		t.Fatal(err)
	}
	was := r.file("Amber 720p")
	now, err := markBeside(r.lib, toMark{File: was, final: final})
	if err != nil {
		t.Fatal(err)
	}
	r.h.noteMark(r.lib, markChange{was, now, final}, 0)
	r.travel(true)
	r.says(false, "Done again: marked version 2 for deletion, in Amber Road (1999).")
	r.travel(true)
	if err := os.Remove(final); err != nil {
		t.Fatal(err)
	}
	r.says(false, "Not done again: marked version 2 for deletion, in Amber Road (1999). The new file is not there any more.")
	r.marked("Amber 720p", false)
	r.steps(0, 0)
}

// Mark all others is one click, so one step; and on the page of a final file the keys are only for its marks.
func TestUndoMarkAll(t *testing.T) {
	r := newUndoRun(t)
	final := filepath.Join(r.dir, "Amber Road (1999) 2160p.mkv")
	if err := os.WriteFile(final, []byte("final"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.lib.Placed(final)
	r.until("the final file", func() bool { return len(r.lib.View().Titles[0].Versions) == 4 })
	mark := func(group int, names ...string) {
		for _, n := range names {
			was := r.file(n)
			now, err := markBeside(r.lib, toMark{File: was, final: final})
			if err != nil {
				t.Fatal(err)
			}
			r.h.noteMark(r.lib, markChange{was, now, final}, group)
		}
	}
	mark(0, "Amber 1080p")
	mark(1, "Amber 720p", "Amber 480p")
	r.steps(2, 0)
	r.keep("Picked version 1", "Cold 1080p", titles.Keep{Picture: true})
	page := wish{back: true, final: final}
	if st := r.h.find(page, nil); st == nil || len(st.marks) != 2 || st == r.h.find(wish{back: true}, nil) {
		t.Fatalf("on the page: %+v", st)
	}
	if st := r.h.find(wish{back: true, final: "other.mkv"}, nil); st != nil {
		t.Errorf("on the page of another one: %+v", st)
	}
	travel := func(w wish, want string) {
		t.Helper()
		tr := r.h.begin(r.h.find(w, nil), w.back)
		tr.run(r.lib, false)
		r.h.finish(tr)
		if got := tr.said(true); got != want {
			t.Errorf("said %q, want %q", got, want)
		}
	}
	travel(page, "Undone: marked 2 versions for deletion, in Amber Road (1999).")
	r.marked("Amber 1080p", true)
	r.marked("Amber 720p", false)
	r.marked("Amber 480p", false)
	r.steps(2, 1)
	travel(wish{final: final}, "Done again: marked 2 versions for deletion, in Amber Road (1999).")
	r.marked("Amber 720p", true)
	r.marked("Amber 480p", true)
	r.steps(3, 0)
	if fs := r.facts(); len(fs) != 1 || fs[0].kind != factPicked {
		t.Errorf("the pick is %+v", fs)
	}
}

// A step is only for a comparison where all its versions are open.
func TestStepOpen(t *testing.T) {
	st := deed{choice: choice{is: []fact{{kind: factPicked, path: "b"}}}, marks: []markChange{{was: titles.File{Path: "c" + cleanup.Suffix}, is: titles.File{Path: "c"}}}, sides: &[2][2]string{{"a", "b"}, {"a", "d"}}}
	for _, c := range []struct {
		open string
		want bool
	}{{"a", false}, {"a c d", false}, {"a b d", false}, {"a b c", false}, {"a b c d", true}, {"a b" + cleanup.Suffix + " c d e", true}} {
		if got := st.open(strings.Fields(c.open)); got != c.want {
			t.Errorf("%s: %v", c.open, got)
		}
	}
}

// What the person does while a step is done again is newer than that, and both can be undone.
func TestNewWhileDoneAgain(t *testing.T) {
	h := newHistory()
	h.add(&deed{text: "a"})
	h.add(&deed{text: "b"})
	h.finish(h.begin(h.next(true, nil), true))
	tr := h.begin(h.next(false, nil), false)
	h.add(&deed{text: "c"})
	h.finish(tr)
	var got []string
	for _, st := range h.done {
		got = append(got, st.text)
	}
	if fmt.Sprint(got) != "[a b c]" || len(h.undone) != 0 {
		t.Errorf("%v, %d to redo", got, len(h.undone))
	}
}
