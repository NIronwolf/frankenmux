// SPDX-License-Identifier: GPL-3.0-or-later

package sqlitex

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRemoteReasonPathShapes(t *testing.T) {
	local := filepath.VolumeName(os.TempDir()) // the temp dir's drive is assumed local
	for _, c := range []struct {
		dir    string
		remote bool
	}{
		{`\\host\share\dir`, true},
		{`//host/share/dir`, true},
		{`\\?\UNC\host\share\dir`, true},
		{`\\.\UNC\host\share\dir`, true},
		{local + `\`, false},
		{`\\?\` + local + `\dir`, false},
		{`\\.\` + local + `\dir`, false},
	} {
		if got := remoteReason(c.dir) != ""; got != c.remote {
			t.Errorf("%q: remote %v, want %v", c.dir, got, c.remote)
		}
	}
}
