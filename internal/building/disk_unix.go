// SPDX-License-Identifier: GPL-3.0-or-later

//go:build !windows

package building

import (
	"os"
	"syscall"
)

// onOtherDisks reports whether moving a file from one folder to the other copies it.
func onOtherDisks(a, b string) bool {
	x, errA := os.Stat(a)
	y, errB := os.Stat(b)
	if errA != nil || errB != nil {
		return false
	}
	s, ok := x.Sys().(*syscall.Stat_t)
	t, also := y.Sys().(*syscall.Stat_t)
	return ok && also && s.Dev != t.Dev
}
