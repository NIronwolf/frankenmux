// SPDX-License-Identifier: GPL-3.0-or-later

package merge

import (
	"testing"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
)

func TestSaysDamage(t *testing.T) {
	r := newReading(&file{media: media.Source{}}, nil)
	for line, want := range map[string]bool{
		"[in#0 @ 0x55] [error] Referenced QT chapter track not found": false,
		"[in#0 @ 0x55] [error] something else":                        true,
		"[in#0 @ 0x55] [warning] something else":                      false,
	} {
		if got := r.isDamage(line); got != want {
			t.Errorf("%s: %t", line, got)
		}
	}
}
