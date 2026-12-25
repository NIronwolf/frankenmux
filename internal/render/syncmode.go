// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"errors"
	"fmt"
	"math"
	"strings"

	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
)

// syncMode is how B is mapped onto A. The mapping itself is either the ordinary
// timestamp policy (a nil FrameAlignment plus B's content offset) or one of the two
// explicit anchored forms, which are the same relation the --aligned-* flags build.
type syncMode int

const (
	syncTimestamp       syncMode = iota // B follows A by timestamp, shifted by the offset of the last adopted pair.
	syncAnchoredSame                    // One shared cadence, two anchor pictures (--aligned-fps).
	syncAnchoredUnequal                 // A cadence per source, two anchor pictures (--aligned-fps-a/-b).
	syncModes                           // How many modes the mode key goes through.
	syncAuto                            // Found when the pair was opened: one speed, an offset that can change (autosync.go).
)

// String is the human wording used in the title and the console.
func (m syncMode) String() string {
	switch m {
	case syncAnchoredSame:
		return "anchored same-cadence"
	case syncAnchoredUnequal:
		return "anchored unequal-cadence"
	case syncAuto:
		return "automatic"
	}
	return "timestamp"
}

// alignmentMode is the mode a given alignment represents. Equal declared rates are
// the same-cadence form however they were entered. A scoped timestamp offset is
// the timestamp relation limited to a Range.
func alignmentMode(a *timeline.FrameAlignment) syncMode {
	switch {
	case a != nil && a.Kind == timeline.WholeFilm:
		return syncAuto
	case a == nil || a.Kind == timeline.TimestampOffset:
		return syncTimestamp
	case a.FPS != 0 || sameRate(a.Cadences[0], a.Cadences[1]):
		return syncAnchoredSame
	}
	return syncAnchoredUnequal
}

func sameRate(a, b float64) bool {
	return a > 0 && b > 0 && math.Abs(a-b)/math.Max(a, b) < 1e-6
}

// modesAfter is the order the mode key tries modes in: the others, cyclically.
// The automatic sync is left for timestamp mode.
func modesAfter(m syncMode) []syncMode {
	if m == syncAuto {
		return []syncMode{syncTimestamp}
	}
	return []syncMode{(m + 1) % syncModes, (m + 2) % syncModes}
}

// syncSpeed is B's clock rate with A at one. Timestamp mode runs both at one.
func syncSpeed(a *timeline.FrameAlignment) float64 {
	if a == nil {
		return 1
	}
	return a.Speed()
}

// resolveRate picks one source's declared cadence: the manual override when set,
// otherwise the rate its packet index showed. A source whose packets do not sit
// on one constant grid (or whose index has not arrived) has no usable rate.
func resolveRate(side int, override, native float64, constant bool) (float64, error) {
	name := string("AB"[side])
	if override > 0 {
		return override, nil
	}
	if native <= 0 {
		return 0, refuse(refuseRateUnknown, side, "%s rate unknown: the packet index has not arrived; try again, or set one with R", name)
	}
	if !constant {
		return 0, refuse(refuseRateNotConst, side, "%s packet timing is not at one constant rate (%.3f fps mean); set a rate with R if you know it", name, native)
	}
	return native, nil
}

// buildAlignment makes the alignment for mode from two cadences and the pair of
// pictures declared to correspond. Timestamp mode has none (nil). Same-cadence
// refuses rates that differ rather than silently picking one.
func buildAlignment(mode syncMode, rates, anchors [2]float64) (*timeline.FrameAlignment, error) {
	switch mode {
	case syncAnchoredSame:
		if !sameRate(rates[0], rates[1]) {
			return nil, refuse(refuseUnequalRates, 0, "same-cadence needs equal rates, but A is %.3f fps and B is %.3f fps", rates[0], rates[1])
		}
		return &timeline.FrameAlignment{Anchors: anchors, FPS: rates[0]}, nil
	case syncAnchoredUnequal:
		return &timeline.FrameAlignment{Anchors: anchors, Cadences: rates}, nil
	}
	return nil, nil
}

// syncChoice is one candidate relation for the sync controls to try: a mode with
// the manual rates to declare for it (zero means "from the packet index").
type syncChoice struct {
	mode     syncMode
	override [2]float64
}

// rateLabel names a manual rate for console output.
func rateLabel(override float64) string {
	if override <= 0 {
		return "index"
	}
	return fmt.Sprintf("%.3f", override)
}

// syncPlan is a validated relation, ready to commit without further failure modes
// of its own. alignment is nil for timestamp mode.
type syncPlan struct {
	mode      syncMode
	alignment *timeline.FrameAlignment
	rates     [2]float64 // Declared cadences; zero in timestamp mode.
}

// planSync resolves rates, builds and validates the alignment for mode against
// sources (already carrying their packet grids and, when known, their timing
// flags). It touches no player state. A nil validate skips the grid check.
func planSync(mode syncMode, override, native [2]float64, constant [2]bool, anchors [2]float64, validate func(*timeline.FrameAlignment) error) (syncPlan, error) {
	if mode == syncTimestamp {
		return syncPlan{mode: mode}, nil
	}
	var rates [2]float64
	var errs []error
	for i := range rates {
		r, err := resolveRate(i, override[i], native[i], constant[i])
		rates[i] = r
		if err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) > 0 {
		return syncPlan{}, errors.Join(errs...)
	}
	a, err := buildAlignment(mode, rates, anchors)
	if err != nil {
		return syncPlan{}, err
	}
	if validate != nil {
		if err := validate(a); err != nil {
			return syncPlan{}, &syncRefusal{kind: refuseGridMismatch, err: err}
		}
	}
	return syncPlan{mode: mode, alignment: a, rates: rates}, nil
}

// overrideAfterKey is the manual rate override after the rate key for side. In
// same-cadence mode there is one cadence, so both sides move together.
func overrideAfterKey(mode syncMode, current [2]float64, side int) [2]float64 {
	next := timeline.NextRate(current[side])
	if mode == syncAnchoredSame {
		return [2]float64{next, next}
	}
	current[side] = next
	return current
}

// Keys for the sync controls. GLFW key codes: Enter 257, M 77, R 82.
const (
	keySetAnchor  = 257
	keySyncMode   = 77
	keyRateChoice = 82
)

// isSyncKey reports whether a decoded key code is one of the sync controls.
func isSyncKey(key int) bool {
	return key == keySetAnchor || key == keySyncMode || key == keyRateChoice
}

// syncReadout is the status-strip line for the active relation. It uses only the
// strip's glyph set (upper case, no punctuation beyond . - ( ) =).
func syncReadout(mode syncMode, a *timeline.FrameAlignment, offset float64, override [2]float64) string {
	var b strings.Builder
	switch mode {
	case syncAnchoredSame:
		fmt.Fprintf(&b, "SYNC ANCHORED SAME CADENCE %.3f FPS", a.LocalFPS(0))
	case syncAnchoredUnequal:
		fmt.Fprintf(&b, "SYNC ANCHORED UNEQUAL CADENCE A %.3f B %.3f FPS", a.LocalFPS(0), a.LocalFPS(1))
	default:
		b.WriteString("SYNC TIMESTAMP")
		if a != nil {
			offset = a.Anchors[0] - a.Anchors[1] // A timestamp offset lives in the anchors.
		}
		if math.Abs(offset) > 5e-4 {
			fmt.Fprintf(&b, " B OFFSET %.3f", offset)
		}
		if a != nil && a.Scoped() {
			fmt.Fprintf(&b, " RANGE A %s", rangeText(a.Range))
		}
		return b.String()
	}
	fmt.Fprintf(&b, " ANCHORS A %.3f B %.3f", a.Anchors[0], a.Anchors[1])
	if a.Scoped() {
		fmt.Fprintf(&b, " RANGE A %s", rangeText(a.Range))
	}
	switch {
	case override[0] > 0 && override[1] > 0:
		b.WriteString(" (OVERRIDE A B)")
	case override[0] > 0:
		b.WriteString(" (OVERRIDE A)")
	case override[1] > 0:
		b.WriteString(" (OVERRIDE B)")
	}
	return b.String()
}

// syncTitle is the window-title form of the same information.
func syncTitle(mode syncMode, a *timeline.FrameAlignment, offset float64) string {
	switch mode {
	case syncAuto:
		return "sync automatic: " + mapText(*a.Map)
	case syncAnchoredSame, syncAnchoredUnequal:
		text := fmt.Sprintf("sync %s A %.3f fps B %.3f fps B speed %.5gx anchors A %.3f B %.3f", mode, a.LocalFPS(0), a.LocalFPS(1), a.Speed(), a.Anchors[0], a.Anchors[1])
		if a.Scoped() {
			text += " range A " + rangeText(a.Range)
		}
		return text
	}
	if a != nil {
		offset = a.Anchors[0] - a.Anchors[1]
	}
	text := "sync timestamp"
	if math.Abs(offset) > 5e-4 {
		text = fmt.Sprintf("sync timestamp B offset %.3f", offset)
	}
	if a != nil && a.Scoped() {
		text += " range A " + rangeText(a.Range)
	}
	return text
}

// overrideNote is the on-screen note when a manual rate differs from the file's
// measured rate by more than sync.RateWarn: the quarter-picture tolerance can
// accept the wrong rate on a short clip, so the choice is said out loud. "" when
// the rate agrees or either is unknown.
func overrideNote(side int, override, measured float64) string {
	if override <= 0 || measured <= 0 || math.Abs(override/measured-1) <= timeline.RateWarn {
		return ""
	}
	return fitNotice(fmt.Sprintf("%c SET TO %.5g - MEASURED %.5g", "AB"[side&1], override, measured), noticeMax)
}
