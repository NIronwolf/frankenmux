# Building frankenmux

The native renderer is opt-in (`mpvgl` plus cgo). Without it the program builds with no
native libraries but cannot show anything; `make check` builds that portable path for Linux
and Windows. It is **not** a rendering build. `make app` builds the real Linux program,
`bin/frankenmux` (`make app` is its old name); `make app-windows-cross` compile-checks the
real Windows renderer from Linux (see below; it runs nothing).
Tag `imgui` adds the buttons in the window, drawn with Dear ImGui through the
prebuilt `cimgui-go` module (C++, so a C++ compiler is needed too). `make app` and
`make app-windows-cross` use both tags. With `mpvgl` alone the player has no buttons
and works by its keys. The first build with `imgui` compiles about a minute and a half
longer; later ones do not. If GCC itself crashes on that first build (`internal compiler
error`, seen now and then with GCC 16.2), run it again. System mpv and OpenGL remain runtime dependencies, and so does GLFW except in `make app` on Linux;
redistribution must include applicable GPL notices and sources.

## Linux

Install Go matching go.mod, a C compiler, pkg-config, FFmpeg (ffmpeg and ffprobe),
libmpv development headers, GLFW development headers and OpenGL development headers.
For Debian-family systems the native packages are `libmpv-dev libglfw3-dev
libgl-dev pkg-config ffmpeg build-essential`.

`make app` does not use the system's GLFW. On Wayland a program needs one more call than GLFW has to
let the mouse move its window, to know which half of the picture a file is dropped on, to fill the display its window is on, and to keep the panel's own window in front of the film, so `scripts/glfw.sh` fetches the official GLFW 3.5.1 source (checked by its SHA-256),
adds `third_party/glfw/drag.patch` and builds a static library in `build/glfw/`. That happens once, and again when the patch changes. It needs
curl, CMake, patch, wayland-scanner and the headers of Wayland, xkbcommon and X11; for Debian-family systems
`curl cmake patch libwayland-dev libxkbcommon-dev xorg-dev`.

A plain `go build` or `go test` with the tags still uses the system's GLFW and lacks only those four things on Wayland (a dropped file is just added to the list, full screen goes to the first display, and a click on the film can hide the panel's own window behind it). To
test with ours (`CGO_LDFLAGS` is needed: Go's build cache does not notice what pkg-config finds):

```sh
glfw=$(scripts/glfw.sh)
PKG_CONFIG_PATH=$glfw/lib/pkgconfig CGO_LDFLAGS="-O2 -g -L$glfw/lib" go test -tags 'mpvgl imgui' ./internal/render
```

```sh
make check
make app
bin/frankenmux --version
bin/frankenmux --diag
bin/frankenmux 'source A.mkv' 'source B.mkv'
```

GLFW selects its installed platform backend. The app prints the selected backend.
It requires OpenGL 3.3. Both cores render into equal-sized RGBA8 FBOs in one GL
context. mpv preserves aspect ratio with letterboxing. The compositor copies
nearest texels without adding color conversion. This is an SDR comparison target;
HDR sources carry a persistent brightness warning. No native HDR output is claimed.

**Window size and full screen.** The window opens with the picture at 100%: one screen
pixel for each pixel of file A as it is meant to be shown (non-square pixels count at
their shown width; B is scaled to match). Alt+1, Alt+2 and Alt+3 size the window for a
picture at 50%, 100% and 200%; Alt+Enter or Alt+4 for the largest picture that fits the display. The
controls and the panel with the versions come on top of that size. A picture that does not fit the usable part of the
display gets the largest size that does. Where the height of the controls is what is missing, such as for a 2160 lines high picture on a display
of 2160 lines, they lie over the picture and come and go with the mouse as in full screen, and the panel stays beside it.
That is so for as long as the window keeps that height; in one of any other height the controls are below the picture. After resizing by hand the picture fits the
window and is never stretched. A new percentage shows in the help line for a moment, and I shows it all the time.

The whole image of both files is always there. When A and B have different shapes, both lie in one frame that is just large enough for the two, so the film can
get another size when another version is shown, and at no other time. Widescreen films are as wide as each other there, as in a cinema with a fixed screen width; an older 4:3 film beside
its widened version is as high. `--width` and `--height` open at a fixed size instead.

F11, or its button, turns full screen on and off. It shows the picture without the controls and the panel, on
the display the window is on, and the window gets its size back afterwards. All keys work there
except the size keys, which do nothing. Escape is for getting out of an action in progress,
which is manual sync mode or the drag of a version; otherwise it does nothing. Q quits, and so does closing the window from the desktop (Alt+F4).

**No border.** The window has no border and no title bar. Drag the picture to move it, from the panels of the sound and the subtitles too;
the black around the picture and the open areas of the panel and the controls work as well (beside and between the cards and buttons).
A double click in any of those places maximizes the window, and another restores it. In full screen nothing moves. On Windows and Wayland the edges resize it (10 pixels, and 24 at the corners; a button that close to an edge stays a button), and dragging it to an edge of the display snaps it, if the desktop does that.
On Wayland both need the GLFW that `make app` builds in (see [Linux](#linux)). With the system's GLFW, and for the edges on X11,
the desktop's own way remains: Meta + drag to move, and Meta + drag with the middle or the right button to resize, whichever the desktop is set to.

**The controls.** Under the video, from top to bottom:

- the position slider, with a ruler that has the times;
- the buttons: back to the list, one picture back (held down it goes on back), play or pause, one picture forward
  (held down it plays, as the period key does), the time, the sound with - and +. At the right the sync and **Swap sides**, or in the sound and subtitles panels what acts on
  the selected track, and then Info, Shortcuts and Full screen. In a narrow window some have only their sign;
- the help line, which says what the thing under the mouse does. Without one it says what was just done, or in the sound and subtitles panels which track you hear or see.

A button does what its key does, with Shift too. The slider and the time are those of the left video.
A click on the slider jumps when the button is let go. While it is dragged both sides show the last keyframe
(a picture stored whole, which needs no other one decoded before it) at or before the newest place, so the picture follows quickly; the two can be
different moments, and the status says `MOVING (NOT MATCHED)`. Letting go makes one exact jump to that place, and both sides match again.
A drag in playback stops it, and it goes on after the release. Any other control during a drag makes the exact jump first. The padlock beside the sync button is closed while a sync of the whole video is in force,
found automatically or locked by hand, and open otherwise. The button starts manual sync mode (Y), and in
the mode it locks the pair (Enter); the three buttons at the left do nothing there, like their keys.
In full screen, and in a window that the picture needs all of (see *Window size*), the controls show over the lower edge of the picture when the mouse moves and go
two seconds after it stops, unless the pointer is on them. The mouse in the panel does not bring them up.

**Fading.** While the film plays, the controls and the panel fade to 42 % of their light, so that they do not outshine it. Each comes back while the mouse is over it, and both on
a pause. How far they fade is a setting, from 0 (gone) to 100 (no fade), and remembered in `panel.json` in the data directory. Manual sync mode, dialogs and the shortcuts do not fade.

**What is playing.** I, or **Info**, shows a card over the picture for each of the two files, the left one at the upper left and the right one at the
upper right, and hides them again: the version's number, the file's name and folder, and a table with source, edition, picture size, HDR, codec, bit rate, picture rate, file size and sound,
where each side is (time and picture number), its speed if that is not its own, the size on screen, how the right side is
synced to the left one, and warnings about a file's picture timing. What is clearly better than in every other version is underlined, by the rules of *Pick the best*. The left card also names the sound track that is heard and the version it
comes from, with `(off)` or `(not heard)` while it is silent. The panels of the sound and the subtitles show one picture, so it is that one alone; the latter also names the subtitles that are shown. It works in full
screen and in manual sync mode too. The cards lie over the picture where there is no room beside it: neither the window nor the picture changes its size, and the mouse goes through. In a small window they have smaller text.
While they are there, the empty part of the window is gray, and black bars that are part of a file are hatched (see *Which black is in the file*).
A build without the `imgui` tag prints it to stdout instead.

**The loupe.** L switches it on and off. It shows the part of the picture around the mouse enlarged and follows the mouse: the right version, and the left one while
Shift is held, on either side of the split. The same part of the film stays in its middle, whatever the size of the two files. Up and Down, with
Shift too, change the version in it. The number of the version is in its lower corner, at the left for the left version and at the right for the right one.
The mouse wheel changes the magnification, which is shown for a moment: at `1x` one pixel of the larger file is one pixel of the screen, at `3x`, the usual, it is three wide and three high, up to `16x`.
Ctrl and the wheel change the size of the loupe. Both are remembered, in `panel.json` in the data directory. Pixels are shown as they are, without smoothing. What a file with a smaller picture than the other has in the loupe is a choice in **Settings...** in the list of titles:
**As in the picture**, the usual, has it scaled up to the size of the other one first, as in the picture itself. With **Raw pixels, while paused** each pixel of that file is a square of one color, a quarter of a second after the picture has come to rest; while the film plays, and during a jump or a step, the loupe is as in the picture. The part of the film
and its size stay the same, so these squares are larger than those of the other file, and one can be a pixel of the screen wider than the next where the sizes do not divide evenly. The color of most files has fewer pixels than their
brightness; that is still scaled up. If a file's pixels are not square, as on a DVD, it is also scaled in one direction, to its right shape. Subtitles in the picture are drawn at the size of the file.
A file larger than 3840x2160 is scaled down to that in both. The colors are those of the picture.
While it is on, the numbers of the two versions are in the upper corners of the picture. Both move to the lower corners when the loupe comes near, and back when it is away; the cards of Info have the same numbers and replace them.
The mouse pointer is hidden while the loupe is in sight, because it would cover the middle. Over the panel and the controls there is no loupe, but the pointer. It lies over the split and the outline, and behind
the panel and the controls, and over the cards of Info. The panels of the sound and the subtitles show the left picture alone, and so does the loupe there. In manual sync mode, where L steps the right picture, it is hidden, and it is
back afterwards. It works playing or paused and in full screen; while the film plays its pictures come first, so on a slow GPU the loupe and the split follow the mouse only with each picture. It needs the `imgui` tag.

**Which black is in the file.** On a pause a thin outline shows what each file's own picture covers: light blue for the left file, pink for the right
one, each on its side of the split. Black bars inside it are part of the file; black outside is only there because the two files or the window have different shapes.
It is gone after 1.5 seconds, and stays while I is on, playing or paused. An outline around all of the picture area means that all black in it is in the file.
Stepping does not bring it back. The place is the one that mpv reports for its video, always the whole image of the file. The panels of the sound and the subtitles have no outline,
nor has a build without the `imgui` tag.

While Info is open, black bars inside a file are hatched. They are looked for when it is opened, by `ffmpeg` in ten pictures of the file, so they come a moment later. What is black at both edges in all of
those pictures is a bar, as high as the smaller of the two; below 1% of the picture it is left out. It is a hint for the eye: nothing is cropped.

Buttons have their key on them where there is room, and only where the key acts now: those on **Pick** and **Mark for deletion** are on the versions left and right, those on **Keep** and **Make default** on the track that is heard.

**Shortcuts.** `?` or `/`, or the button, shows a keyboard in the place of the panel, at the same height, with what each key does on this page. Where the panel is at a side, hidden
or in its own window, it lies over the lower part of the picture. Nothing else moves. A tap switches; holding the key shows it until it is let go. All keys work while it is there.

On Wayland a program is not told where its window is or how much of the display is free.
The app asks once at the start, with a maximized window that is never shown, so the size
that fits is that of the display the desktop chose then. The desktop alone places
the window: after growing it may reach past the edge of the screen. Full screen
goes to the first display, and GNOME may maximize a window that opens almost as large as
the display (black bars at the sides; the size keys undo that).

**Opening files.** Files and folders can be given on the command line or dropped on the window. A folder stands for
the videos in it (`.mkv`, `.mp4`, `.m2ts` and the like, not in folders inside it). Without any file the window opens
with the list of titles (below), and files dropped there are opened right away. One file is shown alone until there is a second; the keys and buttons that need two say so. What is
dropped is added to the list of versions and disturbs nothing that plays. A single file dropped on the left or right half of
the picture goes to that side too. A file that is in the list already is not added again, and one that is no video is
refused with a line over the picture.

`make install-desktop` offers `bin/frankenmux` under "Open with" for videos on Linux, for this user, and
`make uninstall-desktop` takes that back. The program must stay where it is. The default player stays the same: where the
desktop would take the new program because none was chosen by hand, the one it used before is written down as the choice.
Windows: see [below](#open-with-on-windows).

**The list of titles.** Without files the program shows the titles that have more than one version, in the folders that
you added. The folders are in groups, at the lower right. Each group is one collection: the versions of a title can be in different folders of its group, but not in two groups.

- **Add folder...** opens a form with the folder, its group, and whether it is the main folder of that. **Browse...** in it opens the
  system's own chooser (on Linux that of the program `zenity`; without it the path can be typed). A folder dropped on the list opens the form with its path filled in.
- **Add group...** opens a form with a name and a type. *Movies* goes by the IMDb ID in the name of the file or its folder, and else by title and year. *Generic*
  goes by the name alone, without what describes the encoding: `big_buck_bunny_crf18.mkv` and `Big Buck Bunny 4000k.mp4` are one title.
- **Edit...** beside a group or a folder opens the same form for it, with the button that removes it. Removing one leaves the files where they are.
- A click on a group shows its titles only, and **All groups** those of all. The buttons over the list do the same.

One folder of each group can be the main folder: see *Cleaning up* below. **Open files...** opens videos right away, without a folder.

A click selects a title, and a double click or **Compare** opens it. The box at the right has the selected one: what is chosen for its final file so far,
and its versions, in order of bit rate, so the largest opens on the left and the next on the right. Until the media information is read they go by file size.
**View files** lists all files of the title with everything the program knows about each, down to every sound and subtitle track. There a file can be compared, shown in the
file manager, moved to the main folder and marked for deletion.

The folders are looked through in the background at each start, while the list from the last time is already there. The media information is
read only for titles with several versions, and only for new or changed files. Nothing is synced ahead of time.

A title is called easy, with the reason in its row, if

- two versions look the same: the same size, and the same content in the few places that were compared (not in all of it), or
- one version is lower in resolution and in bit rate than another, and has no sound or subtitle track (by language, type and
  channels) that the other lacks. A track without a language never counts as covered. Subtitles in files of their own are not looked at.

The program chooses nothing by itself. A click on the head of a column sorts by it, and another one turns the order round; at first the easy ones come first. The buttons over the list
choose which titles are in it: all, those not looked at yet, or those done. All this is remembered. The question mark beside *Status* and *Easy note* says what they mean. In a form Tab goes to the next field, Enter saves and Escape cancels.
Everything can be done with the mouse; the keys in the list are for speed:

| Key | |
| --- | --- |
| Up / Down, PgUp / PgDn, Home / End | another title; the mouse wheel scrolls |
| Enter, or a double click | compare its versions |
| V | view its files |
| D | mark it as done, or not |
| F or Ctrl+F | find by title or year; Escape empties the field and then leaves it |
| Ctrl+Z, Ctrl+Y or Ctrl+Shift+Z | undo and redo |
| Escape | show all again after a search; back from the marked files, to the comparison if they were opened from there |

B, or the button `Titles` in the row under the picture, goes back from a title to the same place in the list. A title that was
opened counts as looked at. The folders and their groups are kept in `groups.json` in the config directory, what is looked at, done or kept in `titles.json` in
the data directory, and what was read from the files in the cache directory; that one can be deleted. The
list needs the `imgui` tag.

Before there were groups the folders were in `folders.json`. That is still read, with one group made for each type in it. With the first change of a folder
that file is renamed to `folders.old.json` and `groups.json` is written. An older version of the program then finds no folders, and as long as none is added there it marks, moves and deletes nothing.
If a folder is inside another one, its files belong to the inner one and its group.
A folder that is in another group already by another path, such as a link, is refused. If the list has such a pair from before, nothing there is marked, moved or deleted until one of the two is removed.
Folders cannot be changed while a file is being moved to the main folder or a final file to its folder.
If a title comes together from two groups with a picked picture in each, neither pick counts and neither file can be marked until you pick again. The same goes for
versions from two groups that are compared with each other. What was saved of them stays until then, and a default track too.

**Cleaning up.** In a comparison the card of the version in the main folder has a star and says *Main folder*, and each version has these buttons:

- **Mark for deletion**. On a marked one it is red and says **Marked**, and a click takes the mark away. Nothing is deleted yet: the file gets `.deleteme` at the end of its name,
  so the mark is there after a restart and in any file manager. Marked versions are red as a whole and keep their place in the list. **Del** does the same for the version on the
  right, and then the next one that is not marked comes to the right. Up and Down pass over marked ones; a click still shows them.
- **Move to main**, if there is a main folder for its group and the version is not in it. It goes into the title's folder there, or into a new one. If its name is taken
  it gets ` (2)`, which is said. Between two disks or shares it is copied, compared with the original, and the original is then marked, not deleted.
  Moves run one after the other in the background; a line under the panel and under the list of titles shows how far the first is, with **Cancel**.
  Quitting meanwhile asks first. A file cannot be marked while it is being moved.

A version that something is kept from cannot be marked or deleted until the final file is built (see *Building the final file*): the picked one, and each with a kept sound or subtitle track, a separate subtitle file included.
Take the pick or the track back to mark it. The other way round, picking a marked version or keeping a track of it takes its mark away. It can be moved to the main folder; the choice goes along. What is picked and kept, with the default track and the shift of kept tracks,
is saved in `titles.json` for files in your folders, and is there again when the title is opened. If such a file has changed or is gone, it no longer counts as kept.

The last version of a title cannot be marked, nor the one in the main folder while no other version is there. The reason is shown over the picture.
This works for files in your folders. For others the buttons are off until their folder is added to the list.

**Marked files...** in the list of titles shows all of them, title by title: at the left the marked ones, at the right what stays. The match goes by names and can be wrong, so look at it.
**Delete for good...** asks once more, naming each file and its folder, and then deletes exactly those that were listed when you pressed it. Each is checked again just before, and left alone if it has changed or if no other version is left.
**Marked files...** is also in the panel, on all three pages, and on as soon as a version of the title is marked. It closes the comparison and opens the same list with the files of this title only, which the list says;
**Show all titles** adds the others. **Delete for good...** is always about the files in sight. **Back to the comparison**, Escape or B opens the comparison again, without the deleted files: on the Picture page, at the same time in the film,
paused if it was, with the same versions on the left and right if they are still there.
A log of all this is in the data directory. The rules are in [ADR 0005](decisions/0005-cleanup-of-originals.md).

**Pick the best.** The button in the card *Final file so far*, or P on each of the three pages, picks what is clearly the best, so that only the rest is left to decide by eye. It does nothing until you press it.

- Picture: the higher resolution, and HDR rather than none. Only where both are level and the codec is the same does the picture's own bit rate count. Pictures with their black bars cut off have
  the same resolution as those with them.
- Sound, for each language: lossless rather than not, and more channels. The bit rate does not count. The first one kept is the default, if there is no default yet.
- A difference of 5 % or less is none.
- Where the facts disagree (one has the higher resolution, another has HDR), are alike or are not known, that part stays open, and the line below the picture says why: *Left open: picture (1 has the higher resolution, 2 has HDR).*
- What you picked or kept is never replaced: a picked picture stays, and a language with a kept track is left alone. Commentaries, subtitles and tracks without a language are left alone too.
- A version marked for deletion does not count, and no mark is set or taken away. One Ctrl+Z takes all of it back.

The same rules (`internal/render/best.go`) decide what is underlined on the cards. There the first sound track is compared with those of the other versions in its language, and the bit rate only between the two versions on screen.

**Undo and redo.** The buttons **Undo** and **Redo** are in the row under the picture, over the list of titles, in *View files* and on the page with the marked files; Ctrl+Z and Ctrl+Y (or Ctrl+Shift+Z) do the same.
They take back, and do again, what you chose: the picked picture, kept tracks with the default and what you said about commentaries, marks for deletion, which version is on which side, and a title marked as done.
A line says what was undone, and pointing at a button says what it would do.

- In the list they are about all titles, the last thing first, and the line names the title. In a comparison they are only about that title.
- What came of a choice goes back with it: the default that the program set, the mark that was taken away because you picked the version, and the next version that Del showed. Going through versions with Up and Down is one step.
  Which version was on which side is forgotten when the title is closed.
- Taking back a mark gives the file its name back, with the same rules as the button. If something is in the way, or if what would be changed is not as you left it any more, because of another window for instance,
  nothing is changed, the line says why, and that step is dropped. The next Ctrl+Z goes on with the one before it.
- Moving a file, deleting and building cannot be undone. After them the steps that were about those files are gone. Undo never brings a file back and never deletes one.
- On the page of a finished build Ctrl+Z and Ctrl+Y are only for the marks that were made there. **Mark all others for deletion** is one step. In the form, and while a file is built, they do nothing.
- The place in the film is not part of it, nor is the sync: that has Backspace. While you sync by hand both are off, and in a text field the keys are those of the field.
- In a comparison with only some of a title's versions, a step about one that is not open is refused and dropped.
- Leaving a comparison waits until a mark on its way, and an undo asked for, are done.
- The last 100 steps are kept, until the program is closed.

**Building the final file.** **Build final file...** in the panel, on all three pages, is on as soon as a picture is picked; Ctrl+B does the same. It opens a page in the place of the comparison. A film that plays is paused, and goes on when you come back.
At the left is the form, at the right a long strip of film with what goes into the file: stills of the picked picture, the sound tracks beside it and the subtitles below, each in the color of its version and with its number.
Point at a part in the form and it lights up on the film, and the other way round. The form has

- the parts in the order they get in the file: the picture, the sound with the default track first, commentaries, subtitles. Each has its version, format and group.
  What cannot be used is red and says why, and **Leave out** builds the file without it. That is only for this file; what you kept stays kept;
- one line that says whether something is missing. The most important comes first; if there is more, **and 1 more** says so and the line at the bottom of the window has it while the mouse is there:
  - in red that the file would have no sound track, if a version has one and none is kept. A commentary alone does not count. **Build final file** stays off until one is kept.
    **Add playing track** keeps the one in use in the Sound tab, and is there unless that is a commentary. If no version has a sound track the file is built without one, and nothing is said;
  - that no subtitles are kept, though a version has some, or that there is sound in a language without subtitles in it, though a version has those: *French sound, but no French subtitles. Version 2 has them.*
    **Go to subtitles** opens that tab. The file can be built all the same;
- the name, which you can change. It is proposed as soon as the files are read, also while a version is still being lined up; until then the field says what it waits for. **Use proposed name** brings the proposed one back. A name that cannot be used, or that is taken, says so;
- the folder. The proposed one is the title's folder in the main folder, as with **Move to main folder**. Without a main folder it is that of the version with the picture;
- about how large the file gets, and how much room there is.

The file is first built in the staging folder (`storage.staging_dir` in the settings, see [settings](settings.md)). If that cannot be used the form asks for another one and saves it.
A version that is not lined up with the picked one yet is lined up while the form is open, and **Build final file** stays off until then.

**Build final file** works in the background, one file after another, also those of a second window. The page then shows how far it is: a bar, how much is written, and about how long it still takes, once the speed so far says something about that.
The film runs through at the speed of the work, with what is done in full light. **Stop building...** asks first. **Titles** (B) goes on to the next title, and **Back to the comparison** (Esc) to this one; the build goes on either way.
Two lines under the panel and under the list of titles show how far it is, how many wait, and the title. Click them for the page of the build; with **Earlier** and **Later** there are all
builds since the program was started. Until one has ended the versions it needs cannot be marked or moved. Quitting asks first. A build that fails or is cancelled
leaves nothing behind, and what you kept is still kept.

Each file is checked against the originals before it goes to its folder; see [merge](merge.md). Then nothing of the versions is kept any more, except of those where you changed what is kept since you pressed Build, and the page
names the other versions of the title. The two lines then say *Built. Click to clean up*, and the click opens that page:

- **Play the final file** (Enter) opens it beside the version that its picture is from, or alone once the others are deleted.
- **Mark for deletion** is there for each of the other versions, and **Mark all others for deletion** marks all that are listed, with their number and size. If one cannot be marked, the page says which and why, and the others are marked.
  Nothing more is marked once the new file is gone from its place.
- **Delete marked files...** opens the list of marked files, limited to this title; see *Cleaning up*. From a comparison it closes that, and the way back is the same as there.

Nothing is marked or deleted by itself. If the file went to a folder that is not in the list of titles, there are no such buttons.

**Radarr.** Radarr may later replace a file that you chose, as its quality profile can rank another version higher. **Settings...** in the list of titles has, below how far the controls fade while the film plays and what the loupe shows, a form for Radarr's
address and API key, with **Test**. It is off until that is saved with **Ask Radarr** on. Then a few lines at the bottom of the panel say whether Radarr would replace the version in the main folder
with one like any of the title's other versions, and why, and the page of a new file says so for that. The quality and score of each version are in the line at the bottom while the mouse is on it.
**Stop Radarr replacing it** is only there if it would. It sets that one film to unmonitored, and is the only setting that this program ever changes in Radarr. A few seconds after a file in the main folder was placed, moved there, marked, unmarked or deleted, Radarr is also asked to rescan that film. If that fails, a line says so, and Radarr finds the change at its daily rescan. How it decides: [radarr](radarr.md).

**Several versions.** Give two or more files of one title:

```sh
bin/frankenmux 'version 1.mkv' 'version 2.mkv' 'version 3.mkv'
```

The first two are shown left and right (A and B in the sync messages). The panel
lists all of them. Each version has a card with

- its number, whether it is on the left or right, and its running time to the picture, such as `1:57:35:12`. The last number is the pictures after the last full second
  of real time (not timecode), so at 23.976 a second it goes from 0 to 23. It is that of the picture track: a few seconds at both ends of the file are read for it, in the background and only once.
  Until then the time is what the file says of itself, and the last number is missing; it stays away where the picture rate varies or the times do not fit one rate;
- colored tags. Picture size, SDR or the kind of HDR, codec and the first sound track (with how many more there are) are read from the file.
  *Atmos* and *DTS:X* are there if any of its sound tracks has them. Without a ground, only with a thin line, a name says so but nothing was found in the file.
  Source (Remux, Blu-ray, WEB-DL, WEBRip, HDTV, DVD), edition and group are only in the file's name, so they are as the name says; what it does not say has no tag;
- picture rate, bit rate and file size, with a bar for the last two against the largest of the title. What is clearly the best of the title is underlined, and the bit rate if it is clearly the better one of the two that are compared;
- a star and *Main folder* if it is there, marked or not. The version you picked is green as a whole, a marked one red.

The part of the name that differs is there only where the tags and the running time are the same as those of another version, and while a file is being read.
Rest the mouse on a card for the whole name and the number of pictures, and on a tag for what it means. The bit rate is that of the video;
where the file does not say it, it is the whole file's, marked `total`. The list is in order of bit rate, largest first,
as soon as all files are read, and stays that way: marking, renaming and moving change no place and no number, and files that are added later come after the others.
The first two files on the command line stay on the left and right wherever they are in the list. A long list scrolls inside
the panel, and Up and Down bring the version that they choose into view. To put another version on a side:

- press **Show left** or **Show right** on its card, or click the card for the right side, Shift+click for the left;
- or drag it onto the left or right half of the picture; Escape or letting go elsewhere cancels;
- or press Down or Up for the next or previous one on the right, with Shift on the left.

A version that is on the other side already changes places with the one there; X does that too.
The other side keeps its picture, and the place in the video, the split and playing or pausing
stay as they are. The new pair is synced like a pair that is opened: from the stored result at
once, or in the background with the progress in the help line. What was given for the first pair
on the command line (`--offset-*`, `--aligned-*`) does not apply to later pairs, which are
synced automatically unless `--no-auto-sync` is given. Manual sync mode ends without locking
when a side changes. While a file opens the old picture stays and says `RIGHT: LOADING 3`.

G marks the version on the right as your pick, Shift+G the left one, and the button in the list
any of them; the same again takes the mark away. A picked version cannot be marked for deletion: see *Cleaning up*.
C hides the panel or shows it again. The window keeps its size through all of this; the size
keys go by the version that is on the left when they are pressed. A build without the `imgui` tag has the keys but no panel.

**Where the panel is.** Five small buttons put it below the picture, at its right, at its left, above it, or in a window of its own. Until one is pressed it is below, and at the right on a display that is
more than 2.1 times as wide as it is high. The choice is remembered. Below and above, the cards are in a row; at the sides they are in a column.

**The final file so far.** Beside the cards, on all three pages, a frame of film shows what is chosen: the picture, each sound track and each subtitle track in the color of its version, with its number and language,
and about how large the file gets. What is not chosen yet is an empty outline. Below it is **Build final file...**, and at its left the button for the files that are being built.

**A window of its own** lets you have the film in full screen on one display and
the panel on another. The main window keeps its size, and the picture may use the panel's room. One of the other four buttons, or closing the panel's
window, ends that; C hides and shows the panel wherever it is. All keys do the same from both windows, and what is typed goes to the main one.
Only dragging a version onto the picture does not work from there. Forms and questions stay in the main window, and the panel waits for them.
The panel's window belongs to the main one: it stays in front of the film, in full screen too, but not in front of other programs, and it is minimized with the main window.
While the panel is out, a film in full screen stays when another window takes the focus; otherwise it is minimized then.
The panel's place, and its window's size, are remembered for the next start in `panel.json` in the data directory. Where that window is, is remembered on
Windows and X11, as long as that display is there. A window that is too large for that display, or hangs over its edge, is made to fit there. On Wayland a program cannot know or choose where its window is, so the desktop decides each time.

**Sound.** The panel has three pages: Picture, Sound and Subtitles. Click one, or go on with Tab and back with Shift+Tab. The
window and the picture keep their size. What is shown in the last two is the picture you picked, alone, or
the left one if none is picked; going back, both sides are as they were. The sound panel lists every sound track of
every version with its language, title, format, channels and bit rate, as far as the file says. The tracks of a version lie on one card below its number. Lossless formats (TrueHD, DTS-HD MA, FLAC, PCM, ALAC) say so when the mouse is on their tag, and
Dolby Atmos and DTS:X have a tag of their own. Rest the mouse on a tag for what it means. The track that is heard has a white edge and says **Heard**;
what is kept is green.

- Down, Up or a click selects a track, which is heard at once at the same moment of the video.
  T or **Flip** flips between the last two.
- G keeps the track or lets it go, Shift+G or **Make default** makes it the default. The first one kept is the
  default until then. What is kept is saved: see *Cleaning up*.
- F and H, or **Earlier** and **Later**, move the track by 10 ms, with Shift 100 ms, with Alt 1 ms. Each track has
  its own nudge. It is on the button between the two; that one or Backspace removes it. It is hardly ever needed.
- M or the loudspeaker in the controls turns the sound off and on, - and = change the volume, in all panels.

Commentaries come after the other tracks of their version and say *Commentary*. A track is one if the file marks it so or its
title says so. Where that is wrong, select the track and use **Mark commentary** or **No commentary** in the controls; that is saved like what is kept.
A commentary can be kept, but it cannot be the default.

A track of another version is placed by the sync of the two pictures and nothing else, changes
of offset included. The sound itself is not analysed. If that sync is not known yet, it is found
as for any pair, and until then the track is silent and says `Lining up: 40 %`. A track
that cannot be played, or whose version cannot be lined up, says why. One whose version runs at
another speed than the picture says that the picture takes on its speed
if it is the default sound; it cannot be heard yet.
The picture panel plays the same track, which is the left version's default one until you
choose. In a build without the `imgui` tag the keys work, with a line over the picture.

mpv plays the picture and its track in one player on one clock. The track is opened as
an external file there and moved by `audio-delay`. Because mpv takes a new delay or track over
only gradually in playback, every selection, nudge and change of offset is followed by an exact seek
to the same place. The sound is off and the picture stands still while mpv decodes from
the keyframe before that place: 10 to 60 ms with small test clips, and on a fast desktop, with keyframes 10 s apart,
up to 0.1 s at 1080p and 0.4 s at 2160p. A slower machine takes longer. A track of the left version is opened as a second file too, so its data is read twice.

**Subtitles.** The third tab lists every subtitle track of every version in the same way: language, title, format (SRT, ASS, PGS, VobSub and others),
whether it is text or pictures, and the tags *Forced* and *SDH* (for the hard of hearing). *Separate file* is one that lies next to the video and whose name begins with
the video's name, such as `Film.en.forced.srt`; language, forced and SDH are as that name says. Files ending in .srt, .ass, .ssa, .vtt, .sup, and .sub with or without .idx are listed.

- None are shown until you choose some. Down, Up or a click shows a track over the picture at once. **Subtitles off** or O shows the picture without; Up from the first track gets there too.
- T flips between the last two, Off included.
- G keeps a track or lets it go. None is the default by itself: Shift+G makes it so, and the same again takes that back.
- F, H and Backspace nudge as for sound.

Subtitles are shown in this panel only, not where pictures or sound are compared. The sound you selected goes on.
A track of another version is placed by the sync of the two pictures, changes of offset included, and says on its card if it is not lined up yet, cannot be, or
runs at another speed. At a change of offset a line can be cut short or left out.

Tracks inside a video are copied by ffmpeg, for the time around the picture, to a small file in the temporary directory, which mpv then opens. So after a selection or a jump they can take
a moment, longer with large files on a slow disk or share; the card says so. The videos are only read, and the small files are deleted when the title is closed.

**Automatic sync.** Two files that are opened are synced by themselves. Playback and
controls work from the start; meanwhile the app decodes a few short stretches of both
files in the background and compares the pictures. `SYNCING 40%` over the picture counts the
places compared. After the first two B moves into place, and what I shows says
so, for example `Synced: 21.563 s later than the left one`. The rest of the video is then checked at eleven
places, and the result shows over the picture for five seconds, for example
`SYNCED - B 21.6 S LATER`. If the offset changes along the way, the change
is searched for and followed too, in playback and in every seek. Until that check is
finished, pictures far from the start can be a few pictures out. The result is
remembered, so the same pair is in sync at once the next time, until one of the files
changes. Two frame rates (23.976, 24 and 25) work, whether the video runs faster or has the
same length. If the two do not look like the same video, nothing changes, and
`NOT SYNCED - THE TWO DO NOT LOOK LIKE THE SAME VIDEO` stays over the picture until a key
is pressed. Backspace undoes the sync. Shift+Y finds it anew, also when one is stored or was set by hand, and
stores the new one; Backspace then goes back to the one before. Sync set
by hand (manual sync, Enter, or stepping B) wins over an automatic result that comes later. Stepping
B with Shift-comma/period after the sync corrects it for the whole video. `--no-auto-sync`
turns all of this off; `--aligned-*` and `--offset-*` flags do too.

**Manual sync.** For when the automatic sync is wrong. Y, or the "Sync" button in the row under the picture, pauses and turns the mode on. The two pictures are then
stepped separately until they match: A and D take the left picture one back and forward, J
and L the right one; with Shift they go one second. Held down they go on, each step once the last picture is on screen, and stop when let go. The buttons
over the picture do the same, Shift included, each pair on its own side. Between them stands how
far B has moved from the sync there was, for example `B 3 pictures later (0.125 s)`.

- **Lock** (Enter) makes the pair on screen the match for the whole video and stays
  paused. If the offset changes along the video, the changes stay and all of it moves by the
  same correction. The result is stored, so the pair opens with it next time, and an automatic
  sync never replaces it, not even one still being computed. Backspace afterwards returns to
  the sync there was before, in the store too.
- **Cancel** (Escape) returns to the sync, the place and the playing there were before.
- 0 to 9 jump as always, both sides, and keep the correction so far, to check it elsewhere.
- The other player keys do nothing in the mode. F11, the size keys, the sound keys (M, -, =) and the help work, and Q
  quits without locking.

In full screen the mode works too, and its buttons stay while it is on.

**Two picture rates in manual sync.** When the rates differ, for example 23.976 and 25, each
side has one more button with the rate of its video, the one in use in yellow:

- **S** plays both videos picture for picture at the left video's rate: the right one runs slower
  or faster to fit. **K** does the same at the right video's rate, and the left one adapts.
  Which picture belongs to which is the same for both.
- Pressing the one in use again plays each video at its own speed. That is right when both
  have the same running time.

A change keeps the pair on screen as the match. Lock stores the choice too, and Escape takes it
back. If there was no sync yet, the mode starts with S when the running times say that one video is
the other run at another speed, and moves B to the matching place, counting from the start
of both files. A pair you stepped by hand before stays, and so does the speed; press S or K then.

It can miss a sync, or part of one: when one version has far more material before the title itself starts
(over about 45 seconds; up to two and a half minutes is tried in a second round), when an
inserted scene is undone again between two of the places checked, or when a file runs at a
speed that its frame rate does not explain.

Space pauses/resumes; left/right seek both files five seconds, and Shift-left/right one
minute, in both panels (with `--no-auto-sync` they seek A alone).
0 returns home and 1–9 jump to 10–90% of reference A duration (an unavailable
duration leaves the position unchanged; with Alt the digits never jump). Q quits. PgUp/PgDn seek A to the
previous/next chapter and B follows the current mapping; PgUp more than 5 s into
a chapter returns to that chapter's start first. Comma/period step both files one
picture back/forward, and holding period plays the pair until it is released;
Shift-comma/period step B alone. With `--no-auto-sync`, comma/period step A alone and the
following applies to A as it does to B. A forward tap steps once. Tapped
during playback, it steps the selected side once and playback resumes on release,
keeping the stepped pair as the new alignment. Holding past 180 ms plays only the
selected side until release, then stays paused. The side is captured at press;
release or focus loss stops the hold. Holding Left or Right jumps again once the last jump is on screen, playing or paused. Holding comma, with Shift or without, steps back
again and again: the next step starts only when the last picture is on screen, and nothing
is queued (at most 30 pictures a second), so it stops with the key or when the window loses focus. Quick taps all count.
Independent controls pause normal comparison and show ALIGNING (UNVALIDATED).
Space resumes comparison using the selected pair as the new alignment.
Enter sets the anchor without resuming: step A and B to the same picture, press
Enter, and that pair becomes the anchor of the active sync mode (the two anchor
pictures in an anchored mode, B's content offset in timestamp mode). It acts only
while paused. The `--aligned-*` flags start the app in an anchored mode, same-cadence or
unequal-cadence; there is no key for these modes any more. They need each source's measured rate, which the app reads
in seconds from short windows of packet timestamps (the sampled check; see
[picture timing](timing-check.md)) without waiting for the full packet scan. A
source's rate is the constant rate its pictures sit on, within a quarter picture
of the grid across the file, whatever its container label says; a source that is
not at one constant rate must be given a rate.
The full scan runs in the background afterwards at low priority (`--no-full-scan`
skips it) and verifies; anchored modes read `(UNVERIFIED)` until it agrees.
A relation that cannot be
validated leaves the current relation unchanged and prints the reason
(`control warning: sync unchanged ...`). The same reasons also show in the
window over the picture for 5 seconds, for example `ANCHOR NEEDS PAUSE ...` or `NO CHAPTERS
IN REFERENCE`.

**Status strip.** Only a build without the `imgui` tag and `--measure` runs have it, below the picture; otherwise the
picture gets that room, and I shows what is of use from it. Its fourth line
starts with the picture's size in percent. While the rates are being measured it reads `CHECKING RATES 3 S`,
then `FULL SCAN (B) 42 S` (the file being read and the seconds spent; ffprobe reports no progress) and
rotates any timing warnings (`A LABEL 23.81 IS 23.976`, `B DROPPED PICTURES: 20`; see
[picture timing](timing-check.md)). If the rates could not be measured it falls back
to `INDEXING PACKETS (A) 12 S`, or `INDEX UNAVAILABLE` if that failed too. A
refused or surprising control replaces that line for 5 seconds, for example `ANCHOR NEEDS PAUSE ...` or `NO CHAPTERS
IN REFERENCE`, and so does `FULL SCAN DONE`. Long messages
are cut at a word boundary with `...`; the console keeps the full text. Runs with
`--measure` keep the three-line strip and show none of this. Enter first settles a hold that was just released (its last picture can still land) before it reads the pair.

The vertical split is held in the middle when a title opens. A click on the picture (press and
let go in place) lets it follow the mouse, from the next time the mouse moves; another click holds it
where it is. A thin white line marks it and fades out about a second after the mouse rests. The
split stays where it was when the mouse leaves the picture, and the row, the panel and the buttons do not move it. A double click leaves the split alone. The split
keeps still while the button is down, and a drag moves the window instead. The sound
panel shows one picture, without a split. `--debug` prints all effective
mpv options for both cores to stdout at startup.
A build without the `imgui` tag has no row and no buttons; there ? prints the list of all keys to stdout. The [status glossary](status-glossary.md) explains every term in the status
strip, title and console warnings.
The title shows playing/paused, both PTS, HDR and playback-health warnings.
Status properties arrive through typed mpv observations; the title updates at
most four times per second. The compositor retains unchanged frames, redrawing
for video, split, its line, geometry and expose changes.
Only A is heard; B is always muted. Both retain their audio clocks. Paused seek/step reads the
reference's reported double-precision PTS after playback restart, exact-seeks B,
and verifies its reported PTS, retrying up to three times. Timeline mapping is
currently identity time (no edit/cut offsets). Playback renders each core's update
with mpv target-time blocking; it does not wait at a boolean paired-update barrier.
A persistent PTS mismatch triggers a bounded clock-hold transaction. After a
25 ms filter, both cores pause, pump their queued frames, then exact-seek to the
stationary reference PTS. Target-time render blocking is disabled only during
this paused hold, so queued frames cannot consume another playback interval.
Seeking both cores resets their audio clocks to the
same origin. Both playback-restart events and new rendered frames are required
before releasing the clocks. Command replies alone do not establish settlement.
The clocks get 500 ms to stop and the seeks 3 s to land, as exact seeks on a network
file are often slow. There are two seconds between transactions. After two of them an
unresolved episode ends, unless the pair is held back on screen: then they go on, so
that the picture does not stay frozen. 500 ms of matching frames starts
the count again.
User pause/seek/step cancels the policy and suppresses callback-driven repairs
throughout the control operation. Paused controls retain their existing landing
verification. Repair briefly holds the reference as well as the follower.
The loop polls every 1 ms; mpv target-time blocking
provides presentation pacing. Independent frame dropping is disabled on every platform.
GLFW dispatch stays on the process startup thread. A separate pinned render owner
services both render contexts, including during a modal resize loop, while a
control owner handles synchronous mpv commands and properties. Size and refresh
callbacks request redraw without taking ownership of the GL context.
On Windows, a core that is playing outside a control (steady playback, A while B is
held, or the side a forward hold plays; `deferPaced`) keeps a
panel update pending until its mpv target time is within 1 ms (window: more than
1 ms and at most 250 ms ahead on the `mpv_get_time_ns` clock; anything else takes
the unchanged blocking draw), so the shared owner is not parked in target-time
waits; controls and repairs render queued frames immediately as before, and settle
waits for any deferred frame. The window arithmetic lives in
`internal/render/defer_policy.h` and is unit tested (both bounds, past targets,
nanosecond/microsecond/millisecond unit mismatch). Startup prints one `hold_path`
line saying whether the hold is configured (Windows) or off (elsewhere); it is an
assumption until playback produces samples. The first eligible target sample, the
first in-window sample (`verified=active`) and, if 120 samples pass without any
in-window target, a one-time `WARNING` are printed from the render owner, and
`--profile` prints `present_withheld`. A libmpv change of the clock unit therefore
shows up as that warning instead of silently restoring owner stalls.
Windows `present` re-snapshots a core whose render serial advanced after its
snapshot instead of skipping that present, but only when the core's cursor can
resolve the PTS of that exact serial. If it cannot (invalid anchor, serial outside
the installed timeline), the present is withheld untouched and the next pump
snapshots the serial together with freshly drained mpv events; newer pixels are
never committed under an older PTS. `pause(true)` publishes "no deferred waits" to
the render owner before it pauses either core (it used to wait for the first
settle pump). A Windows pause from playback waits for 100 ms without new frames,
then exact-follows B if the covered pair differs. That wait keeps servicing input:
the split follows the mouse, quit is honoured at once, and the controls that
never touch a picture (help, window size, fullscreen, volume, options dump) run immediately; other keys
pressed meanwhile are queued in order and dispatched afterwards, because a
control (especially a frame step) must not count the late picture as its own, so
a frame-affecting key pressed within that 100 ms still waits out the remainder
(at most 100 ms past the last late picture, 1 s hard bound; unchanged from
before except that the input is no longer unread meanwhile).
On every platform a pause from playback exact-follows B when the settled pair
differs, so a mixed-rate pair paused at EOF (each core holds its own last
picture) shows the B picture that maps to A's presented picture; A is the
reference. Linux keeps the original blocking draw and strict skip, and has no
100 ms wait.

Playback, seek and step are available when both first frames show. An optional
packet PTS worker (`ffprobe -show_packets`, no full-file decode) starts after the
first presentation and never gates ordinary controls. Packet timestamps are
sorted into presentation order. A cursor anchored to verified paused PTS tracks
new render frames (excluding redraw/repeat requests) and reported VO drops;
seek restart rebases it. Until metadata is ready, repair uses sampled mpv PTS.
The cursor avoids mistaking asynchronously advanced clock properties for FBO
identity. Measurement still verifies actual embedded frame codes independently.
Source color signaling comes from mpv at runtime.
Startup milestones include `interactive`, measured from entry to render.Run.
Two consecutive two-second windows below 80% of expected presentation rate (or
with at least two drops) latch a playback headroom warning until pause/seek.
User mpv configuration is disabled.
There is no edit/cut alignment UI in this prototype. Timeline coverage errors are
reported as missing matches. Paths pass as individual arguments without shell parsing.

## Windows (MSYS2 UCRT64)

Use **MSYS2 UCRT64**, not the MSYS or MINGW64 shell. Install Go matching go.mod
and make sure the UCRT64 compiler and DLL directory precede other toolchains in PATH.

```sh
pacman -S --needed mingw-w64-ucrt-x86_64-gcc mingw-w64-ucrt-x86_64-pkgconf mingw-w64-ucrt-x86_64-mpv mingw-w64-ucrt-x86_64-glfw mingw-w64-ucrt-x86_64-ffmpeg
export CGO_LDFLAGS_ALLOW='-l:cimgui\.a'
CGO_ENABLED=1 go build -tags 'mpvgl imgui' -ldflags "-X gitea.nironwolf.com/nironwolf/frankenmux/internal/buildinfo.Version=$(git describe --tags --always --dirty)" -o bin/frankenmux.exe ./cmd/frankenmux
bin/frankenmux.exe --diag
bin/frankenmux.exe 'C:\Media\source A.mkv' '\\server\share\source B.mkv'
```

`CGO_LDFLAGS_ALLOW` lets through the one linker option of cimgui-go that Go does not
know. Keep the UCRT64 DLLs discoverable through PATH; `imgui` adds `libstdc++-6.dll` and
`libgcc_s_seh-1.dll`, which come with the compiler. The Windows GL entry points are
resolved through GLFW. See [Windows runtime evidence](runtime-windows.md) for
native build results and remaining owner checks.

### A folder to start by a double click

```powershell
powershell -ExecutionPolicy Bypass -File scripts\windows-app.ps1
powershell -ExecutionPolicy Bypass -File scripts\windows-app.ps1 -Install
```

Run either with the PATH of the build above (Go and the UCRT64 `bin`). The first makes `dist\frankenmux`: the program,
`ffmpeg`, `ffprobe`, the DLLs they need by their import tables, and the license texts. The folder works anywhere, without MSYS2.
The program looks for `ffmpeg` and `ffprobe` beside itself first and then in the PATH.

The second makes the same folder and puts it at `%LOCALAPPDATA%\Programs\frankenmux`, the one place for the latest build on this
computer, instead of the build there. It adds `frankenmux` to the Start menu and registers that program under "Open with". It needs no administrator.
While the program there is running it stops with a message and changes nothing. Settings, decisions and the cache are in other folders and stay.

The script builds with `-H windowsgui`, so no console window opens. Started from a terminal the program still prints there,
but the prompt comes back at once, because Windows shells do not wait for such a program. Redirected output works as usual, and PowerShell waits when it is piped:
`frankenmux.exe --version | Out-String`.

Some MSYS2 packages come without their license text. The script warns about each that has none in `packaging/licenses/<name>.txt` either.
Such a folder is for your own use only until the text is there.

### Open with on Windows

```sh
bin/frankenmux.exe --register-open-with
bin/frankenmux.exe --unregister-open-with
```

The first offers the program, where it is now, under "Open with" for video files; the second takes that back. Both write
only to the user's own part of the registry and leave the default player alone. Registering also removes the entry that the
program made under its old name, `frankenmux-wipe.exe`. Started from there, a program that is not in a
[folder with everything it needs](#a-folder-to-start-by-a-double-click) needs its DLLs, `ffmpeg` and `ffprobe` in the PATH of the user, not only in that of the MSYS2 shell. Windows starts it once for each
selected file, with `--open-with`: the first waits until no other has come for a second and opens
all of them in one window, in the order of their names. They find each other through small files in `opening` in the cache directory.

For an Optimus high-performance driver hint, build a separate executable:
`go build -tags "mpvgl imgui optimus" -o bin/frankenmux-nvidia.exe ./cmd/frankenmux`.
The optional `optimus` tag exports `NvOptimusEnablement` and
`AmdPowerXpressRequestHighPerformance` on Windows. Omit it for the default adapter.
This is a startup driver hint, not a runtime flag; Windows per-app preferences
can override it. Check the printed GL renderer rather than assuming selection.
On Windows, CPU uses GetProcessTimes and peak RSS uses peak working set;
neither includes GPU allocations. Set TEMP, TMP, GOCACHE, GOPATH and GOMODCACHE
to a scratch drive before building/testing when system-drive space is limited.

Laptop checklist: record GPU, driver, mpv/FFmpeg versions and selected backend;
open paths containing spaces and Unicode and a drive-letter/UNC pair; run visibly
for at least 60 seconds, pause/resume, seek, step both directions, move the split;
confirm aspect ratios and the HDR warning. Run both measurement variants below,
record drops, CPU/GPU time and memory. Compare color against standalone mpv with
the same options and obtain owner verification of color and wipe.

## CI image

CI runs its commands through `scripts/ci.sh`, in a container with the tools already
installed. The image comes from `.gitea/ci.Dockerfile`. The first job that needs it builds
it on the CI server, where it stays; it is not in a registry. Go's module and build caches
stay there too, in the Docker volume `frankenmux-ci`.

- **To add or change a tool,** edit `.gitea/ci.Dockerfile`. The image's tag has a hash of
  that file and of `scripts/windows-cross-deps.sh`, so the next job builds a new one.
- **Each quarter** it is built again, for security fixes. Images from before the last
  quarter are removed then.
- **Ubuntu is pinned,** and with it the ffmpeg version the tests run with. Change it on
  purpose, not in passing.

## Windows cross-build check (Linux, CI)

`make app-windows-cross` cross-compiles the native renderer for Windows from Linux.
CI runs it on every PR (job `windows-native`), because the only runner is Linux.
It builds `frankenmux` with `-tags 'mpvgl imgui'` (and with `optimus`) through cgo,
runs `go vet` with and without `imgui`, compiles every test binary without running it
(`go test -run '^$' -exec /bin/true`), and compiles the C test harnesses in
`internal/render/testdata` with the Windows compiler. That catches Windows-only
compile errors and link errors such as a missing GL entry point.

**It does not run anything on Windows.** Windows tests, the GUI tests and all
runtime behavior are still checked only on the Windows laptop (see
`needs/windows-validation` in [validation](validation.md)). A green job does not show
that the program starts, renders or links against the right DLL versions at runtime.

Requirements: `x86_64-w64-mingw32-gcc` and `-g++` (Debian/Ubuntu `gcc-mingw-w64-x86-64`
and `g++-mingw-w64-x86-64`, Arch `mingw-w64-gcc`), `pkg-config`, `curl`, `zstd`, Go matching go.mod. The mpv and GLFW
headers and import libraries come from pinned MSYS2 UCRT64 packages, fetched by exact
filename from `repo.msys2.org` and verified against SHA-256 sums in
`scripts/windows-cross-deps.sh`. They are extracted (headers and `.dll.a` only, no DLLs)
into `~/.cache/frankenmux/windows-cross`, or `$FRANKENMUX_WINDOWS_DEPS`, and are never
committed. To update a pin, change the filename and sum in that script.

Differences from the laptop build: the Debian/Ubuntu cross compiler targets the older
`msvcrt` C runtime, while the MSYS2 libraries and the laptop build use UCRT. For
import-library linking this does not matter, but the produced `.exe` is only a build
artifact, not something to distribute. mpv's own dependencies (FFmpeg and others) are
not needed, since only `libmpv.dll.a` is linked.

## Synthetic pairs by eye

Naming a fixture without `--measure` opens the generated pair in the normal
interactive window (press Space to play). The files are generated at run time and
deleted on exit. `--fixture-visual-sync` draws the visual-sync pattern into the
`1080`, `mixed` and `retimed` fixtures: the whole picture alternates blue and
yellow on every picture, and the lower half turns red every other second. In sync,
the red lower half switches at the same instant on both sides of the wipe. In
`retimed` (same pictures, 23.976 against 25 fps, opened in the anchored
unequal-cadence mode) the blue/yellow alternation also matches. In `mixed`
(24 against 25 fps, different pictures) it does not, and is not expected to.

```sh
bin/frankenmux --fixture mixed --fixture-visual-sync
bin/frankenmux --fixture retimed --fixture-visual-sync
```

## Measurement

```sh
bin/frankenmux --measure --fixture 1080 --auto-exit 60
bin/frankenmux --measure --fixture 4k10 --auto-exit 60
bin/frankenmux --measure --fixture mixed --auto-exit 60
bin/frankenmux --measure --fixture retimed --auto-exit 60
bin/frankenmux --measure --fixture long --auto-exit 1740
bin/frankenmux --measure --fixture long2398 --fixture-minutes 10 --auto-exit 540
```

`mixed` pairs a 24 fps A with a 25 fps B over the same 70 s timeline. `retimed`
pairs a 23.976 fps A with the same pictures retimed to 25 fps; it implies
`--compare-identity` and explicit 23.976/25 cadence alignment unless alignment
flags are given. `--compare-identity` scores pairs by the encoded frame ID
instead of the PTS oracle, for retimed or re-encoded fixture paths; PTS-based
clock and interval columns then describe the differing timestamps, not errors.

`--fixture sync_pop` makes clips for measuring picture against sound, 60 s each, at 23.976,
24, 25, 29.97, 30, 50, 59.94 and 60 fps, and opens them all in the list. Once a second one
picture is white, and a 1 kHz tone lasts exactly as long. `--scratch DIR` keeps the files,
for another player. The app itself still plays without sound.

`long` and `long2398` are the low-entropy shot-list fixtures (see
`internal/testmedia/README.md`): 1080p, 30 minutes by default
(`--fixture-minutes`), about 64 MB per side and about a minute to generate.
`long` pairs 24 fps with 25 fps and `long2398` pairs 23.976 fps with 24 fps, both
on the same shot timeline, so they show slip and repair over many minutes, and
seeks far from the start. They are nearly static, so they do not load the
decoder; keep using the 70 s fixtures for decode-load and keep-up checks. Stop
the timed phase short of the end (`--auto-exit` below the length) unless the
run is meant to test end-of-file behaviour.

`--readback-every N` reads identities back every Nth present during the timed
playback phase only; controls and landings always read back. Use it where
per-present readback starves the render owner (seen on Intel UHD 630). Scored
playback samples are then one per readback, so sample counts are not comparable
across values of N.

The rapid-forward control burst steps up to 48 pictures, fewer when the fixture
has fewer after the post-index seeks, and is skipped for a side parked on its
last picture. Hotkey step expectations hold at a side's first and last picture.

Use `--scratch DIR` to retain and reuse the generated fixtures in an explicit
scratch directory; omit it for automatic cleanup. Never point it at an owner
media directory. The report includes rendered-frame counts and final identities
so matching samples cannot conceal a stalled pair.

Each run generates disposable `internal/testmedia` fixtures in an OS scratch
directory and removes them on exit. No owner media is used. Each pair opens the
same fixture twice: 24 fps, 70 seconds, with PCM audio. The `visual_sync` variant is 1080p with alternating colors from internal/testmedia.
The second variant is
3840×2160 HEVC 10-bit with HDR10 metadata. The first is 1920×1080 H.264. The 4K fixture uses real PQ conversion.
Measurement windows default to 1280×720 independently of source-sized measurement
FBOs. Use `--visible --width 2560 --height 1440`, `--fullscreen`, or
`--resize-stress` (a window resize every two seconds). Reports include repair
transaction and resize counts, per-episode repair counts, and completed-episode
median/p95/max durations (p95 uses nearest rank). `--repair-stress` explicitly injects a single 250 ms follower
offset after three seconds to exercise recovery independently of resize timing.
Ordinary launch FBOs remain a fixed 1280×720 comparison canvas.

The harness reads the frame-code band center from both FBOs and decodes the embedded frame identities. Seek,
reference forward/back step, playback and final pause are reported separately.
Identity expectations use the **rendered reference identity's sorted packet PTS**, not
an assumed FPS or a possibly newer mpv clock property. Clock offset (time-pos),
interval gap and invalid IDs are separate metrics; touching half-open intervals
have zero numeric gap and can still have different identities. Invalid IDs must
never be treated as successful matches.

GPU time covers the compositor only, synchronously queried. Render-loop wall time
includes readback and presentation; process CPU excludes fixture generation/probing.
Peak RSS covers the application including probing. Go heap is not native/GPU memory.
Row readback and synchronous timer queries perturb performance. This is a correctness
harness, not a throughput benchmark or measurement of physical scanout. Native
mpv rendering GPU time and GPU allocation are not measured. Frame-drop-count is
reported per core. The spike's 60-second sync budget must be evaluated from exact
counts; adjacent-frame zero gaps alone do not prove sync. Differing-rate, offset,
cut, VFR, and long-duration drift coverage remain additional validation work.

## Fullscreen profiling

`--profile` prints aggregate presentation counts, native render/swap wall times,
synchronous property-read counts and process CPU on exit. It adds no per-frame
logging or readback; native timers are off without this flag. Use ordinary
synthetic paths to measure the normal rendering path:

```sh
bin/frankenmux --profile --fullscreen-stress --auto-exit 12 'fixture.mkv' 'fixture.mkv'
bin/frankenmux --profile --fullscreen-stress --start-paused --auto-exit 12 'fixture.mkv' 'fixture.mkv'
```

`--vsync auto|on|off|adaptive` selects the window swap interval for one run. Without it
the window uses the `comparison.vsync` setting, else `auto` (interval 1 on Windows, 0
elsewhere); the startup `vsync:` line names which one chose. `--profile` also prints swap-time percentiles
(`swap_p50/p95/p99_ms`) and the interval actually applied. `--fixture pan` shows a
fast moving bar for judging tearing by eye. See [vsync.md](vsync.md).

`--fullscreen-stress` toggles every three seconds and ignores keyboard input
except Q. `--start-paused` preserves the initial paused state with
`--auto-exit`; ordinary launches without an exit duration already start paused.
For an independent frame-code correctness check, combine `--measure --visible
--fixture visual_sync --fullscreen-stress --auto-exit 60`. Measurement readback
and GPU queries perturb timing, so those CPU figures are not normal-path profiles.

The program accepts `--offset-a` / `--offset-b`: seconds of shared content
at each file's local PTS zero (e.g. `--offset-a=.5` for a 12-frame cut at 24 fps).
Offsets are supplied alignment, not automatically detected cuts. `--measure`
can take two generated fixture paths; `--identity-a` / `--identity-b` specify
the first encoded frame ID when testing trimmed testmedia fixtures. Interactive
canvases use the larger display-size source (including SAR), capped at 3840×2160.

## Decoder experiments and profiling

Software decode remains the baseline (default or explicit `--hwdec=no`).
`--hwdec=auto` opts into mpv hardware selection with software fallback.
Per-core `decoder` log lines report actual `hwdec-current`, codec, decoder
description and pixel format; `unavailable` during initialization is explicit.
Observations plus one-second asynchronous refresh track changes. Requested auto
alone is not hardware evidence.

`--profile --auto-exit=10 A B` profiles ordinary playback without readbacks.
Use `--measure` separately for embedded synthetic identities; its pixel readbacks
perturb performance. GPU copy/composition query results resolve asynchronously;
pending/skipped samples are reported. Go allocations exclude C/driver allocations;
texture bytes are the application's known RGBA8 storage, not total GPU usage.
See [threading gates](issue6-threading-plan.md) and
[hardware results and known failing gates](issue6-hardware-evidence.md).
The new desktop tests opt in with `FRANKENMUX_GUI_DECODER=1` (TestDecoderPaths)
or `FRANKENMUX_GUI_COLOR=1` (TestDecoderColor). Equality failures are retained,
not a license to change the default decoder.
