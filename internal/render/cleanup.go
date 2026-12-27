// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cleanup"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/titles"
)

// Marking versions for deletion, moving one to the main library, and deleting the marked
// ones (issue 123): the keys, words and decisions. internal/titles changes the files,
// render.go and front.go have what comes of it, and imgui_cleanup.go the drawing.

// Keys, as GLFW codes, and what the mouse asks for.
const (
	keyMark = 261 // Del

	// In the panel: these plus the number of a release.
	keyMarkFile = 5000
	keyMoveFile = 5500

	// Wherever a move is shown, and the question before quitting.
	keyAskQuit    = 1420 // Quitting was asked for while a file is being moved; ASK_QUIT in input_queue.h.
	keyCancelMove = 1421
	keyGoOn       = 1422
	keyStopQuit   = 1423

	keyMarkedHere = 1424 // In the panel: the page with the marked files, of this title only.

	// In the list of titles.
	keyMarkedFiles = 9030 // The page with the marked files,
	keyMarkedBack  = 9031 // and back from there.
	keyUnmarkFile  = 9032 // pointedMark is the file.
	keyDeleteAsk   = 9033 // The files are those that were drawn: drawnMarks.
	keyDeleteYes   = 9034
	keyDeleteNo    = 9035 // Also closes the result.
	keyDeleteStop  = 9036
	keyMarkedAll   = 9037 // The page is to show all titles.
)

const addFolderFirst = "Add its folder to the list of titles first"

// fileCare is what the panel offers for the file of a version.
type fileCare struct {
	shown  bool   // There is a list of titles, and it is known what it says of the file.
	off    string // Why it cannot be marked or moved, "" if it can.
	main   bool   // It is in the main library.
	move   bool   // It is not, and its group has one.
	moving string // How far it is with the move.
}

const movingNow = "Moving..."

// careOf is that for a file.
func careOf(p titles.Place, now titles.Moving) fileCare {
	c := fileCare{shown: true, main: p.Main, move: p.HasOne && !p.Main}
	switch {
	case p.Moving:
		c.off, c.moving = "It is being moved to the main folder", "Waiting to be moved"
		if now.File.Path == p.File.Path {
			c.moving = movingNow
		}
	case p.Held:
		c.off = "It is needed for a final file that is being built"
	case !p.Folder:
		c.off = addFolderFirst
	case p.File.Path == "":
		c.off = "It is not in the list of titles yet"
	}
	return c
}

// message is a sentence over the picture. It stays for as long as it takes to read.
type message struct {
	text  string
	until time.Time
}

func (m *message) post(now time.Time, text string) {
	m.text, m.until = text, now.Add(max(noticeDuration, 3*time.Second+time.Duration(len(text))*70*time.Millisecond))
}

func (m *message) active(now time.Time) string {
	if now.Before(m.until) {
		return m.text
	}
	return ""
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

// markBeside marks a version as long as the final file that is to replace it is there.
func markBeside(lib *titles.Library, f toMark) (titles.File, error) {
	final, err := os.Stat(f.final)
	if err != nil || !final.Mode().IsRegular() {
		return titles.File{}, errors.New("The new file is not there any more")
	}
	if s, err := os.Stat(f.Path); err == nil && os.SameFile(s, final) {
		return titles.File{}, errors.New("This is the new file itself, in a folder that is in the list under two paths")
	}
	return changeMark(lib, f.File, true)
}

// movingText is the line about the moves, "" if there are none. The percent come first, as
// there may be no room for all of the name.
func movingText(m titles.Moving) string {
	if m.File.Path == "" {
		return ""
	}
	s := fmt.Sprintf("Moving %d%%: %s", m.Percent, filepath.Base(m.File.Path))
	if m.Waiting > 0 {
		s += fmt.Sprintf(" (%d more waiting)", m.Waiting)
	}
	return s
}

// moveEnded says what became of a move.
func moveEnded(m titles.Move) string {
	name := filepath.Base(m.From.Path)
	switch now := filepath.Base(m.File.Path); {
	case errors.Is(m.Err, context.Canceled):
		return "The move was cancelled. The file stays where it was: " + name
	case m.Err != nil && m.File.Path == "":
		return fmt.Sprintf("Not moved: %s. %s", name, sentence(m.Err))
	case m.Err != nil:
		return fmt.Sprintf("%s: %s", name, sentence(m.Err))
	case now != name:
		return fmt.Sprintf("Moved to the main folder. There was a file with its name already, so it is now %s", now)
	case m.Original.Path != "":
		return "Copied to the main folder, and the original marked for deletion: " + name
	default:
		return "Moved to the main folder: " + name
	}
}

// sentence is a reason with a full stop.
func sentence(err error) string { return strings.TrimSuffix(err.Error(), ".") + "." }

// shortPath is a path, or as much of it as fits: folders in its middle go first, and names stay whole for
// as long as there is room for one.
func shortPath(path string, fits func(string) bool) string {
	if fits(path) {
		return path
	}
	cut := func(r rune) bool { return r == '/' || r == '\\' }
	start := len(path) - len(strings.TrimLeftFunc(path, cut)) // Such as \\ before a server.
	if i := strings.IndexFunc(path[start:], cut); i >= 0 {
		start += i + 1
	}
	for _, from := range []string{path[:start], ""} {
		for i, r := range path {
			if s := from + "..." + path[i:]; cut(r) && i >= start && fits(s) {
				return s
			}
		}
	}
	name := []rune(path[strings.LastIndexFunc(path, cut)+1:])
	for len(name) > 0 && !fits(".../"+string(name)+"...") {
		name = name[:len(name)-1]
	}
	return ".../" + string(name) + "..."
}

func filesText(n int, size int64) string {
	return fmt.Sprintf("%s (%s)", counted(n, "file"), spaceText(size))
}

// markedLabel is the button that opens the page with the marked files.
func markedLabel(n int, size int64) string {
	if n == 0 {
		return "Marked files..."
	}
	return fmt.Sprintf("Marked files (%d, %s)...", n, spaceText(size))
}

// onlyTitle is the title that the page with the marked files is limited to; none without a key.
type onlyTitle struct{ key, name string }

func onlyOf(t titles.Title) onlyTitle { return onlyTitle{t.Key, headingText(t.Name, t.Year)} }

// marksHere is the marked files of the title that is open.
type marksHere struct {
	title onlyTitle
	n     int
	size  int64
}

// marksOf is that for the title that the first of the files is of that the list knows.
func marksOf(v *titles.View, paths []string) (m marksHere) {
	for _, p := range paths {
		if t, ok := v.Of(p); ok {
			m.title, m.n = onlyOf(t), len(t.Marked)
			for _, f := range t.Marked {
				m.size += f.Size
			}
			break
		}
	}
	return m
}

// inPage is the marked files that the page shows, and their size. The question and Delete are
// about exactly these.
func (s *browseState) inPage() (files []titles.Marked, size int64) {
	for _, m := range s.marks {
		if s.only.key == "" || m.Key == s.only.key {
			files = append(files, m)
			size += m.Size
		}
	}
	return files, size
}

// comeBack is a comparison that was left for the page with the marked files.
type comeBack struct {
	releases []string
	sides    [2]int
	at       float64 // Where the left one was, in seconds,
	paused   bool
}

// now is what there still is of it: without the deleted files, and with those that were
// unmarked under their names. It asks the disk.
func (c comeBack) now() comeBack {
	out := comeBack{at: c.at, paused: c.paused, sides: [2]int{-1, -1}}
	for i, p := range c.releases {
		other := p + cleanup.Suffix
		if cleanup.IsMarked(p) {
			other = cleanup.Original(p)
		}
		for _, q := range []string{p, other} {
			if _, err := os.Lstat(q); err != nil || slices.Contains(out.releases, q) {
				continue
			}
			for side := range c.sides {
				if c.sides[side] == i {
					out.sides[side] = len(out.releases)
				}
			}
			out.releases = append(out.releases, q)
			break
		}
	}
	if len(out.releases) < 2 {
		out.sides = [2]int{}
		return out
	}
	// The place of a deleted one goes to the first that is free, if possible one without a mark.
	for side := range out.sides {
		for _, marked := range []bool{false, true} {
			for i, p := range out.releases {
				if out.sides[side] < 0 && out.sides[1-side] != i && cleanup.IsMarked(p) == marked {
					out.sides[side] = i
				}
			}
		}
	}
	return out
}

// deletion is the dialog for deleting: the question, the progress and the result.
type deletion struct {
	id    int // 0 while there is none. Each time it opens it is another.
	files []titles.Marked
	size  int64

	running, stopping, ended bool
	out                      []titles.Deleted
}

func (d deletion) question() string {
	it := "This"
	if len(d.files) > 0 {
		it = filesText(len(d.files), d.size)
	}
	return fmt.Sprintf("Delete %s for good? This cannot be undone.", it)
}

// about is the names of the files that the question is about, each with its folder.
func (d deletion) about() (out [][2]string) {
	for _, f := range d.files {
		out = append(out, [2]string{baseName(f.Path), filepath.Dir(f.Path)})
	}
	return out
}

// result is what was deleted, and a line for each file that was not.
func (d deletion) result() (done string, not []string) {
	n, size := 0, int64(0)
	for _, f := range d.out {
		if f.Err == nil {
			n++
			size += f.Size
		} else {
			not = append(not, filepath.Base(f.Path)+": "+sentence(f.Err))
		}
	}
	switch {
	case n == 0:
		done = "Nothing was deleted."
	default:
		done = filesText(n, size) + " deleted."
	}
	if len(not) > 0 {
		done += fmt.Sprintf(" Not deleted: %s.", counted(len(not), "file"))
	}
	return done, not
}

// askDelete opens the question about exactly these files, which were in sight.
func (b *browser) askDelete(files []titles.Marked) {
	if len(files) == 0 || b.deletion.id != 0 {
		return
	}
	b.forms++
	b.deletion = deletion{id: b.forms, files: slices.Clone(files)}
	for _, f := range files {
		b.deletion.size += f.Size
	}
}

// deleted takes over what became of one of them.
func (b *browser) deleted(f titles.Deleted) {
	d := &b.deletion
	d.out = append(slices.Clone(d.out), f)
	if len(d.out) == len(d.files) {
		d.running, d.ended = false, true
	}
}
