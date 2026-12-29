// SPDX-License-Identifier: GPL-3.0-or-later

package building

import (
	"path/filepath"
	"strings"
)

// onOtherDisks reports whether moving a file from one folder to the other copies it.
func onOtherDisks(a, b string) bool {
	return !strings.EqualFold(filepath.VolumeName(a), filepath.VolumeName(b))
}
