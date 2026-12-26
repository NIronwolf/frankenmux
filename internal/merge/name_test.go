// SPDX-License-Identifier: GPL-3.0-or-later

package merge

import (
	"path/filepath"
	"strings"
	"testing"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
)

// kept is a track for a name: its version's file name and what is in it.
type kept struct {
	kind             Kind
	file             string
	codec, profile   string
	layout, language string
}

func nameFor(video media.VideoStream, picture string, tracks ...kept) string {
	p := &Plan{}
	open := func(name string) *file {
		for _, f := range p.files {
			if filepath.Base(f.Path) == name {
				return f
			}
		}
		f := &file{groups: groupsOf(name)}
		f.Path = filepath.Join("films", "A folder", name)
		p.files = append(p.files, f)
		return f
	}
	f := open(picture)
	f.media.Video = []media.VideoStream{video}
	p.Tracks = []Planned{{Track: Track{File: f.Path}, file: f, version: f}}
	for _, k := range tracks {
		f := open(k.file)
		t := Planned{Track: Track{File: f.Path, Index: len(f.media.Audio)}, Kind: k.kind, file: f, version: f}
		t.stream.Tags = map[string]string{"language": k.language}
		a := media.AudioStream{}
		a.Codec, a.ChannelLayout = media.Some(k.codec), media.Some(k.layout)
		if n := map[string]int{"mono": 1, "stereo": 2}[k.layout]; n > 0 {
			a.Channels = media.Some(n)
		}
		if k.profile != "" {
			a.Profile = media.Some(k.profile)
		}
		f.media.Audio = append(f.media.Audio, a)
		p.Tracks = append(p.Tracks, t)
	}
	return p.name()
}

func video(codec string, w, h int, kind media.Kind) media.VideoStream {
	v := media.VideoStream{Width: media.Some(w), Height: media.Some(h), BitDepth: media.Fact[int]{Value: 10, Basis: media.BasisDeclared}}
	v.Codec = media.Some(codec)
	v.Color.Class.Kind = kind
	return v
}

func TestName(t *testing.T) {
	hd := video("h264", 1920, 800, media.KindSDR)
	uhd := video("hevc", 3840, 1600, media.KindHDR10)
	dv := video("hevc", 3840, 2160, media.KindDolbyVision)
	dv.Color.DolbyVision.Value.BaseLayer = media.Some("hdr10")
	french := func(group string) kept {
		return kept{Sound, "Title (2001) {imdb-tt0000001} [Bluray-1080p][DTS 5.1][FR][x264]-" + group + ".mkv", "dts", "DTS", "5.1(side)", "fre"}
	}
	for _, c := range []struct {
		what, want string
		video      media.VideoStream
		picture    string
		tracks     []kept
	}{
		{"the issue's example", "Title (2001) {imdb-tt0000001} [Bluray-1080p][DTS 5.1][FR][x264][GroupA+GroupB]-MERGED.mkv",
			hd, "Title (2001) {imdb-tt0000001} [Bluray-1080p][AC3 5.1][HU+FR][x264]-GroupA.mkv", []kept{french("GroupB")}},
		{"parts that were not there, and an edition", "Title (2001) {imdb-tt0000001} {edition-Extended} [Remux-2160p][HDR10][TrueHD Atmos 7.1][FR+EN][x265][GroupA+GroupC+GroupB]-MERGED.mkv",
			uhd, "Title (2001) {imdb-tt0000001} {edition-Extended} [Remux-2160p][HEVC]-GroupA.mkv", []kept{
				{Sound, "Title.2001.1080p.BluRay-GroupC.mkv", "truehd", "Dolby TrueHD + Dolby Atmos", "7.1", "fra"},
				{Sound, "Title.2001.1080p.BluRay-GroupC.mkv", "ac3", "", "stereo", "eng"},
				{Subtitles, "Title.2001.1080p.BluRay.x264-GroupB.mkv", "", "", "", ""}, {Commentary, "Title (2001).mkv", "aac", "LC", "mono", "ger"}}},
		{"Atmos only if it is there, and English alone", "Title (2001) [Bluray-1080p][TrueHD 7.1][x264][GroupA]-MERGED.mkv",
			hd, "Title (2001) [Bluray-1080p][TrueHD Atmos 7.1][x264]-GroupA.mkv", []kept{{Sound, "Title (2001) [Bluray-1080p][TrueHD Atmos 7.1][x264]-GroupA.mkv", "truehd", "Dolby TrueHD", "7.1", "eng"}}},
		{"a scene name", "Title Two (2001) [Bluray-1080p][AC3 2.0][x264][GRP]-MERGED.mkv",
			hd, "Title.Two.2001.1080p.BluRay.x264-GRP.mkv", []kept{{Sound, "Title.Two.2001.1080p.BluRay.x264-GRP.mkv", "ac3", "", "stereo", "eng"}}},
		{"a merged one again", "Title (2001) [Bluray-1080p][DTS 5.1][FR][x264][GroupA+GroupC+GroupB]-MERGED.mkv",
			hd, "Title (2001) [Bluray-1080p][AAC 2.0][x264][GroupA+GroupC]-MERGED.mkv", []kept{french("GroupB")}},
		{"a merged one gives sound", "Title (2001) [WEBDL-1080p][DTS 5.1][FR][x264][GroupX+GroupA+GroupB]-MERGED.mkv",
			hd, "Title (2001) [WEBDL-1080p][EAC3 5.1][h264]-GroupX.mkv", []kept{{Sound, "Title (2001) [Bluray-1080p][DTS 5.1][FR][x264][GroupA+GroupB]-MERGED.mkv", "dts", "DTS", "5.1", "fra"}}},
		{"no group is known", "Title (2001) [DVD-1080p][x264]-MERGED.mkv", hd, "Title (2001) [DVD][x264].mkv", nil},
		{"another order and spaces, with bits", "Title (2001) - [3D] [WEBDL-2160p] [DV HDR10] [10bit] [x265] [EAC3 Atmos] [5.1] [GroupA]-MERGED.mkv",
			dv, "Title (2001) - [3D] [WEBDL-2160p] [HDR] [8bit] [x265] [AAC] [2.0]-GroupA.mkv",
			[]kept{{Sound, "Title (2001) - [3D] [WEBDL-2160p] [HDR] [8bit] [x265] [AAC] [2.0]-GroupA.mkv", "eac3", "Dolby Digital Plus + Dolby Atmos", "5.1(side)", "eng"}}},
		{"signs that Windows does not take", "Title - Again (2001) [Bluray-1080p][DTS-HD MA 5.1][x264]-MERGED.mkv",
			hd, "Title: Again? (2001) [Bluray-1080p][x264].mkv", []kept{{Sound, "b.mkv", "dts", "DTS-HD MA", "5.1", "eng"}}},
		{"always x265", "Title (2001) [WEBDL-2160p][HDR10][x265][GroupA]-MERGED.mkv", uhd, "Title (2001) [WEBDL-2160p][HDR10][h265]-GroupA.mkv", nil},
		{"and x264", "Title (2001) [WEBDL-1080p][x264][GroupA]-MERGED.mkv", hd, "Title.2001.1080p.WEB-DL.H.264-GroupA.mkv", nil},
		{"a merged one that lost its groups", "Title (2001) [Bluray-1080p][x264]-MERGED.mkv", hd, "Title (2001) [Bluray-1080p][AVC]-MERGED.mkv", nil},
		{"the size is that of the picture", "Title (2001) [WEBDL-720p][x264][GroupA]-MERGED.mkv", video("h264", 1280, 536, media.KindSDR), "Title (2001) [WEBDL-1080p][HDR10][x264]-GroupA.mkv", nil},
		{"groups with a dash", "Title (2001) [Bluray-1080p][DTS 5.1][FR][x264][WvF-FTP+D-Z0N3]-MERGED.mkv",
			hd, "Title (2001) [Bluray-1080p][EAC3 5.1][DE+EN][h264]-WvF-FTP.mkv", []kept{french("D-Z0N3")}},
		{"a merged one with such groups", "Title (2001) [Bluray-1080p][DTS 5.1][FR][x264][WvF-FTP+D-Z0N3+GroupB]-MERGED.mkv",
			hd, "Title (2001) [Bluray-1080p][x264][WvF-FTP+D-Z0N3]-MERGED.mkv", []kept{french("GroupB")}},
		{"DTS 96/24", "Title (2001) [Bluray-1080p][DTS 96+24 5.1][x264]-MERGED.mkv",
			hd, "Title (2001) [Bluray-1080p][AC3 2.0][x264].mkv", []kept{{Sound, "b.mkv", "dts", "DTS 96/24", "5.1", "eng"}}},
	} {
		got := nameFor(c.video, c.picture, c.tracks...)
		if got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.what, got, c.want)
		}
		if err := CheckName(got); err != nil {
			t.Errorf("%s: %v", c.what, err)
		}
	}
}

// Every sound format as a library manager writes it is known, so that it gets replaced.
func TestSoundWords(t *testing.T) {
	for _, format := range []string{"TrueHD Atmos", "TrueHD", "FLAC", "DTS-X", "DTS-HD MA", "DTS-ES", "DTS-HD HRA", "DTS Express", "DTS 96+24", "DTS 96-24", "DTS",
		"EAC3 Atmos", "EAC3", "AC3", "HE-AAC", "xHE-AAC", "AAC", "MP3", "MP2", "Opus", "PCM", "Vorbis", "WMA", "alac", "mlp", "DDP", "DD+", "E-AC-3", "DTS-HD"} {
		for _, name := range []string{"Title (2001) [Bluray-1080p][" + format + " 7.1][x264].mkv", "Title (2001) [Bluray-1080p][" + format + "][x264].mkv"} {
			got := nameFor(video("h264", 1920, 800, media.KindSDR), name, kept{Sound, "b.mkv", "eac3", "", "5.1", "eng"})
			if want := "Title (2001) [Bluray-1080p][EAC3 5.1][x264]-MERGED.mkv"; got != want {
				t.Errorf("%s: %s", name, got)
			}
		}
	}
}

func TestGroups(t *testing.T) {
	for name, want := range map[string]string{
		"Title (2001) [Bluray-1080p][x264]-GroupA.mkv":           "GroupA",
		"Title (2001) [Bluray-1080p][x264]-GroupA.mkv.deleteme":  "GroupA",
		"Title (2001) [Bluray-1080p][x264][A1+B2+FR]-MERGED.mkv": "A1 B2 FR",
		"Title (2001) [Bluray-1080p][x264][FR]-MERGED.mkv":       "FR",
		"Title (2001) [Bluray-1080p][DTS 5.1][x264]-MERGED.mkv":  "",
		"Title.2001.1080p.WEB-DL.mkv":                            "",
		"Title.mkv":                                              "",
	} {
		if got := strings.Join(groupsOf(name), " "); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
}

func TestCheckName(t *testing.T) {
	for name, want := range map[string]string{
		"Title (2001) [x264]-MERGED.mkv":  "",
		"Title.mp4":                       "must end with .mkv",
		".mkv":                            "needs a name",
		"":                                "needs a name",
		"a/b.mkv":                         "cannot have / in it",
		"a\\b.mkv":                        "cannot have \\ in it",
		"What?.mkv":                       "cannot have ? in it",
		"Title .mkv":                      "cannot end with",
		"con.mkv":                         "Windows keeps",
		"LPT1.x.mkv":                      "Windows keeps",
		"Contact.mkv":                     "",
		strings.Repeat("é", 122) + ".mkv": "too long. Take out about 2 signs",
	} {
		err := CheckName(name)
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%q: %v, want %q", name, err, want)
		}
	}
}
