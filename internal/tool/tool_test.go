// SPDX-License-Identifier: GPL-3.0-or-later

package tool

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// The program beside ours comes before the one in the PATH, which comes when there is none.
func TestFindOrder(t *testing.T) {
	file := "ffprobe"
	if runtime.GOOS == "windows" {
		file += ".exe"
	}
	beside, path := t.TempDir(), t.TempDir()
	t.Setenv("PATH", path)
	put := func(p string) string {
		t.Helper()
		if err := os.WriteFile(p, nil, 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	inPath := put(filepath.Join(path, file))
	if got := exec.Command(find(beside, "ffprobe")).Path; got != inPath {
		t.Errorf("with none beside: %q, want %q", got, inPath)
	}
	// A folder of that name is not the program.
	if err := os.Mkdir(filepath.Join(beside, file), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := exec.Command(find(beside, "ffprobe")).Path; got != inPath {
		t.Errorf("with a folder beside: %q, want %q", got, inPath)
	}
	if err := os.Remove(filepath.Join(beside, file)); err != nil {
		t.Fatal(err)
	}
	want := put(filepath.Join(beside, file))
	if got := exec.Command(find(beside, "ffprobe")).Path; got != want {
		t.Errorf("with one beside: %q, want %q", got, want)
	}
	if given := filepath.Join(path, "ffprobe"); find(beside, given) != given {
		t.Errorf("a given path became %q", find(beside, given))
	}
}

func TestHelperProcess(t *testing.T) {
	if os.Getenv("FRANKENMUX_TOOL_HELPER") == "" {
		t.Skip("helper")
	}
	io.Copy(os.Stdout, os.Stdin)
	os.Exit(0)
}

// Command looks beside this test program first, and the command's pipes work.
func TestCommand(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	name := filepath.Base(exe)
	if runtime.GOOS == "windows" {
		name = name[:len(name)-len(".exe")]
	}
	cmd := Command(t.Context(), name, "-test.run=^TestHelperProcess$")
	if cmd.Path != exe {
		t.Fatalf("it would start %q, want %q", cmd.Path, exe)
	}
	cmd.Env = append(os.Environ(), "FRANKENMUX_TOOL_HELPER=1")
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	go func() { io.WriteString(in, "through"); in.Close() }()
	if out, err := cmd.Output(); err != nil || string(out) != "through" {
		t.Fatalf("%q, %v", out, err)
	}
}
