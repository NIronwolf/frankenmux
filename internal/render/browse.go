// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"errors"
	"fmt"
	"io/fs"
	"math"
	"slices"
	"strings"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/titles"
)

// The list of titles with several versions (issue 122), which is what the window shows
// while none is open. This file has its keys and words; internal/titles finds the titles,
// front.go has the loop and imgui_browse.go the drawing.

// keyBack goes from a title back to the list.
const keyBack = 66 // B

// Keys of the list, as GLFW codes. Up, Down and Enter are those of the releases panel.
const (
	keyPageUp   = 266
	keyPageDown = 267
	keyHome     = 268
	keyEnd      = 269
	keyEnter    = 257
	keyEnter2   = 335 // On the number pad.

	keyDone = 68 // D
	keyFind = 70 // F

	// What the mouse and the form ask for. The first two are about clickedTitle. Some have
	// the number of a folder or of a choice added.
	keyOpenTitle    = 9000
	keyDoneTitle    = 9001
	keySearched     = 9002 // searchText has changed.
	keyAddFolder    = 9003
	keyOpenFiles    = 9004
	keyBrowseFolder = 9005 // The form's Browse button, and its others. What is in it is
	keyFormAdd      = 9006 // enteredForm.
	keyFormCancel   = 9007
	keySortBy       = 9010
	keyShowOnly     = 9020
	keyFolderEdit   = 9100
	keyFolderDrop   = 9400
	mostFolders     = 300
)

// folderForm is the form for a folder.
type folderForm struct {
	id  int    // 0 while there is none. Each time it opens it is another.
	was string // The folder that is changed, "" for a new one.
	titles.Folder
	given   int // Path is to be taken over whenever this has changed.
	busy    bool
	problem string
}

// browseState is what the list shows.
type browseState struct {
	titles  []titles.Title
	at      int  // The selected one.
	chosen  bool // By the person. Until then it is the first one, whichever that is.
	reveal  int  // It is to be in sight whenever this has changed.
	folders []titles.FolderState

	search   string
	finding  int // The search is to have the keys whenever this has changed.
	form     folderForm
	choosing bool // The system's chooser is open.
	order    titles.Order
	show     titles.Show
	line     string // The line at the lower edge.
	middle   string // What there is instead of titles, in lines.

	marks    []titles.Marked // The files marked for deletion, and their size.
	size     int64
	cleaning bool // They are shown instead of the titles,
	only     onlyTitle
	compared bool // and that was opened from a comparison, which Back goes to.
	deletion deletion
	moving   string // movingText.
	asking   bool   // The question before quitting is open,
	builds   bool   // and a final file is being built.
	building bool   // The list of builds is open.

	settable bool // There are settings to show,
	connect  connectForm
}

// browser is the list as the person left it. It outlives the titles that are opened.
type browser struct {
	lib  *titles.Library
	view *titles.View
	browseState
	keep map[string]bool // Titles that stay in the list whatever show says.

	forms   int      // How many there have been.
	waiting []string // Folders that were dropped, for the forms after this one.

	message string
	until   time.Time
	drawn   string // For what line and middle were made.
}

func newBrowser(lib *titles.Library) *browser {
	b := &browser{lib: lib, keep: map[string]bool{}}
	b.order, b.show = lib.Listed()
	b.refresh()
	return b
}

// say shows a message at the lower edge for a while.
func (b *browser) say(now time.Time, text string) {
	b.message, b.until = text, now.Add(2*noticeDuration)
}

// refresh takes over what the library has found since. The selected title stays selected.
func (b *browser) refresh() bool {
	v := b.lib.View()
	if v == b.view {
		return false
	}
	b.view, b.folders = v, v.Folders
	b.marks, b.size = v.Marked, v.MarkedSize
	b.pick()
	return true
}

// pick makes the list anew.
func (b *browser) pick() {
	key := ""
	if b.chosen {
		key = b.selected().Key
	} else {
		b.at = 0
	}
	b.titles = titles.Pick(b.view.Titles, b.search, b.order, b.show, b.keep)
	if i := slices.IndexFunc(b.titles, func(f titles.Title) bool { return f.Key == key }); i >= 0 {
		b.at = i
	}
	b.at = max(0, min(b.at, len(b.titles)-1))
}

// anew is pick after the person asked for another list: it begins at its top.
func (b *browser) anew() {
	clear(b.keep)
	b.at, b.chosen = 0, false
	b.pick()
	b.reveal++
}

// selected is the selected title, one without a key if the list is empty.
func (b *browser) selected() titles.Title {
	if b.at < 0 || b.at >= len(b.titles) {
		return titles.Title{}
	}
	return b.titles[b.at]
}

func (b *browser) move(by int) {
	b.at, b.chosen = max(0, min(b.at+by, len(b.titles)-1)), true
	b.reveal++
}

// key does what a key or click asks for. It returns the title to open. page is how many
// titles are in sight. What needs the disk or the system's chooser is for the caller.
func (b *browser) key(key, page int, clicked string) (open *titles.Title) {
	if b.asking || b.building || b.deletion.id != 0 || b.connect.id != 0 {
		return nil // The dialog comes first.
	}
	if b.cleaning {
		if key == keyMarkedBack || key == keyBack || key == keyEscape {
			b.cleaning, b.only = false, onlyTitle{}
		}
		if key == keyMarkedAll {
			b.only = onlyTitle{}
		}
		return nil
	}
	if key == keyOpenTitle || key == keyDoneTitle {
		if i := slices.IndexFunc(b.titles, func(f titles.Title) bool { return f.Key == clicked }); i >= 0 {
			b.at, b.chosen = i, true
		} else {
			return nil
		}
	}
	switch key {
	case keyEnter, keyEnter2, keyOpenTitle:
		if f := b.selected(); f.Key != "" {
			b.chosen = true
			b.keep[f.Key] = true
			b.lib.Seen(f.Key)
			return &f
		}
	case keyDone, keyDoneTitle:
		if f := b.selected(); f.Key != "" {
			b.keep[f.Key], b.chosen = true, true
			b.lib.ToggleDone(f.Key)
		}
	case keyNextRelease:
		b.move(1)
	case keyPrevRelease:
		b.move(-1)
	case keyPageDown:
		b.move(page)
	case keyPageUp:
		b.move(-page)
	case keyHome:
		b.move(-len(b.titles))
	case keyEnd:
		b.move(len(b.titles))
	case keyFind:
		if len(b.folders) > 0 {
			b.finding++
		}
	case keyAddFolder:
		b.openForm("", titles.Folder{Kind: titles.Movies})
	case keyFormCancel:
		b.closeForm()
	case keyMarkedFiles:
		b.cleaning, b.only = true, onlyTitle{}
	case keyEscape:
		b.find("")
	}
	switch {
	case key >= keySortBy && key < keySortBy+int(titles.Orders):
		b.order = titles.Order(key - keySortBy)
		b.lib.KeepListed(b.order, b.show)
		b.anew()
	case key >= keyShowOnly && key < keyShowOnly+int(titles.Shows):
		b.show = titles.Show(key - keyShowOnly)
		b.lib.KeepListed(b.order, b.show)
		b.anew()
	case key >= keyFolderEdit && key < keyFolderEdit+mostFolders:
		if i := key - keyFolderEdit; i < len(b.folders) {
			b.openForm(b.folders[i].Path, b.folders[i].Folder)
		}
	case key >= keyFolderDrop && key < keyFolderDrop+mostFolders:
		if i := key - keyFolderDrop; i < len(b.folders) {
			said := "Removed. The files stay where they are."
			if err := b.lib.Remove(b.folders[i].Path); err != nil {
				said = sentence(err)
			}
			b.say(time.Now(), said)
		}
	}
	return nil
}

func (b *browser) openForm(was string, f titles.Folder) {
	b.forms++
	b.form = folderForm{id: b.forms, was: was, Folder: f}
}

// closeForm takes the form away, or opens it for the next of the folders that were dropped.
func (b *browser) closeForm() {
	b.form = folderForm{}
	if len(b.waiting) > 0 {
		path := b.waiting[0]
		b.waiting = b.waiting[1:]
		b.dropFolders(path)
	}
}

// dropFolders puts dropped folders into the form, one after the other.
func (b *browser) dropFolders(paths ...string) {
	b.waiting = append(b.waiting, paths[1:]...)
	if b.form.id == 0 {
		b.openForm("", titles.Folder{Kind: titles.Movies})
	}
	b.givePath(paths[0])
}

// givePath puts a path into the open form.
func (b *browser) givePath(path string) {
	b.form.Path, b.form.problem = path, ""
	b.form.given++
}

// enter takes over what the person has put into the form. It reports whether the folder is
// to be checked, after which checked goes on.
func (b *browser) enter(f titles.Folder) bool {
	if b.form.id == 0 || b.form.busy {
		return false
	}
	f.Path = strings.Trim(strings.TrimSpace(f.Path), `"'`)
	b.form.Folder, b.form.problem, b.form.busy = f, "", f.Path != ""
	if f.Path == "" {
		b.form.problem = "Choose a folder first."
		b.form.given++ // The field gets the keys again.
	}
	return b.form.busy
}

// checked adds the folder of form id, or changes it, unless there is something against it.
func (b *browser) checked(id int, path string, err error) {
	if id != b.form.id {
		return // Cancelled since.
	}
	b.form.busy = false
	if err == nil {
		b.form.Path = path
		err = b.lib.Put(b.form.was, b.form.Folder)
	}
	if errors.Is(err, titles.ErrFixed) {
		b.form.problem = sentence(err)
		return
	}
	if errors.Is(err, fs.ErrNotExist) {
		b.form.problem = "There is no folder with this path."
		return
	}
	if err != nil {
		b.form.problem = "This folder cannot be used: " + err.Error()
		return
	}
	b.closeForm()
}

// find makes the list for another search. The selected title stays so if it is there and
// the search is empty.
func (b *browser) find(s string) {
	if s == b.search {
		return
	}
	if b.search = s; s != "" {
		b.chosen = false
	}
	clear(b.keep)
	b.pick()
	b.reveal++
}

// words sets the texts about the list. It reports whether they have changed.
func (b *browser) words(now time.Time) bool {
	looking := slices.ContainsFunc(b.folders, func(f titles.FolderState) bool { return f.Looking })
	b.middle = ""
	switch {
	case len(b.folders) == 0:
		b.middle = "No folders yet\nAdd the folders with your videos to see the titles that have more than one version.\nYou can also drop folders or files on this window."
	case len(b.titles) > 0:
	case len(b.view.Titles) > 0 && b.search == "" && b.show == titles.Done:
		b.middle = "Nothing is done yet"
	case len(b.view.Titles) > 0 && b.search == "":
		b.middle = "Nothing left to look at"
	case len(b.view.Titles) > 0:
		b.middle = "No such title"
	case looking:
		b.middle = "Looking for titles..."
	default:
		b.middle = "No title with more than one version"
	}
	b.line = ""
	if len(b.folders) > 0 {
		several, marked := 0, 0
		for i := range b.view.Titles {
			if len(b.view.Titles[i].Versions) > 1 {
				several++
			} else {
				marked++
			}
		}
		b.line = counted(several, "title") + " with more than one version"
		if marked > 0 {
			b.line += fmt.Sprintf(" and %d with marked files", marked)
		}
		b.line += ", of " + counted(b.view.Total, "title")
		if n := len(b.titles); n != len(b.view.Titles) {
			b.line = fmt.Sprintf("%d shown of %s", n, b.line)
		}
		switch {
		case looking:
			b.line += " - looking for changes..."
		case b.view.Reading > 0:
			b.line += fmt.Sprintf(" - finding the easy ones, %s to read", counted(b.view.Reading, "file"))
		}
	}
	if now.Before(b.until) {
		b.line = b.message
	}
	was := b.drawn
	b.drawn = b.line + b.middle
	return was != b.drawn
}

func counted(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}

// spaceText is a size as people write it.
func spaceText(size int64) string {
	switch {
	case size >= 1e12:
		return fmt.Sprintf("%.1f TB", float64(size)/1e12)
	case size >= 1e9:
		return fmt.Sprintf("%.1f GB", float64(size)/1e9)
	}
	return fmt.Sprintf("%.0f MB", math.Ceil(float64(size)/1e6))
}

// folderText is the line under a folder.
func folderText(f titles.FolderState) string {
	switch {
	case f.Looking:
		return "Looking for changes..."
	case f.Problem && f.Files == 0:
		return "Cannot be read"
	case f.Problem:
		return counted(f.Files, "file") + "; some of it cannot be read now"
	}
	return counted(f.Files, "file")
}

var folderKinds = []titles.Kind{titles.Movies, titles.Generic}

// kindName is a type of folder as the form has it.
func kindName(k titles.Kind) string {
	if k == titles.Generic {
		return "Generic"
	}
	return "Movies"
}

// kindMeans says what a type of folder is for.
func kindMeans(k titles.Kind) string {
	if k == titles.Generic {
		return "Matched by the file name"
	}
	return "Matched by IMDb ID, or title and year"
}

// versionPaths are the files of a title, the marked ones last.
func versionPaths(t *titles.Title) (paths []string) {
	for _, f := range slices.Concat(t.Versions, t.Marked) {
		paths = append(paths, f.Path)
	}
	return paths
}
