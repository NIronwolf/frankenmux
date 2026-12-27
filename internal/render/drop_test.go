// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl

package render

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestReadDrop(t *testing.T) {
	dir := t.TempDir()
	make := func(name string, args ...string) string {
		t.Helper()
		p := filepath.Join(dir, name)
		if b, err := exec.Command("ffmpeg", append(append([]string{"-v", "error"}, args...), p)...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, b)
		}
		return p
	}
	name := `Été [1978] "映画" 100%.mkv`
	if runtime.GOOS == "windows" { // It allows no double quote in a name.
		name = strings.ReplaceAll(name, `"`, "")
	}
	film := make(name, "-f", "lavfi", "-i", "testsrc=s=64x36:d=1")
	photo := make("photo.jpg", "-f", "lavfi", "-i", "testsrc=s=64x36", "-frames:v", "1")
	png := make("photo.png", "-f", "lavfi", "-i", "testsrc=s=64x36", "-frames:v", "1")
	sound := make("sound.mka", "-f", "lavfi", "-i", "sine=d=1")
	text := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(text, []byte("no film"), 0o600); err != nil {
		t.Fatal(err)
	}
	empty := t.TempDir()
	for _, c := range []struct {
		drop  []string
		files int
		side  int
		no    string
	}{
		{[]string{film}, 1, 1, ""},
		{[]string{dir}, 1, -1, ""},
		{[]string{film, film}, 1, -1, ""},
		{[]string{text}, 0, 1, "NOT A VIDEO: A.TXT"},
		{[]string{photo}, 0, 1, "NOT A VIDEO: PHOTO.JPG"},
		{[]string{film, png, sound}, 1, -1, "2 FILES ARE NOT VIDEOS"},
		{[]string{empty}, 0, -1, "NO VIDEOS IN THIS FOLDER"},
	} {
		a := readDrop(context.Background(), dropped{c.drop, 1})
		if len(a.files) != c.files || a.side != c.side || a.no != c.no {
			t.Errorf("%q: %d files, side %d, %q", c.drop, len(a.files), a.side, a.no)
		}
		if len(a.files) > 0 && (a.files[0].path != film || a.files[0].size != [2]int{64, 36}) {
			t.Errorf("%q: read %+v", c.drop, a.files[0])
		}
	}
}
