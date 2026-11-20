// SPDX-License-Identifier: GPL-3.0-or-later

//go:build windows

package inventory

import (
	"os/exec"
	"syscall"
)

const (
	createNewProcessGroup = 0x00000200
	detachedProcess       = 0x00000008
)

// detach starts the child without frankenmux's console and in its own process
// group, so a Ctrl-C aimed at frankenmux does not reach the comparator.
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNewProcessGroup | detachedProcess}
}
