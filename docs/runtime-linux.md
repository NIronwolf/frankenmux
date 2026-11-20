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

## Mixed frame-rate playback sync budget (#17)

A pair at two picture rates changes picture at two sets of instants, so a sample
taken between a reference change and the follower's change can show either
follower picture and still be what a correct display shows. The strict identity
rule used so far (the follower picture that contains the reference picture's start)
counts that as a mismatch. The budget, in `internal/sync/budget.go`, is judged in
content time (local PTS plus the source offset) against what a correct display can
show:

- **Overlap (hard).** A displayed pair is inside the budget when the two pictures'
  intervals overlap, so some content instant shows exactly this pair. Touching or
  separated intervals are outside: the follower is that many pictures from the
  nearest allowed one. Any outside sample fails, at any count.
- **Presented instant (late share).** Overlap alone passes a follower that is a
  whole picture behind for most of a reference picture. When the sample's time on
  screen is known (dated from the sample that first saw the reference picture), the
  follower must contain the reference's presented content time (its start plus the
  time on screen) to within 3 ms (`InstantSlack`), a proposed sampling tolerance,
  not a demonstrated bound. A sample past that is late. Late samples may be at most
  1% of the dated ones (`LateBudget`), enforced from 1000 dated samples up
  (`MinDatedForLate`). Below that the run reports `insufficient evidence`, never a
  pass, whatever share was late (999 of 999 late is not a pass); the budget test
  treats insufficient evidence as a failure. A reference on screen longer than its
  own picture (a stall, or the intentional hold at end of file) has no presented
  instant: those samples are reported as `budget_held_undetermined`, excluded from
  the instant test and judged by overlap only. That is undetermined timing, not
  evidence that the pair froze correctly; `budget_held_follower_moved` counts held
  samples where the follower still changed, which an end-of-file hold does not show
  and a stall may.
- **Scope.** Only timed playback of a pair whose rates differ, in timestamp mode,
  with packet times, is scored this way. Same-rate playback, anchored and identity
  modes, and every seek/step/pause/EOF control keep the strict rule.

The old scheduler failed this budget systematically. Both the composite gate and
the repair test used the strict rule, so the follower was committed only when the
reference changed. It then stayed on one picture for the reference's whole picture
(up to a full follower picture stale), and a follower that was a few ms ahead (for
example reference 2.958 s, follower 2.960 s: overlap 40 ms) was judged a mismatch,
held the composite and could trigger a repair seek. The new gate (`playMatches`
in `internal/render/render.go`) admits any pair inside the overlap budget during
steady playback of a mixed-rate pair, so the follower changes at its own instants;
a new follower picture is shown with the reference picture already on screen when
only the follower changed. Seek, step, pause, landing and repair targets still use
the strict rule, and same-rate pairs never take the new gate.

Repair health is not overlap. A follower can be accepted by overlap while about
28 ms stale (24/25: reference [0.958333, 1.000), follower [0.920, 0.960)), and each
such match would clear the controller's pending mismatch, so repeated stale episodes
shorter than its continuous 25 ms window would never add up. `PairHealth`
(`internal/sync/pairhealth.go`) feeds the controller the follower's presented-time lag
instead (the same quantity as the late test), smoothed with a 0.5 s time constant: a
grid transition shows a few milliseconds once per picture and averages out, while a
follower persistently later than about 13 ms (smoothed lag above 2 ms, a proposed
bound) is repaired within a second. A pair outside overlap is still unhealthy at once.
`TestPairHealth*` (pure, deterministic) steps the real controllers at 1 ms: ordinary
transitions with the follower up to 2 ms late never repair; one stall shorter than a
picture does not; a persistent 20 or 30 ms delay at five rate pairs repairs exactly
once within a second and stays healthy after; and the same 20 ms delay is never
repaired by an overlap-only controller, which is the defect.

Measured with `FRANKENMUX_GUI_BUDGET=<pair> go test -tags mpvgl ./internal/render
-run TestMixedRateBudget -v -count=1`: two unedited 640×360 fixtures of 20 s with
audio and the visual-sync code, 8 s of timed playback in a visible 1280×720 window,
timestamp mode, native Wayland, RTX 3090 Ti, mpv 0.41, `--vsync auto` (swap interval 0).
One run per row unless stated. Samples are composited identities read back after each present.

Before (strict gate; measurement code only):

| A / B | Samples | Outside overlap | Dated | Late (>3 ms) | Max error ms | Repairs |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| 24 / 25 | 3922 | 0 | 3885 | 1475 (38.0%) | 40.0 | 2 |
| 23.976 / 25 | 3829 | 0 | 3790 | 1371 (36.2%) | 38.0 | 0 |
| 23.976 / 24 | 3870 | 0 | 3835 | 92 (2.4%) | 7.7 | 0 |

An earlier set before the instant test existed (overlap only, same scheduling) had
0 samples outside overlap for all three, and 2, 2 and 1 repairs. Three of those five
repairs fired with the decoded pair inside the overlap budget (follower 1 to 2 ms
ahead of the reference picture, or 3.7 ms of overlap), so they were strict-rule
artifacts: each holds both clocks and seeks.

After (budget gate):

| A / B | Samples | Outside overlap | Dated | Held | Late (>3 ms) | p99 / max error ms | Repairs | Budget |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | --- |
| 24 / 25 | 3753 | 0 | 3715 | 0 | 11 (0.30%) | 1.2 / 17.8 | 0 | pass |
| 23.976 / 25 | 3628 | 44 | 3527 | 61 | 85 (2.4%) | 10.6 / 29.9 | 1 | **fail** |
| 23.976 / 24 | 3670 | 0 | 3625 | 5 | 4 (0.11%) | 0.0 / 12.2 | 0 | pass |
| 24 / 24 (same rate, strict) | 4006 | | | | | | 0 | 0 mismatches |

Other runs of the same code, because the spread between runs is large: 24 / 25 gave
12 late of 3598 samples (max 21.5 ms), **171 late of 3596 (4.8%, p99 20.7, max 33.6; over
the 1% line)**, and 30 late of 3529 (0.85%, held 0); 23.976 / 25 gave 18 late of 3608
(0.5%, 0 outside, no repair); 23.976 / 24 gave 6 late of 3643. Some of these were taken
before the held rule and the pause check below, so held counts exist only where shown.

What did not get fixed: in the failing 23.976 / 25 run, 44 samples (one episode)
were a whole follower picture behind and one repair fired; this is the follower
player falling a picture behind for at least 25 ms, which the old scheduler also
showed (before: 2 repairs on 24 / 25). In the diagnostic runs, no late sample had a
decoder picture waiting that composition had not shown (`late_decoder_ahead=0`), so
the late samples are the follower player being late, not the gate holding it. The
cause was not investigated, and the one 24 / 25 run with 171 late samples was not
diagnosed (its diagnostics did not exist yet). Nothing here shows the same follower
lag does not also happen on Windows.

Existing GUI tests, once each after the change: `TestComposedSync` mode `mixed` passed
(3750 playback samples, 0 mismatches, 0 repairs; run before the held rule, which only
loosens the scoring); `TestPauseAtEOF` passed all three subtests. `mixed-eof` had failed twice under the first versions of the scoring (held
reference at end of file counted as late; one late sample of 430 judged as a share),
which is why held samples and the 1000-sample minimum exist; the run above is the
first with the final scoring.

The final-pause check now allows up to 100 ms of transient latency for the composite to
catch up (the pause does not land instantly), then applies the strict comparison. Linux skips a present while a core's serial is ahead of its last
snapshot, and the composite then still shows the last playback pair, which for a
mixed-rate pair is inside the budget but may not be the strict relation a paused pair
lands on. One 24 / 25 run showed that as a single final-pause mismatch. A pair still
wrong after the 100 ms fails; the wait is the same bounded catch-up the sampled runs
use, and the interactive loop presents again within milliseconds.

Not validated: Windows (steps in the PR), the visual-sync fixture at 25 fps by eye
(owner), display refresh timing (the budget is judged on composited identities, not
scanout), the dating of a reference picture's appearance (about 1 ms loop resolution;
the 3 ms slack is a judgment, not a measured limit), and any pair other than the three
above. The 1% late share, the 3 ms tolerance and the 2 ms smoothed-lag repair bound are
proposed thresholds for the owner to accept or tighten.

### Review follow-up (PR #65)

Repair health now uses `PairHealth` (above), and the budget reports a verdict
(`pass`, `fail`, `insufficient evidence`) and counts held references as undetermined.
One run each after the change, same setup as above: 24 / 25 passed (3639 samples,
0 outside overlap, 3595 dated, 9 late = 0.25%, p99 1.3 ms, max 6.2 ms, 1 held sample
with the follower unmoved, 0 repairs, final pause matched); 24 / 24 (strict) had 3921
samples, 0 mismatches, 0 repairs. `TestComposedSync` mode `mixed` passed with one
repair: at 1.15 s of playback the follower picture started 35 ms after the reference's
(3.080 s against 3.045 s, 6.7 ms of overlap), a follower ahead of the reference that
the overlap rule alone accepted and the lag measure repaired. The earlier `mixed` run
had none, so it is one more datum on how often the repair fires, not a measured rate.
That is one run each; no claim is made about the spread, which was large before.

### Review follow-up 2 (PR #65)

- **Committed, not candidate.** `service()` runs before the composite is presented,
  so the pair it saw (`framePTS()`) is the newest decoded one, while the gate may
  keep an older picture on screen. Repair health now measures the distance on the
  committed pair (what a viewer sees, including a follower the gate is withholding
  while the players drift); the candidate pair still has to overlap in content time,
  and a candidate outside overlap is unhealthy at once. The distance is unsigned:
  a follower early or late by the same amount counts the same.
- **Deterministic tests, no GUI** (`internal/sync/pairhealth_test.go`, real
  `PairHealth` and `Repair`, six rate pairs including both orders of 23.976/25):
  a follower up to 2 ms ahead or late, a follower that advances up to 8 ms early in
  the last fifth of every reference picture, and one 1 to 8 ms ahead throughout never
  repair in 30 s; observation cadence 0.5 to 5 ms, three phases, 60% timing jitter and
  a reference seen 0 or 5 ms late never repair ordinary playback, and a persistent
  30 ms delay, late or ahead, repairs once within a second at every cadence; a seek
  that leaves a decaying residual (30 ms over 4 pictures, halving every 40 ms, 15 ms
  over 8 pictures, and the ahead mirror) is followed by no second repair; a seek that
  removes nothing is bounded by the controller's two attempts. Changing `LagLimit` to
  0.2 ms or 50 ms makes several of these fail, so they do discriminate.
- **Repair trace.** Each mixed-rate repair prints `repair_trace reason=... smoothed_ms
  limit_ms elapsed_ms distance_ms` at the hold, then the last 40 observations before
  it and the observations during the hold (`repair_trace before|during t_ms elapsed_ms
  dated held distance_ms smoothed_ms ref_committed ref_candidate fol_committed
  fol_candidate`). The line format is unit-tested; the trace has not yet been seen on
  a real repair.
- `TestComposedSync` mode `mixed`, once: passed, 3730 playback samples, 0 outside
  overlap, 11 late of 3692 dated (verdict pass), 0 repairs. The earlier run's one
  repair (follower start 35 ms after the reference's) did not recur, and since that run
  had no trace, whether that repair was needed is still undetermined.

### Review follow-up 3 (PR #65)

- **Trace panic fixed.** The repair trace's ring was indexed by `healthRows-40` and
  panicked when a repair held with fewer than 40 observations (for example 30: index
  -10). The ring is now a pure `HealthTrace` (`internal/sync/pairhealth.go`) whose
  `Last` and `Since` clamp to what exists and to the 48 retained; tests cover an empty
  ring, 30 observations, exactly full, wrapped, and marks before, at and after the
  retained range.
- **Gate, committed state and repair, together.** The presentation gate is factored
  into pure `BudgetGate` (the renderer calls it), and `gatesim_test.go` drives it with
  the committed pair, `PairHealth` and `Repair` at 1 ms, with the repair sequence as
  the renderer runs it (hold stops both players, the seek keeps them busy for 30 ms,
  they resume from a residual delay). At all six rate pairs a follower the gate is
  withholding (60 ms late or ahead, more than a picture, so the committed picture stays
  stale) is repaired exactly once and the committed follower is inside the budget at
  the end, whether the seek removes the delay or leaves a residual that decays over 4
  pictures, 8 pictures, halving every 40 ms, or half a second. A seek that fixes
  nothing is bounded at two repairs in 30 s. No hold, repair, hold loop appeared.
  **Limit of the simulation:** it tests how the gate, health and repair controllers
  interact, not the exact landing and release sequence. It does not model seek landing
  pictures, the paused reference the seek targets, or the rebase on release, and it
  commits before observing health where the renderer observes first. An unmatched or
  late landing picture could behave differently in the real renderer.
- **Presentation stall.** A committed reference held past its own picture has no
  presented instant, so the committed pair said nothing while the display was stalled.
  `PairHealth` now falls back to the candidate pair in that case (dated from the
  candidate reference's own changes): players that drift during a display stall are
  repaired (tested), and a display stall with healthy players is not (tested), since
  re-seeking the players cannot fix a stalled display. **Known limit:** if the candidate
  reference is held past its picture too (decoding stalled as well), nothing is measured
  (`held=true` in the trace) and only the candidate-overlap check applies, so a
  follower that drifts by less than a picture while both stall is not repaired until
  one of them moves again.
- `go test -race ./internal/sync ./internal/render` and `make check` pass. No GUI run
  was made for this round.
