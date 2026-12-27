// SPDX-License-Identifier: GPL-3.0-or-later

package reveal

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

// File opens the folder of a file in the Explorer, with the file selected.
func File(_ context.Context, path string) error {
	if strings.ContainsRune(path, '"') { // No name can have one.
		return errors.New("This is not the name of a file")
	}
	cmd := exec.Command("explorer.exe")
	// The Explorer reads its command line itself, and wants the quotes behind the comma.
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `explorer.exe /select,"` + filepath.Clean(path) + `"`}
	if err := cmd.Start(); err != nil {
		return ErrMissing
	}
	go cmd.Wait() // Its exit code says nothing.
	return nil
}
