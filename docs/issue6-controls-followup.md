# Issue #6 control follow-up

Prepared base: `644b979`. Resize remains unresolved. This change retains render
pacing and Windows modal refresh behavior, replaces fixed control settlement
with completion checks, and adds digit jumps and q. Chapter keys remain deferred.

## Implementation and upstream comparison

Controls snapshot render serial/restart counters before accepting a seek. Settlement
requires command completion, no active seek, playback restart and a newly rendered
video frame. Forward step requires a new frame but does not require restart (mpv
need not restart for forward stepping). A 20-second deadline returns an error;
it never certifies an incomplete frame. Existing pause/follow operations now return
immediately when nothing remains outstanding. Successful seeks retain paused state.
GLFW press callbacks queue short presses even while settlement polls events; quit
sets the close flag immediately. The queue holds 255 presses; overflow drops newest.
Controls remain serialized; rapid input is queued rather than superseding seeks.
Synchronous libmpv command/property calls can still delay event handling.

Primary sources inspected on 2026-11-09, upstream revision
`a61f6c3abd87510072df01c846b941031b079a02`:

- [vo_libmpv.c](https://github.com/mpv-player/mpv/blob/a61f6c3abd87510072df01c846b941031b079a02/video/out/vo_libmpv.c): render consumes the queued frame, then waits on presentation when blocking is enabled.
- [playloop.c](https://github.com/mpv-player/mpv/blob/a61f6c3abd87510072df01c846b941031b079a02/player/playloop.c): playback restart follows readiness of audio/video; command acceptance alone is insufficient.
- [vo.c](https://github.com/mpv-player/mpv/blob/a61f6c3abd87510072df01c846b941031b079a02/video/out/vo.c): standalone VO owns its thread and wakeup/wait scheduling. Our GLFW dispatch shares the render thread and its blocking waits.
- Installed `mpv/render.h`, NEXT_FRAME_INFO and BLOCK_FOR_TARGET_TIME documentation: target time uses `mpv_get_time_us` units/base; disabling blocking requires application timing to preserve A/V synchronization. Installed player reports v0.41.0-dirty; upstream master is research evidence, not proof of identical installed internals.

## Evidence

Linux NVIDIA RTX 3090 Ti, generated 1920×1080/24 fps identity fixture, no owner
media. Native measurement uses a 1280×720 canvas; ordinary playback selects source
size. Logs and generated files remain ignored locally. Owner reported approving a
Wayland desktop integration dialog during an early test: GUI launch was assisted,
not demonstrated unattended.

| Check | Result |
| --- | --- |
| `make check`, `make wipe`, `go test -tags mpvgl ./internal/render` | Passed |
| Baseline four paused seeks | 6.204 s phase wall time, measured from packet-index output to seek report |
| Retained four paused seeks | 44.224 / 27.020 / 45.019 / 80.437 ms (196.700 ms total) |
| Retained EOF seeks | 133.092 / 152.109 ms |
| Wayland visible measurement, 8 s, initial 2560×1440, three discrete resizes, two fullscreen transitions (7680×2160) | Four seeks, three steps, six EOF controls and final pause: zero invalid IDs or identity mismatches |
| Same run playback | 2/208 identity mismatches, one 6 ms completed episode, zero positive interval gaps/drops/repairs, no throughput warning; final A/B ID 193 |
| X11 short input test | Focused window, digits 5/0/9 sent 10 ms apart: three seek reports (85.508/48.054/28.161 ms), q exited 0 |
| Digit target unit tests | 0 works without duration; 1–9 reject nonfinite/nonpositive durations; percentage targets checked |

Resize profiling: baseline at 2560×1440 spent 4664.850 ms of five seconds in
native rendering (240 renders); retained eight-second discrete/fullscreen run
spent 7504.643 ms there (384 renders). Composition submission/swap totals were
35.856/20.122 ms in the latter. Blocking render scheduling demonstrably dominates
main-loop occupancy; this does not exclude compositor/GPU costs during physical
border dragging. X11 scripted 120-request bursts used 2100×1200 through 2680×1490:
baseline submission 585 ms, standalone mpv 680 ms. Submission time is not visible
resize latency or evidence that either displayed every geometry. Retained burst
also completed, but no physical drag or visual smoothness claim is made.

An experimental NEXT_FRAME_INFO target-time deferral was tested and reverted:
it stalled playback and produced unresolved identity mismatch/drop regressions.
No timing disable or deferral remains. A follow-up should investigate render/UI
thread ownership and installed libmpv scheduling before selecting a resize fix.

Windows: pure-Go cross-build only; native runtime and modal drag unverified for
this change. Cross-family review remains required. Windows checklist: short digit
presses while seeking, q/Escape during seeks, paused and playing percentage jumps,
step/EOF, fullscreen, and physical resize with pauses mid-drag and final geometry.
Linux physical drag, input-driven playing-seek latency/sync, long playback,
unknown-duration GUI behavior, and owner color/wipe verification remain outstanding.
EOF/step identity tests cover synthetic fixtures only, not arbitrary demuxers.

## Review corrections

Immediate async command rejection clears the completion requirement like sync
rejection. Settlement errors (including timeout and quit) abandon that wait's
completion requirement while retaining actual mpv command/seek state; they still
return an error and never certify frame alignment. Seek timing output requires
`--profile`. Failed asynchronous repair replies deliberately propagate an error:
the prototype stops instead of continuing after a failed synchronization repair.
A future recoverable repair state would need to keep comparison marked invalid.
