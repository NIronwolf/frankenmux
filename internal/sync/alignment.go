// SPDX-License-Identifier: GPL-3.0-or-later
package sync

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// FrameAlignment is an explicit assertion that two identified pictures correspond.
// Its Kind says how: OrdinalCadence (the zero value) asserts that the compared span
// has the supplied constant cadence, without inserted/deleted/repeated content (FPS
// equality alone cannot establish this); TimestampOffset maps by presentation time
// plus the offset the anchors imply and asserts no cadence at all.
// Anchors are local presentation timestamps, not absolute packet ordinals.
// Offsets still govern the ordinary timestamp mapping when this is nil.
//
// Range scopes the alignment (ADR 0004, scope.go): A positions outside it have no
// mapping, which is the "no matching frame" state. The zero Range is the whole
// file, so every unscoped alignment behaves exactly as it always did.
type FrameAlignment struct {
	Kind     Kind
	Anchors  [2]float64
	FPS      float64    // Same-cadence shorthand, mutually exclusive with Cadences. OrdinalCadence only.
	Cadences [2]float64 // Explicit local picture rates; never inferred from metadata. OrdinalCadence only.
	Range    Range      // A frame starts where the mapping is defined; zero is the whole file.
	Map      *TimeMap   // WholeFilm only, instead of Anchors. Never changed in place.
}

// LocalFPS returns the explicitly declared cadence for one source.
func (a FrameAlignment) LocalFPS(side int) float64 {
	if a.FPS != 0 {
		return a.FPS
	}
	return a.Cadences[side]
}

// Speed is the follower clock rate with A running at speed one. A timestamp offset
// runs both clocks at one.
func (a FrameAlignment) Speed() float64 {
	switch a.Kind {
	case TimestampOffset:
		return 1
	case WholeFilm:
		return a.Map.Scale
	}
	return a.LocalFPS(0) / a.LocalFPS(1)
}

// Validate rejects grids inconsistent with the declaration. A picture may sit up
// to a quarter picture (Tolerance) from its grid point, which covers millisecond
// mux quantization and a few milliseconds of drift over a film; a missing
// timestamp, VFR excursion or drift past that is rejected. This checks timing
// only; it cannot detect a same-duration edit.
//
// A scoped ordinal alignment checks only the pictures it can map (see
// validateScoped); an unscoped one checks the whole supplied grid, as before.
func (a FrameAlignment) Validate(s [2]Source) error {
	if err := a.Range.validate(); err != nil {
		return err
	}
	switch a.Kind {
	case OrdinalCadence:
	case TimestampOffset:
		return a.validateTimestamp(s)
	case WholeFilm:
		if a.Map == nil {
			return fmt.Errorf("no time map")
		}
		return a.Map.Validate()
	default:
		return fmt.Errorf("unknown alignment kind %d", int(a.Kind))
	}
	if a.FPS != 0 && a.Cadences != [2]float64{} {
		return fmt.Errorf("aligned-fps and per-source cadences are mutually exclusive")
	}
	for i := range s {
		fps := a.LocalFPS(i)
		if !Finite(fps) || fps <= 0 || 1/fps <= .0044 {
			return fmt.Errorf("invalid aligned cadence")
		}
	}
	if !Finite(a.Speed()) || a.Speed() < .01 || a.Speed() > 100 {
		return fmt.Errorf("aligned clock ratio must be between 0.01 and 100")
	}
	for i, src := range s {
		fps := a.LocalFPS(i)
		if src.IncompleteTiming {
			return fmt.Errorf("source %d packet timing is incomplete or duplicated", i)
		}
		if !Finite(a.Anchors[i]) {
			return fmt.Errorf("invalid alignment anchor")
		}
		// Unknown container FPS is not an error here: before the packet index
		// arrives the declared cadence drives the mapping, and once a complete
		// grid exists the per-frame check below confirms it.
		if src.FPS > 0 && math.Abs(src.FPS-fps)/fps > .00001 {
			return fmt.Errorf("source %d cadence differs from declared alignment", i)
		}
		if len(src.Frames) == 0 {
			continue
		}
		if a.Scoped() {
			if err := a.validateScoped(i, src); err != nil {
				return err
			}
			continue
		}
		origin := src.Frames[0].Start
		for n, f := range src.Frames {
			if !Finite(f.Start) || !Finite(f.End) {
				return fmt.Errorf("source %d has invalid frame interval at %d", i, n)
			}
			if math.Abs(f.Start-origin-float64(n)/fps) > Tolerance(fps) {
				return fmt.Errorf("source %d has nonuniform cadence at frame %d: start %.6f, expected %.6f at declared %.6f fps (grid error over %.1f ms, a quarter picture)", i, n, f.Start, origin+float64(n)/fps, fps, Tolerance(fps)*1000)
			}
		}
		n := int(math.Round((a.Anchors[i] - origin) * fps))
		if n < 0 || n >= len(src.Frames) || math.Abs(src.Frames[n].Start-a.Anchors[i]) > .0011 {
			return fmt.Errorf("source %d anchor is not a covered frame start", i)
		}
	}
	return nil
}

func (a FrameAlignment) ordinal(s Source, p float64, side int) int {
	fps := a.LocalFPS(side)
	origin := s.Start
	if len(s.Frames) > 0 {
		origin = s.Frames[0].Start
	}
	return int(math.Round((p - origin) * fps))
}

// Target advances relative to the two explicit anchors. It never assumes that
// the first pictures in the files depict the same content. Validate must succeed
// before use and again when optional packet metadata becomes available.
//
// valid is false when no B picture can be named for A's position: B has no
// picture there (missing coverage), or A is outside the Range (missing
// alignment, ADR 0004). In the second case the returned time is not clamped to
// B's file but is the mapped picture of the nearest Range endpoint, the picture
// B holds: Range[0] before the Range, Range[1] after it.
func (a FrameAlignment) Target(s [2]Source, reference float64) (float64, bool) {
	if !Finite(reference) {
		return s[1].Start, false
	}
	if a.Scoped() {
		switch p := s[0].ObservedStart(reference); {
		case p < a.Range[0]-muxRounding:
			t, _ := a.target(s, a.Range[0])
			return t, false
		case p > a.Range[1]+muxRounding:
			t, _ := a.target(s, a.Range[1])
			return t, false
		}
	}
	return a.target(s, reference)
}

// target is the mapping itself, with no regard to the Range.
func (a FrameAlignment) target(s [2]Source, reference float64) (float64, bool) {
	if a.Kind == WholeFilm {
		// Judged at the middle of A's picture, so that rounded timestamps cannot tip
		// the answer to a neighbour. B's own Offset plays no part.
		at, ok := a.Map.At(reference + s[0].pictureLength(reference)/2)
		b := s[1]
		b.Offset = 0
		p, covered := b.Target(at)
		return p, ok && covered
	}
	if a.Kind == TimestampOffset {
		src, content := a.timestampSource(s, reference)
		return src.Target(content)
	}
	if a.Scoped() && len(s[0].Frames) > 0 && len(s[1].Frames) > 0 {
		// A scoped ordinal alignment cannot number B's pictures from the start of
		// the file: its grid is only known to be uniform near the Range. Count
		// pictures from the anchor instead.
		n := a.pictureIndex(s[1], a.Anchors[1]) + int(math.Round((s[0].ObservedStart(reference)-a.Anchors[0])*a.LocalFPS(0)))
		return s[1].Frames[max(0, min(n, len(s[1].Frames)-1))].Start, n >= 0 && n < len(s[1].Frames)
	}
	n := a.ordinal(s[0], reference, 0) - a.ordinal(s[0], a.Anchors[0], 0) + a.ordinal(s[1], a.Anchors[1], 1)
	if len(s[1].Frames) > 0 {
		return s[1].Frames[max(0, min(n, len(s[1].Frames)-1))].Start, n >= 0 && n < len(s[1].Frames)
	}
	fps := a.LocalFPS(1)
	p := s[1].Start + float64(n)/fps
	last := s[1].Start + math.Max(0, math.Ceil((s[1].End-s[1].Start)*fps-1e-7)-1)/fps
	return math.Max(s[1].Start, math.Min(last, p)), n >= 0 && p < s[1].End
}

// Matches reports whether shown (a B local PTS) is the picture the mapping names
// for A's picture at reference. valid is false in the two no-matching-frame cases
// of Target, and then matched is false too: such a position is never a match.
func (a FrameAlignment) Matches(s [2]Source, reference, shown float64) (bool, bool) {
	if a.OutsideRange(s, reference) {
		return false, false
	}
	if a.Kind == TimestampOffset {
		src, content := a.timestampSource(s, reference)
		return src.Matches(content, shown)
	}
	target, valid := a.Target(s, reference)
	if a.Kind == WholeFilm && !valid {
		return false, false
	}
	return a.samePicture(s[1], target, shown), valid
}

// ParseRate parses a picture rate as a decimal or N/D. Common rounded NTSC
// decimals are mapped to their exact rational rates, since the rounded values
// drift by milliseconds over a feature-length grid.
func ParseRate(text string) (float64, error) {
	if text == "" {
		return 0, nil
	}
	var v float64
	if n, d, ok := strings.Cut(text, "/"); ok {
		num, e1 := strconv.ParseFloat(n, 64)
		den, e2 := strconv.ParseFloat(d, 64)
		if e1 != nil || e2 != nil || den == 0 {
			return 0, fmt.Errorf("invalid rate %q: want a decimal or N/D", text)
		}
		v = num / den
	} else {
		var err error
		if v, err = strconv.ParseFloat(text, 64); err != nil {
			return 0, fmt.Errorf("invalid rate %q: want a decimal or N/D", text)
		}
		for _, alias := range [][2]float64{{23.976, 24000. / 1001}, {29.97, 30000. / 1001}, {59.94, 60000. / 1001}, {47.952, 48000. / 1001}, {119.88, 120000. / 1001}} {
			if v == alias[0] {
				v = alias[1]
			}
		}
	}
	if !Finite(v) || v <= 0 {
		return 0, fmt.Errorf("invalid rate %q: must be positive and finite", text)
	}
	return v, nil
}

// rateFlag adapts ParseRate to flag.Value.
type rateFlag struct{ v *float64 }

// RateFlag returns a flag.Value that stores a parsed rate in v.
func RateFlag(v *float64) *rateFlag { return &rateFlag{v} }
func (r *rateFlag) String() string {
	if r == nil || r.v == nil || *r.v == 0 {
		return "0"
	}
	return strconv.FormatFloat(*r.v, 'g', -1, 64)
}
func (r *rateFlag) Set(text string) error {
	v, err := ParseRate(text)
	if err != nil {
		return err
	}
	*r.v = v
	return nil
}
