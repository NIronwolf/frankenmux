// SPDX-License-Identifier: GPL-3.0-or-later

//go:build !linux && !darwin && !windows

package cache

// remoteReason cannot tell on this OS.
func remoteReason(dir string) string { return "" }
