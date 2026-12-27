// SPDX-License-Identifier: GPL-3.0-or-later

// Package reveal shows a file in the file manager of the desktop. It changes nothing.
package reveal

import "errors"

// ErrMissing says that no file manager was found.
var ErrMissing = errors.New("No file manager was found on this computer")
