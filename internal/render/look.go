// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui && !imguispike

package render

import (
	_ "embed"
	"fmt"
	"math"
	"strings"
	"unsafe"

	"github.com/AllenDang/cimgui-go/imgui"
)

// The look of the program (docs/look.md): its colors, sizes and fonts by what they are for, and the
// parts that are drawn in more than one place. No other file has a color of its own
// (look_test.go). Sizes are at 100% display scaling.

func rgb(hex uint32) imgui.Vec4 {
	return imgui.NewVec4(float32(hex>>16)/255, float32(hex>>8&255)/255, float32(hex&255)/255, 1)
}

// faint is a color that lets through what is below it.
func faint(c imgui.Vec4, strong float32) imgui.Vec4 {
	c.W *= strong
	return c
}

var (
	white, black = rgb(0xffffff), rgb(0x000000)

	// Surfaces and lines.
	pageBack     = rgb(0x1a1a1a) // The window, the row under the film and the panel.
	cardBack     = rgb(0x2d2d2d) // A version, a file, a build.
	cardHover    = rgb(0x363636)
	shownLine    = rgb(0x8c8c8c) // Around a card that is on screen.
	dialogBack   = rgb(0x262626)
	dialogLine   = rgb(0x6a6a6a)
	veil         = faint(black, .73) // Over what is behind a dialog.
	fieldBack    = rgb(0x101010)
	fieldHover   = rgb(0x1c1c1c)
	fieldLine    = rgb(0x5a5a5a)
	selectedBack = rgb(0x3a3a3a) // With a white bar at the left.
	noteBack     = rgb(0x343434) // A warning that stops nothing.
	infoBack     = rgb(0x141414) // Nothing shines through it.
	infoLine     = rgb(0x4c4c4c)
	overFilm     = faint(pageBack, .97) // The shortcuts and messages over the picture.
	rulerBack    = rgb(0x232323)
	rulerDone    = rgb(0x343434) // The part of the film before this picture.
	rulerLine    = rgb(0x8c8c8c)
	cardLine     = rgb(0x434343) // Between the tracks of a version.
	trackNow     = rgb(0x434343) // The one that is heard or shown, if it is not kept.
	meterBack    = rgb(0x1a1a1a)
	keyLine      = rgb(0x8c8c8c) // Around a key that does something, on the drawn keyboard,
	keyUnused    = rgb(0x3a3a3a) // and one that does not.
	filmAround   = rgb(0x3e3e3e) // What is in no file, while Info shows that.
	hatchLine    = faint(white, .38)
	scrollGrab   = rgb(0x5c5c5c)

	// Text.
	textBright = rgb(0xededed)
	textDim    = rgb(0xb0b0b0) // The second in rank.
	textHelp   = rgb(0xd6d6d6)
	textDone   = rgb(0xb4b4b4) // A title that is done.
	textGroup  = rgb(0xc6c6c6) // A release group.
	textOff    = rgb(0x979797) // A button that is off.
	textOnRed  = rgb(0xe3c9c7) // The second in rank on a red card.
	textDark   = rgb(0x111111) // On white.
	textBad    = rgb(0xff9a90) // An error on the page or in a dialog.

	// Meaning. Green is only for what goes into the final file, red only for deletion and errors.
	pickedFill = rgb(0x31774f) // The buttons Picked, Kept and Done.
	pickedBack = rgb(0x20372b) // The picked version and a kept track,
	pickedLine = rgb(0x498362)
	pickedNow  = rgb(0x2e483b) // and one that is heard or shown.
	markedFill = rgb(0xc72e29) // The button Marked, those that delete, and the line around what is marked.
	markedBack = rgb(0x541e1c)
	noLine     = rgb(0xdc5a56) // Around what cannot be used.
	stateFill  = rgb(0x565656) // A state that is no choice for the final file: Left, this tab, Default.
	mainFill   = rgb(0xefefef) // The main button.

	buttonLine = rgb(0x787878)
	offLine    = rgb(0x5d5d5d)

	// The outlines of what the left and the right file cover.
	outlineColors = [2]imgui.Vec4{rgb(0x33d9ff), rgb(0xff73cc)}
	outlineDark   = faint(black, .8)

	onMarked  = faint(black, .31) // A tag on red.
	plainLine = rgb(0x5c5c5c)     // Around a tag without a ground
	tagFills  = map[tagKind]imgui.Vec4{
		tagSource: rgb(0x3e5065), tagEdition: rgb(0x404040), tagSize: rgb(0x4f4f4f), tagRange: rgb(0x5c4c38),
		tagCodec: rgb(0x534b63), tagSound: rgb(0x2e4e52), tagSubtitles: rgb(0x47503f), tagOther: rgb(0x404040),
		tagState: stateFill,
	}

	// The list of titles.
	sideBack     = rgb(0x222222) // The boxes at its right.
	rowLine      = rgb(0x313131) // Between two rows,
	sideLine     = rgb(0x434343) // two parts of a box
	headLine     = rgb(0x6a6a6a) // and below the names of the columns.
	groupBack    = rgb(0x4a4a4a) // The group whose titles are shown.
	textNote     = rgb(0xcfcfcf)
	brandColor   = rgb(0xe9875a) // The sign of the program.
	rowHover     = faint(white, .05)
	previewLight = rgb(0x4a3a2a) // The film in the settings, where there is no still.

	// The small film frame (film.go).
	filmBack  = rgb(0x0b0b0b)
	filmHole  = rgb(0x545454)
	filmEmpty = rgb(0x6a6a6a) // Around the place of what is not chosen yet, or left out,
	filmBlank = rgb(0x3c3c3c) // and of what is not written yet.

	// The build page.
	ruleLine  = rgb(0x4c4c4c)
	partHover = faint(white, .1) // The part that the mouse is on, in the list or on the film.

	// The versions: the color, and the darker one of the stripes.
	ticketColors = [6][2]imgui.Vec4{
		{rgb(0xe9b320), rgb(0x8b6a0e)}, {rgb(0x3c89e2), rgb(0x144985)}, {rgb(0xac6ad7), rgb(0x552079)},
		{rgb(0xe87a30), rgb(0x8a400f)}, {rgb(0x21b0ba), rgb(0x177b82)}, {rgb(0xda58aa), rgb(0x7d1c5a)},
	}
)

const (
	cardRound   = 6
	buttonRound = 4.5
	tagRound    = 2.5
	tagHigh     = 21
	tagPad      = 6.5
	tagGap      = 5
	capRound    = 3
	capLeast    = 19
	capHigh     = 17
	buttonGap   = 7  // Between the sign, the word and the key.
	iconSize    = 17 // The sign on a button; it is a little smaller than this.

	ticketSmall, ticketNormal = 38, 54
	ticketShape               = .68 // Its height by its width.
)

// Fonts. ImGui's size of a font is the height of a line in it. The designers' sizes go by the em;
// these turn one into the other.
const (
	parkEm   = 1.33
	grenzeEm = 1.48
	routedEm = 1657. / 1024
)

// Where the middle of a capital is in the line, from the top.
const (
	parkMiddle   = .511
	grenzeMiddle = .538
	routedMiddle = .549
)

//go:embed fonts/NationalPark-500.ttf
var park500 []byte

//go:embed fonts/NationalPark-550.ttf
var park550 []byte

//go:embed fonts/NationalPark-600.ttf
var park600 []byte

//go:embed fonts/NationalPark-650.ttf
var park650 []byte

//go:embed fonts/NationalPark-400-one.ttf
var parkOne []byte

//go:embed fonts/Grenze-400.ttf
var grenze400 []byte

//go:embed fonts/Grenze-600.ttf
var grenze600 []byte

//go:embed fonts/routed-gothic.ttf
var routed400 []byte

// role is what a text is for, which gives it its font and size.
type role int

const (
	faceText role = iota // All that is none of the others.
	faceStrong
	faceButton
	faceButtonSmall
	faceMain // The main button of a page.
	faceTag
	faceCap     // The key on a button.
	faceFigures // Times and other numbers that stand below each other.
	faceGroup
	faceTitle
	faceYear
	faceHeading      // Of a page or a dialog,
	faceHeadingLight // and what is after it, such as the year. No page has that yet (#201).
	faceHeadingSmall // Of a box in the panel.
	faceGroupCard    // A release group on a card.
	faceTime         // Where the film is.
	faceHelp         // The help line.
	faceKey          // What a key does, on the drawn keyboard,
	faceKeyName      // and what is on it.
	faceNumber       // On a ticket. Its size goes by that.

	// The list of titles.
	faceBrand // The name of the program.
	faceSelected
	faceSelectedLight
	faceSection // A heading in the list and in a form,
	faceSectionLight
	faceColumn // and of a column.
	faceNote
	faceFile       // The name of a file.
	faceGroupLarge // A release group where there is room.

	// The build page.
	facePage // Its heading,
	facePageLight
	facePart     // its text,
	facePartKind // what a part is,
	facePercent  // and how far it is.
	faceLeft
	roles
)

// roleLook is a font by its index in loadFonts, its size, and where capitals have their middle.
type roleLook struct {
	font         int
	size, middle float32
}

const (
	fontPark500 = iota
	fontPark550
	fontPark600
	fontPark650
	fontGrenze400
	fontGrenze600
	fontRouted
	fontCount
)

const textSize = 14.5 * parkEm // Of the normal text.

var roleLooks = [roles]roleLook{
	faceText:          {fontPark500, textSize, parkMiddle},
	faceStrong:        {fontPark600, textSize, parkMiddle},
	faceButton:        {fontPark550, 14 * parkEm, parkMiddle},
	faceButtonSmall:   {fontPark550, 13 * parkEm, parkMiddle},
	faceMain:          {fontPark650, 14 * parkEm, parkMiddle},
	faceTag:           {fontPark500, 13.2 * parkEm, parkMiddle},
	faceCap:           {fontRouted, 12 * routedEm, routedMiddle},
	faceFigures:       {fontRouted, 15.5 * routedEm, routedMiddle},
	faceGroup:         {fontRouted, 14.5 * routedEm, routedMiddle},
	faceTitle:         {fontPark600, 17 * parkEm, parkMiddle},
	faceYear:          {fontPark500, 15 * parkEm, parkMiddle},
	faceHeading:       {fontGrenze600, 22 * grenzeEm, grenzeMiddle},
	faceHeadingLight:  {fontGrenze400, 22 * grenzeEm, grenzeMiddle},
	faceHeadingSmall:  {fontGrenze600, 20 * grenzeEm, grenzeMiddle},
	faceGroupCard:     {fontRouted, 20.5 * routedEm, routedMiddle},
	faceTime:          {fontRouted, 24 * routedEm, routedMiddle},
	faceHelp:          {fontPark500, 15 * parkEm, parkMiddle},
	faceKey:           {fontPark500, 12 * parkEm, parkMiddle},
	faceKeyName:       {fontRouted, 13 * routedEm, routedMiddle},
	faceNumber:        {fontRouted, .56 * routedEm, routedMiddle}, // Times the width of the ticket.
	faceBrand:         {fontGrenze600, 31 * grenzeEm, grenzeMiddle},
	faceSelected:      {fontGrenze600, 30 * grenzeEm, grenzeMiddle},
	faceSelectedLight: {fontGrenze400, 30 * grenzeEm, grenzeMiddle},
	faceSection:       {fontGrenze600, 19 * grenzeEm, grenzeMiddle},
	faceSectionLight:  {fontGrenze400, 19 * grenzeEm, grenzeMiddle},
	faceColumn:        {fontPark600, 13.5 * parkEm, parkMiddle},
	faceNote:          {fontPark500, 13.3 * parkEm, parkMiddle},
	faceFile:          {fontPark600, 15.5 * parkEm, parkMiddle},
	faceGroupLarge:    {fontRouted, 19 * routedEm, routedMiddle},
	facePage:          {fontGrenze600, 32 * grenzeEm, grenzeMiddle},
	facePageLight:     {fontGrenze400, 32 * grenzeEm, grenzeMiddle},
	facePart:          {fontPark500, 16 * parkEm, parkMiddle},
	facePartKind:      {fontPark650, 16 * parkEm, parkMiddle},
	facePercent:       {fontRouted, 50 * routedEm, routedMiddle},
	faceLeft:          {fontPark500, 20 * parkEm, parkMiddle},
}

// fonts are those of one ImGui context. Each window has its own, as its textures are its own.
type fonts [fontCount]*imgui.Font

// look is how the layer draws at the moment. Render owner only.
var look = struct {
	fonts
	k    float32 // The size of things against 100%, in pixels.
	unit float32 // A unit of the window in pixels. The mouse and the tests count in those.
}{k: 1, unit: 1}

// loadFonts adds the fonts to the current context. ImGui draws a letter when it is first needed, at
// the size in pixels that it then has, so they are sharp at every scaling and cost nothing before.
func loadFonts() (f fonts) {
	atlas := imgui.CurrentIO().Fonts()
	const reference = 100 // The size in em: only what merged fonts have to each other matters.
	add := func(data []byte, size float32, set func(*imgui.FontConfig)) *imgui.Font {
		config := imgui.NewFontConfig()
		defer config.Destroy()
		config.SetFontDataOwnedByAtlas(false) // It is part of the program, and never moves.
		if set != nil {
			set(config)
		}
		return atlas.AddFontFromMemoryTTFV(uintptr(unsafe.Pointer(&data[0])), int32(len(data)), size*reference, config, nil)
	}
	merged := func(c *imgui.FontConfig) { c.SetMergeMode(true) }
	for i, data := range [][]byte{park500, park550, park600, park650, grenze400, grenze600} {
		if i < fontGrenze400 {
			f[i] = add(data, parkEm, nil)
			continue
		}
		f[i] = add(data, grenzeEm, nil)
		add(park500, parkEm, merged) // For the few signs that only this one has.
	}
	// The digit 1 of Routed Gothic is a bare stroke. That of National Park takes its place, a
	// little larger and as wide as the other digits.
	f[fontRouted] = add(routed400, routedEm, func(c *imgui.FontConfig) { c.SetGlyphExcludeRanges(&noOne[0]) })
	add(parkOne, 1.02*parkEm, func(c *imgui.FontConfig) {
		c.SetMergeMode(true)
		c.SetGlyphMinAdvanceX(672. / 1024 * reference)
	})
	add(park500, parkEm, merged)
	return f
}

// noOne is the range from 1 to 1. ImGui keeps a copy of it.
var noOne = [3]imgui.Wchar{'1', '1', 0}

// startLook gives the current ImGui context its fonts and colors.
func startLook() fonts {
	f := loadFonts()
	imgui.StyleColorsDark()
	s := imgui.CurrentStyle()
	s.SetFontSizeBase(textSize)
	s.SetDisabledAlpha(1) // What is off has a look of its own.
	c := s.Colors()
	for _, set := range []struct {
		color imgui.Vec4
		of    []imgui.Col
	}{
		{textBright, []imgui.Col{imgui.ColText, imgui.ColCheckMark, imgui.ColPlotHistogram}},
		{textOff, []imgui.Col{imgui.ColTextDisabled}},
		{pageBack, []imgui.Col{imgui.ColWindowBg}},
		{fieldBack, []imgui.Col{imgui.ColPopupBg, imgui.ColFrameBg, imgui.ColFrameBgActive}},
		{fieldHover, []imgui.Col{imgui.ColFrameBgHovered}},
		{fieldLine, []imgui.Col{imgui.ColBorder}},
		{dialogBack, []imgui.Col{imgui.ColTitleBg, imgui.ColTitleBgActive}},
		{veil, []imgui.Col{imgui.ColModalWindowDimBg}},
		{faint(black, 0), []imgui.Col{imgui.ColChildBg, imgui.ColScrollbarBg, imgui.ColButton, imgui.ColBorderShadow}},
		{scrollGrab, []imgui.Col{imgui.ColScrollbarGrab}},
		{shownLine, []imgui.Col{imgui.ColScrollbarGrabHovered, imgui.ColScrollbarGrabActive}},
		{stateFill, []imgui.Col{imgui.ColCheckboxSelectedBg, imgui.ColHeader, imgui.ColHeaderActive, imgui.ColTextSelectedBg}},
		{selectedBack, []imgui.Col{imgui.ColHeaderHovered, imgui.ColButtonHovered, imgui.ColButtonActive}},
		{white, []imgui.Col{imgui.ColNavCursor}},
	} {
		for _, at := range set.of {
			c[at] = set.color
		}
	}
	s.SetColors(&c)
	return f
}

// setScale has all that follows drawn at the size k. Each part of the window begins with it.
func setScale(k float32) float32 {
	if !(k > 0) {
		k = 1
	}
	look.k = k
	s := imgui.CurrentStyle()
	s.SetFontScaleDpi(k)
	s.SetScrollbarSize(12 * k)
	s.SetScrollbarRounding(6 * k)
	s.SetPopupRounding(4 * k)
	s.SetItemInnerSpacing(imgui.NewVec2(7*k, 4*k))
	imgui.PushFont(look.fonts[fontPark500], textSize) // It takes the scale in.
	imgui.PopFont()
	return k
}

// hairline is one pixel, or more where things are large.
func hairline() float32 { return max(1, float32(math.Floor(float64(look.k)))) }

func (r role) font() (*imgui.Font, float32) { return look.fonts[roleLooks[r].font], r.pixels(look.k) }

// pixels is the size at the scale k: whole ones, as ImGui has it.
func (r role) pixels(k float32) float32 {
	return max(1, float32(math.Round(float64(roleLooks[r].size*k))))
}

// push has ImGui write in this font until imgui.PopFont.
func (r role) push() { imgui.PushFont(look.fonts[roleLooks[r].font], roleLooks[r].size) }

func (r role) wide(s string) float32 {
	font, size := r.font()
	return font.CalcTextSizeA(size, math.MaxFloat32, 0, s).X
}

// write puts s at x, with the middle of its capitals at y.
func (r role) write(draw *imgui.DrawList, x, y float32, color imgui.Vec4, s string) {
	font, size := r.font()
	draw.AddTextFontPtr(font, size, imgui.NewVec2(x, float32(math.Round(float64(y-size*roleLooks[r].middle)))), imgui.ColorU32Vec4(color), s)
}

// sized is write with letters that are part of their size.
func (r role) sized(draw *imgui.DrawList, x, y, part float32, color imgui.Vec4, s string) {
	font, size := r.font()
	size *= part
	draw.AddTextFontPtr(font, size, imgui.NewVec2(x, float32(math.Round(float64(y-size*roleLooks[r].middle)))), imgui.ColorU32Vec4(color), s)
}

// A release group is in capitals with some room between them.
const groupSpace = .05 / routedEm // By the size of the font.

func groupWide(s string) float32 { return faceGroup.groupWide(s) }

func writeGroup(draw *imgui.DrawList, x, y float32, color imgui.Vec4, s string) {
	faceGroup.writeGroup(draw, x, y, color, s)
}

func (r role) groupWide(s string) float32 {
	s = strings.ToUpper(s)
	return r.wide(s) + float32(len([]rune(s))-1)*groupSpace*r.pixels(look.k)
}

func (r role) writeGroup(draw *imgui.DrawList, x, y float32, color imgui.Vec4, s string) {
	for _, c := range strings.ToUpper(s) {
		r.write(draw, x, y, color, string(c))
		x += r.wide(string(c)) + groupSpace*r.pixels(look.k)
	}
}

func text(color imgui.Vec4, s string) {
	imgui.PushStyleColorVec4(imgui.ColText, color)
	imgui.TextUnformatted(s) // Names can hold anything, so never a format.
	imgui.PopStyleColor()
}

// textIn is a line of text in another font, high units high: a normal line, or one with buttons.
func textIn(r role, high float32, color imgui.Vec4, s string) {
	at := imgui.CursorScreenPos()
	r.write(imgui.WindowDrawList(), at.X, at.Y+high*parkMiddle, color, s)
	imgui.Dummy(imgui.NewVec2(r.wide(s), high))
}

// ticketHigh is the height of a ticket that is wide at 100%.
func ticketHigh(wide float32) float32 { return ticketShape * wide * look.k }

// ticket draws the sign of version n, wide units wide, with its upper left corner at x, y. It is the
// same everywhere, so a version is known by it.
func ticket(draw *imgui.DrawList, n int, x, y, wide float32) (to imgui.Vec2) {
	s := wide / 100 // The shape is on a field of 100 x 68.
	at := func(px, py float32) imgui.Vec2 { return imgui.NewVec2(x+px*s, y+py*s) }
	to = at(100, 100*ticketShape)
	n = max(1, n)
	colors, pattern := ticketColors[(n-1)%6], (n-1)/6%3
	shape := func() {
		draw.PathLineTo(at(5, 4))
		draw.PathLineTo(at(95, 4))
		draw.PathLineTo(at(95, 23))
		draw.PathBezierQuadraticCurveToV(at(85, 34), at(95, 45), 8)
		draw.PathLineTo(at(95, 64))
		draw.PathLineTo(at(5, 64))
		draw.PathLineTo(at(5, 45))
		draw.PathBezierQuadraticCurveToV(at(15, 34), at(5, 23), 8)
	}
	shape()
	draw.PathFillConcave(imgui.ColorU32Vec4(textDark))
	if pattern > 0 {
		const top, low, step = 7, 61, 6.5 * math.Sqrt2
		draw.PushClipRectV(at(8, top), at(92, low), true)
		for from := float32(-54); from < 100; from += 2 * step {
			a, b := from, from+(low-top) // Leaning to the right,
			if pattern == 2 {
				a, b = b, a // or to the left.
			}
			draw.AddQuadFilled(at(a, low), at(b, top), at(b+step, top), at(a+step, low), imgui.ColorU32Vec4(colors[1]))
		}
		draw.PopClipRect()
	}
	shape()
	draw.PathStrokeV(imgui.ColorU32Vec4(colors[0]), 7*s, imgui.DrawFlagsClosed)

	number, look1 := fmt.Sprint(n), roleLooks[faceNumber]
	font, size := look.fonts[look1.font], look1.size*wide
	place := imgui.NewVec2(x+(wide-font.CalcTextSizeA(size, math.MaxFloat32, 0, number).X)/2, y+wide*ticketShape/2-size*look1.middle)
	if pattern > 0 { // The stripes would eat it.
		out := .08 * .56 * wide
		for i := range 12 {
			sin, cos := math.Sincos(float64(i) * math.Pi / 6)
			draw.AddTextFontPtr(font, size, imgui.NewVec2(place.X+out*float32(cos), place.Y+out*float32(sin)), imgui.ColorU32Vec4(textDark), number)
		}
	}
	draw.AddTextFontPtr(font, size, place, imgui.ColorU32Vec4(white), number)
	return to
}

// keyCap is a key in its outline, with its middle at y. A key has at least a square one.
func keyCap(draw *imgui.DrawList, x, y float32, color imgui.Vec4, key string) {
	wide, high := capWide(key), float32(math.Round(float64(capHigh*look.k)))
	top := float32(math.Round(float64(y - high/2)))
	color = faint(color, .75)
	draw.AddRectV(imgui.NewVec2(x, top), imgui.NewVec2(x+wide, top+high), imgui.ColorU32Vec4(color), capRound*look.k, hairline(), 0)
	faceCap.write(draw, x+(wide-faceCap.wide(key))/2, y, color, key)
}

// bigKey is a key as large as on a keyboard, with its middle at x, y.
func bigKey(draw *imgui.DrawList, x, y float32, color imgui.Vec4, key string) {
	half := 13 * look.k
	draw.AddRectV(imgui.NewVec2(x-half, y-half), imgui.NewVec2(x+half, y+half), imgui.ColorU32Vec4(color), capRound*look.k, hairline(), 0)
	faceTitle.write(draw, x-faceTitle.wide(key)/2, y, color, key)
}

func capWide(key string) float32 {
	if key == "" {
		return 0
	}
	return max(capLeast*look.k, faceCap.wide(key)+8*look.k)
}

// chip is a word on a ground of its own, as high as a button, with its upper left corner at
// x, y. It returns its width.
func chip(word string, ground imgui.Vec4, x, y float32) float32 {
	pad, high := tagPad*look.k, imgui.FrameHeight()
	wide := faceTag.wide(word) + 2*pad
	in := (high - tagHigh*look.k) / 2
	draw := imgui.WindowDrawList()
	draw.AddRectFilledV(imgui.NewVec2(x, y+in), imgui.NewVec2(x+wide, y+high-in), imgui.ColorU32Vec4(ground), tagRound*look.k, 0)
	faceTag.write(draw, x+pad, y+high/2, white, word)
	return wide
}

// box is a ground with a line around it. Without a line that has no strength.
func box(draw *imgui.DrawList, from, to imgui.Vec2, ground, line imgui.Vec4, round float32) {
	draw.AddRectFilledV(from, to, imgui.ColorU32Vec4(ground), round*look.k, 0)
	if line.W > 0 {
		in := hairline() / 2
		draw.AddRectV(imgui.NewVec2(from.X+in, from.Y+in), imgui.NewVec2(to.X-in, to.Y-in), imgui.ColorU32Vec4(line), round*look.k, hairline(), 0)
	}
}

// notice is a warning on a ground of its own, as wide as there is room: red when it stops something.
func notice(stops bool, s string) {
	pad := imgui.NewVec2(10*look.k, 6*look.k)
	at, wide := imgui.CursorScreenPos(), imgui.ContentRegionAvail().X
	high := imgui.CalcTextSizeV(s, false, wide-2*pad.X).Y + 2*pad.Y
	ground, line := noteBack, faint(black, 0)
	if stops {
		ground, line = markedBack, noLine
	}
	box(imgui.WindowDrawList(), at, imgui.NewVec2(at.X+wide, at.Y+high), ground, line, buttonRound)
	imgui.SetCursorScreenPos(imgui.NewVec2(at.X+pad.X, at.Y+pad.Y))
	imgui.PushTextWrapPosV(imgui.CursorPosX() + wide - 2*pad.X)
	text(textBright, s)
	imgui.PopTextWrapPos()
	imgui.SetCursorScreenPos(at)
	imgui.Dummy(imgui.NewVec2(wide, high))
}

// centered writes a heading and the lines below it around x, from y on, and returns where it ends.
func centered(draw *imgui.DrawList, x, y, wide float32, lines ...string) float32 {
	clip := imgui.NewVec4(x-wide/2, 0, x+wide/2, imgui.CurrentIO().DisplaySize().Y)
	for i, s := range lines {
		r, color := faceText, textDim
		if i == 0 {
			r, color = faceHeading, textBright
		}
		font, size := r.font()
		room := font.CalcTextSizeA(size, math.MaxFloat32, wide, s)
		draw.AddTextFontPtrV(font, size, imgui.NewVec2(x-room.X/2, y), imgui.ColorU32Vec4(color), s, wide, &clip)
		y += room.Y + 6*look.k
	}
	return y
}

// percentBar is how far something is, wide x high from the upper left corner at.
func percentBar(draw *imgui.DrawList, at imgui.Vec2, wide, high, part float32) {
	box(draw, at, imgui.NewVec2(at.X+wide, at.Y+high), fieldBack, faint(black, 0), high/2/look.k)
	if part > 0 {
		draw.AddRectFilledV(at, imgui.NewVec2(at.X+max(high, wide*min(1, part)), at.Y+high), imgui.ColorU32Vec4(textBright), high/2, 0)
	}
}

// underline says that something is clearly better than the others. y is where it is.
func underline(draw *imgui.DrawList, x, y, wide float32, color imgui.Vec4) {
	thick := max(1, float32(math.Round(1.7*float64(look.k))))
	y = float32(math.Round(float64(y)))
	draw.AddRectFilled(imgui.NewVec2(x, y), imgui.NewVec2(x+wide, y+thick), imgui.ColorU32Vec4(color))
}

// meter compares a figure with the largest one. Its middle is at y.
func meter(draw *imgui.DrawList, x, y, wide, part float32) {
	high := 6 * look.k
	draw.AddRectFilledV(imgui.NewVec2(x, y-high/2), imgui.NewVec2(x+wide, y+high/2), imgui.ColorU32Vec4(meterBack), high/2, 0)
	draw.AddRectFilledV(imgui.NewVec2(x, y-high/2), imgui.NewVec2(x+max(high, wide*min(1, part)), y+high/2), imgui.ColorU32Vec4(textDim), high/2, 0)
}

// star is the sign of the main library, with its middle at x, y.
func star(draw *imgui.DrawList, x, y, radius float32, color imgui.Vec4) {
	for i := range 10 {
		r := float64(radius)
		if i%2 == 1 {
			r *= .45
		}
		sin, cos := math.Sincos(float64(i)*math.Pi/5 - math.Pi/2)
		draw.PathLineTo(imgui.NewVec2(x+float32(r*cos), y+float32(r*sin)))
	}
	draw.PathFillConcave(imgui.ColorU32Vec4(color))
}

const mainWordText = "Main folder"

func mainWordWide() float32 { return 17*look.k + faceButtonSmall.wide(mainWordText) }

// mainWord says at the cursor that something is in the main library.
func mainWord() {
	const word = mainWordText
	at, high := imgui.CursorScreenPos(), imgui.TextLineHeight()
	draw, y := imgui.WindowDrawList(), at.Y+high*parkMiddle
	star(draw, at.X+6*look.k, y, 6*look.k, textBright)
	faceButtonSmall.write(draw, at.X+17*look.k, y, textBright, word)
	imgui.Dummy(imgui.NewVec2(17*look.k+faceButtonSmall.wide(word), high))
}

// fit is s, or as much of its start as fits into wide, with dots.
func (r role) fit(s string, wide float32) string {
	if r.wide(s) <= wide {
		return s
	}
	runes := []rune(s)
	low, high := 0, len(runes) // Of so many the low ones fit.
	for low < high {
		if n := (low + high + 1) / 2; r.wide(string(runes[:n])+"...") <= wide {
			low = n
		} else {
			high = n - 1
		}
	}
	return strings.TrimRight(string(runes[:low]), " ") + "..."
}

// line writes s at x, with the middle of its capitals at y, or as much of it as fits into wide. It
// returns where it ends.
func (r role) line(draw *imgui.DrawList, x, y, wide float32, color imgui.Vec4, s string) float32 {
	s = r.fit(s, wide)
	r.write(draw, x, y, color, s)
	return x + r.wide(s)
}

// brand is the sign of the program, high pixels high, with its upper left corner at x, y. It returns
// its width.
func brand(draw *imgui.DrawList, x, y, high float32) float32 {
	s := high / 46 // It is drawn on a field of 56 x 46.
	at := func(px, py float32) imgui.Vec2 { return imgui.NewVec2(x+px*s, y+py*s) }
	fill, dark := imgui.ColorU32Vec4(brandColor), imgui.ColorU32Vec4(pageBack)
	for _, p := range [][2]float32{{7, 3}, {49, 3}, {49, 32}, {42, 42}, {14, 42}, {7, 32}} {
		draw.PathLineTo(at(p[0], p[1]))
	}
	draw.PathFillConvex(fill)
	draw.AddRectFilled(at(0, 23), at(7.5, 32), fill)
	draw.AddRectFilled(at(48.5, 23), at(56, 32), fill)
	for px := float32(11); px < 45; px += 9.6 {
		draw.AddRectFilled(at(px, 6.5), at(min(45, px+5), 11.5), dark)
	}
	line := func(wide float32, from, to imgui.Vec2) {
		draw.PathLineTo(from)
		draw.PathLineTo(to)
		draw.PathStrokeV(dark, wide*s, 0)
	}
	line(3.6, at(13, 21), at(24, 22))
	line(3.6, at(32, 22), at(43, 21))
	line(3.6, at(20, 33), at(36, 33))
	for i := range 3 {
		px := 24 + 5*float32(i)
		line(2, at(px, 29), at(px, 37))
	}
	return 56 * s
}

// pageScale is the size of things on a page that fills a window of w x h: larger where there is more
// room than on a Full HD display, and smaller where there is less. k is the display's scaling.
func pageScale(w, h, k float32) float32 {
	if !(k > 0) {
		k = 1
	}
	return k * max(.66, float32(math.Pow(float64(min(w/(1920*k), h/(1080*k))), .6)))
}
