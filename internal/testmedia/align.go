// SPDX-License-Identifier: GPL-3.0-or-later

// Shot lists and ground truth for the auto-alignment fixtures F1-F10 of
// docs/design/auto-alignment.md section 11. F4 and F5 are in alignvariant.go.

package testmedia

import (
	"math"
	"math/rand/v2"
	"slices"
)

// EventKind is the kind of a hard event, as the detector should report it.
type EventKind int

const (
	CutEvent EventKind = iota
	FlashEvent
)

// Event is a hard event at a picture number.
type Event struct {
	Picture int
	Kind    EventKind
}

// HardEvents returns the cuts and flashes in picture order. For CloseCutList
// use its cases instead: the detector merges some of those cuts by design.
func (t ShotTruth) HardEvents() []Event {
	var e []Event
	for _, c := range t.Cuts {
		e = append(e, Event{c, CutEvent})
	}
	for _, f := range t.Flashes {
		e = append(e, Event{f, FlashEvent})
	}
	slices.SortFunc(e, func(a, b Event) int { return a.Picture - b.Picture })
	return e
}

// Piece is one stretch of content both sides hold, as ground truth: A's time t
// corresponds to B's time Ratio*t+Offset for t in [A[0], A[1]). Times are in
// seconds from each file's first picture.
type Piece struct {
	A, B          [2]float64
	Ratio, Offset float64
}

// Retimed converts a piece for a B side that plays the same pictures at
// another cadence (CadenceVariant with retimed set): fpsFrom is B's rate
// before retiming, fpsTo after.
func (p Piece) Retimed(fpsFrom, fpsTo float64) Piece {
	r := fpsFrom / fpsTo
	p.B = [2]float64{p.B[0] * r, p.B[1] * r}
	p.Ratio *= r
	p.Offset *= r
	return p
}

// Pieces returns the content correspondence between the two variants of lists
// that share their master timeline, at equal or different rates (Ratio 1:
// same wall time). Edges are exact to one picture of the slower rate.
func Pieces(a ShotList, va Variant, b ShotList, vb Variant) ([]Piece, error) {
	type span struct{ master, out, end float64 } // master start, file start and end
	spans := func(l ShotList, v Variant) ([]span, error) {
		t, err := l.Truth(v)
		if err != nil {
			return nil, err
		}
		d := float64(l.FPSDen) / float64(l.FPSNum)
		var s []span
		o := 0
		for _, sp := range t.Spans {
			s = append(s, span{float64(sp[0]) * d, float64(o) * d, float64(o+sp[1]) * d})
			o += sp[1]
		}
		return s, nil
	}
	sa, err := spans(a, va)
	if err != nil {
		return nil, err
	}
	sb, err := spans(b, vb)
	if err != nil {
		return nil, err
	}
	// Differing rates round shot starts differently, by under two pictures.
	slack := 2 * max(float64(a.FPSDen)/float64(a.FPSNum), float64(b.FPSDen)/float64(b.FPSNum))
	var out []Piece
	for _, x := range sa {
		for _, y := range sb {
			lo := max(x.master, y.master)
			hi := min(x.master+x.end-x.out, y.master+y.end-y.out)
			if hi-lo <= slack {
				continue
			}
			from := x.out + lo - x.master
			offset := (y.out - y.master) - (x.out - x.master)
			p := Piece{A: [2]float64{from, from + hi - lo}, B: [2]float64{from + offset, from + offset + hi - lo}, Ratio: 1, Offset: offset}
			if n := len(out); n > 0 && math.Abs(out[n-1].Offset-offset) < 1e-9 && math.Abs(out[n-1].A[1]-from) <= slack {
				out[n-1].A[1], out[n-1].B[1] = p.A[1], p.B[1]
				continue
			}
			out = append(out, p)
		}
	}
	return out, nil
}

// randomShots fills seconds with hard-cut shots of minGap to maxGap seconds.
// look carries the previous look across calls, so neighbours always differ.
// No run of eight cuts is near enough to even to look like flicker.
func randomShots(r *rand.Rand, look *int, seconds, minGap, maxGap float64) []Shot {
	var shots []Shot
	for left := seconds; left > 1e-9; {
		d := minGap + r.Float64()*(maxGap-minGap)
		for tries := 0; tries < 100 && nearlyEven(shots, d); tries++ {
			d = minGap + r.Float64()*(maxGap-minGap)
		}
		if left-d < minGap {
			d = left
		}
		left -= d
		shots = append(shots, Shot{Seconds: d, Look: nextLook(r, look)})
	}
	return shots
}

// nearlyEven reports that the last six shots and next have a length CV under
// 0.25, a margin over the detector's 0.2.
func nearlyEven(shots []Shot, next float64) bool {
	if len(shots) < 6 {
		return false
	}
	lengths := []float64{next}
	for _, s := range shots[len(shots)-6:] {
		lengths = append(lengths, s.Seconds)
	}
	var sum, sq float64
	for _, v := range lengths {
		sum, sq = sum+v, sq+v*v
	}
	mean := sum / 7
	return math.Sqrt(max(0, sq/7-mean*mean)) < 0.25*mean
}

func nextLook(r *rand.Rand, look *int) int {
	n := r.IntN(len(palette) - 1)
	if n >= *look {
		n++
	}
	*look = n
	return n
}

func seeded(seed uint64) (*rand.Rand, *int) {
	look := -1
	return rand.New(rand.NewPCG(seed, 0x616c69676e)), &look
}

func newList(w, h, fpsNum, fpsDen int, shots []Shot) ShotList {
	return ShotList{Width: w, Height: h, FPSNum: fpsNum, FPSDen: fpsDen, Shots: shots}
}

// AlignmentList is about six minutes of irregularly cut shots with a flash, a
// Near cut, an equal-mean cut and dissolve, fades, a pan trap and edge objects.
// It is the base of the grade-and-rate pair (F1) and of F5.
func AlignmentList(w, h, fpsNum, fpsDen int) ShotList {
	r, look := seeded(1)
	shots := randomShots(r, look, 90, 2, 12)
	add := func(s ...Shot) { shots = append(shots, s...) }
	shot := func(seconds float64) Shot { return Shot{Seconds: seconds, Look: nextLook(r, look)} }
	s := shot(12)
	s.Pulses = []Pulse{{At: 5, Levels: []int{120}}}
	add(s)
	near := Shot{Seconds: 7, Look: s.Look, Near: true}
	add(near)
	s = shot(9)
	s.In, s.InSeconds = Dissolve, 2
	add(s)
	// The edge object and the fade after it use dim looks: the object stands
	// out, and no fade step reaches the detector's 6-code floor, even where a
	// gamma grade is steep near black.
	dim := func(seconds float64) Shot {
		prev := *look
		s := shot(seconds)
		for palette[s.Look].luma > 90 || s.Look == prev {
			s.Look = nextLook(r, look)
		}
		return s
	}
	s = dim(11)
	s.Edge = true
	add(s)
	s = dim(10)
	s.In, s.InSeconds = FadeBlack, 6
	add(s)
	add(randomShots(r, look, 60, 2, 12)...)
	add(Shot{Seconds: 5, Split: 1}, Shot{Seconds: 8, Split: 2}, Shot{Seconds: 7, Split: 1, In: Dissolve, InSeconds: 2})
	s = shot(12)
	s.Pan = true
	add(s)
	for _, d := range []float64{6, 13, 4} {
		s = shot(d)
		s.Edge = true
		add(s)
	}
	add(randomShots(r, look, 120, 2, 12)...)
	return newList(w, h, fpsNum, fpsDen, shots)
}

// OpeningTailList is F2: an opening only A has, shared material, and a tail
// only A has.
func OpeningTailList(w, h, fpsNum, fpsDen int) ShotList {
	r, look := seeded(2)
	only := func(s []Shot) []Shot {
		for i := range s {
			s[i].Only = 1 + int(VariantA)
		}
		return s
	}
	shots := only(randomShots(r, look, 45, 3, 9))
	shots = append(shots, randomShots(r, look, 300, 2, 12)...)
	shots = append(shots, only(randomShots(r, look, 60, 3, 9))...)
	return newList(w, h, fpsNum, fpsDen, shots)
}

// Pattern names an F3 list: content that must not produce a suggestion.
type Pattern string

const (
	Metronome   Pattern = "metronome"    // ten minutes, a cut every 10 s
	Sparse      Pattern = "sparse"       // ten minutes, four cuts
	Static      Pattern = "static"       // one ten-minute shot with two flashes
	Strobing    Pattern = "strobe"       // one minute, 20 s of it an 8 Hz strobe
	Repeated    Pattern = "repeated"     // a five-minute pattern twice
	SlowRegular Pattern = "slow-regular" // five minutes, a cut every 4 s
)

// PatternList returns the F3 list p. An unknown name gives an empty list,
// which fails to render.
func PatternList(p Pattern, w, h, fpsNum, fpsDen int) ShotList {
	r, look := seeded(3)
	regular := func(n int, gap float64) []Shot {
		var s []Shot
		for range n {
			s = append(s, Shot{Seconds: gap, Look: nextLook(r, look)})
		}
		return s
	}
	var shots []Shot
	switch p {
	case Metronome:
		shots = regular(60, 10)
	case SlowRegular:
		shots = regular(75, 4)
	case Sparse:
		for _, d := range []float64{83, 171, 97, 143, 106} {
			shots = append(shots, Shot{Seconds: d, Look: nextLook(r, look)})
		}
	case Static:
		shots = []Shot{{Seconds: 600, Pulses: []Pulse{{At: 137, Levels: []int{150}}, {At: 411, Levels: []int{150}}}}}
	case Strobing:
		shots = []Shot{{Seconds: 17}, {Seconds: 22, Look: 2, Strobe: Strobe{From: 1, Seconds: 20, Hz: 8}}, {Seconds: 21, Look: 4}}
	case Repeated:
		half := randomShots(r, look, 300, 2, 12)
		// The second copy starts with a cut too: its first look must differ.
		for half[len(half)-1].Look == half[0].Look {
			half[len(half)-1].Look = (half[len(half)-1].Look + 1) % len(palette)
			if n := len(half); n > 1 && half[n-2].Look == half[n-1].Look {
				half[n-1].Look = (half[n-1].Look + 1) % len(palette)
			}
		}
		shots = append(slices.Clone(half), half...)
	}
	return newList(w, h, fpsNum, fpsDen, shots)
}

// UnrelatedList is F6: six minutes whose looks and timings depend only on
// seed. Lists with different seeds share no content.
func UnrelatedList(seed uint64, w, h, fpsNum, fpsDen int) ShotList {
	r, look := seeded(1000 + seed)
	return newList(w, h, fpsNum, fpsDen, randomShots(r, look, 360, 2, 12))
}

// FlashCase is one F7 flash or dropout: Levels are display-code offsets from
// the base look, starting at picture At of the list's A variant.
type FlashCase struct {
	Name   string
	At     int
	Levels []int
}

// Looks of the palette by brightness, used by F7 and F8.
const darkLook, midLook, brightLook = 2, 4, 3 // palette lumas 60, 90, 210

// FlashList is F7: every flash and dropout shape, each in its own shot.
func FlashList(w, h, fpsNum, fpsDen int) (ShotList, []FlashCase) {
	cases := []struct {
		name   string
		look   int
		levels []int
	}{
		{"one picture", midLook, []int{100}},
		{"two pictures", midLook, []int{100, 100}},
		{"three pictures", midLook, []int{100, 100, 100}},
		{"bright look, small rise", brightLook, []int{40}},
		{"bright look, large fall", brightLook, []int{-190}},
		{"dark look, large rise", darkLook, []int{180}},
		{"dark look, small fall", darkLook, []int{-45}},
		{"return edges below threshold", midLook, []int{20, 15, 10, 5}},
		{"linear decay", darkLook, []int{100, 80, 60, 40, 20}},
		{"plateau then decay", darkLook, []int{100, 100, 100, 75, 50, 25}},
		{"dark dropout", midLook, []int{-80, -80}},
	}
	var shots []Shot
	var out []FlashCase
	l := newList(w, h, fpsNum, fpsDen, nil)
	t := 0.0
	for i, c := range cases {
		d := 7 + float64(i*5%7) // irregular, so the events never look like flicker
		// Neighbours on one look differ by Near, so each shot starts with a cut.
		near := i > 0 && shots[i-1].Look == c.look && !shots[i-1].Near
		shots = append(shots, Shot{Seconds: d, Look: c.look, Near: near, Pulses: []Pulse{{At: 3, Levels: c.levels}}})
		out = append(out, FlashCase{Name: c.name, At: l.frame(t) + l.frame(3), Levels: c.levels})
		t += d
	}
	l.Shots = shots
	return l, out
}

// CloseCase is one F8 pair or blend. Changes are the pictures that really
// differ from their predecessor by a new shot; Want is what the detector
// should report under the design note's cluster and flash rules.
type CloseCase struct {
	Name    string
	Changes []int
	Want    []Event
}

// CloseCutList is F8: cut pairs 3, 2 and 1 pictures apart, with and without
// the level returning, and a cut blended over two pictures whose first mixed
// picture is weak. The cuts into each case's lead shot are ordinary events and
// are listed in that case too.
func CloseCutList(w, h, fpsNum, fpsDen int) (ShotList, []CloseCase) {
	l := newList(w, h, fpsNum, fpsDen, nil)
	var cases []CloseCase
	t := 0.0 // seconds
	add := func(s Shot) int {
		at := l.frame(t)
		if s.Frames > 0 {
			t += float64(s.Frames*fpsDen) / float64(fpsNum)
		} else {
			t += s.Seconds
		}
		l.Shots = append(l.Shots, s)
		return at
	}
	// lead starts a case on its own look, so the cut into it is ordinary.
	lead := func(c *CloseCase, look int, seconds float64) {
		at := add(Shot{Seconds: seconds, Look: look})
		if at > 0 {
			c.Changes = append(c.Changes, at)
			c.Want = append(c.Want, Event{at, CutEvent})
		}
	}
	i := 0
	for _, returns := range []bool{false, true} {
		for _, gap := range []int{3, 2, 1} {
			c := CloseCase{Name: map[bool]string{false: "no return", true: "return"}[returns] + ", " + string(rune('0'+gap)) + " apart"}
			// Looks 2, 4, 6 and 7 are lumas 60, 90, 120 and 150.
			first, mid, last := 2, 4, 6
			if returns {
				// To 210 and back. Lead looks alternate so that each case
				// still begins with a cut.
				first = 4 - 2*(i%2)
				mid, last = 3, first
			}
			lead(&c, first, 4+float64(i*3%5))
			x := add(Shot{Frames: gap, Look: mid})
			y := add(Shot{Seconds: 5 + float64(i%3), Look: last})
			c.Changes = append(c.Changes, x, y)
			switch {
			case returns:
				c.Want = append(c.Want, Event{x, FlashEvent})
			case gap < 3:
				c.Want = append(c.Want, Event{x, CutEvent})
			default:
				c.Want = append(c.Want, Event{x, CutEvent}, Event{y, CutEvent})
			}
			cases = append(cases, c)
			i++
		}
	}
	c := CloseCase{Name: "blend with weak first picture"}
	const blendLook = 6 // luma 120, unlike the case before
	lead(&c, blendLook, 6)
	// The same look 20 levels brighter, whose first picture is only 5 brighter:
	// a quarter-way blend of the two.
	levels := slices.Repeat([]int{20}, l.frame(8))
	levels[0] = 5
	x := add(Shot{Seconds: 8, Look: blendLook, Pulses: []Pulse{{Levels: levels, Blend: true}}})
	c.Changes = append(c.Changes, x)
	c.Want = append(c.Want, Event{x, CutEvent})
	return l, append(cases, c)
}

// TwinList is F9: two shots with equal mean luma and opposite layout, joined
// by a hard cut (the first cut) and by a dissolve (the gradual range).
func TwinList(w, h, fpsNum, fpsDen int) ShotList {
	return newList(w, h, fpsNum, fpsDen, []Shot{
		{Seconds: 8, Split: 1},
		{Seconds: 11, Split: 2},
		{Seconds: 9, Split: 1, In: Dissolve, InSeconds: 2},
	})
}

// EditFixture is one F10 pair: variant A and B of List. Static is the A time
// range of the event-free stretch between the halves, zero when there is none.
type EditFixture struct {
	Name   string
	List   ShotList
	Static [2]float64
}

// EditFixtures is F10. Cuts in the halves are 2-10 s apart, so their median
// gap is small enough for a 45 s stretch to count as quiet.
func EditFixtures(w, h, fpsNum, fpsDen int) []EditFixture {
	type build struct {
		name                      string
		half, opening, ins, still float64
		trim                      float64
	}
	builds := []build{
		{name: "insert-1s", half: 300, ins: 1},
		{name: "split-50-50", half: 240, ins: 90},
		{name: "static-180s", half: 240, opening: 17, still: 180},
		{name: "static-150s", half: 240, opening: 17, still: 150},
		{name: "static-100s", half: 240, opening: 17, still: 100},
		{name: "static-45s", half: 240, opening: 17, still: 45},
		{name: "two-offsets", half: 240, still: 150, trim: 10},
	}
	var out []EditFixture
	for _, b := range builds {
		r, look := seeded(10)
		var shots []Shot
		bOnly := func(seconds float64) Shot {
			return Shot{Seconds: seconds, Only: 1 + int(VariantB)}
		}
		if b.opening > 0 {
			s := bOnly(b.opening)
			s.Look = nextLook(r, look)
			shots = append(shots, s)
		}
		shots = append(shots, randomShots(r, look, b.half, 2, 10)...)
		second, secondLook := seeded(11)
		rest := randomShots(second, secondLook, b.half, 2, 10)
		// Looks around the join must differ with and without the middle shot.
		between := -1
		if b.ins > 0 || b.still > 0 {
			between = 0
			for between == *look || between == rest[0].Look {
				between++
			}
		}
		for rest[0].Look == *look || rest[0].Look == between {
			rest[0].Look = (rest[0].Look + 1) % len(palette)
			if len(rest) > 1 && rest[0].Look == rest[1].Look {
				rest[0].Look = (rest[0].Look + 1) % len(palette)
			}
		}
		f := EditFixture{Name: b.name}
		if b.ins > 0 {
			s := bOnly(b.ins)
			s.Look = between
			shots = append(shots, s)
		}
		if b.still > 0 {
			// A's time of the stretch: every earlier shot A has.
			for _, s := range shots {
				if s.Only != 1+int(VariantB) {
					f.Static[0] += s.Seconds
				}
			}
			f.Static[1] = f.Static[0] + b.still
			shots = append(shots, Shot{Seconds: b.still, Look: between, TrimB: b.trim})
		}
		f.List = newList(w, h, fpsNum, fpsDen, append(shots, rest...))
		out = append(out, f)
	}
	return out
}
