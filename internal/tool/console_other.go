// SPDX-License-Identifier: GPL-3.0-or-later

//go:build !windows

package tool

import "os/exec"

func hideConsole(*exec.Cmd) {}
