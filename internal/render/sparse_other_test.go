// SPDX-License-Identifier: GPL-3.0-or-later

//go:build !windows

package render

import "os"

// sparse has nothing to do: a file that is only made longer takes no room.
func sparse(*os.File) error { return nil }
