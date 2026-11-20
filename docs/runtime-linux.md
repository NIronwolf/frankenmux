# Continuous resize follow-up (2026-11-09)

Linux size/expose callbacks now only set a dirty bit. GLFW drains queued
notifications before the main loop services playback and composites the latest
framebuffer size; intermediate sizes no longer each trigger GPU work, swaps, or
framebuffer logging. Geometry logs remain enabled, so this does not hide work.
Windows retains its existing modal-loop rendering on every notification, with
a re-entry guard. An initially proposed 60 Hz callback limit was removed after
review found it could leave stale geometry when the user pauses mid-drag.

Evidence for this follow-up:

| Check | Result |
| --- | --- |
| `make check` | passed, including Linux/default Windows builds and license checks |
| `make wipe` | passed, Linux native renderer |
| `go test -tags mpvgl ./internal/render` | passed |
| C callback-policy burst through `go test` | 200,000 size/expose notifications without main-loop service; Linux zero callback draws, Windows 200,000 draws, recursive notification guarded, final dirty retained |
| Native Wayland GUI, RTX 3090 Ti | 12 s synthetic 1280×720/24 fps playback with built-in resize/fullscreen stress, exit 0; 288 presentations, 576 native renders, 0 repairs, final A/B PTS 12.000, max swap 2.491 ms |

After removing the Windows rate limit and fixing test-host portability,
`make check`, `make wipe`, and native renderer tests passed again. A further
8 s Wayland run with the synthetic visual-sync fixture and resize/fullscreen
stress exited successfully: 192 presentations, 384 native renders, zero repairs,
final A/B PTS 8.000, maximum swap 2.436 ms.

The GUI runs used only generated test patterns. It exercises programmatic discrete
resizes and fullscreen transitions, **not physical border dragging**. No physical
drag backlog/settling latency, input-driven seek regression, visual color/wipe
correctness, or Windows runtime behavior was validated in this follow-up.
`xdotool` could not address the native Wayland window; this GLFW installation
also failed Wayland connection when attempting to remove the Wayland display.

Manual verification on both native Linux (Wayland and X11 where available) and
Windows: drag borders continuously for 10–20 seconds while playing and paused,
including fast reversals and large sizes. Confirm the latest size appears during
dragging and settles promptly on release without seconds of catch-up logs.
Record release-to-final-presentation latency, renderer/platform, and load. Repeat
pause/resume, forward/back seeks and steps, wipe movement, minimize/restore,
expose, and fullscreen entry/exit after the burst. Windows must retain live
modal resizing. Driver and rendering costs can still affect frame time.

# Issue 6 Linux runtime evidence

## Bounded repair follow-up

2026-11-09, native Wayland / RTX 3090 Ti (driver 615.78.08), synthetic
24 fps sources only. Load remained uncontrolled: another media player and model
server were active, with 22,096 MiB of GPU memory allocated before the runs.
Runs and fixture generation were sequential; unrelated jobs were left running.

At `cc361a1`, a fresh 12 s 1080p `--repair-stress` run had 32/299 mismatches
and five follower seeks. The startup episode took 750 ms / three seeks; the
injected 250 ms offset took 540 ms / two seeks. Across those two episodes,
median/p95/max were 645/750/750 ms (nearest-rank p95). The first seek used a
reference PTS that advanced during decode; subsequent residual errors were
integrated into bias. Bias carried across recovery: at injection, reference
7.292 / follower 6.958 produced target 7.750, then an opposite-direction seek.
This demonstrates stale targeting and overshoot; driver/decode contributions
to the Windows failure are not isolated by this Linux run.

Repair now filters 25 ms transients, holds both clocks, pumps queued frames, and exact-seeks both cores
to the stationary reference PTS. This resets both audio-clock origins as well
as aligning pixels. A follower-only hold experiment recovered initially in
216–236 ms but one trial later oscillated at one-frame offsets; it was rejected.
The paired transaction waits for both playback-restart events and new frames,
not command acceptance or an assumed seek duration. During the hold only,
target-time render blocking is disabled: retaining it cost another 42 ms while
clocks were already paused, yielding 232–260 ms episodes in rejected trials.
A 500 ms deadline releases
the hold on failure. Two-second backoff and a two-transaction cap (initial attempt plus one retry) prevent seek
storms; 500 ms of stable matches rearms the cap. Each transaction issues one
reference and one follower seek. User controls cancel repair and suppress it
throughout pause/seek/step, including refresh callbacks. The reference briefly
stops during repair, a deliberate change from the previous moving-target policy.

Three final 12 s 1080p injected-offset trials completed one episode each in
194, 240 and 193 ms: median/p95/max **194/240/240 ms**. Each used one
paired transaction (one follower seek plus one reference seek), with no later
oscillation or unresolved episode. Mismatches/samples were 88/395, 84/402 and
85/404; all invalid IDs and raw drops were zero, final pause matched, and no
headroom warning latched. These three loaded-machine trials meet the <250 ms
target; native Windows recovery remains unvalidated.

Durations span first differing embedded-ID sample
to next matching sample, not physical scanout. Repeated samples during the hold
inflate mismatch counts relative to a playback-paced loop; episode time and
seek count are the recovery criteria. Completed-episode median/p95 and repairs
per episode are now emitted by measure mode; unresolved episodes remain explicit.

Final sequential 60 s controls on the repaired path:

| Source / stress | Different IDs / samples | Repair transactions | Resizes | Raw drops A/B | Final IDs A/B |
| --- | --- | --- | --- | --- | --- |
| 1080p | 0/1454 | 0 | 0 | 0/0 | 1539/1539 |
| Real-PQ 4K / 10-bit | 0/1439 | 0 | 0 | 0/0 | 1538/1538 |
| visual_sync / visible resize | 0/1385 | 0 | 29 | 0/0 | 1538/1538 |

All invalid IDs, seek/step/final-pause mismatches, unresolved episodes and
headroom warnings were zero. `make check`, native tagged tests/vet and native
Linux build passed. Windows is compiled (portable stub) only for this change;
fresh GTX repair validation, cross-family review, and owner color/scanout checks
remain pending. No Windows recovery guarantee follows from the Linux timings.

## Fullscreen performance follow-up

The earlier fixed-size runs did not measure the paused fullscreen path. The
ordinary loop kept composing/swapping unchanged frames and updating the title
on every poll. A paused 12 s run with three fullscreen transitions submitted
7,266 images despite only two libmpv renders. This is unnecessary application
work; normal video pixels remain in libmpv/OpenGL, not Go image buffers.

The follow-up at `8da1aaa` presents only after a video, split, geometry or expose
change. Typed mpv property observations replace hot-loop synchronous getters;
titles update at most four times per second (immediately for key actions).
Paused polling uses 8 ms rather than 1 ms. Uniform locations are cached and
playback repair commands are asynchronous, with command-reply errors handled.
`--profile` adds aggregate CPU/wall timings only; native timing is disabled
without it. Normal playback still performs no pixel readback or GPU queries.

Sequential 12 s ordinary-path profiles, synthetic 1080p visual_sync, native
Wayland/RTX 3090 Ti, three fullscreen transitions each, no measurement readback:

| State / build | Presents | Titles | Synchronous property reads | CPU s | Reference renders |
| --- | --- | --- | --- | --- | --- |
| Paused / previous loop | 7266 | 7260 | 43564 | 2.552 | 2 |
| Paused / optimized | 7 | 48 | 0 | 0.451 | 3 |
| Playing / previous loop | 308 | 302 | 2723 | 3.036 | 289 |
| Playing / optimized | 286 | 44 | 0 | 2.400 | 289 |

Paused CPU fell 82%; playing CPU fell 21% with the same frame progress.
The previous-loop binary was instrumented from c4a5a4d; f9dc681 changed only
measurement reporting and Windows evidence. Programmatic stress ignores key
input except Escape so accidental input cannot pause the playback control.
The standalone mpv control (one software-decoded stream, GPU/OpenGL Wayland,
same scaling/SDR options and three transitions) reached 11.792 s in 12 s with
zero drops; total process CPU was 1.315 s including startup/teardown. It is not
a direct two-decoder CPU comparison.

Correctness checks with row readback/GPU queries enabled, sequential runs:

| Fixture / stress | Seconds | Fullscreen transitions | Different IDs / samples | Repairs | Final IDs A/B | CPU s |
| --- | --- | --- | --- | --- | --- | --- |
| visual_sync / fullscreen | 60 | 19 | 0/1413 | 0 | 1539/1539 | 14.265 |
| real-PQ 4K / fullscreen | 60 | 19 | 0/1401 | 0 | 1538/1538 | 114.395 |
| visual_sync / five resizes | 12 | 0 | 0/280 | 0 | 387/387 | 2.983 |
| visual_sync / injected 250 ms follower offset | 12 | 0 | 14/297 | 2 | 387/387 | 4.233 |

All seek/step/final-pause samples passed, invalid IDs were zero, raw drop counters
were 0/0, and no headroom warning latched. The injected mismatch episode lasted
0.582 s and resolved; its transient mismatches remain failures during repair.
Fullscreen framebuffer was 7680×2160. Both 60 s runs advanced about 60 s of source
video. Clock-offset metrics now use observed/cached mpv values; frame-code
identity remains the independent correctness check.

Other media/model-server load remained active; GPU allocation before profiling
was 22,093 MiB with 543 MiB free and utilization 42%. These are loaded-machine
observations, not isolated throughput guarantees. Owner testing of the actual
reported fullscreen problem and fresh native Windows validation are still needed.
`make check`, tagged tests/vet and native Linux build passed.

## Earlier presentation-cursor measurements

2026-11-09, presentation-cursor implementation at `c426381`: native Wayland,
RTX 3090 Ti, driver 615.78.08, mpv 0.41/API 2.5, GLFW 3.5.1, FFmpeg n9.0.2.
Evidence is runtime-linux, not owner-verified color or physical scanout.
All media came from internal/testmedia in scratch. Fixtures are 70 s/24 fps
with PCM audio; 4k10 now uses real PQ, not merely HDR metadata on SDR pixels.

Runs below were sequential. Load was uncontrolled: an unrelated model server
used about eight CPU cores and 18 GiB VRAM; Plex and desktop applications were
active. GPU use varied, with roughly 21–22 GiB of 23 GiB allocated. Do not
interpret these as isolated throughput benchmarks. No unrelated job was stopped.

## Final measurements

The first three rows ran for 60 s; the size controls ran visibly for 12 s.
The visual_sync 60 s row includes 29 programmatic resizes (960×540,
1280×720 and 1600×900). Fullscreen framebuffer is **7680×2160** on this machine.
720/1440 controls reported 1280×720/2560×1440 framebuffers; FBOs stayed at the
source resolution, including throughout resize. Identity metrics read the
actual embedded frame codes, independently of the synchronization cursor.

| Source / window | Seconds | Different IDs / samples | Repairs | Last mismatch s | Raw drops A/B | CPU s | Peak RSS KiB |
| --- | --- | --- | --- | --- | --- | --- | --- |
| 1080 | 60 | 19/1456 | 2 | 0.900 | 1/1 | 24.001 | 779932 |
| 4k10 | 60 | 0/1441 | 0 | 0.000 | 1/1 | 128.643 | 2469992 |
| visual_sync | 60 | 0/1414 | 0 | 0.000 | 1/1 | 19.761 | 780720 |
| visual_sync-720 | 12 | 0/314 | 0 | 0.000 | 1/1 | 4.275 | 776408 |
| visual_sync-1440 | 12 | 0/301 | 0 | 0.000 | 1/1 | 6.883 | 782520 |
| visual_sync-fullscreen | 12 | 0/313 | 0 | 0.000 | 1/1 | 2.888 | 771716 |
| 4k10-720 | 12 | 0/306 | 0 | 0.000 | 1/1 | 25.337 | 2336816 |
| 4k10-1440 | 12 | 0/287 | 0 | 0.000 | 1/1 | 28.339 | 2442324 |
| 4k10-fullscreen | 12 | 0/296 | 0 | 0.000 | 1/1 | 25.545 | 2389556 |

All rows: invalid IDs zero; four seeks, three forward/back steps, and final pause
had zero identity mismatches and zero interval gaps. A nonzero playback mismatch
count is a failure during those samples, even when it subsequently converges.
Last mismatch is seconds after playback starts; zero means none observed.
Drops are raw mpv counters captured before final pause: they can include setup
and reset on repair seeks, so they are not cumulative playback drop histories.

1080: composition 20.727 ms, Go heap 19890176 bytes, renders 1452/1447, final IDs 1537/1537, warning false.
4k10: composition 40.333 ms, Go heap 69935104 bytes, renders 1455/1470, final IDs 1538/1538, warning false.
visual_sync: composition 20.454 ms, Go heap 19914752 bytes, renders 1451/1459, final IDs 1537/1537, warning false.

## Startup and controls

Times start at render.Run (fixture generation excluded), and mark readiness of
both first frames, not measured scanout. No full decode or index gates controls.
The optional packet worker starts only after first presentation; ordinary
seek/step uses the settled reference PTS and verifies the follower landing.

| Source | Interactive ms | Packet worker ms |
| --- | --- | --- |
| 1080 | 677.892 | 111.694 |
| 4k10 | 995.256 | 113.599 |
| visual_sync | 815.913 | 92.207 |

Separate ordinary two-path visible launches (1280×720 comparison canvas) reached
interactive at **889.345 ms for 1080p** and **984.423 ms for 4K**. These are observed
loaded-machine launches, not cold-start percentiles.

A separate 12 s `--repair-stress` run injected a 250 ms follower offset after
3 s: 40/318 identity mismatches, four repairs, last mismatch at 4.796 s, then
matching frames through completion. Invalid IDs and final-pause mismatches were
zero; raw drops were 1/1 and the headroom warning latched during this deliberate
fault. Reference playback was never paused by repair.

## Diagnosis and limits

There is no resize-driven FBO reallocation: allocations happen once at panel
creation. Composition GPU totals above are small; they do not measure mpv's
render/decode work. The old boolean paired-update barrier cannot recover a
skipped update. [mpv 0.41's VO code](https://github.com/mpv-player/mpv/blob/v0.41.0/video/out/vo_libmpv.c)
can discard a pending render after 200 ms even with independent dropping off. Independent clock-property reads can also describe newer queued
frames rather than retained FBOs, and can trigger destructive false repairs.
The final path uses new-frame/redraw/repeat information plus an optional sorted
packet timeline anchored to paused PTS, with VO drops and seek restart rebasing.
The pure repair and cursor policies are unit-tested, including VFR intervals.
`make check`, tagged native tests/vet and the Linux native build passed.

The loop no longer waits 16 ms after mpv target-time pacing; it polls at 1 ms,
and swap interval is zero (still the Linux default under `--vsync auto`; interval 1
parks the render owner about 20 ms per swap here, see [vsync.md](vsync.md)). Normal playback performs neither readback nor
synchronous GPU timing queries. Both resize/refresh callbacks render while
GLFW dispatches events, including modal resize loops. Platform-specific window
position queries are skipped on Wayland.

A visual fullscreen control during development changed from 228/266 mismatches
and 15 A drops at 16 ms polling to 0/304 and zero drops at 1 ms. Other early
controls exposed repeated-reseek loops; bounded residual seek compensation and
presentation cursors address that mechanism. The owner's original complete
fullscreen stall was not reproduced in the earlier-renderer baseline controls;
these results establish current progress at each size, not one proven cause
for every historical stall. Historical failures remain in git
history; they must not be mistaken for final-build results.

The old 4K `GLFW/GL initialization: -2` means glfwCreateWindow failed, but the old
code discarded GLFW's actual error. It was not a decoder failure (cores were
created later). A source-sized 4K-window control with the earlier presentation
code succeeded today. The historical driver/compositor failure is **not
reproduced or definitively explained**. The app now prints the GLFW error code
and description and creates a modest window independently of source-sized FBOs;
all final launches above succeeded. VRAM pressure is a hypothesis, not a finding.

Readback/GPU queries perturb timing. RSS includes native allocations, Go heap
does not; GPU memory, native decode GPU time and scanout are unmeasured.
Packet cursor assumptions still need arbitrary release cuts and VFR runtime,
long drift and actual modal-drag/minimise/focus-loss validation. Windows native
re-validation and cross-family review remain pending. Owner color/HDR/wipe
verification remains required. No universal sync guarantee is claimed.

## Mixed-grid and EOF review fixes (2026-11-09)

Native Wayland, RTX 3090 Ti, mpv 0.41. Content time is local PTS plus the
supplied source offset. A matching B frame contains A's content time in B's
own half-open interval; equal frame numbers/starts across rates are not required.
`--measure` now accepts two fixture paths. Each run below used 5 s of the event
loop, including the retained EOF display after the short fixtures finished.

| A / B (testmedia) | Play mismatches / samples | No matching frame samples | Repairs |
| --- | ---: | ---: | ---: |
| fps23976 / fps24 | 0 / 207 | 0 | 0 |
| fps24 / fps25 | 26 / 231 | 0 | 1 |
| offset12 / fps24 (`--offset-a=.5 --identity-a=12`) | 0 / 257 | 0 | 0 |
| fps24 / 36-frame fps24 (3 s / 1.5 s) | 0 / 209 | 174 | 0 |

All exited normally on the requested timer, with zero invalid IDs/drops.
Four seeks, three steps, six EOF-control samples (seek to duration and duration+5,
then forward/back step), and final pause had zero mismatches where coverage
existed. Missing coverage is counted separately and holds a boundary frame with
`B: no matching frame`; reference EOF pauses/aligns the pair without closing it.
The 24/25 run still had genuine presentation mismatches: max positive interval
gap 37 ms, last mismatch at 2.930 s, final pause matched. Its second episode
lasted 1.868 s including the blocking EOF alignment. This is **not** evidence
of perfectly synchronized mixed-rate playback. Pure tests cover all combinations
of 23.976/24/25 fps, offsets, unknown samples, clamping, and repair retry/rearming.

A synthetic remux with container start time +2 s confirmed that mpv reports
rebased local PTS. The packet index now subtracts format start time; the shifted
pair's seek/step/EOF and playback measurements also matched. A standalone mpv
IPC experiment (`--vo=null --pause=yes --keep-open=always`) seeking to 100 s in
a 3 s fixture emitted `seek`, `playback-restart`, `seeking=false`, settled at
2.958 s, and remained alive. Native controls clamp before issuing those seeks.

60 s resize-stress regressions (29 programmatic resizes each): 1080p had
2/1426 mismatches in one 16 ms startup episode; visual_sync had 0/1412.
Both had zero repairs, drops, invalid IDs, positive interval gaps, or control/final
pause mismatches. These are programmatic resize tests, not modal window-drag
or owner visual/color verification. A visible paused launch selected a 640×360
canvas from the fixtures instead of the old fixed 1280×720.

`make check`, tagged native tests/vet and Linux native build passed. Packet
metadata still buffers JSON in a background worker; streaming/large-remux memory
optimization is deferred. Missing PTS packets are skipped, and a missing final
duration is estimated from the preceding interval. Indexing status is visible.

## Anchors and sync modes in the app (#18)

Enter, M and R set the anchor, switch the sync mode and choose the rates without
relaunching (keys and behavior: [build.md](build.md); terms:
[status-glossary.md](status-glossary.md)). Linux, Wayland, NVIDIA RTX 3090 Ti:

- `TestAnchorsInApp` (`FRANKENMUX_GUI_SYNC=1 go test -tags mpvgl ./internal/render
  -run TestAnchorsInApp -v -count=1`) steps A and B to a picture, injects the keys
  through the native callback, and compares the composed identities after three
  seeks with what the equivalent flags give. `retimed` (same pictures at 23.976 and
  25 fps): rates 23.976/25 read from the packet index, same-cadence skipped as the
  rates differ, anchors A ID 7 / B ID 10 (deliberately not the same picture, so a
  missing anchor shows), seeks to 20/50/80% give B three pictures ahead of A, equal
  to `--aligned-fps-a 24000/1001 --aligned-fps-b 25` with those anchors. The same
  run switches mode at EOF (both directions, pair kept at 239/239) and during
  playback (resumes, declared rates cleared, B speed back to 1). `mixed` (24 and 25
  fps, one timeline): Enter in timestamp mode adopts A ID 24 / B ID 30 as an offset
  of -0.199 s, equal to `--offset-b -0.199` and different from the default mapping.
  `enter-alone` checks that Enter stores the anchors with nothing else adopting the
  pair, and that it refuses during playback.
- Review follow-up (PR #63): Enter now goes through a settled pause, and a forward
  hold that was just released counts as a play->pause transition (so the Windows
  quiesce wait runs even though the core no longer reports playing). New subtests:
  `enter-after-hold` (pauseQuiesce switched on; hold released, A still running, Enter
  at once: anchors equal the pair that stays on screen and the quiesce ran; it fails
  with the old Enter, and with the transition flag ignored), `same-cadence` (trimmed
  B, M picks same-cadence, equal to `--aligned-fps`), R / Shift+R checked against
  the mpv speed property in unequal and same-cadence modes, `rollback` (packet timing
  flagged incomplete: refused Enter and rate key keep the anchors, the declared rates
  and the pending manual alignment), and both mpv `pause` properties checked at EOF.
  The fps shown is labelled MEAN when the packets are not at one constant rate.
- Disabling the adoption in Enter made `enter-alone` and `mixed` fail, so the test
  does detect a missing anchor.
- The status strip gained a third line, so its height is now computed from the
  number of lines (still 40 px for two) and seven glyphs were added (G Y U Q V ( ) =).
  `TestComposedSync` modes identical, bframes, mixed, missing, cadence,
  cadence-trim, retimed-immediate and retimed-reverse passed. `retimed` and
  `retimed-repair` failed intermittently with `composed_pair_stalled`, on origin/main
  (2 of 12 runs) as well as on this branch (5 of 17). The counts cannot tell whether
  this branch is worse; it was not investigated or fixed here.

Not validated: how the three-line strip looks (the glyph set is unit-tested, not
seen), a real PAL speed-up pair, Windows. Windows steps are in the PR for #18.
