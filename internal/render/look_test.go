// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/titles"
)

// The colors are all in look.go, so that a change of the look is made in one place.
func TestColorsInOnePlace(t *testing.T) {
	files, err := filepath.Glob("imgui_*.go")
	if err != nil || len(files) < 10 {
		t.Fatal(files, err)
	}
	color := regexp.MustCompile(`NewVec4\(\s*-?[0-9.]|\brgb\(|ColorU32Vec4\(imgui\.NewVec4|0x[0-9a-fA-F]{6}\b`)
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") || f == "imgui_spike.go" {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(b), "\n") {
			if color.MatchString(line) {
				t.Errorf("%s:%d has a color of its own: %s", f, i+1, strings.TrimSpace(line))
			}
		}
	}
}

func TestEveryTagIsExplained(t *testing.T) {
	// known has the tag in the table by its own name, not only what is said of any other of its kind.
	explained := func(tag cardTag, known bool) {
		t.Helper()
		lines := tag.about()
		if len(lines) == 0 {
			t.Errorf("nothing says what %q is", tag.text)
		}
		for _, l := range lines {
			if l.name == "" || !strings.HasSuffix(l.says, ".") && !strings.Contains(l.says, "\n") || strings.Contains(l.says, "{") {
				t.Errorf("%q: %q", tag.text, l)
			}
			if known && (l.says == tagAbout[unknownTag[tag.kind]] || l.says == tagAbout["Other channels"]) {
				t.Errorf("%q has no sentence of its own", l.name)
			}
		}
	}
	name := func(quality string) cardTag {
		return cardTag{kind: tagSource, text: titles.ReadName("d/Film (2001) [" + quality + "-1080p]-GRP.mkv").Source}
	}
	for _, q := range []string{"Remux", "Bluray", "WEBDL", "WEBRip", "HDTV", "SDTV", "DVD"} {
		explained(name(q), true)
	}
	explained(cardTag{kind: tagSource, text: "WEB"}, false)
	for _, e := range []string{"Directors Cut", "Final Cut", "Theatrical", "Extended", "Unrated", "Uncut", "Special Edition", "Ultimate Cut", "Collectors Edition", "Anniversary Edition", "Criterion", "Remastered", "IMAX", "Open Matte", "Extended Remastered"} {
		edition := titles.ReadName("d/Film (2001) " + e + " [Bluray-1080p].mkv").Edition
		if edition == "" {
			t.Errorf("no edition in %q", e)
		}
		for _, part := range strings.Split(edition, ", ") {
			if tagAbout[part] == "" {
				t.Errorf("nothing says what %q is", part)
			}
		}
		explained(cardTag{kind: tagEdition, text: edition}, false)
	}
	explained(cardTag{kind: tagEdition, text: "Something of its own"}, false)
	for _, k := range []media.Kind{media.KindSDR, media.KindHDR10, media.KindHLG, media.KindPQ, media.KindHDR10Plus, media.KindDolbyVision} {
		explained(cardTag{kind: tagRange, text: kindNames[k]}, true)
	}
	for _, c := range []string{"hevc", "h264", "av1", "vp9", "vc1", "mpeg2video", "mpeg4"} {
		var v media.VideoStream
		v.Codec = media.Some(c)
		explained(cardTag{kind: tagCodec, text: codecName(v)}, true)
	}
	explained(cardTag{kind: tagCodec, text: "THEORA"}, false)
	for _, k := range soundKinds {
		for _, objects := range []string{"", dolbyAtmos, dtsX} {
			for _, tag := range (soundFormat{soundKind: k, objects: objects, said: dolbyAtmos, channels: "5.1", rate: "640 kb/s"}).tags() {
				explained(tag, tag.kind == tagSound)
			}
		}
		for _, more := range []string{"", " Mono", " Stereo", " 2.1", " 3.0", " 4.0", " 5.0", " 5.1", " 6.1", " 7.1", " 5.1 +2 more"} {
			explained(cardTag{kind: tagSound, text: k.short + more}, true)
		}
		explained(cardTag{kind: tagSound, text: k.short + " 12 channels"}, false)
	}
	explained(cardTag{kind: tagSound, text: "No sound"}, true)
	explained(cardTag{kind: tagSound, text: "COOK 5.1"}, false)
	for _, kinds := range []map[string]subtitleKind{subtitleKinds, separateKinds} {
		for _, k := range kinds {
			for _, tag := range (subtitleIs{subtitleKind: k, forced: true, sdh: true, file: "a/b.srt"}).tags() {
				explained(tag, true)
			}
		}
	}
	explained(cardTag{kind: tagSubtitles, text: "ARIB_CAPTION"}, false)
	for _, tag := range []cardTag{{kind: tagOther, text: "Commentary"}, {kind: tagState, text: "Default"}, {kind: tagGroup, text: "GRP"}, objectsSaidTag(dtsX, "The file name")} {
		explained(tag, false)
	}
	// As the names of files have them, in the form for the final file.
	for text, want := range map[string]string{
		"TrueHD Atmos 7.1": "TrueHD|Atmos|7.1", "DTS-X 7.1": "DTS-X|7.1", "EAC3 Atmos 5.1": "EAC3|Atmos|5.1", "AAC 1.0": "AAC|1.0", "DTS 96+24 5.1": "DTS 96+24|5.1",
	} {
		tag := cardTag{kind: tagSound, text: text}
		explained(tag, true)
		var got []string
		for _, l := range tag.about() {
			got = append(got, l.name)
		}
		if strings.Join(got, "|") != want {
			t.Errorf("%s: %q", text, got)
		}
	}
	for _, s := range []string{"x264", "x265", "AV1", "VP9", "VC1", "MPEG2", "MPEG4"} {
		explained(cardTag{kind: tagCodec, text: s}, true)
	}
	for _, s := range []string{"SRT", "PGS", "VOBSUB", "ASS", "MOV_TEXT", "WEBVTT", "DVB_SUBTITLE"} {
		explained(cardTag{kind: tagSubtitles, text: s}, true)
	}
}

func TestSizeOfPicture(t *testing.T) {
	for size, want := range map[[2]int]struct {
		of  string
		cut bool
	}{
		{3840, 2160}: {"UHD", false}, {3840, 1600}: {"UHD", true}, {2880, 2160}: {"UHD", true},
		{3996, 2160}: {"4K", false}, {4096, 1716}: {"4K", false}, {4096, 2160}: {"4K", false},
		{1998, 1080}: {"2K", false}, {2048, 858}: {"2K", false}, {2560, 1080}: {"Other size", false},
		{1920, 1080}: {"1080p", false}, {1920, 1088}: {"1080p", false}, {1920, 804}: {"1080p", true}, {1440, 1080}: {"1080p", true},
		{1280, 720}: {"720p", false}, {1280, 536}: {"720p", true}, {960, 720}: {"720p", true},
		{720, 576}: {"576p", false}, {720, 480}: {"480p", false}, {640, 480}: {"480p", false},
		{2560, 1440}: {"Other size", false}, {640, 360}: {"Other size", false}, {7680, 4320}: {"Other size", false},
	} {
		var v media.VideoStream
		v.Width, v.Height = media.Some(size[0]), media.Some(size[1])
		says, cut := sizeLine(v).says, ", stored without the black bars"
		if strings.Contains(says, cut) != want.cut || strings.ReplaceAll(says, cut, "") != strings.ReplaceAll(tagAbout[want.of], "{cut}", "") {
			t.Errorf("%v: %q", size, says)
		}
	}
}
