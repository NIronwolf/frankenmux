# Issue 6 decoder and production profiling evidence

2026-11-10, scoped implementation from 2306cfa. Linux native Wayland,
RTX 3090 Ti, NVIDIA 615.78.08, installed libmpv API 2.5 / mpv 0.41.0-dirty,
GLFW pkg-config 3.5.1. Generated media only. No input modification, owner-media
dependency, installed application replacement, push or merge. Logs/fixtures remain
ignored locally. Native Windows, cross-family review and owner display/color
approval remain pending. Highest evidence: runtime-linux, submitted buffers.

Read [the threading plan](issue6-threading-plan.md) before continuing.
This commit adds opt-in --hwdec=auto (default/explicit --hwdec=no retained),
per-core observed decoder status plus periodic async refresh, asynchronous GPU
timers for copies/composition, production allocation/GC/status/command-marshalling
counters, a status benchmark and opt-in decoder/control/color matrices.
It does not repair the render/client ownership cycle or implement hold-to-play.

## First matrix: preserve the failure

FRANKENMUX_GUI_DECODER=1, TestDecoderPaths: six generated H264/HEVC8/HEVC10
software/auto cases, each with 8 seconds of playback plus the full control suite.
H264 software/auto, HEVC8 software/auto and HEVC10 auto passed. All three auto
cases reported nvdec/cuda on both cores. HEVC10 software failed at startup,
before its control/playback phases. This is a failed matrix, not a passing retry.

Sanitized original trace (all times seconds):

- Before initial follow: both actual/observed/presented/mapped PTS=0, ID=0,
  serial=1, restart=0, FPS=0, cursor anchor PTS=0/serial=1.
- After follow: A actual/observed/presented PTS=0, mapped=0.041666667, ID=0,
  serial=1, restart=1, FPS=24, cursor anchor=0/1.
- B actual/observed/presented/mapped PTS=0, ID=0, serial=2, restart=2, FPS=24,
  anchor=0/2. Target=0.
- Error: initial matching frame landing unconfirmed.

This reproduces an initial-landing failure with richer evidence; it does not
establish the original report's cause. No tolerance, retry or mapping fix added.
Next investigation: instrument cursor anchor/current drop counts and FPS/event
ordering around initial rebase/follow; compare against unchanged embedded ID=0.
Then write a pure cursor/event-order regression before changing the mapping.
Do this within the complete control-boundary stage, preserving exact-read and
new-frame/restart requirements.

## SDR equality and unavailable pipeline

Commands:

```sh
FRANKENMUX_GUI_COLOR=1 go test -tags mpvgl ./internal/render -run '^TestColorOutput$' -v -count=1
FRANKENMUX_GUI_COLOR=1 FRANKENMUX_GUI_UNAVAILABLE=vaapi-copy go test -tags mpvgl ./internal/render -run '^TestDecoderColor$' -v -count=1
```

Generated 256x64 compressed limited-range BT.709 SDR gray ramp/highlight/chroma
patches, identical compressed file for software/auto. The strict equality gate
**failed**; do not loosen it or infer perceptual acceptability.

| Codec | Actual auto backend / pixel format | Different RGBA bytes / 65536 | Maximum byte delta |
| --- | --- | ---: | ---: |
| H264 | nvdec / cuda | 2232 | 1 |
| HEVC8 | vdpau-copy / nv12 | 2400 | 1 |
| HEVC10 | vdpau-copy / p016 | 128 | 1 |

Software reported no with yuv420p/yuv420p/yuv420p10 respectively. Probe now
requests final async status replies in addition to observations; decoder-desc
was H.264 or HEVC on the corresponding source. Tiny-frame HEVC selected a
different hardware path than the 640x360 control matrix. Why is not isolated.

The first deliberately unavailable pipeline requested vaapi with
gpu-hwdec-interop=no. The stronger final test requests vaapi-copy with an explicit
nonexistent vaapi-device inside the test's temporary directory, independently
making that hardware device unavailable (interop also disabled). All three cases
reported final actual hwdec-current=no, software pixelformat, and bytes equal to
the software baseline. This validates unavailable-device/pipeline fallback,
not a machine with every hardware device physically absent, nor forced
midstream device-loss recovery. Both remain next-stage platform tests.

Existing missing-transfer/tagged BT.709, chroma and dirty-sRGB regression passed;
mid-gray remained 124 with target-peak=auto versus 164 for negative-control 100.
The color probe's load is now async with checked reply; wait_event timeout is
zero. Its lifecycle remains covered by the ownership audit.

No default hardware change is justified by these results.

## Final-code control repetition (does not erase first failure)

After adding decoder-desc and periodic async status refresh, the final six-case
matrix completed. All auto cases reported nvdec/cuda on both cores; software
reported no. Same generated identities and control assertions, no relaxed checks.

| Codec/path | Playback samples | Composed final IDs A/B |
| --- | ---: | --- |
| H264 no | 6530 | 238/238 |
| H264 auto | 7006 | 237/237 |
| HEVC8 no | 7064 | 237/237 |
| HEVC8 auto | 7058 | 237/237 |
| HEVC10 no | 7023 | 237/237 |
| HEVC10 auto | 7061 | 237/237 |

All final runs: zero playback invalid/mismatched IDs or positive interval gaps,
one injected repair transaction, three discrete resizes and two fullscreen
transitions. Decoder and composed final IDs matched. Seek, backstep, playing
seek, EOF, manual A/B selection, independent 48-frame sequences, boundary
no-ops, queued modifier/repeat dispatch and saturated quit passed. Retaining the
validated pair hid transient decoder divergence during repair as intended.
This is scripted callback coverage, not physical input or new HOLD semantics.
The first startup failure and color equality failures remain blocking findings.

## Production baseline (readbacks OFF)

Sequential final binary runs, generated 14-second H264 testsrc2, two copies of
the same path, source-sized FBOs, ten-second production playback with --profile.
1080p used discrete resize/fullscreen stress (4 resize-bearing presents);
UHD used fixed window. No other validation playback or encoding overlapped each
run. Desktop load uncontrolled, one run per configuration; no statistical or
cross-platform performance guarantee. Both auto runs observed nvdec/cuda.

| Source/path | Go allocs / bytes | GC count / max pause ms | Status ms | CPU s / peak RSS KiB | Dispatch max ms | Render-call max ms / swap max ms |
| --- | --- | --- | ---: | --- | ---: | --- |
| 1080p no | 115215 / 2937936 | 1 / .059 | 20.780 | 1.516 / 760580 | 40.594 | 3.543 / 38.343 |
| 1080p auto | 117221 / 2990944 | 1 / .038 | 18.538 | .627 / 588712 | 28.076 | 1.375 / 26.214 |
| UHD no | 109992 / 2831832 | 1 / .033 | 18.829 | 4.240 / 1453764 | 45.119 | 3.829 / 40.959 |
| UHD auto | 117285 / 2998992 | 1 / .071 | 19.016 | .746 / 895264 | 22.414 | .649 / 20.238 |

Roughly 11–12k Go allocations/s and 0.28–0.30 MB/s; texture reuse does not
eliminate Go allocations. GC total equals max in these one-GC runs. Native
allocations and GPU resource totals are not measured by Go statistics. RSS is
whole-process high-water memory, including startup, not GPU memory.

Every run: 479 commits, 478 render calls, zero synchronous property reads during
production loop, 40 titles. Commit bytes were 3973017600 at 1080p and
15892070400 at UHD; texture storage 33177600/132710400 bytes. These are known
RGBA8 payload accounting, excluding all mpv/driver/decode/window allocations.
Copies read and write memory; commit bytes count destination bytes only.

| Source/path | Copy submit total ms | Copy GPU total / max per copy ms | Compose GPU total ms |
| --- | ---: | --- | ---: |
| 1080p no | 8.796 | 9.901 / .024 | 14.673 |
| 1080p auto | 13.263 | 9.853 / .022 | 14.929 |
| UHD no | 6.765 | 24.618 / .053 | 5.091 |
| UHD auto | 15.474 | 24.593 / .056 | 5.061 |

All copy queries resolved (479 samples), zero pending/skipped, no glFinish,
no immediate query-result wait. Composition samples were 244 at 1080p and 241
at UHD. Sum of worst two UHD copy samples is .112 ms, below the proposed
1 ms/pair investigation gate for these workloads. No rotation optimization is
justified here. This is not a bandwidth/memory proof for other GPUs or HDR FBOs.

Dispatch maxima <50 ms in these final runs, but earlier production auto 1080p
recorded 57.660 ms (swap 55.037 ms). That observation remains a latency-gate miss;
a final lower maximum does not erase it. p99, physical release-to-stop latency,
Windows modal drag and scanout remain unmeasured.

Status formatting benchmark: 203.5 ns/op, 104 B/op, 7 allocs/op per side
(CFR source, Go benchmark). Runtime status_ms includes both sides, string
comparison and C readout update, excluding title formatting. No tiny-string
optimization is proposed. Production issued no commands after profiling reset,
so command-marshalling cost was zero there. Diagnostic control profiles recorded
40 builds, .038–.054 ms total (C-string/vector construction only, excludes earlier
seek normalization/string formatting, deferred frees and mpv command execution).
Those control costs are readback-mode evidence, not production latency evidence;
next stage must profile realistic control bursts with readbacks off after the
new boundary exists.

## Checks and handoff

make check, make wipe, native tagged render tests and tagged vet passed.
After removing the unused synchronous compositor return value, native rebuild,
native tests/vet, the existing SDR regression and H264 auto full-control
subcase passed again. Final unavailable-device/color repetition reproduced the
same byte differences and all three software fallbacks.
Windows checks here are portable CLI/stub cross-builds, not native renderer
runtime. Remote CI has not run on this local work. No cross-family review
performed (Codex only as requested).

The equality test remains deliberately failing when explicitly opted in.
The first full matrix failed once at HEVC10 software startup; final matrix
passed six cases. Preserve both logs and findings when the parent continues.
Next stage is the complete thread/control boundary, then separate hold-to-play
edit and input tests; color hardware-byte differences require decoder/format
isolation before any default hardware proposal. Native Windows checklist:
both GPUs if available, no/auto actual-state logs, codec/control/color matrix,
modal resize/minimize/focus loss/fullscreen, release while busy, load error,
close during initialization/seek/modal dispatch, repeated shutdown/resource checks.
