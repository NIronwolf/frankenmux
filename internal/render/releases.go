// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"cmp"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cleanup"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/titles"
)

// Choosing among several releases of one film (issue 113): a panel beside the film
// lists them, and any of them can be put on the left or right. This file has its keys
// and words; render.go has what a change does to the players, imgui_overlay.go the
// drawing.

// Keys of the panel, as GLFW codes. Up and Down change the right side, which is the
// one that is tried out; Shift means the left one.
const (
	keyNextRelease = 264  // Down
	keyPrevRelease = 265  // Up
	keySwapSides   = 88   // X
	keyPanel       = 67   // C, for choices.
	keyPullPanel   = 1460 // The panel gets its own window,
	keyPutPanel    = 1461 // and is back where it was.
	keyPanelBelow  = 1462 // It goes to a side of the picture, in the order of place_bottom and so on in native.h.
	keyPanelRight  = 1463
	keyPanelLeft   = 1464
	keyPanelTop    = 1465

	// What the mouse asks for in the panel: these plus the number of a release. They
	// are past every key.
	keyPutRelease  = 2000 // On the left, or with the Shift bit on the right.
	keyMarkRelease = 4000
)

// noStaging is said where no final file can be built.
const noStaging = "There is no folder for final files yet: it is in the settings, in the list of titles"

// dropAnother is said while there is only one release.
const dropAnother = "DROP ANOTHER FILE TO COMPARE WITH"

// isReleaseKey reports whether a key or click is about the list of releases.
func isReleaseKey(key int) bool {
	return key == keyNextRelease || key == keyPrevRelease || key == keySwapSides || key == keyKeep || key == keyMark || key >= keyPutRelease && key < keyPutTrack
}

// nextRelease is the release step places from release from in the list, going round at the
// ends. It passes over the marked ones and over skip, which is on the other side; if there
// is no other it is from itself.
func nextRelease(rows []panelRow, from, step, skip int) int {
	order := inOrder(rows)
	at := slices.Index(order, from)
	for range order {
		at = (at + step + len(order)) % len(order)
		if i := order[at]; i != skip && !rows[i].marked {
			return i
		}
	}
	return from
}

// putRelease is the pair after release i goes to side. One that is on the other side
// changes places with what is there.
func putRelease(sides [2]int, i, side int) [2]int {
	if sides[1-side] == i {
		return [2]int{sides[1], sides[0]}
	}
	sides[side] = i
	return sides
}

// panelRow is one release in the list.
type panelRow struct {
	number int // Its place in the list, from 1. Everything else goes by the index.
	weight
	best  best
	name  string
	facts string // releaseFacts; empty until the file is read.
	title string // The film's, if the file has it.

	// What the card says (card.go).
	file        string         // The whole name.
	said        titles.Release // By that name,
	is          measured       // and by the file.
	saidObjects string         // Dolby Atmos or DTS:X, by that name.
	named       bool           // The short name is needed to tell it from the others.

	marked bool // For deletion.
	care   fileCare
	kept   string // Why it cannot be marked: something is kept of it. "" if nothing is.
}

// weight is what the list is in order of: the bit rate, and the size where that is the same.
type weight struct{ rate, size int64 }

func weightOf(s media.Source) weight {
	rate, _ := s.BitRate()
	return weight{rate, s.Container.Size.Or(0)}
}

// largestFirst is for sorting.
func largestFirst(a, b weight) int {
	return cmp.Or(cmp.Compare(b.rate, a.rate), cmp.Compare(b.size, a.size))
}

// numberRows gives the rows their places, largest first, marked or not. That is done once
// for a title: a version keeps its place whatever is done with it, so that it is found where it
// was. The rows stay where they are, so nothing that goes by their index notices.
func numberRows(rows []panelRow) {
	order := inOrder(rows)
	slices.SortStableFunc(order, func(a, b int) int {
		return largestFirst(rows[a].weight, rows[b].weight)
	})
	for n, i := range order {
		rows[i].number = n + 1
	}
}

// versionNumbers has the numbers of the files that were compared since the start of the program, by
// their names before any mark: the lists of files elsewhere show the same tickets.
var versionNumbers sync.Map

func rememberNumbers(paths []string, rows []panelRow) {
	for i, r := range rows[:min(len(rows), len(paths))] {
		if r.number > 0 {
			versionNumbers.Store(cleanup.Original(paths[i]), r.number)
		}
	}
}

// versionNumber is that of a file, 0 if it was not compared.
func versionNumber(path string) int {
	n, _ := versionNumbers.Load(cleanup.Original(path))
	number, _ := n.(int)
	return number
}

// inOrder is the indexes of the rows as they are listed.
func inOrder(rows []panelRow) []int {
	order := make([]int, len(rows))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int { return cmp.Compare(rows[a].number, rows[b].number) })
	return order
}

// panelState is what the panel shows.
type panelState struct {
	title  string // What is compared, with the year; "" if that is not known.
	rows   []panelRow
	sides  [2]int // The releases on the left and right.
	pair   [2]int // Those in the picture panel, also while the sound panel shows one picture.
	picked int    // -1 for none.
	alone  bool   // There is one release, and nothing to compare it with yet.
	build  buildOffer
	radarr radarrView // About the one in the main library.
	marks  marksHere

	// The panel of the sound or the subtitles is there instead of the list of releases.
	sound, subtitles bool
	tracks           []trackRow
	noSubtitles      bool // None is selected.
	volume           int
	muted            bool
	heard            string // What is heard or shown, in a sentence, on those.

	film  filmFrame // What is chosen for the final file,
	about string    // and about how large that gets.
}

const (
	nameBreaks = " ._-/"
	nameOpens  = "([{"
)

// shortNames tells the files apart by what their names do not have in common at the
// start, which is mostly the film's title. Files with the same name go by their folder.
func shortNames(paths []string) []string {
	names := make([]string, len(paths))
	paths = slices.Clone(paths)
	for i, p := range paths {
		paths[i] = cleanup.Original(p)
	}
	count := map[string]int{}
	for i, p := range paths {
		names[i] = strings.TrimSuffix(filepath.Base(p), filepath.Ext(p))
		count[names[i]]++
	}
	for i, p := range paths {
		if count[names[i]] > 1 {
			names[i] = filepath.Base(filepath.Dir(p)) + "/" + names[i]
		}
	}
	if len(names) == 1 {
		return names
	}
	common := names[0]
	for _, n := range names {
		for !strings.HasPrefix(n, common) {
			common = common[:len(common)-1]
		}
	}
	cut := max(strings.LastIndexAny(common, nameBreaks)+1, strings.LastIndexAny(common, nameOpens))
	for _, n := range names {
		if cut == len(n) {
			return names
		}
	}
	for i := range names {
		names[i] = names[i][cut:]
	}
	return names
}

var codecNames = map[string]string{
	"h264": "H.264", "mpeg2video": "MPEG-2", "mpeg4": "MPEG-4", "vc1": "VC-1",
}

var kindNames = map[media.Kind]string{
	media.KindSDR: "SDR", media.KindHDR10: "HDR10", media.KindHLG: "HLG", media.KindPQ: "HDR (PQ)",
	media.KindHDR10Plus: "HDR10+", media.KindDolbyVision: "Dolby Vision",
}

// releaseFacts are the two lines about a file that I shows. What is not known is left out.
func releaseFacts(s media.Source) string {
	if len(s.Video) == 0 {
		return "No picture found in this file"
	}
	v := s.Video[0]
	var picture []string
	for _, f := range []string{pictureSize(v), codecName(v), pictureRate(v)} {
		if f != "" {
			picture = append(picture, f)
		}
	}
	var data []string
	if k := kindNames[v.Color.Class.Kind]; k != "" {
		data = append(data, k)
	}
	return strings.Join(picture, ", ") + "\n" + strings.Join(append(data, dataFacts(s)...), ", ")
}

func pictureSize(v media.VideoStream) string {
	if w, h := v.Width.Or(0), v.Height.Or(0); w > 0 && h > 0 {
		return fmt.Sprintf("%dx%d", w, h)
	}
	return ""
}

func codecName(v media.VideoStream) string {
	c := v.Codec.Or("")
	return strings.ToUpper(cmp.Or(codecNames[c], c))
}

func pictureRate(v media.VideoStream) string {
	rate, ok := v.AvgFrameRate.Get()
	if !ok {
		rate, ok = v.RealFrameRate.Get()
	}
	if !ok {
		return ""
	}
	return rateName(rate.Float()) + " fps"
}

// dataFacts are the bit rate and the size of the file.
func dataFacts(s media.Source) (data []string) {
	if bits, whole := s.BitRate(); bits > 0 {
		rate := fmt.Sprintf("%.1f Mb/s", float64(bits)/1e6)
		if whole { // With the sound and all else.
			rate += " total"
		}
		data = append(data, rate)
	}
	if size, ok := s.Container.Size.Get(); ok {
		data = append(data, spaceText(size))
	}
	return data
}
