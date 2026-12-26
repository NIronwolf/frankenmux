// SPDX-License-Identifier: GPL-3.0-or-later

//go:build !windows

package opening

import "errors"

var errNotWindows = errors.New("only for Windows; on Linux use make install-desktop and make uninstall-desktop")

func Register() error   { return errNotWindows }
func Unregister() error { return errNotWindows }
