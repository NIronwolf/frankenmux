// SPDX-License-Identifier: GPL-3.0-or-later

package titles

import (
	"cmp"
	"path/filepath"
	"slices"
	"strings"
)

// Column is what the list is sorted by, and Show which titles are in it.
type (
	Column string
	Show   int
)

const (
	Unsorted   Column = "" // The easy ones first, then by title.
	ByTitle    Column = "title"
	ByVersions Column = "versions"
	BySize     Column = "size"
	ByStatus   Column = "status"
	ByEasy     Column = "easy"
)

// Columns are those that can be sorted by, in their order.
var Columns = []Column{ByTitle, ByVersions, BySize, ByStatus, ByEasy}

const (
	All Show = iota
	NotSeen
	Done
	Shows // How many there are.
)

func (s Show) String() string { return [...]string{"All", "Not looked at", "Done"}[s] }

// Listing is how the person has the list. It is kept from run to run.
type Listing struct {
	By        Column   `json:"by,omitempty"`
	Down      bool     `json:"down,omitempty"` // The largest first.
	Show      Show     `json:"show,omitempty"`
	Group     string   `json:"group,omitempty"`  // Only the titles of this one; "" for all.
	Last      string   `json:"last,omitempty"`   // The group that was shown last.
	Folded    []string `json:"folded,omitempty"` // Groups whose folders are not shown.
	Explained bool     `json:"explained,omitempty"`
}

func (l *Library) listedPath() string { return filepath.Join(l.o.Data, "list.json") }

// Listed is what KeepListed has kept, also from an earlier run.
func (l *Library) Listed() Listing {
	var v Listing
	l.load(l.listedPath(), &v)
	if v.By != Unsorted && !slices.Contains(Columns, v.By) {
		v.By = Unsorted
	}
	if v.Show < 0 || v.Show >= Shows {
		v.Show = All
	}
	return v
}

func (l *Library) KeepListed(v Listing) { l.save(l.listedPath(), v) }

// Status is how far the person is with a title: 0 it was never opened, 1 it was, 2 it is done.
func (t *Title) Status() int {
	switch {
	case t.Done:
		return 2
	case t.Seen:
		return 1
	}
	return 0
}

// Count is how many versions there are, those marked for deletion too.
func (t *Title) Count() int { return len(t.Versions) + len(t.Marked) }

// in reports whether show has the title.
func (t *Title) in(show Show) bool {
	switch show {
	case NotSeen:
		return t.Status() == 0
	case Done:
		return t.Done
	}
	return true
}

// Counts is how many of the titles each Show has.
func Counts(titles []Title) (n [Shows]int) {
	for i := range titles {
		for s := range Shows {
			if titles[i].in(s) {
				n[s]++
			}
		}
	}
	return n
}

// Pick is the titles that have every word of search, sorted. Those in keep are there
// whatever Show says, so that a title does not go away under the person's hands. The titles are to
// be sorted by name, and of one group already (InGroup).
func Pick(titles []Title, search string, how Listing, keep map[string]bool) []Title {
	words := strings.Fields(fold(search))
	at := make([]int, 0, len(titles)) // Sorting these is quicker than sorting titles.
next:
	for i := range titles {
		if t := &titles[i]; !keep[t.Key] && !t.in(how.Show) {
			continue
		}
		for _, w := range words {
			if !strings.Contains(titles[i].match, w) {
				continue next
			}
		}
		at = append(at, i)
	}
	last := func(is bool) int { // What does not have it comes last, whichever way it is sorted.
		if is {
			return 1
		}
		return 0
	}
	slices.SortStableFunc(at, func(i, j int) int { // Else they stay by title.
		a, b, by := &titles[i], &titles[j], 0
		switch how.By {
		case Unsorted:
			return cmp.Compare(last(a.Easy == ""), last(b.Easy == ""))
		case ByTitle:
			by = cmp.Compare(i, j)
		case ByVersions:
			by = cmp.Compare(a.Count(), b.Count())
		case BySize:
			by = cmp.Compare(a.Size, b.Size)
		case ByStatus:
			by = cmp.Compare(a.Status(), b.Status())
		case ByEasy:
			if (a.Easy == "") != (b.Easy == "") {
				return cmp.Compare(last(a.Easy == ""), last(b.Easy == ""))
			}
			by = strings.Compare(a.Note, b.Note)
		}
		if how.Down {
			by = -by
		}
		return by
	})
	out := make([]Title, len(at))
	for i, j := range at {
		out[i] = titles[j]
	}
	return out
}
