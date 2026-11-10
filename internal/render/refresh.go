// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl

package render

import "C"

// Legacy diagnostic link symbol. Production callbacks only mark geometry dirty;
// the independent renderer continues throughout Windows modal event dispatch.
//
//export refresh_frame
func refresh_frame() {}
