// SPDX-License-Identifier: GPL-3.0-or-later

//go:build !windows

package inventory

import (
	"os/exec"
	"syscall"
)

// detach puts the child in its own session, so a Ctrl-C or a closed terminal
// aimed at frankenmux does not reach the comparator.
func detach(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }
