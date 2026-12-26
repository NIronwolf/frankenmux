// SPDX-License-Identifier: GPL-3.0-or-later

package titles

import (
	"cmp"
	"slices"
	"strings"
)

// Order is how the list is sorted, and Show which titles are in it.
type (
	Order int
	Show  int
)

const (
	EasyFirst Order = iota
	MostVersions
	MostSpace
	Orders // How many there are.
)

const (
	All Show = iota
	NotSeen
	Done
	Shows
)

func (o Order) String() string {
	return [...]string{"Easy ones first", "Most versions first", "Most space first"}[o]
}

func (s Show) String() string { return [...]string{"All titles", "Not looked at yet", "Done"}[s] }

// Pick is the titles that have every word of search, sorted. Those in keep are there
// whatever show says, so that a title does not go away under the person's hands.
func Pick(titles []Title, search string, order Order, show Show, keep map[string]bool) []Title {
	words := strings.Fields(strings.ToLower(search))
	var out []Title
next:
	for _, f := range titles {
		if !keep[f.Key] && (show == NotSeen && (f.Seen || f.Done) || show == Done && !f.Done) {
			continue
		}
		for _, w := range words {
			if !strings.Contains(f.match, w) {
				continue next
			}
		}
		out = append(out, f)
	}
	slices.SortStableFunc(out, func(a, b Title) int { // Else they stay by title.
		switch order {
		case MostVersions:
			return cmp.Compare(len(b.Versions), len(a.Versions))
		case MostSpace:
			return cmp.Compare(b.Size, a.Size)
		}
		if (a.Easy != "") != (b.Easy != "") {
			if a.Easy != "" {
				return -1
			}
			return 1
		}
		return 0
	})
	return out
}
