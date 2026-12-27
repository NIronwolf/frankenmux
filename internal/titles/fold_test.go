// SPDX-License-Identifier: GPL-3.0-or-later

package titles

import (
	"slices"
	"testing"
)

func TestFold(t *testing.T) {
	for name, want := range map[string]string{
		"Winter": "winter", "Černý": "cerny", "C\u030cerny\u0301": "cerny", "Éclair Łódź": "eclair lodz", "Smørrebrød": "smorrebrod", "Straße": "strasse", "映画": "映画",
	} {
		if got := fold(name); got != want {
			t.Errorf("%q: %q, not %q", name, got, want)
		}
	}
	marked := []Marked{{Name: "Winter"}, {Name: "Černý"}, {Name: "Dawn"}, {Name: "Cat"}}
	sortMarked(marked)
	if !slices.EqualFunc(marked, []string{"Cat", "Černý", "Dawn", "Winter"}, func(m Marked, s string) bool { return m.Name == s }) {
		t.Errorf("sorted as %+v", marked)
	}
	for _, search := range []string{"cerny", "Černý"} {
		if got := Pick([]Title{{Name: "Winter", match: fold("Winter")}, {Name: "Černý", match: fold("Černý")}}, search, Listing{}, nil); len(got) != 1 || got[0].Name != "Černý" {
			t.Errorf("%q finds %+v", search, got)
		}
	}
}
