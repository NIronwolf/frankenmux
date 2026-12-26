// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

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
	keyErase    = 259

	keyDone  = 68 // D
	keyFind  = 70 // F
	keyOrder = 83 // S
	keyShow  = 86 // V
	keyAdd   = 65 // A
	keyPaste = 1401

	// What the mouse asks for. The first two are about clickedTitle, the others have the
	// number of a folder added.
	keyOpenTitle  = 9000
	keyDoneTitle  = 9001
	keyFolderKind = 9100
	keyFolderMain = 9400
	keyFolderDrop = 9700
	mostFolders   = 300
)

// typingIn is where typed text goes.
type typingIn int

const (
	typeNothing typingIn = iota
	typeSearch
	typePath
)

// browseState is what the list shows.
type browseState struct {
	titles  []titles.Title
	at      int  // The selected one.
	chosen  bool // By the person. Until then it is the first one, whichever that is.
	reveal  int  // It is to be in sight whenever this has changed.
	folders []titles.FolderState

	search, path string
	typing       typingIn
	order        titles.Order
	show         titles.Show
	line         string // The line at the lower edge.
	middle       string // What there is instead of titles, in lines.
}

// browser is the list as the person left it. It outlives the titles that are opened.
type browser struct {
	lib  *titles.Library
	view *titles.View
	browseState
	keep map[string]bool // Titles that stay in the list whatever show says.

	message string
	until   time.Time
	drawn   string // For what line and middle were made.
}

func newBrowser(lib *titles.Library) *browser {
	b := &browser{lib: lib, keep: map[string]bool{}}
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

// key does what a key or click asks for. It returns the title to open, or the path of a
// folder to add. page is how many titles are in sight.
func (b *browser) key(key, page int, clicked string) (open *titles.Title, add string) {
	if key == keyOpenTitle || key == keyDoneTitle {
		if i := slices.IndexFunc(b.titles, func(f titles.Title) bool { return f.Key == clicked }); i >= 0 {
			b.at, b.chosen = i, true
		} else {
			return nil, ""
		}
	}
	if b.typing != typeNothing {
		text := &b.search
		if b.typing == typePath {
			text = &b.path
		}
		switch key {
		case keyErase:
			if r := []rune(*text); len(r) > 0 {
				*text = string(r[:len(r)-1])
			}
			b.typed()
			return nil, ""
		case keyEscape:
			*text = ""
			b.typed()
			b.typing = typeNothing
			return nil, ""
		case keyEnter, keyEnter2:
			if b.typing == typePath {
				add, b.path = strings.Trim(strings.TrimSpace(b.path), `"'`), ""
				b.typing = typeNothing
				return nil, add
			}
		}
	}
	switch key {
	case keyEnter, keyEnter2, keyOpenTitle:
		if f := b.selected(); f.Key != "" {
			b.typing, b.chosen = typeNothing, true
			b.keep[f.Key] = true
			b.lib.Seen(f.Key)
			return &f, ""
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
		b.typing = typeSearch
	case keyAdd:
		b.typing = typePath
	case keyOrder:
		b.order = (b.order + 1) % titles.Orders
		b.anew()
	case keyShow:
		b.show = (b.show + 1) % titles.Shows
		b.anew()
	case keyEscape:
		if b.search != "" {
			b.search = ""
			b.typed()
		}
	}
	if i := key % 100; key >= keyFolderKind && key < keyFolderDrop+mostFolders {
		if i = (key - keyFolderKind) % mostFolders; i < len(b.folders) {
			f := b.folders[i]
			switch key - i {
			case keyFolderKind:
				kind := titles.Movies
				if f.Kind == titles.Movies {
					kind = titles.Generic
				}
				b.lib.SetKind(f.Path, kind)
			case keyFolderMain:
				b.lib.SetMain(f.Path, !f.Main)
			case keyFolderDrop:
				b.lib.Remove(f.Path)
			}
		}
	}
	return nil, ""
}

// typed makes the list for another search. The selected title stays so if it is there.
func (b *browser) typed() {
	if b.typing == typePath {
		return
	}
	clear(b.keep)
	b.pick()
	b.reveal++
}

// text takes typed or pasted text.
func (b *browser) text(s string) {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	switch b.typing {
	case typeSearch:
		b.search += s
		b.chosen = false
		b.typed()
	case typePath:
		b.path += s
	}
}

// words sets the texts about the list. It reports whether they have changed.
func (b *browser) words(now time.Time) bool {
	looking := slices.ContainsFunc(b.folders, func(f titles.FolderState) bool { return f.Looking })
	b.middle = ""
	switch {
	case len(b.folders) == 0:
		b.middle = "Drop a folder with videos here\nor press A and type or paste its path. You then see the titles that have more than one version.\nFiles that you drop are opened right away."
	case len(b.titles) > 0:
	case len(b.view.Titles) > 0:
		b.middle = "No such title"
	case looking:
		b.middle = "Looking for titles..."
	default:
		b.middle = "No title with more than one version"
	}
	b.line = ""
	if len(b.folders) > 0 {
		b.line = fmt.Sprintf("%s with more than one version, of %s", counted(len(b.view.Titles), "title"), counted(b.view.Total, "title"))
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

func folderName(f titles.FolderState) string { return filepath.Base(f.Path) }

func versionPaths(t *titles.Title) []string {
	paths := make([]string, len(t.Versions))
	for i := range t.Versions {
		paths[i] = t.Versions[i].Path
	}
	return paths
}
