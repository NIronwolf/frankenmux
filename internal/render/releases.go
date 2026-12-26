// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"cmp"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strings"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cleanup"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
)

// Choosing among several releases of one film (issue 113): a panel beside the film
// lists them, and any of them can be put on the left or right. This file has its keys
// and words; render.go has what a change does to the players, imgui_overlay.go the
// drawing.

// Keys of the panel, as GLFW codes. Up and Down change the right side, which is the
// one that is tried out; Shift means the left one.
const (
	keyNextRelease = 264 // Down
	keyPrevRelease = 265 // Up
	keySwapSides   = 88  // X
	keyPanel       = 67  // C, for choices.

	// What the mouse asks for in the panel: these plus the number of a release. They
	// are past every key.
	keyPutRelease  = 2000 // On the left, or with the Shift bit on the right.
	keyMarkRelease = 4000
)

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
	name  string
	facts string // Two lines; empty until the file is read.
	title string // The film's, if the file has it.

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

// numberRows gives the rows their places, largest first and the marked ones last. The rows stay where they are, so
// nothing that goes by their index notices.
func numberRows(rows []panelRow) {
	order := inOrder(rows)
	slices.SortStableFunc(order, func(a, b int) int {
		if rows[a].marked != rows[b].marked {
			if rows[b].marked {
				return -1
			}
			return 1
		}
		return largestFirst(rows[a].weight, rows[b].weight)
	})
	for n, i := range order {
		rows[i].number = n + 1
	}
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
	rows   []panelRow
	sides  [2]int // The releases on the left and right.
	picked int    // -1 for none.
	alone  bool   // There is one release, and nothing to compare it with yet.

	// The sound panel is there instead of the list of releases.
	sound  bool
	tracks []trackRow
	volume int
	muted  bool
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

// releaseFacts are the two lines about a file in the list. What is not known is left out.
func releaseFacts(s media.Source) string {
	if len(s.Video) == 0 {
		return "No picture found in this file"
	}
	v := s.Video[0]
	var picture, data []string
	if w, h := v.Width.Or(0), v.Height.Or(0); w > 0 && h > 0 {
		picture = append(picture, fmt.Sprintf("%dx%d", w, h))
	}
	if c, ok := v.Codec.Get(); ok {
		if n := codecNames[c]; n != "" {
			c = n
		}
		picture = append(picture, strings.ToUpper(c))
	}
	rate, ok := v.AvgFrameRate.Get()
	if !ok {
		rate, ok = v.RealFrameRate.Get()
	}
	if ok {
		picture = append(picture, rateName(rate.Float())+" fps")
	}
	if k := kindNames[v.Color.Class.Kind]; k != "" {
		data = append(data, k)
	}
	if bits, whole := s.BitRate(); bits > 0 {
		rate := fmt.Sprintf("%.1f Mb/s", float64(bits)/1e6)
		if whole { // With the sound and all else.
			rate += " total"
		}
		data = append(data, rate)
	}
	if size, ok := s.Container.Size.Get(); ok {
		if size >= 1e9 {
			data = append(data, fmt.Sprintf("%.1f GB", float64(size)/1e9))
		} else {
			data = append(data, fmt.Sprintf("%.0f MB", math.Ceil(float64(size)/1e6)))
		}
	}
	return strings.Join(picture, ", ") + "\n" + strings.Join(data, ", ")
}
