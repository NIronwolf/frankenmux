// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func TestRefreshEventBurst(t *testing.T) {
	cc, err := exec.LookPath("cc")
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("C compiler required for callback policy regression in CI")
		}
		t.Skip("C compiler unavailable")
	}
	for _, platform := range []string{"linux", "windows"} {
		t.Run(platform, func(t *testing.T) {
			if platform == "linux" && runtime.GOOS == "windows" {
				// MinGW headers reject a non-Win32 target; Linux hosts cover it.
				t.Skip("non-Win32 branch needs a non-Windows C toolchain")
			}
			name := "refresh-test"
			if runtime.GOOS == "windows" {
				name += ".exe"
			}
			binary := filepath.Join(t.TempDir(), name)
			args := []string{"-std=c99", "-Wall", "-Wextra", "-Werror", "-I.", "testdata/refresh_policy.c", "-o", binary}
			if platform == "windows" {
				args = append(args, "-D_WIN32")
			} else {
				args = append(args, "-U_WIN32")
			}
			if out, err := exec.Command(cc, args...).CombinedOutput(); err != nil {
				t.Fatalf("compile: %v\n%s", err, out)
			}
			if out, err := exec.Command(binary).CombinedOutput(); err != nil {
				t.Fatalf("burst: %v\n%s", err, out)
			}
		})
	}
}
