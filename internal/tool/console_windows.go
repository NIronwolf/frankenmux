// SPDX-License-Identifier: GPL-3.0-or-later

package tool

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// hideConsole is needed because the program has no console that a command could share, so
// Windows would open a new one for each.
func hideConsole(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
}
