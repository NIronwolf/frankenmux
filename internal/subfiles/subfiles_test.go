// SPDX-License-Identifier: GPL-3.0-or-later

package subfiles

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestBeside(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{
		"Amber Road.mkv": "", "Amber Road.Extended.mkv.deleteme": "", "Amber Road 2.mkv": "",
		"Amber Road.srt": "", "Amber Road.en.srt": "", "amber road.EN.Forced.ass": "", "Amber Road.eng.sdh.srt": "", "Amber Road.en.hi.vtt": "", "Amber Road.hi.srt": "",
		"Amber Road.pt-BR.srt": "", "Amber Road-fre.sup": "", "Amber Road.en.Directors notes.srt": "",
		"Amber Road.Extended.de.srt": "", "Amber Road 2.en.srt": "", "Amber Roads.en.srt": "", "Other.en.srt": "", "Amber Road.nfo": "", ".Amber Road.en.srt": "",
		"Amber Road.idx": "# VobSub index file, v7\nlangidx: 0\n\nid: en, index: 0\ntimestamp: 00:00:01:000, filepos: 000000000\ntimestamp: 00:00:03:000, filepos: 000000800\n\nid: fr, index: 1\n\nid: de, index: 2\ntimestamp: 00:00:01:000, filepos: 000001000\n",
		"Amber Road.sub": "", "Amber Road.nl.sub": "",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	at := func(name string) string { return filepath.Join(dir, name) }
	got := Beside(at("Amber Road.mkv"))
	want := []Track{
		{Path: at("Amber Road-fre.sup"), Format: "sup", Language: "fre"},
		{Path: at("Amber Road.en.Directors notes.srt"), Format: "srt", Language: "en", Title: "Directors notes"},
		{Path: at("Amber Road.en.hi.vtt"), Format: "vtt", Language: "en", SDH: true},
		{Path: at("Amber Road.en.srt"), Format: "srt", Language: "en"},
		{Path: at("Amber Road.eng.sdh.srt"), Format: "srt", Language: "eng", SDH: true},
		{Path: at("Amber Road.hi.srt"), Format: "srt", Language: "hi"},
		{Path: at("Amber Road.idx"), Format: "idx", Language: "en"},
		{Path: at("Amber Road.idx"), Index: 1, Format: "idx", Language: "de"},
		{Path: at("Amber Road.nl.sub"), Format: "sub", Language: "nl"},
		{Path: at("Amber Road.pt-BR.srt"), Format: "srt", Language: "pt", Title: "pt-BR"},
		{Path: at("Amber Road.srt"), Format: "srt"},
		{Path: at("amber road.EN.Forced.ass"), Format: "ass", Language: "en", Forced: true},
	}
	if !slices.Equal(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	// A version that is marked for deletion has another ending.
	if got := Beside(at("Amber Road.Extended.mkv.deleteme")); len(got) != 1 || got[0].Path != at("Amber Road.Extended.de.srt") {
		t.Errorf("of the marked one: %+v", got)
	}
	if got := Read(at("Amber Road.eng.sdh.srt"), "/elsewhere/Amber Road.mkv"); len(got) != 1 || got[0].Language != "eng" || !got[0].SDH {
		t.Errorf("%+v", got)
	}
	if got := Read(at("Amber Road.hi.srt"), "/elsewhere/Another Name.mkv"); len(got) != 1 || got[0].Language != "hi" || got[0].Title != "" {
		t.Errorf("%+v", got)
	}
	if got := Read(at("gone.srt"), "gone.mkv"); got != nil {
		t.Errorf("%+v", got)
	}
}
