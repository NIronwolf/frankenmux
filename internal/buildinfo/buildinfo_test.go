// SPDX-License-Identifier: GPL-3.0-or-later

package buildinfo

import "testing"

func TestDefaultVersion(t *testing.T) {
	if Version != "dev" {
		t.Errorf("Version = %q, want dev", Version)
	}
}
