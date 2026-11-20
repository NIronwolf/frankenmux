// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// TestSwapStats runs the C tests for the --profile swap statistics: nearest-rank
// percentiles, strict threshold boundaries and overflow (swap_stats.h), without a
// GL context.
func TestSwapStats(t *testing.T) {
	cc, err := exec.LookPath("cc")
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("C compiler required for swap stats regression in CI")
		}
		t.Skip("C compiler unavailable")
	}
	for _, platform := range []string{"linux", "windows"} {
		t.Run(platform, func(t *testing.T) {
			if platform == "linux" && runtime.GOOS == "windows" {
				t.Skip("non-Win32 branch needs a non-Windows C toolchain")
			}
			name := "swap-stats-test"
			if runtime.GOOS == "windows" {
				name += ".exe"
			}
			binary := filepath.Join(t.TempDir(), name)
			// The header is platform independent; both defines prove that.
			args := []string{"-std=c99", "-Wall", "-Wextra", "-Werror", "-I.", "testdata/swap_stats.c", "-o", binary}
			if platform == "windows" {
				args = append(args, "-D_WIN32")
			} else {
				args = append(args, "-U_WIN32")
			}
			if out, err := exec.Command(cc, args...).CombinedOutput(); err != nil {
				t.Fatalf("compile: %v\n%s", err, out)
			}
			if out, err := exec.Command(binary).CombinedOutput(); err != nil {
				t.Fatalf("swap stats: %v\n%s", err, out)
			}
		})
	}
}
