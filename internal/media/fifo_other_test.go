// SPDX-License-Identifier: GPL-3.0-or-later

//go:build !unix

package media

import "testing"

func makeFIFO(t *testing.T, dir string) (string, bool) { return "", false }
