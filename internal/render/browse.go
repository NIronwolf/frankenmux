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
	keyView = 86 // V

	// What the mouse and the forms ask for. Those marked with * are about clickedOn: the key of a
	// title, the ID of a group, or the path of a folder or file.
	keyOpenTitle    = 9000 // *
	keySelectTitle  = 9001 // *
	keyViewTitle    = 9002 // * Its files.
	keySearched     = 9003 // searchText has changed.
	keyOpenFiles    = 9004
	keyAddFolder    = 9005
	keyFolderEdit   = 9006 // *
	keyBrowseFolder = 9007 // The buttons of the form for a folder. What is in it is
	keyFormAdd      = 9008 // enteredForm.
	keyFormCancel   = 9009
	keyFormRemove   = 9010
	keyAddGroup     = 9011
	keyGroupEdit    = 9012 // *
	keyGroupSave    = 9013 // The buttons of the form for a group, with enteredGroup.
	keyGroupCancel  = 9014
	keyGroupRemove  = 9015
	keyGroupShow    = 9016 // * "" is all groups.
	keyGroupFold    = 9017 // *
	keyGotIt        = 9018 // The explanation of the columns has been read.
	keyShowOnly     = 9020 // Plus a titles.Show.
	keySortBy       = 9050 // Plus the number of a column.
	keyFilesClose   = 9060 // The buttons of View files.
	keyFileRight    = 9061 // *
	keyFileReveal   = 9062 // *
	keyFileMove     = 9063 // *
	keyFileMark     = 9064 // *
)

// folderForm is the form for a folder.
type folderForm struct {
	id  int    // 0 while there is none. Each time it opens it is another.
	was string // The folder that is changed, "" for a new one.
	titles.Folder
	groups  []titles.Group // To choose from.
	given   int            // Path is to be taken over whenever this has changed.
	busy    bool
	problem string
}

// groupForm is that for a group. One without an ID is new.
type groupForm struct {
	id int
	titles.Group
	folders int // How many there are in it.
	problem string
}

// groupLine is a group as the list of folders has it.
type groupLine struct {
	titles.Group
	titles int
	folded bool
}

// browseState is what the list shows.
type browseState struct {
	titles  []titles.Title
	easy    int  // How many of them are easy ones, which come first; -1 if they are sorted in another way.
	at      int  // The selected one.
	chosen  bool // By the person. Until then it is the first one, whichever that is.
	reveal  int  // It is to be in sight whenever this has changed.
	how     titles.Listing
	last    titles.Group      // The group that has a button of its own.
	counts  [titles.Shows]int // Of the titles of the group.
	groups  []groupLine
	several int // The titles of all groups.
	folders []titles.FolderState

	search   string
	finding  int // The search is to have the keys whenever this has changed.
	form     folderForm
	group    groupForm
	choosing bool   // The system's chooser is open.
	line     string // What there is to say, at the lower edge.
	work     string // What goes on in the background, beside it.
	middle   string // What there is instead of titles, in lines.

	aside aside // About the selected title.
	files filesView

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

	offers offers // What can be undone and done again.

	settable bool // There are settings to show,
	connect  connectForm
}

// empty reports that there is nothing to look for titles in yet.
func (s *browseState) empty() bool { return len(s.folders) == 0 && len(s.groups) == 0 }

// inMain reports whether a file is in the main folder of its group: a folder inside of that can be
// one of its own.
func (s *browseState) inMain(path string) bool {
	long, main := 0, false
	for i := range s.folders {
		f := &s.folders[i]
		if in := strings.TrimRight(f.Path, `/\`); len(in) >= long && len(path) > len(in) && strings.HasPrefix(path, in) && strings.ContainsRune(`/\`, rune(path[len(in)])) {
			long, main = len(in), f.Main
		}
	}
	return main
}

// dialog reports that one is open, which comes before the list.
func (s *browseState) dialog() bool {
	return s.asking || s.building || s.deletion.id != 0 || s.connect.id != 0 || s.files.id != 0
}

// browser is the list as the person left it. It outlives the titles that are opened.
type browser struct {
	lib  *titles.Library
	view *titles.View
	browseState
	ofGroup []titles.Title  // Those of the group that is shown.
	keep    map[string]bool // Titles that stay in the list whatever is to be shown.
	history *history

	forms   int      // How many there have been.
	waiting []string // Folders that were dropped, for the forms after this one.
	right   string   // The version that is to be on the right in the comparison that opens.
	asides  *asides

	message string
	until   time.Time
	drawn   string // For what line, work and middle were made.
}

func newBrowser(lib *titles.Library) *browser {
	b := &browser{lib: lib, keep: map[string]bool{}, asides: newAsides(lib), history: newHistory()}
	b.how = lib.Listed()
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
	b.regroup()
	b.pick()
	b.followFilesView()
	return true
}

// regroup makes all that goes by the groups.
func (b *browser) regroup() {
	group := func(id string) (titles.Group, bool) {
		i := slices.IndexFunc(b.view.Groups, func(g titles.Group) bool { return g.ID == id })
		if i < 0 {
			return titles.Group{}, false
		}
		return b.view.Groups[i], true
	}
	if _, ok := group(b.how.Group); !ok {
		b.how.Group = ""
	}
	last, ok := group(b.how.Last)
	if !ok && len(b.view.Groups) > 0 {
		last = b.view.Groups[0]
	}
	b.last, b.how.Last = last, last.ID
	b.several = len(b.view.Titles)
	number := map[string]int{}
	for i := range b.view.Titles {
		number[b.view.Titles[i].Group]++
	}
	b.groups = nil
	for _, g := range b.view.Groups {
		b.groups = append(b.groups, groupLine{g, number[g.ID], slices.Contains(b.how.Folded, g.ID)})
	}
	b.ofGroup = titles.InGroup(b.view.Titles, b.how.Group)
}

// pick makes the list anew.
func (b *browser) pick() {
	key := ""
	if b.chosen {
		key = b.selected().Key
	} else {
		b.at = 0
	}
	b.counts = titles.Counts(b.ofGroup)
	b.titles = titles.Pick(b.ofGroup, b.search, b.how, b.keep)
	b.easy = -1
	if b.how.By == titles.Unsorted {
		if b.easy = slices.IndexFunc(b.titles, func(f titles.Title) bool { return f.Easy == "" }); b.easy < 0 {
			b.easy = len(b.titles)
		}
	}
	if i := slices.IndexFunc(b.titles, func(f titles.Title) bool { return f.Key == key }); i >= 0 {
		b.at = i
	}
	b.at = max(0, min(b.at, len(b.titles)-1))
}

// anew is pick after the person asked for another list: it begins at its top.
func (b *browser) anew() {
	clear(b.keep)
	b.at, b.chosen = 0, false
	b.regroup()
	b.pick()
	b.reveal++
	b.lib.KeepListed(b.how)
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

// sort goes on with a column: up, down, and not sorted by it any more.
func (b *browser) sort(by titles.Column) {
	switch {
	case b.how.By != by:
		b.how.By, b.how.Down = by, false
	case !b.how.Down:
		b.how.Down = true
	default:
		b.how.By, b.how.Down = titles.Unsorted, false
	}
	b.anew()
}

// showGroup shows the titles of one group only, or without an ID those of all.
func (b *browser) showGroup(id string) {
	if b.how.Group = id; id != "" {
		b.how.Last = id
	}
	b.anew()
}

// key does what a key or click asks for. It returns the title to open. page is how many
// titles are in sight, and clicked what the click was on. What needs the disk or the system's
// chooser is for the caller.
func (b *browser) key(key, page int, clicked string) (open *titles.Title) {
	if b.files.id != 0 {
		if open = b.filesKey(key, clicked); open == nil {
			return nil
		}
		b.keep[open.Key] = true
		b.lib.Seen(open.Key)
		return open
	}
	if b.dialog() {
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
	if key == keyOpenTitle || key == keySelectTitle || key == keyViewTitle {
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
	case keyView, keyViewTitle:
		if f := b.selected(); f.Key != "" {
			b.chosen = true
			b.openFiles(f)
		}
	case keyDone:
		if f := b.selected(); f.Key != "" {
			b.keep[f.Key], b.chosen = true, true
			b.lib.ToggleDone(f.Key)
			b.history.add(&deed{title: headingText(f.Name, f.Year), of: originals(versionPaths(&f)), text: doneText(!f.Done), done: &doneChange{f.Key, !f.Done}})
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
		if !b.empty() {
			b.finding++
		}
	case keyAddFolder:
		b.openForm("", titles.Folder{})
	case keyFolderEdit:
		if i := slices.IndexFunc(b.folders, func(f titles.FolderState) bool { return f.Path == clicked }); i >= 0 {
			b.openForm(clicked, b.folders[i].Folder)
		}
	case keyFormCancel:
		b.closeForm()
	case keyFormRemove:
		b.removeFolder()
	case keyAddGroup:
		b.openGroup(titles.Group{Kind: titles.Movies})
	case keyGroupEdit:
		if i := slices.IndexFunc(b.view.Groups, func(g titles.Group) bool { return g.ID == clicked }); i >= 0 {
			b.openGroup(b.view.Groups[i])
		}
	case keyGroupCancel:
		b.group = groupForm{}
	case keyGroupRemove:
		b.removeGroup()
	case keyGroupShow:
		b.showGroup(clicked)
	case keyGroupFold:
		b.fold(clicked)
	case keyGotIt:
		b.how.Explained = true
		b.lib.KeepListed(b.how)
	case keyMarkedFiles:
		b.cleaning, b.only = true, onlyTitle{}
	case keyEscape:
		b.find("")
	}
	switch {
	case key >= keySortBy && key < keySortBy+len(titles.Columns):
		b.sort(titles.Columns[key-keySortBy])
	case key >= keyShowOnly && key < keyShowOnly+int(titles.Shows):
		b.how.Show = titles.Show(key - keyShowOnly)
		b.anew()
	}
	return nil
}

func (b *browser) fold(id string) {
	if i := slices.Index(b.how.Folded, id); i >= 0 {
		b.how.Folded = slices.Delete(slices.Clone(b.how.Folded), i, i+1)
	} else {
		b.how.Folded = append(slices.Clone(b.how.Folded), id)
	}
	b.regroup()
	b.lib.KeepListed(b.how)
}

// usualGroups are what a folder can go into before there is any group. The library makes the one
// that is chosen.
var usualGroups = []titles.Group{{ID: string(titles.Movies), Name: "Movies", Kind: titles.Movies}, {ID: string(titles.Generic), Name: "Generic", Kind: titles.Generic}}

// openForm opens the form for a folder. One without a group goes into the one that is shown.
func (b *browser) openForm(was string, f titles.Folder) {
	b.forms++
	form := folderForm{id: b.forms, was: was, Folder: f, groups: b.view.Groups}
	if len(form.groups) == 0 {
		form.groups = usualGroups
	}
	if form.Group == "" {
		form.Group = b.how.Last
	}
	at := max(0, slices.IndexFunc(form.groups, func(g titles.Group) bool { return g.ID == form.Group }))
	form.Group, form.Kind = form.groups[at].ID, form.groups[at].Kind
	b.form = form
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
	b.group = groupForm{}
	if b.form.id == 0 {
		b.openForm("", titles.Folder{})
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
		b.form.problem = "Type the path of a folder first, or browse for it."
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
		b.form.problem = "This folder cannot be used: " + sentence(err)
		return
	}
	name, main := "", b.form.Main
	for _, g := range b.lib.View().Groups {
		if g.ID == b.form.Group {
			name = g.Name
		}
	}
	for _, f := range b.lib.View().Folders {
		main = main || f.Group == b.form.Group && f.Main
	}
	said := fmt.Sprintf("Saved: %s, in the group %s.", b.form.Path, name)
	if !main {
		said += " This group has no main folder."
	}
	b.say(time.Now(), said)
	if i := slices.Index(b.how.Folded, b.form.Group); i >= 0 {
		b.fold(b.form.Group) // The folder is to be seen.
	}
	b.closeForm()
}

// removeFolder takes the folder of the form off the list.
func (b *browser) removeFolder() {
	if b.form.was == "" || b.form.busy {
		return
	}
	if err := b.lib.Remove(b.form.was); err != nil {
		b.form.problem = sentence(err)
		return
	}
	b.say(time.Now(), b.form.was+" is off the list. Its files stay where they are.")
	b.closeForm()
}

func (b *browser) openGroup(g titles.Group) {
	b.forms++
	b.group = groupForm{id: b.forms, Group: g}
	for _, f := range b.folders {
		if g.ID != "" && f.Group == g.ID {
			b.group.folders++
		}
	}
}

// saveGroup adds the group of the form, or changes it.
func (b *browser) saveGroup(g titles.Group) {
	f := &b.group
	if f.id == 0 {
		return
	}
	g.ID, g.Name = f.ID, strings.TrimSpace(g.Name)
	f.Group = g
	if g.Name == "" {
		f.problem = "The group needs a name."
		return
	}
	for _, o := range b.view.Groups {
		if o.ID != g.ID && strings.EqualFold(o.Name, g.Name) {
			f.problem = fmt.Sprintf("There is a group %s already.", o.Name)
			return
		}
	}
	now, err := b.lib.PutGroup(g)
	if err != nil {
		f.problem = sentence(err)
		return
	}
	b.group = groupForm{}
	b.say(time.Now(), fmt.Sprintf("Saved: the group %s.", now.Name))
	if g.ID == "" {
		b.refresh()
		b.showGroup(now.ID)
	}
}

// removeGroup takes the group of the form off the list, and its folders with it.
func (b *browser) removeGroup() {
	g := b.group.Group
	if g.ID == "" {
		return
	}
	for _, f := range b.view.Folders {
		if f.Group == g.ID {
			if err := b.lib.Remove(f.Path); err != nil {
				b.group.problem = sentence(err)
				return
			}
		}
	}
	if err := b.lib.RemoveGroup(g.ID); err != nil {
		b.group.problem = sentence(err)
		return
	}
	b.group = groupForm{}
	b.say(time.Now(), g.Name+" is off the list. Its files stay where they are.")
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
	case b.empty():
		b.middle = "No folders yet\nAdd the folders with your videos to see the titles that have more than one version.\nYou can also drop folders or files on this window."
	case len(b.titles) > 0:
	case len(b.ofGroup) > 0 && b.search != "":
		b.middle = "No title fits\nEscape shows all again."
	case len(b.ofGroup) > 0 && b.how.Show == titles.Done:
		b.middle = "Nothing is done yet\nChoose \"All\" above."
	case len(b.ofGroup) > 0:
		b.middle = "Nothing left to look at\nChoose \"All\" above."
	case looking:
		b.middle = "Looking for titles..."
	case b.how.Group != "" && !slices.ContainsFunc(b.folders, func(f titles.FolderState) bool { return f.Group == b.how.Group }):
		b.middle = "This group has no titles yet\nAdd a folder to it."
	default:
		b.middle = "No title with more than one version"
	}
	b.work = ""
	switch {
	case looking:
		b.work = "Looking for changes..."
	case b.view.Reading > 0:
		b.work = fmt.Sprintf("Finding the easy ones, %s to read", counted(b.view.Reading, "file"))
	}
	b.line = ""
	if now.Before(b.until) {
		b.line = b.message
	}
	was := b.drawn
	b.drawn = b.line + b.work + b.middle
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
	case size < 1e6:
		return tinySize
	}
	return fmt.Sprintf("%.0f MB", math.Ceil(float64(size)/1e6))
}

// tinySize is said instead of 0 or 1 MB.
const tinySize = "under 1 MB"

func firstUpper(s string) string { return strings.ToUpper(s[:1]) + s[1:] }

// aboutText is an estimated size.
func aboutText(size string) string {
	if size == tinySize {
		return size
	}
	return "about " + size
}

// folderTrouble is what is wrong with a folder, "" if nothing is.
func folderTrouble(f titles.FolderState) string {
	switch {
	case f.Looking || !f.Problem:
		return ""
	case f.Files == 0:
		return "Cannot be read"
	}
	return "Some of it cannot be read now"
}

var folderKinds = []titles.Kind{titles.Movies, titles.Generic}

// kindName is the type of a group as the form has it.
func kindName(k titles.Kind) string {
	if k == titles.Generic {
		return "Generic"
	}
	return "Movies"
}

// kindMeans says what the type of a group is for.
func kindMeans(k titles.Kind) string {
	if k == titles.Generic {
		return "Generic: files are matched by their name alone, such as encodes of your own video."
	}
	return "Movies: files are matched by IMDb ID, or by title and year."
}

// versionPaths are the files of a title, the marked ones last.
func versionPaths(t *titles.Title) (paths []string) {
	for _, f := range slices.Concat(t.Versions, t.Marked) {
		paths = append(paths, f.Path)
	}
	return paths
}
