// SPDX-License-Identifier: GPL-3.0-or-later

//go:build !linux && !windows

package cleanup

import (
	"errors"
	"os"
	"syscall"
)

func renameNew(from, to string) error { return renameChecked(from, to) }

const errOtherDisk = syscall.EXDEV

func otherDisk(err error) bool { return errors.Is(err, errOtherDisk) }

func inUse(error) bool { return false }

func forget(*os.File) {}
