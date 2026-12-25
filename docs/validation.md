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
| Nothing under `internal/render`, `internal/sync` or the wipe app | none | no GUI tests |
| Render, sync or wipe-app behavior | smoke | `FRANKENMUX_GUI_SYNC=smoke` |
| Sync algorithm (`internal/sync`, alignment, budget, landing) and before a release | all | `FRANKENMUX_GUI_SYNC=all` |

```
FRANKENMUX_GUI_SYNC=smoke go test -tags mpvgl ./internal/render -run 'TestComposedSync|TestAnchorsInApp|TestInitialLanding|TestPauseAtEOF|TestSampledAnchoredBeforeFullScan|TestFullScan|TestAutoSync' -v -count=1
FRANKENMUX_GUI_SYNC=all   go test -tags mpvgl ./internal/render -run 'TestComposedSync|TestAnchorsInApp|TestInitialLanding|TestPauseAtEOF|TestSampledAnchoredBeforeFullScan|TestFullScan|TestAutoSync|TestScopedAlignment' -v -count=1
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
  change of offset are checked by the picture numbers on both sides.
- **all**: every `TestComposedSync` mode, every `TestAnchorsInApp` case,
  `TestInitialLanding`, `TestPauseAtEOF`, the three sampled-timing tests, `TestAutoSyncInApp` and the
  scoped-alignment tests (`TestScopedAlignmentInApp`, `TestScopedAlignmentMeasured`,
  `TestScopedAlignmentManualAnchorIsWholeFile`, `TestScopedAlignmentShortRange`, `TestScopedAlignmentStalledReentry`: playback and seeks across both edges of
  a Range (also one shorter than the follower's re-entry seek), the hold, the status reason, and the no-match counters; hidden windows;
  [ADR 0004](decisions/0004-scoped-alignment-no-matching-frame.md)). The two unanchored diagnostics
  (`cadence-unanchored`, `retimed-unanchored`) must fail; in a tier their subtests
  pass only when `Run` reports `measurement failed`.
- **one mode**: `FRANKENMUX_GUI_SYNC=<mode>` with `-run '^TestComposedSync$'` runs that
  mode alone, as before. Modes: `identical`, `bframes`, `mixed`, `missing`, `uhd`,
  `cadence`, `cadence-trim`, `retimed`, `retimed-reverse`, `retimed-immediate`.
  Run alone, a negative diagnostic fails the test, as before.
- Fullscreen-stress modes (`identical`, `uhd`) run last in every tier. One process
  runs everything, so a crash (see below) would otherwise hide results after it.

`FRANKENMUX_GUI_VSYNC=on|off|auto|adaptive` sets the swap interval of the anchor and
scoped-alignment tests' windows (unset: the program's default). Windows runs at interval 1
where Linux's auto is 0; `on` reproduces that.

The other GUI tests keep their own switches and are not part of a tier:
`FRANKENMUX_GUI_BUDGET=<pair>` (`TestMixedRateBudget`), `FRANKENMUX_GUI_DECODER=1`,
`FRANKENMUX_GUI_COLOR=1`, `FRANKENMUX_GUI_HOLD=1`, `FRANKENMUX_GUI_BRIGHTNESS=1080|4k`
(`TestPassiveBrightness`, visible window, about a minute), `FRANKENMUX_GUI_SUGGEST=1`
(`TestSuggestReview` and `TestSuggestSpeedup`, hidden window, about three and a half minutes; `TestSuggestTooEarly`, visible, seconds), `FRANKENMUX_GUI_LIFECYCLE=1`,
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
| `TestComposedSync` `bframes`, `missing`, `cadence`, `cadence-trim`, `retimed`, `retimed-reverse`, `retimed-immediate` and the two unanchored diagnostics | hidden | control landings and composed-backbuffer identities; no timing, resize or fullscreen. `retimed`'s repair injection is an mpv seek |
| `TestAnchorsInApp` (every case) | hidden | key injection and composed identities after each landing |
| `TestAutoSyncInApp` | hidden | composed picture identities after the sync, jumps, keys and through playback |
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
