# Validation

## Evidence levels (required in every PR)

State the highest level reached on each platform:

1. `compiled`: it builds (cross-compiling counts for this level only)
2. `unit-tested`: automated tests pass, with synthetic fixtures
3. `runtime-linux`: run in the GUI on Linux (state X11 or Wayland and the GPU)
4. `runtime-windows`: run on the owner's Windows laptop (state the GPU)
5. `owner-verified`: the owner confirmed it visually (required for color and wipe claims)

macOS: `compiled` at most unless stated otherwise. Write "unverified" honestly.

## Windows validation

The owner's Windows laptop runs T3 but is not always on.

- When it shows up in `t3_environment_links`, an agent can build and run there directly.
- When it does not, label the issue or PR `needs/windows-validation`, merge on lower
  evidence if the issue allows, and keep going. Before a milestone closes, every
  `needs/windows-validation` item must be resolved or explicitly deferred by the owner.
- Each `risk/high` PR includes a short Windows check script or checklist.

## Test media

- Generate media with ffmpeg at test time (`testdata/generated/`, gitignored). Cover:
  differing frame rates and start times, color tags (including missing tags), ranges,
  HDR metadata, aspect ratios, and multiple audio and subtitle tracks.
- Openly licensed clips (e.g. Blender open movies, CC-BY) are allowed only with
  attribution in `THIRD_PARTY.md`, and are fetched rather than committed when large.
- The owner's real files (`local/fixtures.md`) are optional, read-only, manual validation.
  Tests must never depend on them.

## GUI test tiers

The opt-in GUI tests in `internal/render` open real windows. `make check` and CI
never run them. Run the tier your change needs, once, and only on a machine whose
screen can be used for that long. On the Windows laptop, ask first.

| Change | Tier | Run |
| --- | --- | --- |
| Nothing under `internal/render`, `internal/sync` or the app (`cmd/frankenmux`) | none | no GUI tests |
| Render, sync or app behavior | smoke | `FRANKENMUX_GUI_SYNC=smoke` |
| Sync algorithm (`internal/sync`, alignment, budget, landing) and before a release | all | `FRANKENMUX_GUI_SYNC=all` |

```
FRANKENMUX_GUI_SYNC=smoke go test -tags 'mpvgl imgui' ./internal/render -run 'TestComposedSync|TestAnchorsInApp|TestInitialLanding|TestPauseAtEOF|TestSampledAnchoredBeforeFullScan|TestFullScan|TestAutoSync|TestWindowSizes|TestManualSync|TestRelease|TestSound|TestSubtitles|TestTransport|TestDragLands|TestExactJump|TestHeldSteps|TestSplitFollows|TestInfo|TestLoupe|TestNothingMoves|TestDropFiles|TestBrowseTitles|TestLookTitles|TestManyTitles|TestCleanUp|TestUndo|TestPickBest|TestBuildForm|TestBuildPage|TestRadarr|TestPanelWindow' -v -count=1
FRANKENMUX_GUI_SYNC=all   go test -tags 'mpvgl imgui' ./internal/render -run 'TestComposedSync|TestAnchorsInApp|TestInitialLanding|TestPauseAtEOF|TestSampledAnchoredBeforeFullScan|TestFullScan|TestAutoSync|TestWindowSizes|TestManualSync|TestRelease|TestSound|TestSubtitles|TestTransport|TestDragLands|TestExactJump|TestHeldSteps|TestSplitFollows|TestInfo|TestLoupe|TestNothingMoves|TestDropFiles|TestBrowseTitles|TestLookTitles|TestManyTitles|TestCleanUp|TestUndo|TestPickBest|TestBuildForm|TestBuildPage|TestRadarr|TestPanelWindow' -v -count=1
```

`TestReleasePanel`, `TestSoundPanel`, `TestSubtitlesPanel`, `TestTransportRow`, `TestTransportDrag`, `TestSplitFollows`, `TestInfoOverFilm`, `TestLoupe` and `TestNothingMoves` move the pointer in a visible window, so a real mouse over it makes them
fail. No test plays anything on the sound output: they run with `ao=null` or `ao=pcm`. On GNOME the tests can run on a display of their own, which also keeps windows away
from the person at the machine:

```sh
dbus-run-session -- mutter --headless --wayland --no-x11 --virtual-monitor 2560x1440 --wayland-display fmtest &
WAYLAND_DISPLAY=fmtest DISPLAY= FRANKENMUX_GUI_SYNC=smoke go test ...
```

`TestPanelWindowRealKeys` sends keys and a mouse to the whole desktop through Mutter, so it is for such a display only: run Mutter and the test in the
same `dbus-run-session` and set `FRANKENMUX_GUI_MUTTER_INPUT=1`; without that it skips. It needs Python with GObject introspection.
On Wayland it checks that the panel stays in front only with the GLFW of `make app` ([build](build.md#linux)).

For X11, start Mutter without `--no-x11` and give the test Mutter's own `DISPLAY` (`mutter ... -- command` sets it), `XDG_SESSION_TYPE=x11` and
`WAYLAND_DISPLAY=none`. Do not just unset `WAYLAND_DISPLAY`: GLFW then takes `wayland-0`, which is the desktop of the person at the machine. A new empty
`XDG_RUNTIME_DIR` for Mutter and the test rules that out. The test's output must say `platform: X11/Win32`.

For display scaling, set it on that display with `gdctl` from the same D-Bus session. The scale
must divide the size into whole units: 2800x1750 for 1.75.

```sh
gdctl set --logical-monitor --primary --scale 1.75 --monitor Meta-0
```

Each tier is one process. Its modes run as subtests and share the generated media
(one fixture directory per process, one generation per fixture).

- **smoke**: `TestComposedSync` modes `retimed`, `mixed`, `identical`, plus the
  `retimed` case of `TestAnchorsInApp`, and the three interactive-window tests of the
  sampled timing check (`TestSampledAnchoredBeforeFullScan`,
  `TestFullScanSendsBadAnchoredRelationBack`, `TestFullScanKeepsGridMappingAcrossGap`;
  [picture timing](timing-check.md)). Those open the ordinary (visible) window, once each.
  Also `TestAutoSyncInApp` (hidden, about half a minute): a pair opens out of sync and
  syncs by itself; jumps, keys, a hold, undo, the stored result and playback across a
  change of offset are checked by the picture numbers on both sides. And
  `TestAutoSyncHoldsWhereBHasNothing` (hidden, about ten seconds): B holds its picture
  over a scene only A has, and goes on with the right one afterwards.
  `TestAutoSyncHeldSideStays` (hidden, about ten seconds): the same after a resume and a jump in playback there, also with a B that starts later.
  `TestAutoSyncAgain` (hidden, about five seconds): Shift+Y over a sync set by hand, and Backspace.
  And `TestWindowSizes` (visible, about ten seconds): the size at opening, Alt+1 to Alt+4,
  F11, Escape and Q, the percentage, and the automatic sync's progress and refusal over the
  picture, through the ordinary main loop. `TestWindowSizesAllOfTheHeight` (visible, about six seconds, on a
  display 1440 high) has a picture as high as the display at 100%, with the row over it.
  And `TestManualSyncInApp` (hidden, about 20 seconds): manual sync mode by keys and by clicks
  on its buttons, with every step, jump, cancel, lock, Backspace and the stored result checked
  by the picture numbers. `TestManualSyncTwoRates` (hidden, about 20 seconds): the same video at 23.976 and
  25 pictures a second without an automatic sync, S and K, a lock at either rate checked over the
  whole video and in playback, and opening it again. `TestManualSyncFullScreen` (visible, a second) has the same mode's
  buttons come and go. With `-tags mpvgl` all three run without buttons, by keys alone.
  And `TestReleasesInApp` (hidden, about ten seconds): another version on the right, the left and
  swapped, during the first sync, in manual sync mode and in playback, checked by the picture
  numbers. `TestReleasesDeclaredSync` (hidden, two seconds): a sync given on the command line stays with
  the first pair. `TestReleasePanel` (visible, about 15 seconds, only with the `imgui` tag): the panel by mouse, and
  the window's size through all of it.
  And `TestSoundPlacing` (hidden, about half a minute): which sound track is heard and from which of its
  samples on, after selecting, jumps, nudges and a change of offset, in both panels. Every sample of
  its tracks says which one it is. The output goes to files, which mpv fills faster than real time, so
  this checks the place of each start and not how long the sound is off. `TestSoundPanel` (visible, about 15 seconds,
  only with the `imgui` tag): the sound panel by keys and mouse.
  And `TestSubtitlesPlacing` (hidden, about half a minute): which line is over the picture, read from what the player shows, for own tracks, other versions, separate files,
  nudges and a change of offset. `TestSubtitlesPanel` (visible, about 20 seconds, only with the `imgui` tag): the subtitles panel and the
  commentaries by keys and mouse, what is kept and saved, and that a version with a kept track cannot be marked. `TestTransportRow` (visible, about 20 seconds,
  only with the `imgui` tag): the controls under the picture. Each button by mouse, the position slider by click
  and drag, the shortcuts by tap and by hold, and the controls in full screen.
  `TestTransportDrag` (visible, about 45 seconds, only with the `imgui` tag): the position bar dragged over two encodings with
  a keyframe every 8 and every 10 seconds. It logs the time between changes of the picture and from the release to the exact one.
  `TestDragLandsExactly` (hidden, a few seconds, only with the `imgui` tag): the same by the picture numbers, and in a scene that B lacks.
  `TestExactJumpBeforeFullScan` (hidden, about 15 seconds, only with the `imgui` tag): jumps and steps before the full scan in files whose times run 7 ms behind an even count, by the picture numbers.
  And `TestHeldSteps` (visible, about 20 seconds): the step keys held down and tapped, with every picture
  shown on the way counted, and the jumps of a minute.
  And `TestSplitFollows` (visible, about 10 seconds, only with the `imgui` tag): the split under the mouse,
  held by a click, and left alone by the controls, the panels and a double click, which maximizes the window.
  And `TestInfoOverFilm` (visible, about 10 seconds, only with the `imgui` tag): the cards that I shows over the picture, their place
  in every window size and in full screen, and the mouse going through them.
  And `TestNothingMoves` (visible, about two and a half minutes, only with the `imgui` tag): the place and size of every button, card and of the film, before and after playing, pointing, picking, keeping, marking, Info, the
  shortcuts and more, on all three pages and with the panel in all four places. Run it at 100% and at 175%.
  And `TestLoupe` (visible, about three minutes, only with the `imgui` tag): the loupe in the pixels of the window. The right version,
  the left one with Shift, the same place in files of different size, with and without bars, the wheel, the colors in SDR and HDR, the versions' numbers in the
  corners, nothing else changed, what takes it away, and playback with and without it. A smaller file as in the picture and with its raw pixels,
  each a square of one color, with the picture unchanged, and for a cropped, a rotated and an anamorphic file and at the edge of black bars;
  none in playback, and the right picture on both sides and in the loupe after 40 rounds of steps, jumps, playing and pausing at different moments.
  And `TestDropFiles` (visible, about 10 seconds, only with the `imgui` tag): from an empty window to five versions by
  files and a folder dropped, one side, full screen, and playback going on meanwhile. The drops are made up, without a second program.
  And `TestBrowseTitles` (visible, about 30 seconds, only with the `imgui` tag): the list of titles from the empty state on, groups and folders by their forms with the refusals, a
  title opened by key and by mouse and back to the same place, a title that cannot be opened, and 20 rounds there and
  back with threads, processes, open files and memory counted (the counting only on Linux).
  And `TestCleanUp` (visible, about 15 seconds, only with the `imgui` tag): versions marked, moved to the main folder by renaming and by
  copying, and deleted, by keys and mouse, with the refusals, a cancelled move and quitting during one. It changes and deletes files, so it
  only starts with generated ones in its own temporary folders. That the folders are on two disks is made up.
  And `TestUndoInApp` (visible, about 40 seconds, only with the `imgui` tag): undo and redo by keys and mouse in the list, its search field, *View files*, the page with the marked files and the comparison,
  the marks on the disk, and that the two buttons stay where they are. Run it at 100% and at 175%.
  `TestUndoSlowShare` (visible, about 20 seconds, only with the `imgui` tag): the same while a file is slow to get its new name, with a pick, B and Enter in between.
  And `TestPickBestInApp` (visible, about 15 seconds, only with the `imgui` tag): Pick the best by P and by its button, the line about it, one undo for all of it, a picked version that stays,
  a title where the facts disagree, and Ctrl+B. With `FRANKENMUX_GUI_SHOTS=<folder>` it saves pictures.
  And `TestBuildForm` (visible, about 20 seconds, only with the `imgui` tag): a final file built through the form from two generated versions with an offset, with
  the staging folder asked for, a refused track, wrong and taken names, a cancelled build, another title and the question before quitting meanwhile, and
  the originals markable only afterwards; and that the form waits for the sync. The system's folder chooser is replaced.
  And `TestBuildPage` (visible, about a minute, only with the `imgui` tag): the build page in every state, with 12 sound tracks and 40 subtitle tracks too, and whether what is in two states has the same place and size in both.
  With `FRANKENMUX_GUI_SHOTS=<folder>` it saves a picture of each.
  And `TestRadarr` (visible, about 30 seconds, only with the `imgui` tag): the settings form, with the choice for the loupe, and what the panel and the page of a built file say of
  a version and a built file, with the button that sets the film to unmonitored, the rescan after the build and the line when one fails, against a Radarr made up for the test on this computer.
  And `TestLook` (visible, about 30 seconds, only with the `imgui` tag, and only with `FRANKENMUX_GUI_SHOTS=<folder>`): saves a picture of every
  screen of the program there, from generated clips with made-up names. It checks little by itself: look at the pictures, before and after a change of the look, at
  1920x1080 and 3440x1440 at 100% and 3840x2160 at 175%. `gdctl set --logical-monitor --primary --scale 1.75 --monitor Meta-0` sets the scaling of a headless mutter.
  And `TestLookTitles` (visible, about a minute, only with the `imgui` tag; the pictures only with `FRANKENMUX_GUI_SHOTS`): the same for the list of titles, its forms and dialogs. It also compares the places of the controls before and after each change of
  state, so it fails if something moves. And `TestManyTitles` (visible, about a minute, only with the `imgui` tag): 5000 titles from empty files; how long a frame
  and a letter in the search field take, which it logs, and fails above 5 and 150 ms.
  And `TestPanelWindow` (visible, about 30 seconds, only with the `imgui` tag): the panel in a window of its own, out and back on each page, by C and
  with a title closed and opened, the page with the marked files and back, the main window's size through all of it, and what is remembered. `TestPanelWindowRealKeys` (about 30 seconds): the keys, typing and the
  mouse there, as real input, and that the window stays in front of the film in full screen after a click on that.
- **all**: every `TestComposedSync` mode, every `TestAnchorsInApp` case,
  `TestInitialLanding`, `TestPauseAtEOF`, the three sampled-timing tests, the four
  `TestAutoSync...` tests, `TestWindowSizes`, the three `TestManualSync...` tests, the three `TestRelease...` tests, the two `TestSound...` tests, `TestTransportRow`, `TestTransportDrag`, `TestDragLandsExactly`, `TestExactJumpBeforeFullScan`, `TestHeldSteps`, `TestSplitFollows`, `TestInfoOverFilm`, `TestLoupe`, `TestNothingMoves`, `TestDropFiles`, `TestBrowseTitles`, `TestLookTitles`, `TestManyTitles`, `TestCleanUp`, `TestUndoInApp`, `TestUndoSlowShare`, `TestPickBestInApp`, `TestBuildForm`, `TestBuildPage`, `TestRadarr`, `TestPanelWindow` and `TestPanelWindowPace`. The unanchored diagnostic
  `retimed-unanchored` must fail; in a tier its subtest
  passes only when `Run` reports `measurement failed`.
- **one mode**: `FRANKENMUX_GUI_SYNC=<mode>` with `-run '^TestComposedSync$'` runs that
  mode alone, as before. Modes: `identical`, `bframes`, `mixed`, `missing`, `uhd`,
  `cadence`, `cadence-trim`, `cadence-unanchored`, `retimed`, `retimed-reverse`, `retimed-immediate`.
  Run alone, the negative diagnostic fails the test, as before.
- Fullscreen-stress modes (`identical`, `uhd`) run last in every tier. One process
  runs everything, so a crash (see below) would otherwise hide results after it.

`FRANKENMUX_GUI_VSYNC=on|off|auto|adaptive` sets the swap interval of the anchor and
automatic-sync tests' windows (unset: the program's default). Windows runs at interval 1
where Linux's auto is 0; `on` reproduces that.

The other GUI tests keep their own switches and are not part of a tier:
`FRANKENMUX_GUI_BUDGET=<pair>` (`TestMixedRateBudget`), `FRANKENMUX_GUI_DECODER=1`,
`FRANKENMUX_GUI_COLOR=1`, `FRANKENMUX_GUI_HOLD=1`, `FRANKENMUX_GUI_LIFECYCLE=1`,
`FRANKENMUX_GUI_DRAG=1` (`TestDragKeepsPlaying`, Windows only, visible, about half a minute: playback and
injected keys while the window is in Windows' own move and size loops).

### Hidden or visible window, per test

A test uses a hidden window (`Options.Visible` false, GLFW_VISIBLE false) unless
it measures presentation or needs a mapped window. A hidden window runs the same
render, sync and composed-backbuffer path; what changes is the surface. Measured on
Linux (Wayland, NVIDIA GeForce RTX 3090 Ti, mpv libmpv render API): with the swap
interval at 0, which Linux `auto` always chooses, a hidden window's swaps cost
about nothing (swap p99 0.001 ms, max 0.004 ms) where a visible window's stalled
(p99 0.156 ms, max 164 ms in the `mixed` baseline run). Hiding therefore removes
exactly the compositor stalls that the timing-sensitive tests exist to see, so
those stay visible.

| Test | Window | Why |
| --- | --- | --- |
| `TestComposedSync` `identical` | visible | ResizeStress and FullscreenStress need a mapped, resizable window |
| `TestComposedSync` `uhd` | visible | same stress at 3840x2160 |
| `TestComposedSync` `mixed` | visible | mixed-rate budget scoring compares when pictures reach the swap chain with content time |
| `TestMixedRateBudget` | visible | same budget scoring, per rate pair |
| `TestDecoderPaths` | visible | resize and fullscreen stress on each decoder path |
| `TestForwardHold`, `TestObservedRate`, `TestChapterKeys` and the other hold tests | visible | production path without Measure, which always maps the window and uses real key state |
| `TestWindowSizes`, `TestManualSyncFullScreen`, `TestReleasePanel`, `TestSoundPanel`, `TestSubtitlesPanel`, `TestTransportRow`, `TestTransportDrag`, `TestHeldSteps`, `TestSplitFollows`, `TestInfoOverFilm`, `TestLoupe`, `TestNothingMoves`, `TestDropFiles`, `TestBrowseTitles`, `TestLookTitles`, `TestManyTitles`, `TestCleanUp`, `TestUndoInApp`, `TestUndoSlowShare`, `TestPickBestInApp`, `TestBuildForm`, `TestBuildPage`, `TestRadarr`, `TestPanelWindow`, `TestPanelWindowRealKeys`, `TestPanelWindowPace` | visible | the desktop decides real window sizes and full screen |
| `TestComposedSync` `bframes`, `missing`, `cadence`, `cadence-trim`, `retimed`, `retimed-reverse`, `retimed-immediate` and the two unanchored modes | hidden | control landings and composed-backbuffer identities; no timing, resize or fullscreen. `retimed`'s repair injection is an mpv seek |
| `TestAnchorsInApp` (every case) | hidden | key injection and composed identities after each landing |
| `TestAutoSyncInApp`, `TestAutoSyncHoldsWhereBHasNothing`, `TestAutoSyncHeldSideStays`, `TestManualSyncInApp`, `TestManualSyncTwoRates`, `TestReleasesInApp`, `TestReleasesDeclaredSync`, `TestDragLandsExactly`, `TestExactJumpBeforeFullScan` | hidden | composed picture identities after the sync, jumps, keys and through playback |
| `TestAutoSyncAgain`, `TestSoundPlacing` | hidden | composed picture identities; the samples written by the audio output |
| `TestSubtitlesPlacing` | hidden | the text the player shows, and its screenshot for picture subtitles; not the composed window |
| `TestInitialLanding`, `TestPauseAtEOF` | hidden | startup ordering and the paused picture pair at EOF |
| `TestOwnerLifecycle` | hidden | initialization failure cleanup (already hidden before this change) |
| `TestColorOutput`, `TestDecoderColor` | hidden | the C probe opens its own hidden window and reads the backbuffer before swap (already hidden before this change); not on-screen color |

`FRANKENMUX_GUI_VISIBLE=1` forces every window visible (to watch a run, or to rule the
hidden path out when debugging). `FRANKENMUX_GUI_VISIBLE=0` forces every window
hidden; it exists to measure what hiding changes, and a stress mode run that way is
not a valid result.

On Windows `auto` chooses swap interval 1, and a hidden WGL window may not pace on
vblank at all, so the hidden path needs its own check there. It is labelled
`needs/windows-validation` until the owner's laptop has run a tier.

### Modes removed

- `retimed-repair` was merged into `retimed`. The two differed only in
  `RepairStress`, which only injects a follower offset at 3 s; every check the plain
  run makes also runs in the repair run, so the plain run covered nothing the
  repair run did not. `retimed` now includes the injection.

No other mode was removed. In particular `uhd` is not a subset of `identical`
(resolution), `cadence-trim` is not a superset of `cadence` (different overlap and
end-of-file geometry), and `bframes`, `missing`, `retimed-reverse` and
`retimed-immediate` each change an input the others hold fixed.

### Known flakiness on Linux

The fullscreen-stress modes are flaky on the Wayland/NVIDIA setup used here:
`identical` and `uhd` failed with `invalid, mismatched, or stale samples` (after
`playback cannot keep up`) on unchanged main, and one run died with SIGFPE inside
the GL driver during a fullscreen transition. These failures predate the tiers.
If a GUI run fails with `GLFW/GL initialization: -2` and `EGL failed to allocate
resources`, the GPU is out of memory (another program is holding it); free it and
rerun, since no test ran.
