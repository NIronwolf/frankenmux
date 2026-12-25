# Issue #6: Linux render scheduling follow-up

Base: `373cc20` (PR #14). Linux only: set `video-timing-offset=0` before mpv
initialization. Keep `MPV_RENDER_PARAM_BLOCK_FOR_TARGET_TIME` enabled during
normal playback, audio synchronization, independent-drop prevention, and the
existing controls. Windows keeps its previous scheduling and modal callback
rendering. No ADR or context/thread ownership change is required.

## Why this scheduling change

The default 50 ms render headroom queues nearly every 24 fps frame immediately
after its predecessor. libmpv consumes that frame, renders it, and waits on its
presentation condition. Our single GLFW/GL thread cannot dispatch input during
that wait. Setting headroom to zero makes mpv schedule the frame near its target
instead; blocking presentation still prevents early presentation. The existing
1 ms main-loop sleep gives dispatch opportunities between frames. Rendering and
swap can still block: this is not a general guarantee of a responsive UI.

The tradeoff is losing advance rendering time. Decode/render cost, compositor
stalls, or heavy shaders may make video late. This prototype uses bilinear SDR
comparison with independent dropping disabled; demanding cases still require
runtime evidence and its existing throughput warning. Thread separation would
retain render headroom but require context ownership, synchronized input and
geometry snapshots, and modal rendering changes. That larger reversible redesign
is unnecessary for the measured wait problem. CPU wait occupancy alone says
nothing about GPU saturation.

## Primary sources

Inspected 2026-11-09. Upstream v0.41.0 resolves to
`41f6a645068483470267271e1d09966ca3b9f413`:

- [vo_libmpv.c](https://github.com/mpv-player/mpv/blob/41f6a645068483470267271e1d09966ca3b9f413/video/out/vo_libmpv.c): render consumes `next_frame` and signals the VO before waiting on `present_count`; `flip_page` releases that wait. Deferring consumption until a guessed deadline can obstruct the handshake.
- [vo.c](https://github.com/mpv-player/mpv/blob/41f6a645068483470267271e1d09966ca3b9f413/video/out/vo.c): `vo_is_ready_for_frame` subtracts timing headroom; the VO owns its thread, draw/flip scheduling and event waits.
- [vo_gpu_next.c](https://github.com/mpv-player/mpv/blob/41f6a645068483470267271e1d09966ca3b9f413/video/out/vo_gpu_next.c) and [wayland_common.c](https://github.com/mpv-player/mpv/blob/41f6a645068483470267271e1d09966ca3b9f413/video/out/wayland_common.c): standalone delegates event waits to its platform backend, which polls display and wakeup descriptors. Its ownership/wakeup path differs from an application blocked inside libmpv rendering.
- [render.h](https://github.com/mpv-player/mpv/blob/41f6a645068483470267271e1d09966ca3b9f413/include/mpv/render.h), also installed locally: `mpv_render_context_render` explicitly recommends zero timing offset to avoid limiting application FPS in audio mode. BLOCK_FOR_TARGET_TIME remains enabled here.
- [option documentation](https://github.com/mpv-player/mpv/blob/41f6a645068483470267271e1d09966ca3b9f413/DOCS/man/options.rst): default headroom is 0.050 seconds; high headroom can reduce responsiveness. This option affects audio timing, not display sync modes.
- [GLFW threading rules](https://www.glfw.org/docs/latest/intro_guide.html#thread_safety): event dispatch belongs on the main thread. This change keeps all GLFW/GL operations on the locked thread; no event polling from a worker or recursive callback dispatch is introduced.

Installed Linux player reports `v0.41.0-dirty`, API 2.5; package version
`1:0.41.0-7`, GLFW 3.5.1. The upstream tag explains scheduling but does not
establish the exact installed dirty source revision. Runtime measurements below
exercise the installed library. A local-only clock probe observed raw next-frame
target `136570328` beside client time `170917` microseconds, inconsistent with
a common microsecond scale for this startup frame. The tagged
`get_info` copies internal `frame->pts` directly, while VO timing uses nanoseconds.
This is evidence against assuming the installed NEXT_FRAME_INFO deadline matches
its header; it is not a portable license to divide timestamps heuristically.
No target-time arithmetic or deadline deferral is introduced.

## Measurement scope

Linux GNOME Wayland desktop, NVIDIA RTX 3090 Ti, 7680×2160/120 Hz display.
Synthetic generated 1920×1080/24 fps identity/audio fixture; no owner media.
Wayland identity tests use a 1280×720 render canvas. Ordinary X11 control/resize
tests use the source-sized 1920×1080 canvas. 4K source trial is separate below.
Windows evidence remains compiled only, with native modal behavior unverified.

`--profile` now records time between event dispatch entries, gaps above 16 ms,
resize callback to swap return, and resize-bearing presentations. These measure
application servicing/submission, not compositor presentation or physical
input-to-photon latency. Resize latency starts at the first unconsumed framebuffer
callback, so it includes coalescing and stalls. Gaps include synchronous controls.
Only profile-enabled runs incur these counters; normal input handling is unchanged.

Baseline is the prepared head plus identical dispatch/resize instrumentation.
Binaries/logs stay ignored locally. Run each GUI workload sequentially, with the
same fixture and arguments; unrelated desktop load is uncontrolled. For X11,
set `XDG_SESSION_TYPE=x11` and unset `WAYLAND_DISPLAY` (unsetting alone still
selected Wayland on this installation). Continuous workload: `xdotool windowsize`
at 60 requests/s for four seconds, sinusoidal size changes and reversals,
240 requests total. Small range: 2160–2960 × 1200–1680. Wide range:
6480–7680 × 1860–2160. Sample actual window geometry every 30 requests.
Pause/playing controls and fullscreen entry/exit follow the resize phase.

## Evidence

| Workload | Baseline | After |
| --- | --- | --- |
| Wayland, 8 s identity playback, 2560×1440 | native render 7474.087 ms; dispatch max 52.122 ms, 190 gaps >16 ms | native render 160.879 ms; dispatch max 7.944 ms, zero gaps >16 ms |
| Same identity run | 2 mismatched samples, longest episode 8 ms; zero repairs/drops; final paused IDs 193/193 | 2 mismatched samples, longest episode 3 ms; zero repairs/drops; final paused IDs 190/190 |
| X11 continuous playing resize + controls, 10 s | 97 resize-bearing swaps; callback→swap max 171.708 ms; dispatch max 51.591 ms / 119 gaps >16 ms | 234 resize-bearing swaps; callback→swap max 15.695 ms; dispatch max 18.897 ms / 2 gaps >16 ms |
| X11 continuous paused resize + controls, 10 s | 211 resize-bearing swaps; callback→swap max 86.068 ms | 203 resize-bearing swaps; callback→swap max 84.828 ms |
| X11 7680×2160 fullscreen + controls, 10 s | dispatch max 59.067 ms / 118 gaps >16 ms | dispatch max 20.908 ms / 2 gaps >16 ms |
| X11 continuous wide identity run, 10 s, fullscreen entry/exit | 69 resize-bearing swaps; dispatch max 263.499 ms; callback→swap max 189.317 ms | 78 resize-bearing swaps; dispatch max 167.513 ms; callback→swap max 166.398 ms |

Both Wayland identity runs passed all four exact paused seeks, three steps,
six EOF controls and final paused alignment: zero invalid IDs or identity
mismatches in those phases, zero positive interval gaps during playback,
no throughput warning. Sample counts differ because dispatch frequency changes;
compare episode duration rather than mismatch percentages. Slightly different
end IDs reflect wall-time sampling/clock origin, not a fixed-frame endpoint.

The wide identity run really changed size: sampled geometries included
7472×2108, 6995×1989, 6575×1884 and 6481×1861. GNOME initially constrained
window height to 2123; fullscreen reached 7680×2160. Baseline had zero identity
mismatches, one drop per core and a throughput warning. After had three brief
identity episodes (maximum 3 ms), zero drops/repairs/positive gaps or warnings;
final paused IDs were 238/238 (baseline 241/241). All seek, step, EOF and final
pause phases passed in both. This is a partial improvement at wide sizes;
167 ms dispatch stalls remain. It does not establish smooth border animation.

The X11 ordinary runs each executed short `5`, `0`, pause/resume, Right, forward
and backward step inputs, then fullscreen entry/exit; each logged three seek
completions with no control warning and zero repairs. These ordinary runs do not
decode identity samples, so they demonstrate input acceptance/completion, not
frame-identity proof for those input-driven controls. Paused resize does not
improve: it was already free of playback pacing waits, and other work dominates.

A separate initial 4K-source/1280×720-canvas Wayland stress run (8 s,
discrete resize + fullscreen) had one 542.118 ms swap stall, one repair, and a
129 ms mismatch episode; final paused identities aligned and no drops occurred.
Zero headroom does not eliminate fullscreen/driver stalls; no claim of universal
sync or smoothness follows from the 1080p tests.

Physical border dragging remains unconfirmed. An X11 synthetic mouse-down/move/
release attempt produced no geometry changes under this Wayland compositor;
native Wayland windows cannot be controlled with xdotool. This is not a valid
physical-drag workload. Continuous window-system resize requests above are a
useful stress test but do not prove compositor animation or input-to-photon
latency. Owner visual confirmation, audio lip-sync, color and wipe fidelity,
long-running/heavy-source performance, and native Windows remain unverified.

Windows follow-up checklist: build with native cgo dependencies; drag continuously
while playing and paused, pause mid-drag and confirm final geometry; check rapid
digit seeks, q/Escape, pause/resume, steps/EOF and fullscreen. Windows scheduling
and modal redraw policy are unchanged; policy regression tests still exercise
both branches, but are not Windows runtime evidence.

The injected 250 ms follower-offset repair test (12 s, Wayland, 1080p identity)
completed one repair in both versions. The baseline mismatch episode lasted
157 ms; after, 68 ms. Both released with `settled=true`, ended paused with
matching identities, zero invalid IDs/drops and no unresolved mismatch. Positive
gaps during the deliberate injection were expected (maximum 250 ms). Six other
after episodes resolved in about 2 ms without repair. Native control phases
(seek, step, EOF, pause) all passed.

`make check`, `make wipe`, `go test -tags mpvgl ./internal/render` and
`git diff --check` passed on the final code. Linux evidence: runtime on Wayland
and X11 under Xwayland. Windows: pure-Go cross-build only; native cgo compilation
and runtime still require the Windows follow-up and cross-family review.

Final repeated 4K-source/1280×720-canvas Wayland resize/fullscreen trial (8 s):
all seek/step/EOF/pause identities passed; six playback mismatches resolved
within 5 ms, no invalid IDs/positive gaps/drops/repairs/throughput warning,
final IDs 189/189. Render wall 984.102 ms; dispatch max 20.248 ms, one gap above
16 ms; callback→swap max 15.867 ms, swap max 7.737 ms. The accompanying baseline
trial reported zero playback identity mismatches and 54.384 ms dispatch max,
but exited 1 with `control interrupted by quit` during final pause. The origin
of that close flag was not established, so it is not a complete passing baseline
or a controlled A/B sync comparison. The earlier 542 ms stall remains part of
the evidence; repeated runs do not erase it.


## Paused UHD follow-up: decoration work (2026-11-09)

Since #127 the window has no border at all, so GLFW's fallback decorations described
here are gone too. libdecor stays off.

The timing-offset change above does not address paused resize. A second controlled
A/B isolates a separate bottleneck: GLFW's optional libdecor decoration path on
GNOME Wayland. The fix sets `GLFW_WAYLAND_DISABLE_LIBDECOR` before initialization
on Linux with GLFW 3.4+ headers. This uses GLFW's built-in lightweight decorations
when the compositor does not provide server decorations. It changes the window
chrome (simpler borders/title strip); it retains border resizing, native window
geometry, the EGL context, the source-sized FBOs, and the original wipe shader.
There is no resolution reduction, forced platform selection, new renderer,
product setting, or change to mpv scheduling/control or Win32 modal refresh.
Older GLFW headers retain their existing path.

### Isolation and method

Same GNOME Wayland desktop, RTX 3090 Ti, NVIDIA 615.78.08, GLFW 3.5.1, libmpv
API 2.5, libdecor 0.2.5. Tests were sequential, with generated synthetic media only. No remote
control, global mouse injection, or physical border drag was used. Logs and
instrumented binaries/harnesses remain ignored under `local/resize/`.

A local C harness uses the actual native window initialization and composition
code, two fixed 1920×1080 RGBA textures, and no mpv instances. It issues app-local
`glfwSetWindowSize` requests up to 60 Hz for six seconds, with repeated reversals.
Near UHD: width `3200+640*f`, height `1800+323*f`; wide: `6480+1200*f`,
`1860+263*f`, where `f=(sin(tick*.085)+1)/2`. Actual framebuffer dimensions are
recorded, rather than assuming requested geometry was accepted. Requests can be
coalesced/constrained by the compositor; dimensions can briefly reach the display's
7680×2160 extent. This is continuous programmatic resize, not physical drag.

The local harness times resize requests, event dispatch, completion of preceding
GL work, clear, wipe draw and swap separately. Explicit `glFinish` before the
clear and after clear/draw isolates completion, and intentionally changes pipeline
behavior. Thus these stage times are diagnostic, not production throughput or
pure shader timings. Default-framebuffer allocation/acquisition may block on the
first GL operation; a wait charged there is not evidence of slow clear/shader
execution. Production app runs retain asynchronous GL submission and contain no
new `glFinish`. The original aggregate compose time is still submission wall time.

Near-UHD static harness (first ten warmup iterations excluded):

| Variant | Iterations in 6 s | Iteration median / p95 / max, ms | Resize-request median, ms |
| --- | ---: | ---: | ---: |
| libdecor, static wipe | 238 | 24.78 / 33.64 / 65.61 | 15.82 |
| libdecor, clear only | 246 | 24.02 / 34.20 / 69.81 | 15.92 |
| libdecor, unused depth/stencil/alpha disabled | 236 | 24.87 / 33.24 / 50.40 | 15.79 |
| GLFW fallback decorations, static wipe | 360 | 0.82 / 1.11 / 28.58 | <0.01 |

The static wipe's GPU-completed draw median was about 0.08 ms; clear-only still
stalled. Event-poll median was about 0.06 ms. A local `dlsym` interception of
`libdecor_frame_commit` directly measured 231 calls consuming **3756.017 ms** in
the six-second run (max 81.071 ms, including startup). This provides direct
attribution to synchronous decoration processing, independent of GL submission
accounting. GPU allocation/compositor waits also exist; a debugger-launched
sample stopped in NVIDIA EGL Wayland's `wl_display_roundtrip_queue` inside swap.
These are separate observations, not evidence that every stall is decoration CPU.
A plain LD_PRELOAD symbol override did not intercept GLFW's explicitly resolved
libdecor entry point; only the dlsym-aware probe yielded the call totals above.

Disabling framebuffer logging in the static harness did not eliminate the stalls;
all app A/B results below retain the original unconditional framebuffer `fprintf`,
redirected to a regular local file. No terminal rendering is on this measurement
path; an interactive terminal may add overhead. No log suppression is shipped.

The harness' wide libdecor run became unusually fast after an initial compositor
configure to screen width; that does not reproduce the actual app's wide path.
The app A/B below is the relevant wide evidence. Xwayland's static wide harness
still had a 161.8 ms maximum iteration, with waits moving among prior-work
completion, first framebuffer clear, draw completion and swap. Disabling unused
attachments or selecting EGL instead of GLX did not remove these waits. This fix
makes no Xwayland smoothness claim; no speculative context/backend switch ships.

### Actual application A/B

A diagnostic build of prepared `efe83fd` adds only the same app-local continuous
resize sequence at event dispatch and an environment-controlled decoration init
hint. Each baseline/after pair uses this same binary, same 1920×1080/24 fps
synthetic identity/audio source and source-sized 1920×1080 FBOs, six-second
interactive phase, 2560×1440 initial window. Both retain normal rendering,
logging, title updates and event/control handling. After selects precisely the
init hint shipped by the fix. The paused loop retains its existing 8 ms sleep.
Cold initial growth/allocation is included in maxima.

| Wayland workload | Dispatch max / gaps >16 ms, before → after | Callback-to-swap max, before → after | Resize-bearing swaps, before → after |
| --- | --- | --- | --- |
| Near UHD, paused | 59.140 / 187 → 41.768 / 1 | 42.173 → 33.603 ms | 186 → 337 |
| Near UHD, playing | 53.295 / 203 → 9.794 / 0 | 57.971 → 8.725 ms | 204 → 343 |
| Wide, paused | 89.769 / 109 → 46.559 / 1 | 82.846 → 38.131 ms | 107 → 340 |
| Wide, playing | 131.967 / 88 → 5.323 / 0 | 97.918 → 2.291 ms | 87 → 347 |

Paused CPU consumption fell from 3.217 to 0.244 seconds near UHD and from 3.709
to 0.288 seconds wide. Each run includes initial window growth; the aggregate counters do not locate
the single remaining paused outlier or prove zero latency on subsequent resizes.
Wide playing baseline rendered 92 frames per core versus 145 after in the same
wall interval, without changing the frame-drop policy. Callback-to-swap excludes
work before the framebuffer callback, including part of a synchronous resize
request; dispatch gaps and direct request timing are necessary companion metrics.
Neither metric measures compositor presentation or input-to-photon latency.

X11 under Xwayland with the same diagnostic workload and unchanged GLX path:
near-UHD dispatch maxima 28.741 ms paused / 28.317 ms playing; wide 32.902 /
26.100 ms. Callback-to-swap maxima 20.183 / 20.483 ms near UHD and 24.363 /
24.964 ms wide. Variability versus the earlier 160+ ms harness/prior runs remains;
these lower repeated values do not erase the larger observed driver waits.

Primary GLFW references: [documented libdecor initialization hint](https://www.glfw.org/docs/latest/intro_guide.html#GLFW_WAYLAND_LIBDECOR_hint),
[Wayland resize and fallback decoration implementation](https://github.com/glfw/glfw/blob/master/src/wl_window.c),
and [EGL swap implementation](https://github.com/glfw/glfw/blob/master/src/egl_context.c).
The source explains the libdecor commit in the resize path and the built-in
viewport-based border fallback; the runtime A/B and intercepted calls establish
the bottleneck for this installation. Source inspection does not establish the
exact installed library revision or pin an internal libdecor plugin operation.

Windows remains cross-compiled pure Go only. Its native code path is unchanged;
modal drag, hotkeys, fullscreen and color still require the existing Windows
checklist and owner validation. Native Wayland physical dragging and the simpler
window chrome need owner verification before claiming owner-verified smoothness.


### Regression evidence for the decoration fix

The diagnostic build also ran eight-second identity regressions with continuous
app-local resize on native Wayland, generated 1920×1080/24 fps visual-sync media
and source-sized FBOs. Both near-UHD and wide runs passed four exact seeks,
three steps, six EOF controls and final paused identity alignment, with zero
invalid IDs, zero drops and no throughput warning. Near UHD had three brief
playback mismatch episodes (max 3 ms), no positive interval gaps and no repairs;
final IDs 190/190. Wide included the deliberate 250 ms follower-offset injection:
one repair settled successfully, mismatch max 56 ms including the injection,
positive interval gap max 250 ms as expected; eight other episodes were 2–3 ms,
final IDs 188/188. Dispatch maxima 39.950 / 46.790 ms and callback-to-swap maxima
38.779 / 45.564 ms include initial growth and (wide) the synchronous repair.
The existing `--measure` mode performs GPU timer query/readback work, so these
regressions have more synchronization than ordinary interactive app A/B runs.
The diagnostic resize counter is separate from the built-in discrete stress
counter (`resize_count=0`); actual framebuffer logs confirm hundreds of resizes.

`make check`, `make wipe`, `go test -tags mpvgl ./internal/render`, and
`git diff --check` passed. These do not validate native Windows runtime or
physical hotkeys/dragging, audio lip-sync, or visual color/wipe fidelity.


Final uninstrumented product-binary checks used `--measure --visible --profile
--width 3840 --height 2160 --auto-exit 8 --resize-stress --fullscreen-stress`
with cached generated `visual_sync` and `4k10` fixtures on native Wayland. Both
passed seek/step/EOF/final-pause identities, zero invalid IDs/positive interval
gaps/drops/repairs/throughput warnings, final IDs 190/190. The 1080p source had
six playback mismatch episodes ≤3 ms; the 3840×2160 10-bit PQ source had eight
≤6 ms. Both reached an actual 7680×2160 fullscreen framebuffer while retaining
their respective 1920×1080 and 3840×2160 source-sized FBOs. Dispatch maxima
were 38.638 / 13.724 ms and swap maxima 35.658 / 3.652 ms respectively.
These final checks use the existing **discrete** resize/fullscreen stress as
additional regression coverage; the continuous evidence is the separate A/B
and identity workload above. The prototype still labels HDR as SDR comparison
with untrustworthy brightness; this is identity/control evidence, not validated
HDR appearance. The full-resolution source/FBO dimensions were not reduced.
