// SPDX-License-Identifier: GPL-3.0-or-later

package titles

import (
	"path/filepath"
	"testing"
)

func TestReadName(t *testing.T) {
	for name, want := range map[string]Release{
		"Amber Road (2001) {imdb-tt0000001} {edition-Extended} [Bluray-1080p][HDR][DTS 5.1][FR][x264]-Grp.mkv": {"Blu-ray", "Extended", "Grp"},
		"Amber.Road.2001.Extended.1080p.WEB-DL.DDP5.1.H264-GRP.mkv":                                            {"WEB-DL", "Extended", "GRP"},
		"Amber Road (2001) [Remux-2160p][DV HDR10][TrueHD 7.1]-Grp.mkv.deleteme":                               {"Remux", "", "Grp"},
		"Amber.Road.2001.2160p.UHD.BluRay.REMUX.DTS-HD.MA.5.1-GRP (2).mkv":                                     {"Remux", "", "GRP"},
		"Amber Road (2001) WEBDL-1080p.mkv":                                                                    {"WEB-DL", "", ""},
		"Amber Road (2001) WEBRip-720p Proper.mkv":                                                             {"WEBRip", "", ""},
		"Amber.Road.2001.1080p.WEB.H264-GRP.mkv":                                                               {"WEB", "", "GRP"},
		"Amber Road (2001) HDTV-720p.mkv":                                                                      {"HDTV", "", ""},
		"Amber Road (2001) DVD.mkv":                                                                            {"DVD", "", ""},
		"Amber Road (2001) [SDTV][MP3 2.0][XviD].avi":                                                          {"SDTV", "", ""},
		"Amber.Road.2001.DVDRip.x264.mkv":                                                                      {"DVD", "", ""},
		"Amber.Road.2001.Directors.Cut.Remastered.1080p.Blu-Ray.mkv":                                           {"Blu-ray", "Director's Cut, Remastered", ""},
		"Amber Road (2001) {edition-Director's Cut} [HDTV-1080p].mkv":                                          {"HDTV", "Director's Cut", ""},
		"Amber.Road.1080p.BluRay-GRP.mkv":                                                                      {"Blu-ray", "", "GRP"},
		"Amber Road (2001) 1080p BluRay DTS x265 -GRP.mkv":                                                     {"Blu-ray", "", "GRP"},
		"Amber Road (2001) [WEBDL-1080p][AAC 2.0] -Grp.mkv.deleteme":                                           {"WEB-DL", "", "Grp"},
		"Amber Road (2001) [Bluray-1080p][EAC3 5.1][DE+EN][h264]-GrpA-FTP.mkv":                                 {"Blu-ray", "", "GrpA-FTP"},
		"Amber Road (2001) [Bluray-1080p][x264]-D-Z0N3.mkv":                                                    {"Blu-ray", "", "D-Z0N3"},
		"Amber Road (2001) [Bluray-1080p][x264] -A-B-C.mkv":                                                    {"Blu-ray", "", "A-B-C"},
		"Amber.Road.2001.1080p.BluRay.x264-D-Z0N3.mkv":                                                         {"Blu-ray", "", "D-Z0N3"},
		"Amber.Road.2001.1080p.BluRay.DTS-HD-GRP.mkv":                                                          {"Blu-ray", "", "GRP"},
		"Amber.Road.2001.1080p.BluRay.x264-Part-GRP.mkv":                                                       {"Blu-ray", "", "GRP"},
		// What looks like something and is not.
		"Amber Road (2001) [WEBDL-1080p]-2024-05-12.mkv": {"WEB-DL", "", ""},
		"Amber Road (2001) 1080p - Part.mkv":             {},
		"Amber Road (2001) 1080p x264 -Part 2.mkv":       {},
		"Amber Road (2001) 1080p  -Part.mkv":             {},
		"Amber.Road.2001.1080p.WEB-DL.mkv":               {"WEB-DL", "", ""},
		"Amber.Road.2001.1080p.BluRay.DTS-HD.mkv":        {"Blu-ray", "", ""},
		"The Extended Web of Dvd (2001) 1080p.mkv":       {},
		"Amber Road (2001) - Part-Two.mkv":               {},
		"Amber Road (2001) 1080p 2024-05-12.mkv":         {},
		"harbor-live crf18.mkv":                          {},
		"clip.mkv":                                       {},
	} {
		if got := ReadName(filepath.Join("d", name)); got != want {
			t.Errorf("%s: got %+v, want %+v", name, got, want)
		}
	}
}

func TestNameSaysObjects(t *testing.T) {
	for name, want := range map[string][2]bool{
		"Amber Road (2001) [WEBDL-2160p][EAC3 Atmos 7.1]-Grp.mkv": {true, false},
		"Amber.Road.2001.2160p.TrueHD.Atmos.7.1.x265-GRP.mkv":     {true, false},
		"Amber.Road.2001.1080p.DTS-X.7.1.x264-GRP.mkv":            {false, true},
		"Amber.Road.2001.1080p.DTS-x264.mkv":                      {},
		"The Atmos (2001) 1080p.mkv":                              {},
		"Amber Road (2001) Atmosphere 1080p.mkv":                  {},
	} {
		if a, x := NameSaysObjects(name); a != want[0] || x != want[1] {
			t.Errorf("%s: %t, %t", name, a, x)
		}
	}
}

func TestHeading(t *testing.T) {
	listed := File{Path: "x/a.mkv", name: name{title: "Cold River", year: 2003}}
	for _, c := range []struct {
		files []File
		title string
		year  int
	}{
		{[]File{{Path: "d/Amber.Road.2001.1080p.mkv"}, {Path: "d/amber road (2001) DVD.mkv"}}, "Amber Road", 2001},
		{[]File{{Path: "d/Amber Road 1080p.mkv"}, {Path: "d/Amber Road (2001).mkv"}}, "Amber Road", 2001},
		{[]File{{Path: "d/Amber Road (2001).mkv"}, listed}, "Cold River", 2003},
		{[]File{{Path: "d/Amber Road (2001).mkv"}, {Path: "d/Amber Road (2004).mkv"}}, "", 0},
		{[]File{{Path: "Folder 2001/one.mkv"}, {Path: "Folder 2001/two.mkv"}}, "", 0},
		{[]File{{Path: "d/clip.mkv"}}, "clip", 0},
		{nil, "", 0},
	} {
		if title, year := Heading(c.files); title != c.title || year != c.year {
			t.Errorf("%+v: got %q, %d", c.files, title, year)
		}
	}
}
