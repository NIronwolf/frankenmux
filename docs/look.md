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
- The outlines around the film are blue for the left file and pink for the right one, and nothing else is. Each goes around the file's whole image, bars included.
- Everything else is gray on gray: the page `pageBack`, cards `cardBack`, dialogs `dialogBack`, fields `fieldBack`.
  Text is `textBright`, or `textDim` where it comes second.
- The main folder has a white star, not a color.

## The ticket

A version has one number and one color, and its ticket is the same everywhere: on cards, on track cards,
in the corners of the picture, in the form and in the list of marked files. `ticket` draws all of them.

- Six colors, in this order: yellow, blue, purple, orange, teal, pink. Versions 7 to 12 have the same with
  stripes, 13 to 18 with stripes that lean the other way. Then it starts again.
- Small is 38 wide, normal 54. The height is 0.68 of the width.
- These colors are for nothing but a version.

## The small film frame

`filmFrame` (film.go, imgui_film.go) shows what is chosen for the final file as a frame of 70 mm film: the picture in the color
of its version, the sound tracks beside it, the subtitles below it, each with the number of its version and its language.
More than two channels look like the data on a print, mono and stereo like a wave form.

- It is drawn as wide as its place, and is 700 units wide and 211 to 295 high by the rows of subtitles. Leave the room of 297 always, so that nothing below it moves.
- The picture never changes its place or size. Up to 10 sound tracks and 15 subtitles have a place; the last one counts the rest.
- What is not chosen yet is an empty outline.
- `readStill` gets the picture out of the file. It waits for the disk, so never call it on the window's thread or the render owner.

## The build page

It covers the window (`imgui_build.go`): at the left one block of at most 1000 wide, at the right the long film, 820 wide or 41% of the window.
All of it gets smaller in a window less than 1700 wide.

- The block is a heading, the parts (42 each, more where there are many), the message (58), the fields or the progress (120), and the buttons. Free height is above and below it, never between its rows.
  With more parts than fit the list scrolls inside the block.
- The block has the same height for the form, the build and the file that is done, so nothing jumps when one turns into the next. What the page of a built file has to say scrolls inside it if it is more.
- The message has one line for all there is to say, and the help line is at the bottom of the window. Neither pushes anything away.
- A click or Enter does nothing in the first half second after the page has turned into another state, as it was meant for the one before. Escape works at once.
- The long film (`reel.go`, `imgui_reel.go`) has the measures of 65/70 mm film: five round-edged (Bell & Howell) perforations a picture, the sound beside the image and outside the perforations. It is drawn with the pen of the small frame.
  Several pictures are stills from different moments of the film. The sound looks digital with more than two channels, else like a wave. There is nothing where pictures meet.
- While a file is built the film moves up through a line at 62% of the height: what is done is in full light, what comes is dark. It moves by the real progress and by nothing else, at 24 pictures a second, so that it takes little from the build.
- The stills are read by ffmpeg at the lowest priority, one at a time, only for the page that is open, and kept in memory only. The page of a build that has not ended reads one at most, and shows what the form has read.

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
  there is none, the help line names it, and `?` shows all keys.
- A button keeps its width in all its states: it is as wide as its longest word (`barButton.room`).
- Every button says in the help line what a click does (`hint`).

## Tags

A tag states a fact and is never clickable, so it has no outline like a button's: a quiet ground by the
kind of fact (source, edition, size, range, codec, sound, subtitles). Rates and other plain facts have a
thin line. So has a fact that only a name states, if it was looked for in the file and not found. On red all tags are dark. A release group is no tag: capitals, spaced, without a ground.

Every tag has a sentence, shown when the mouse is on it. A new tag needs one in `tagAbout`, or a test fails.
`cardTag.about` gives the lines, wherever they are shown.

## The comparison

From top to bottom, or from side to side: the film, the controls, the panel. The sizes that the mouse needs too are in `native.h`, the others at the top of `imgui_panel.go`.

- The controls are 121 high: the ruler 40, the buttons 45, the help line 26, and a gap. They are always below the film, and as wide as it has room.
- The panel is 256 high below the film, 264 above it, and 460 wide at a side. It has the pages and places, then the cards, then *Final file so far*, which stays while the cards scroll.
  That has *Builds* in its heading, and *Pick the best* and *Build final file...* below the film frame.
- The film has a margin of 11. Its size goes by the two versions shown (`sharedCanvas`) and by nothing else.
- While the film plays, the controls and the panel fade, each on its own (`fade.go`). What is drawn in them needs nothing for that: `dimmed` darkens all of it at the end. Dialogs, tooltips and the shortcuts do not fade.
- Tooltips and dialogs are opaque.
- Around the film it is black. With Info open it is gray (`filmAround`), so that black bars, which are hatched then, are not taken for the empty part of the window.
- The cards of Info lie beside the film where there is room, else over it. The loupe is over them.
- The keyboard (`keyboard.go`) takes the place of a panel below or above the film; elsewhere it lies over the lower part of the film. It has only keys that act on this page: a new key goes in there and into the list in `controls.go`.

## The list of titles

One line for each title, all the same height; only those in sight are drawn, so thousands of them cost nothing. The columns are as wide as
the list allows, and the same for all titles. What is selected has its details in the boxes at the right, which keep their places and
heights: the title with its film frame, the folders by group, and the marked files. A box scrolls inside itself if it has more.

- The arrows at the head of a column sort by it. They have their place there whether it is sorted by or not.
- A path that is too long is shortened in the middle, between two folders (`shortPath`). The whole one is in the sentence that comes with the mouse.
- A dialog lies over the darkened page and has the room for its error from the start.
- What the disk must be asked is asked in the background, also for a form: until the answer is there the form stays as it is, with its button off.

## What never moves

`TestNothingMoves` measures this on all pages and in all places of the panel, `TestBuildPage` on the build page.

1. A control keeps its place and size in every state. What does not apply is off, not gone.
2. Picking, marking, keeping, playing, Info, the shortcuts and pointing at something change no size of a card, the panel or the film.
   Only another version on the left or right can change the size of the film.
3. A version keeps its number, color and place in the list while its title is open.
4. A list scrolls only when the person scrolls it, or to bring into view what a key has just chosen.
