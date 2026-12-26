// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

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

	// In the list of titles.
	keyMarkedFiles = 9030 // The page with the marked files,
	keyMarkedBack  = 9031 // and back from there.
	keyUnmarkFile  = 9032 // pointedMark is the file.
	keyDeleteAsk   = 9033 // The files are those that were drawn: drawnMarks.
	keyDeleteYes   = 9034
	keyDeleteNo    = 9035 // Also closes the result.
	keyDeleteStop  = 9036
)

const addFolderFirst = "Add its folder to the list of titles first"

// fileCare is what the panel offers for the file of a version.
type fileCare struct {
	shown  bool   // There is a list of titles, and it is known what it says of the file.
	off    string // Why it cannot be marked or moved, "" if it can.
	main   bool   // It is in the main library.
	move   bool   // It is not, and there is one.
	moving string // How far it is with the move.
}

// careOf is that for a file. main is that there is a main library.
func careOf(p titles.Place, main bool, now titles.Moving) fileCare {
	c := fileCare{shown: true, main: p.Main, move: main && !p.Main}
	switch {
	case p.Moving:
		c.off, c.moving = "It is being moved to the main library", "Waiting to be moved"
		if now.File.Path == p.File.Path {
			c.moving = "Moving..."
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
		return fmt.Sprintf("Moved to the main library. There was a file with its name already, so it is now %s", now)
	case m.Original.Path != "":
		return "Copied to the main library, and the original marked for deletion: " + name
	default:
		return "Moved to the main library: " + name
	}
}

// sentence is a reason with a full stop.
func sentence(err error) string { return strings.TrimSuffix(err.Error(), ".") + "." }

// versionsText is the line under a title.
func versionsText(t titles.Title) string {
	s := counted(len(t.Versions), "version")
	if n := len(t.Marked); n > 0 {
		s += fmt.Sprintf(", %d marked", n)
	}
	return s + ", " + spaceText(t.Size)
}

// staysText is what is left of a title when the marked file is gone.
func staysText(m titles.Marked) string {
	if len(m.Stays) == 0 {
		return "No other version is left, so this one will not be deleted"
	}
	s := "stays: " + filepath.Base(m.Stays[0].Path)
	if n := len(m.Stays) - 1; n > 0 {
		s += fmt.Sprintf(", +%d more", n)
	}
	return s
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
