// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// TestDeferPolicy runs the C boundary tests for the Windows steady-playback hold
// window (1 ms exclusive .. 250 ms inclusive on the nanosecond clock) and its
// first-sample probe. The arithmetic lives in defer_policy.h so it can be tested
// without libmpv or a GL context, on any host.
func TestDeferPolicy(t *testing.T) {
	cc, err := exec.LookPath("cc")
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("C compiler required for defer policy regression in CI")
		}
		t.Skip("C compiler unavailable")
	}
	for _, platform := range []string{"linux", "windows"} {
		t.Run(platform, func(t *testing.T) {
			if platform == "linux" && runtime.GOOS == "windows" {
				t.Skip("non-Win32 branch needs a non-Windows C toolchain")
			}
			name := "defer-test"
			if runtime.GOOS == "windows" {
				name += ".exe"
			}
			binary := filepath.Join(t.TempDir(), name)
			// The header is platform independent; both defines prove that.
			args := []string{"-std=c99", "-Wall", "-Wextra", "-Werror", "-I.", "testdata/defer_policy.c", "-o", binary}
			if platform == "windows" {
				args = append(args, "-D_WIN32")
			} else {
				args = append(args, "-U_WIN32")
			}
			if out, err := exec.Command(cc, args...).CombinedOutput(); err != nil {
				t.Fatalf("compile: %v\n%s", err, out)
			}
			if out, err := exec.Command(binary).CombinedOutput(); err != nil {
				t.Fatalf("defer policy: %v\n%s", err, out)
			}
		})
	}
}
