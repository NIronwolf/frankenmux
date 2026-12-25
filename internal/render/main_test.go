// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl

package render

import (
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	code := 0
	// Nothing a test plays reaches the machine's sound output.
	testPlayer = func(int) [][2]string { return [][2]string{{"ao", "null"}} }
	_ = Main(func() error { code = m.Run(); guiMediaCleanup(); return nil })
	os.Exit(code)
}

func TestRejectMainOnWorker(t *testing.T) {
	if err := Main(func() error { t.Error("wrong-thread dispatcher accepted"); return nil }); err == nil {
		t.Fatal("missing startup-thread guard")
	}
}
