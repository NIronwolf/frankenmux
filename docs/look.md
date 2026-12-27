# The look

The rules for everything that is drawn in the window. The values are in `internal/render/look.go`,
which is the only file with colors and fonts; a test fails on a color anywhere else. The sentences
for the tags are in `internal/render/tagabout.go`. For the words, see [ui-wording](ui-wording.md).

All sizes are at 100% display scaling and are multiplied by `look.k`. The layer draws in
the pixels of the display, so text and lines are sharp at every scaling; a thin line is one whole pixel.
The mouse outside ImGui, the areas that take a click and the tests count in units of the window: turn places into those with
`pixelRect`, `cover` or `take`. A mistake there shows only at another scaling than 100%, so run `TestTransportRow` at 175% too.

## Color has a meaning

- **Green** is only for what goes into the final file: *Picked*, *Kept*, *Done*, and the whole card or row of it.
- **Red** is only for deletion and errors: *Marked*, what deletes, the whole card of a marked version, what cannot be used.
- **White** (filled) is the main button of a page or form. There is at most one.
- **Gray** (filled) is a state that is no choice for the final file: on the left or right, this tab, *Default*.
- The outlines around the film are blue for the left file and pink for the right one, and nothing else is.
- Everything else is gray on gray: the page `pageBack`, cards `cardBack`, dialogs `dialogBack`, fields `fieldBack`.
  Text is `textBright`, or `textDim` where it comes second.
- The main library has a white star, not a color.

## The ticket

A version has one number and one color, and its ticket is the same everywhere: on cards, on track cards,
in the corners of the picture, in the form and in the list of marked files. `ticket` draws all of them.

- Six colors, in this order: yellow, blue, purple, orange, teal, pink. Versions 7 to 12 have the same with
  stripes, 13 to 18 with stripes that lean the other way. Then it starts again.
- Small is 38 wide, normal 54. The height is 0.68 of the width.
- These colors are for nothing but a version.

## Fonts

| Font | For |
| --- | --- |
| Grenze | headings of pages and dialogs |
| National Park | all other text, buttons and tags |
| Routed Gothic | the number on a ticket, times, release groups, keys on buttons |

Take one by its role (`faceText`, `faceTag`, `faceFigures` and so on), not by its name. The digit 1 of Routed
Gothic is that of National Park, as its own is a bare stroke. Figures that change or stand below each other are in Routed
Gothic, where all digits have the same width. `scripts/fonts.py` makes another weight.

The fonts have Latin letters with their accents. Other scripts (Greek, Cyrillic, Chinese, Japanese,
Korean) show as question marks.

## Buttons

A button is an outline with a word, a sign, or both. All are drawn by `button` in `imgui_transport.go`.

| State | Look |
| --- | --- |
| Normal | gray outline, nothing in it |
| Under the mouse | white outline, a little brighter inside |
| Main button | white, with dark text |
| Chosen (*Picked*, *Kept*, *Done*) | green |
| *Marked*, and what deletes | red |
| Another state | gray |
| Off | dashed outline, gray text. It stays in its place |
| Has the keyboard | a white ring |

- The key is in a cap on the button, where there is room for it, and only where the key acts now. Where
  there is none, `?` turns the words into the keys.
- A button keeps its width in all its states: it is as wide as its longest word.

## Tags

A tag states a fact and is never clickable, so it has no outline like a button's: a quiet ground by the
kind of fact (source, edition, size, range, codec, sound, subtitles). Rates and other plain facts have a
thin line. So has a fact that only a name states, if it was looked for in the file and not found. On red all tags are dark. A release group is no tag: capitals, spaced, without a ground.

Every tag has a sentence, shown when the mouse is on it. A new tag needs one in `tagAbout`, or a test fails.
`cardTag.about` gives the lines, wherever they are shown.

## What never moves

1. A control keeps its place and size in every state. What does not apply is off, not gone.
2. Picking, marking, keeping and pointing at something change no size of a card, the panel or the film.
3. A version keeps its number, color and place in the list while its title is open.
4. A list scrolls only when the person scrolls it, or to bring into view what a key has just chosen.
