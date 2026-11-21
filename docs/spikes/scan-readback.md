# Scan-by-playing readback spike (S1, #66)

Status: **Linux measured; Windows run once on the earlier head.** The acceptance criteria below were
committed first (`938d47c`), before any prototype code or measurement, so a result cannot move
the bar; they are unchanged. The results follow the criteria. Date: 2026-11-21.

Context: [auto-alignment design note](../design/auto-alignment.md), section 3.1 (nonblocking
readback and handoff), 3.2 (scan contract), 5 (cost), 14 decision 1 (no second decoder; the
fallback is passive measurement only) and 15 (S1 gates). The output of this spike is an
evidence document, not product code. The prototype lives behind the `scanspike` build tag and
default builds do not change.

## Verdict vocabulary

- **pass**: measured on the stated platform, inside the criterion, on the stated fixtures.
- **fail**: measured, outside the criterion. A failed gate sends the feature to passive
  measurement only (decision 1). It is not retried until it passes.
- **unknown**: not measured, or measured under conditions that do not meet the criterion's
  own conditions (for example a drop-notification check in a run that produced no drops).
  `unknown` is never read as pass.

Evidence level per row follows [validation](../validation.md). Windows is not run by this
spike's author; every Windows row is `unknown` until the `defer_paced` half is run there.

## What is measured, and how (fixed with the criteria)

**Fixtures.** Synthetic, generated at test time by `internal/testmedia.GenerateShots`
(`LongShotList`, 24 fps, H.264, with a FLAC track so that audio deselection is real). Two
sizes: **1080p** (1920x1080) and **4K** (3840x2160). Both cores play a file of the same
size. No owner media is touched.

**Scan configuration** (design note 3.2): `unpaced = 1`, `defer_paced = 0`, audio track
deselected, `framedrop=no` (profile), composition not published during the scan, one window
seeks exactly to the start, verified landing, cursor rebase, generation bump, `pause=no`,
measure until the window end, `pause=yes`.

**Reduction:** one pass over the panel FBO into a 16x9 RGBA8 target (mean R, G, B per block;
luma in A), `glReadPixels` into a pixel-pack buffer slot of a **K = 4** ring, `glFenceSync`,
poll with `glClientWaitSync(timeout 0)` once per owner tick, at most 2 slots drained per
tick, a bounded handoff queue (capacity 256 per side) to a consumer goroutine. No
`glFinish`, no blocking map.

**Cells.** Each cell is one (size, speed, reduction variant, option set) with **3 windows of
90 s of media per side**, both cores scanning at once, the render owner serving both. Speeds:
8x and 16x for every size, plus whichever of 4x and 32x gate 3 needs to find the maximum.
Reduction variants: *full* (every source pixel is read, the note's default) and, only if
*full* fails the time criterion, *sparse* (4x4 taps per block, the note's fallback).

**Definitions.**

- *Rendered picture*: one `panel_draw` return with `new_frame != 0` inside a window's
  generation (the renderer's own `serial` increments).
- *Measured picture*: a rendered picture that got a ring slot and was drained to the handoff.
- *Lost (flagged)*: a rendered picture with no sample, recorded with a reason: `ring-full`,
  `queue-full`, `generation` (discarded after a bump), or `unresolved-pts`.
- *Unflagged loss*: a rendered picture counted by the renderer that is neither a delivered
  sample nor a flagged lost record, **or** a picture of the window's packet-index interval
  that was never rendered and for which mpv's `frame-drop-count` did not move (a silent drop).
  Ground truth for the window's pictures is the packet index of the fixture.
- *Added render-owner time per measured picture*: CPU wall time on the render-owner thread,
  from a monotonic clock around the added work only: the reduction issue, readback issue,
  fence creation, the fence polling and drain of that tick, and the handoff send, attributed
  to the pictures measured in that tick. Not a difference of two runs. p50, p99 and max are
  reported; the criterion is on the p99 pooled over a cell's three windows, and the worst
  window's p99 is reported beside it.
- *Control task latency*: a no-op task submitted to the render owner through `call()` from a
  separate goroutine every 10 ms for the whole scan, submit to completion. *Starved*: any
  task not completed within 250 ms.
- *Cancel to paused*: from the cancel request (a flag raised on the control goroutine, as Esc
  would) until both cores report `pause=yes` read back from mpv. Pictures rendered after that
  read-back are counted and reported separately.
- *Achieved speed*: media seconds of PTS advanced per wall second over the window. A speed
  counts as "run" when achieved speed is at least 0.9 times the requested one.
- *Exact restoration*: after Exit, per core: paused, `speed`, audio selection, `unpaced` and
  `defer_paced` equal the saved values; the cursor PTS equals the saved landing PTS, and the
  burned-in frame ID read back from the panel (a synchronous readback, in verification
  steps only) equals the saved landing's ID; no new picture renders for 200 ms afterward.
- *Forced error*: an error injected into the scan loop at a random point, to exercise the
  Exit path. It is not a real decoder fault and the results say so.

**Verification steps** (separate from the timed runs, so their synchronous readbacks do not
distort timing): every delivered sample's resolved PTS is checked against the PTS of the
frame whose burned-in ID the synchronous readback shows; and the GL reduction of that picture
is checked against a CPU reduction of the full synchronous readback.

## Acceptance criteria

Values are those proposed in design note section 15 and in issue #66, unchanged. Two
criteria are added by this spike and marked *(added)*; each is justified where it appears.

| # | Gate | Criterion | Platform |
| --- | --- | --- | --- |
| G1a | PTS resolvable | At 8x, every rendered picture is a delivered sample with a resolved PTS or a flagged lost record: **0 unflagged**. Every resolved PTS equals the PTS of the burned-in ID read back for that picture: **0 mismatches** | Linux; Windows `unknown` until run |
| G1b | Late VO-drop notice | Re-resolving every delivered sample after the window with the final drop count gives the **same PTS** as at drain time, for 100 % of resolved samples, in a run in which `frame-drop-count` actually rose (a run with framedrop forced on at 4K 16x). If no run produced a drop, G1b is `unknown`, not pass | Linux |
| G2a | Added owner time | p99 added render-owner time per measured picture **at most 1 ms at 1080p and 3 ms at 4K**, at 8x, K = 4, both cores scanning | Linux; Windows with `defer_paced` off |
| G2b | Loss at 8x | **At most 1 % of rendered pictures lost at 1080p**; **0 unflagged** at 1080p and 4K. The 4K flagged-lost rate is reported without a limit, as in the note | Linux; Windows with `defer_paced` off |
| G2c | Reduction correct *(added)* | Every block of every verified picture: GL reduction within **2 code values** of the CPU reduction of the same picture. The note's gates time the pass but do not say it returns the right numbers, and a fast pass that returns garbage proves nothing | Linux |
| G3 | Maximum scan speed | A maximum speed exists, among 4x, 8x, 16x and 32x, at which achieved speed is at least 0.9x requested, with **0 unflagged losses**, at both 1080p and 4K. Gate 3 passes if that maximum is **at least 8x at both sizes**. The note does not set a minimum; 8x is the speed its G2 numbers are stated at *(added)*. Also reported: whether `video-sync=desync` is needed, defined as: the default sync fails the "run" or zero-unflagged test at a speed where `desync` passes both | Linux; Windows `unknown` |
| G4a | Control latency | Control task latency p99 **under 20 ms** during a scan, and **0 starved tasks** over at least 60 s of scanning per size (section 3.2 targets) | Linux; Windows `unknown` |
| G4b | Cancel | Cancel to both cores paused **under 250 ms** (p99 over the cancel trials below; the worst is reported) | Linux; Windows `unknown` |
| G5 | Restoration | **100 of 100** cycles of each of scan then cancel, scan to EOF, and scan then forced error restore both cores exactly (300 cycles; any single failure is a fail) | Linux; Windows `unknown` |

Notes on how the criteria are applied:

- A cell passes G2a only if its pooled p99 is inside the bound. The cell with the worst
  result at each size is the one recorded, and every cell is listed, so a passing cell cannot
  hide a failing one at the same size.
- If *full* fails G2a, *sparse* is evaluated against the same bound. A sparse result is a
  pass of the product path only if the doc says so in the verdict, since sparse sampling
  changes what the signal measures.
- Render-owner **stalls** (the longest single owner iteration, and the count over 10 ms) are
  reported for scan and for plain playback of the same file. They have no separate limit:
  the section 3.2 responsiveness targets (G4a) are the limit that matters.
- Gate verdicts are per platform. Windows rows stay `unknown` after this spike's Linux run.
  The Windows run needs the same cells with `defer_paced` disabled (it is part of the scan
  contract) and, as an additional case, with it left on, to show what the hold costs.
- A fail on any of G1a, G1b, G2a, G2b, G3, G4a, G4b or G5 sends the feature to passive
  measurement only (decision 1). G2c failing means the reduction pass is wrong, and sends the
  spike back to fix the pass rather than to a verdict on the path.

## Results

Platform for every number below: Linux, native Wayland, NVIDIA GeForce RTX 3090 Ti (driver
620.70.06) with other programs holding about 8 GB of its memory, Intel Core i9-13900KS, libmpv
from mpv 0.41.0, FFmpeg n9.0.2, Go 1.27.4. Hidden windows (nothing is presented during a scan).
Software decode (`hwdec=no`). Evidence level: **runtime-linux**. System load was not controlled
beyond not running anything else of ours at the same time. Fixtures are the synthetic 24 fps
H.264 shot-list files described above, 10 minutes each, 14,400 pictures: low-entropy pictures
decode much faster than a real release would, so scan speeds here are an upper bound.

### Revision after review

This document was revised after a cross-family review of the first version (PR comment 1710).
What changed: (1) the loss accounting now reconciles the source interval against rendered
pictures plus drops for the timed windows, and the timed cells, probe and verify windows were
rerun with it; (2) the flag-and-abort idea is an unvalidated candidate, not a workable rule,
and the review's finding that `framedrop=no` does not stop all VO drops is recorded; (3) the
prototype's error paths are terminal or classified, and the cancel timer is bound to its
window; (4) G4a states the 4K 16x failure; (5) the wording on the hierarchical reduction and
the restore order is limited to the tested implementation and harness. Every rerun number
below replaces the first version's; the first version's `cycles`, `drops` and `paced` rows are
kept (marked) because the changes do not alter their basis (see the end of this section).

### Verdicts

Reduction variant: **two-pass full** unless a row says otherwise (see
[the reduction variants](#reduction-variants-and-why-there-are-two-full-ones)). The Windows
column is a summary of [Windows (PRISMA)](#windows-prisma), one run each on two GPUs, on the
earlier head (before the reconciliation and error-path fixes); where it says `unknown` nothing
was measured or the check was not part of that run.

| Gate | Linux verdict | Numbers (details below) | Windows |
| --- | --- | --- | --- |
| G1a PTS resolvable | **pass** | 0 unflagged by the owner's counters in every window, and source coverage reconciled for 248 window-sides (all residuals 0; see [loss accounting](#loss-accounting-what-zero-unflagged-means)). ID-level check at 8x, both sizes, both cores: 0 gaps, 0 duplicates, 0 PTS mismatches (1080p also at 16x and 32x, 4K also at 16x and 32x requested, which ran at 10x) | GTX 1080p pass (inferred from a silent verify); others unknown |
| G1b Late VO-drop notice | **fail** | In the forced-drop run, 3,445 of 3,448 resolved PTS at 1080p 16x change when re-resolved with the final drop count; 1,021 were already wrong when resolved. Under the note's own policy 8 of 3,505 were mislabelled. A 20 ms delay left no mislabel among the 2 (1080p) and 4 (4K) samples that stayed resolved: that is an unvalidated candidate, not a result | unknown |
| G2a Added owner time | **pass** | Pooled p99 per measured picture at most 0.103 ms for the two-pass variant (0.12 ms for the single-pass one at 4K) in any cell, probe or cycle set, at both sizes (limits 1 ms and 3 ms); p50 0.02 to 0.05 ms. Caveat: every cell has one outlier of 1 to 2.4 ms (unattributed; the first pictures of a window are the suspect), and in the 100-window cycle sets the worst single short window has its p99 at 1.0 ms (1080p) and 1.8 ms (4K) because that outlier is a large share of ~100 pictures. The criterion is pooled per cell and holds | **FAIL** GTX 1080p (p99 1.56 ms) and Intel (2.03 ms); pass GTX 4K (1.15 ms of 3) |
| G2b Loss at 8x | **pass** | 1080p: 0.00 % flagged lost in steady state (3 windows of 90 s, and 10 windows of 60 s), 0.12 to 0.42 % in 300 short windows that start with a seek (earlier run). 0 unflagged by the owner's counters and by source-coverage reconciliation in the timed windows (the short windows were not reconciled). 4K: 0.31 / 0.32 % flagged in the 8x cell and 0.00 % in the 60 s windows, same 0 unflagged | pass GTX 1080p and 4K (0 %); **FAIL** Intel (61.6 % lost) |
| G2c Reduction correct | **pass** | Largest difference from the CPU reference: 1 code value (limit 2), over 2,710 compared pictures at 1080p and 2,673 at 4K | unknown |
| G3 Maximum scan speed | **pass** | 1080p: 32x (31.98x achieved; 0.34 / 0.40 % flagged lost). 4K: 8x by the 0.9x rule; 16x and 32x requested both ran at 11.2x because two software 4K decoders top out there. `video-sync=desync` is not needed: same speeds and loss with and without it | pass GTX 1080p; **FAIL** GTX 4K (5.5x at 8x) and Intel (6.35x) |
| G4a Control latency | **pass at 8x; fails at 4K and 16x** | 75 s of scanning per size at 8x: p99 1.34 ms at 1080p, 9.9 ms at 4K, 0 starved of about 7,000 calls each. **At 4K and 16x the p99 is 33 ms against the 20 ms criterion: that is a fail** (the same 33 ms without any reduction, so the cause is playback, not readback). The criterion has no speed qualifier; an 8x-only contract would be an owner decision, not a pass of the criterion as written | pass, thin, GTX 1080p; **FAIL** GTX 4K (p99 74 ms) and Intel (62 ms) |
| G4b Cancel | **pass** | Cancel to `pause=yes` read back: p99 11.9 ms at 1080p, 27.8 ms at 4K (max 12.6 and 37.3). Up to 4 more pictures arrive after the acknowledgement | pass on all three |
| G5 Restoration | **pass, with a changed restore order** | 300 of 300 at each size (100 each of cancel, EOF, forced error). The design note's order restores 1 of 20 | pass on all three (300/300) |

**Reading.** By the rule fixed with the criteria, a fail on any gate sends the feature to
passive measurement only (decision 1), and **G1b fails**. Windows adds more failures (below).
On Linux, G4a also fails at 4K and 16x, and
passes only at 8x. The other gates pass on Linux at the tested speeds with the two-pass
reduction. G1b fails when mpv drops pictures; no drop was observed in any unforced run
(`framedrop=no`), but that is observation, not a guarantee: mpv's `vo_libmpv` discards an
outstanding frame after a 200 ms timeout in `flip_page` without consulting `framedrop`
(review finding; [source](https://github.com/mpv-player/mpv/blob/v0.41.0/video/out/vo_libmpv.c#L504-L552)),
so a VO drop can happen in the scan configuration, and nothing here shows how often. No
replacement for the G1b criterion is validated (see the G1b section for what one would need).

### How it was run

All runs: the test `TestScanSpike` in `internal/render`, built with `-tags 'mpvgl scanspike'`.
Two cores play the same fixture, each from its own position, so the render owner serves both.
Per size, one full run of the phases: `cells` (3 windows of 90 s of media
at each speed and variant), `verify`, `probe` (10 windows of 60 s of media at 8x with a no-op
`call()` every 10 ms), `drops`, `paced`, and `cycles` (100 each of cancel, EOF and forced
error). Re-runs after the main one: `probe` at both sizes and the 1080p `cycles`, with the
two-pass reduction (the first versions of those phases still used the single-pass one); and
`verify` with burned-in IDs only (no full-frame readbacks) at both sizes. After the review,
`cells`, `probe` and IDs-only `verify` were run again at both sizes on the head code, with
source-coverage reconciliation on every window; the tables and numbers for those phases are
from that run. The `paced` rows (marked †), `drops` and `cycles` are from the earlier runs;
the review fixes do not change their basis (the cancel timer was only armed in cancel cycles,
where it fires before the window ends, so no stale timer reached a later window, and no error
path fired in the normal path) and they were not reconciled. A smoke run of `verify` and
`drops` on the head code also reconciled to 0 under about 1,000 forced drops per window. The
first-run binaries were built from the driver one commit before the first head (that head
changed `probe` and `cycles` to the two-pass reduction and added the IDs-only switch and the
restore experiments), and the review fixes are the only later library changes. Counting
debugging runs, about 30 test processes were started in total; the numbers here come only from
the runs listed. Raw logs are not committed (they contain
local paths); the tables are transcribed from them by script.

Each cell is one process-run window set, **not repeated**: the only repeats are the three
windows inside a cell. Run-to-run variation is real: the 1080p two-pass 16x cell lost 0.00 % in
the rerun reported here, 0.57 / 0.62 % in the first full run and 0.00 % in an earlier run that
was stopped before it finished; the 32x cell lost 0.15 / 0.25 % and then 0.34 / 0.40 %.

### What was built

| File | What |
| --- | --- |
| `internal/render/scanspike.c`, `scanspike.h` | The GL side. Every GL entry point is loaded through `glfwGetProcAddress`, so the same file can build on Windows. A reduction pass into a 16x9 RGBA8 target (mean R, G, B per block, luma in alpha), `glReadPixels` into one of K = 4 pixel-pack buffers per side, `glFenceSync`, `glClientWaitSync` with timeout 0 (the first poll of a fence flushes), at most 2 slots drained per tick, no `glFinish`, no blocking map. A timer query around the pass (GPU time, reported only). Error paths are terminal or classified: a GL error is caught before the slot enters the ring (the picture is counted lost and the readback stays failed, every later issue is refused and counted), a failed wait or map stops polling and sets the same terminal error (the control loop aborts the window), and a failed unmap marks that sample invalid so it is counted lost and never delivered |
| `internal/render/scanspike.go` | A copy of the render owner loop with the hooks added (default builds keep the original), the consumer goroutine that resolves PTS with `Cursor.AtSource` from the landing cursor and the packet index, a reduced version of `run`'s startup and control (two cores, exact seek and settle, pause, speed, audio deselection, `unpaced` and `defer_paced`), the scan window entry and the single exit path, and the analysis |
| `internal/render/scanspike_gui_test.go` | The measurement driver and its environment switches (below) |

Default builds are unchanged: the branch adds these files and this document and edits no
existing file. `make check` passes on the head commit. `go build -tags mpvgl ./...` and
`go vet -tags 'mpvgl scanspike' ./internal/render` pass. The Windows cross-build
(`make wipe-windows-cross`) could not run here (no mingw GCC on this machine), and the
`scanspike` tag was never compiled for Windows.

The scan follows design note 3.2 except where a result below says otherwise: both cores run
with `unpaced = 1` and `defer_paced = 0`, audio deselected, `framedrop=no`, composition not
published, a window seeks exactly to its start, verified landing and cursor rebase, generation
bump, `pause=no`, measure until the cursor passes the window end or EOF, then pause. Exit
(normal, cancel, EOF and error all take it): pause both and read `pause` back, drain the ring
and queue (bounded 300 ms), bump the generation and free pending slots, restore the settings
and the saved landing, verify the landing.

### Reduction variants and why there are two full ones

| Variant | What it reads | GPU time per picture (p50, 1080p / 4K) | Outcome |
| --- | --- | --- | --- |
| Single pass (the note's "one small pass"; 144 fragments, one per block, each looping over its whole block) | every pixel | 1.88 ms / 11.9 ms | Passes G2a and, at 1080p, G2b at 8x. **Fails at 4K**: 59.9 % of pictures lost at every speed, and the scan itself slows to 3.4x because the GPU queue backs up into the owner (owner iteration p99 28 ms, `call()` p99 114 ms). At 1080p it loses 49.7 % at 16x, and 13.7 to 20.9 % in short post-seek windows even at 8x (the first 1080p `cycles` run used it) |
| **Two pass** (128x72 sub-tile means in RGBA32F with the pixel count in alpha, then a count-weighted mean per block; 9,216 fragments share the work) | every pixel | 0.09 ms / 0.11 ms | Used for the verdicts above |
| Sparse (4x4 taps per block) | 16 pixels per block | 0.03 ms / 0.01 ms | Passes the same gates; it measures a different signal, so it is reported, not recommended as the default |

The criteria were written for "full" and "sparse". A single-pass *full* fails G3 at 4K, so a
literal reading would end the spike there. The two-pass variant reads every pixel too, meets
the definition of *full*, and was tested against the unchanged criteria. That is a design
change to note section 3.1 (a hierarchical pass was needed for the tested implementation and
hardware), and it is flagged as one.

### Cells, 1080p

Lost % is flagged loss (ring full) as a share of rendered pictures, per side. Added owner ms
is the committed definition: CPU wall time on the render owner around the reduction issue, the
polling and drain, and the handoff send, attributed to the pictures measured in that tick (a
tick that measures none carries its time to the next); it includes cgo call overhead. GPU ms is
a timer query, reported only. Rows marked `none` run the scan with no reduction at all, as the
baseline for owner iteration and `call()` latency. Rows marked † are from the first full run
(`paced`, not rerun). The 4K single-pass 32x row has window timeouts (the scan did not finish
its windows), so its speed is n/a.

| Cell | Pictures rendered (A+B) | Lost % A / B | Achieved speed | Added owner ms/picture p50 / p99 / max | GPU ms p50 / p99 | Issue→drain p99 ms | Owner iteration p99 / max ms | `call()` ms p99 / max (starved) |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| speed=8x none | 12964 | n/a | 7.999x | n/a | n/a | n/a | 1.333 / 3.044 | 1.273 / 1.682 (0) |
| speed=16x none | 12965 | n/a | 15.993x | n/a | n/a | n/a | 1.453 / 5.397 | 1.637 / 15.339 (0) |
| speed=4x single-pass | 12964 | 0.06 / 0.08 | 4.000x | 0.045 / 0.097 / 1.037 | 1.876 / 1.973 | 5.501 | 1.375 / 3.306 | 1.240 / 2.417 (0) |
| speed=8x single-pass | 12964 | 0.00 / 0.00 | 7.999x | 0.031 / 0.075 / 1.173 | 1.883 / 1.974 | 6.078 | 1.389 / 3.551 | 1.332 / 2.391 (0) |
| speed=16x single-pass | 12964 | 49.60 / 49.92 | 15.995x | 0.027 / 0.072 / 1.660 | 1.884 / 1.974 | 20.291 | 1.439 / 3.489 | 1.388 / 3.170 (0) |
| speed=32x single-pass | 12986 | 59.88 / 59.88 | 18.900x | 0.025 / 0.065 / 1.474 | 1.883 / 1.974 | 21.959 | 4.782 / 5.881 | 16.358 / 22.136 (0) |
| speed=4x two-pass | 12964 | 0.00 / 0.00 | 3.999x | 0.047 / 0.103 / 0.988 | 0.128 / 1.702 | 6.967 | 1.385 / 3.230 | 0.907 / 1.645 (0) |
| speed=8x two-pass | 12964 | 0.00 / 0.00 | 7.999x | 0.036 / 0.090 / 0.979 | 0.096 / 0.569 | 3.952 | 1.402 / 3.054 | 1.355 / 1.913 (0) |
| speed=16x two-pass | 12964 | 0.00 / 0.00 | 15.994x | 0.025 / 0.067 / 1.052 | 0.059 / 0.137 | 3.082 | 1.413 / 3.464 | 1.441 / 3.670 (0) |
| speed=32x two-pass | 12968 | 0.34 / 0.40 | 31.983x | 0.022 / 0.062 / 1.103 | 0.041 / 0.092 | 4.018 | 1.516 / 3.151 | 3.714 / 8.883 (0) |
| speed=8x sparse 4x4 | 12964 | 0.00 / 0.00 | 7.999x | 0.033 / 0.076 / 1.660 | 0.025 / 0.058 | 3.369 | 1.395 / 3.599 | 1.319 / 1.646 (0) |
| speed=16x sparse 4x4 | 12964 | 0.00 / 0.00 | 15.996x | 0.022 / 0.056 / 1.064 | 0.019 / 0.051 | 4.040 | 1.416 / 3.333 | 1.412 / 2.834 (0) |
| speed=8x two-pass video-sync=desync | 12964 | 0.00 / 0.00 | 7.998x | 0.036 / 0.083 / 0.923 | 0.084 / 0.596 | 3.953 | 1.405 / 3.169 | 1.396 / 2.252 (0) |
| speed=16x two-pass video-sync=desync | 12964 | 0.05 / 0.06 | 15.996x | 0.025 / 0.067 / 1.138 | 0.060 / 0.101 | 3.773 | 1.404 / 2.991 | 1.388 / 2.841 (0) |
| † speed=8x two-pass paced, defer_paced=1 | 12964 | 0.00 / 0.00 | 7.997x | 0.035 / 0.088 / 0.957 | 0.096 / 0.595 | 3.772 | 1.417 / 3.478 | 1.361 / 2.318 (0) |
| † speed=16x two-pass paced, defer_paced=1 | 12965 | 0.62 / 0.69 | 15.995x | 0.025 / 0.073 / 1.080 | 0.056 / 0.146 | 7.760 | 1.490 / 5.329 | 1.661 / 14.332 (0) |

### Cells, 4K

| Cell | Pictures rendered (A+B) | Lost % A / B | Achieved speed | Added owner ms/picture p50 / p99 / max | GPU ms p50 / p99 | Issue→drain p99 ms | Owner iteration p99 / max ms | `call()` ms p99 / max (starved) |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| speed=8x none | 12964 | n/a | 7.997x | n/a | n/a | n/a | 5.053 / 8.226 | 8.391 / 21.933 (0) |
| speed=16x none | 12994 | n/a | 11.251x | n/a | n/a | n/a | 4.915 / 8.985 | 32.868 / 42.694 (0) |
| speed=4x single-pass | 13003 | 59.84 / 59.86 | 3.337x | 0.043 / 0.116 / 2.087 | 12.101 / 13.141 | 124.256 | 27.646 / 30.809 | 118.351 / 203.138 (0) |
| speed=8x single-pass | 12997 | 59.90 / 59.91 | 3.369x | 0.036 / 0.120 / 1.706 | 11.941 / 12.969 | 123.552 | 28.071 / 30.221 | 115.773 / 154.038 (0) |
| speed=16x single-pass | 12992 | 59.91 / 59.92 | 3.374x | 0.039 / 0.091 / 1.515 | 11.942 / 12.902 | 123.183 | 27.876 / 29.747 | 115.760 / 216.837 (0) |
| speed=32x single-pass | 10403 | 59.91 / 59.90 | n/a | 0.037 / 0.105 / 1.602 | 11.938 / 12.900 | 123.339 | 27.960 / 29.515 | 113.114 / 231.666 (0) |
| speed=4x two-pass | 12964 | 0.00 / 0.00 | 3.999x | 0.047 / 0.099 / 1.176 | 0.171 / 0.545 | 3.202 | 4.734 / 8.093 | 3.628 / 5.577 (0) |
| speed=8x two-pass | 12964 | 0.31 / 0.32 | 7.997x | 0.031 / 0.085 / 1.490 | 0.106 / 0.158 | 6.753 | 5.323 / 11.318 | 10.845 / 29.700 (0) |
| speed=16x two-pass | 13006 | 0.00 / 0.00 | 11.190x | 0.029 / 0.065 / 1.304 | 0.106 / 0.110 | 5.167 | 5.180 / 7.688 | 32.943 / 41.641 (0) |
| speed=32x two-pass | 12993 | 0.00 / 0.00 | 11.146x | 0.028 / 0.070 / 1.350 | 0.106 / 0.110 | 5.297 | 5.214 / 10.861 | 37.095 / 56.054 (0) |
| speed=8x sparse 4x4 | 12965 | 0.00 / 0.00 | 7.997x | 0.025 / 0.064 / 1.341 | 0.013 / 0.013 | 5.751 | 5.072 / 8.599 | 9.026 / 32.239 (0) |
| speed=16x sparse 4x4 | 12985 | 0.00 / 0.00 | 11.121x | 0.023 / 0.070 / 1.242 | 0.013 / 0.014 | 5.291 | 5.259 / 7.968 | 31.313 / 41.225 (0) |
| speed=8x two-pass video-sync=desync | 12966 | 0.00 / 0.00 | 7.997x | 0.030 / 0.078 / 1.626 | 0.106 / 0.110 | 5.845 | 5.274 / 8.343 | 9.261 / 29.409 (0) |
| speed=16x two-pass video-sync=desync | 12986 | 0.00 / 0.00 | 11.188x | 0.029 / 0.086 / 1.241 | 0.106 / 0.110 | 5.369 | 5.359 / 7.620 | 30.377 / 66.284 (0) |
| † speed=8x two-pass paced, defer_paced=1 | 12965 | 0.00 / 0.00 | 7.997x | 0.030 / 0.081 / 1.265 | 0.105 / 0.109 | 5.868 | 5.166 / 8.001 | 9.900 / 34.785 (0) |
| † speed=16x two-pass paced, defer_paced=1 | 13002 | 0.00 / 0.00 | 11.222x | 0.029 / 0.088 / 1.258 | 0.105 / 0.110 | 5.228 | 5.190 / 10.661 | 33.571 / 45.102 (0) |

Reading the cells:

- The added owner time is about 0.03 ms median and under 0.11 ms at p99 in every cell, at both
  sizes, for all three variants. It does not move with the variant or with the speed, and is
  about a tenth of the 1 ms limit. The max column shows one outlier of 1 to 2.4 ms per cell
  (the same size in every variant, so not the reduction's cost; not attributed further). The expensive part of the readback is on the GPU, not the
  owner.
- What differs is the GPU time. When it exceeds the picture period, issued passes queue, the
  ring fills (pictures flagged lost) and, at 4K, the back-pressure reaches `mpv_render_context_render`
  and the scan itself slows. The owner never waited on a fence, and every picture it rendered
  is accounted for in the counters (see the next section).
- 4K ceiling: two software 4K decoders sustain about 11.2x in total. The `none` row shows the
  same ceiling and the same control latency (p99 30 ms at 16x), so it belongs to playback.
- On Linux, the paced rows (`unpaced = 0`, `defer_paced = 1`) are as good as the unpaced ones
  at 8x. `defer_paced` is only read by the Windows hold, so the Linux rows say nothing about it.
  Only the Windows run can answer what the hold costs.

### Loss accounting: what "0 unflagged" means

The committed definition has two halves: a rendered picture that is neither delivered nor
flagged lost, and a source picture that was never rendered with no drop counted. The first
version of this document only measured the first half (rendered minus delivered minus flagged),
which cannot see a picture mpv skipped before rendering. The review was right to say so.

Both halves are now measured for every timed window. **Half 1** is the owner's counters:
rendered = resolved + unresolved + ring-full + queue-full + generation-discarded + readback
errors (exactly 0 residual in every window). **Half 2** is source coverage: the pictures of the
packet index after the landing up to the picture mpv itself reports as current when the window
is over (its `time-pos`, read after the ring and queue have drained, not the render serial)
must equal pictures rendered plus the growth of mpv's drop counter. Over the rerun's cells,
probe and verify windows that is 124 window-sides at 1080p and 124 at 4K (two cores, 62 windows
each), and every residual is 0 (not off by one at either boundary). The smoke run with forced
drops reconciles to 0 as well, with about 1,000 drops per window, so the check does see drops
and a silent skip would show as a nonzero residual.

What this does and does not establish. It establishes, for those windows, that no source
picture went missing without either being rendered or being counted as dropped by mpv, and
that nothing rendered went missing from the pipeline unflagged. It does not make the unforced
runs drop-free: a VO drop in the scan configuration would be counted in the drop counter and
reconcile to 0 too, and the review notes that `framedrop=no` does not prevent all of them. The
`paced`, `drops` and `cycles` windows of the first run were not reconciled. The burned-in ID
check remains separate corroboration in its own windows.

### Verification (G1a, G2c)

Separate runs, because they add synchronous readbacks (one row of the code band per picture for
the burned-in ID, and a full-frame readback every 8th picture for the CPU reference), which
slows the scan (for example 4K ran at 4.9x when asked for 8x). The IDs-only re-run keeps the
speed.

- **Burned-in IDs**, every rendered picture of every verify window, both cores: 0 gaps in the
  ID sequence, 0 repeats, 0 undecodable codes, the first picture one after the landing, and
  0 delivered PTS whose frame index differs from the picture's ID. No gap means no silent
  drop. IDs-only runs, achieved speed in brackets: 1080p two-pass at 8x (7.995), 16x (15.99)
  and 32x (31.06); 4K two-pass at 8x (7.99), and at 16x and 32x requested (10.1 and 10.0,
  decode-bound); sparse at 8x on both. With full-frame readbacks too: the same zeros.
- **Reduction against the CPU reference** (mean of the block's pixels, luma of the mean): largest
  difference 1 code value over 1,627 two-pass, 543 single-pass and 540 sparse pictures at
  1080p, and 1,631, 499 and 543 at 4K; none above 2. A further 3,207 pictures in the forced-drop
  runs also stayed within 1.

### Late VO-drop notice (G1b)

The scan configuration (`framedrop=no`) produced no drop in any unforced run: the drop counter
did not move in any cell, verify run, probe or cycle. That is an observation, not a guarantee:
`framedrop=no` does not prevent every VO drop (review finding: mpv 0.41.0 `vo_libmpv.c`
`flip_page` waits at most 200 ms and then discards the outstanding frame and counts it, without
consulting `framedrop`), so the scan configuration can drop under a stalled consumer. To get drops, `framedrop=vo` was forced at 16x
and 32x with burned-in IDs read back. mpv then discarded most pictures (for example 887 of
4,335 at 1080p 16x), and the drop counter matched the gaps in the ID sequence to within 2 per
window, so the counter is a complete account of what was dropped. Labelling is the problem.

The cursor labels serial `s` with `anchor + (s - anchor serial) + drops`, and drops are read
by the control goroutine from a property event. The render owner cannot know the count at the
instant it draws, and the consumer cannot either. Results, 16x, both sides of both windows
(rendered / resolved / mislabelled, where mislabelled means resolved with a PTS whose frame
index differs from the burned-in ID):

| Resolution | 1080p | 4K |
| --- | --- | --- |
| Naive: resolve with the drop count now | 3,448 / 3,448 / **1,021** | 776 / 776 / **650** |
| Same, re-resolved with the final drop count (the criterion) | 3,445 of 3,448 change | 774 of 776 change |
| Design note 3.1 item 8: unresolved (lost) once the count differs from the landing baseline | 3,505 / 19 / **8** | 754 / 14 / **7** |
| Same plus a 5 ms delay before resolving | 3,488 / 10 / **1** | 769 / 19 / **9** |
| Same plus a 20 ms delay | 3,446 / 2 / **0** | 759 / 4 / **0** |
| Same plus a 100 ms delay | 3,537 / 0 / **0** | 723 / 1 / **0** |

At 32x the pattern is the same (1080p naive 1,316 of 1,868 mislabelled; 4K naive 55 of 86;
note-3.1 policy with no delay 19 mislabelled at 1080p, 0 at 4K; 0 with 20 ms at both). The delayed
rows hold each sample on the consumer for that long, one after another, which overflows the
handoff queue at the longer delays (flagged lost, not mislabelled); read the zeros as "no
mislabel", not as a measured latency.

So: the gate as committed fails. A late notice does change what a picture was resolved to, and
under the note's own policy 8 of about 3,500 pictures were mislabelled before the notice
arrived.

**The delayed rows are not a validated mechanism.** The experiment sleeps once per dequeued
sample, so at 20 ms it can resolve at most 50 samples per second per side and every later
sample waits behind the earlier ones. It rejects labels once the counter differs from the
baseline, but it neither stops the scan on a drop nor invalidates labels already emitted. Only
2 samples at 1080p and 4 at 4K stayed resolved in the 20 ms rows, so "0 mislabelled" is a statement
about that tiny subset in this one experiment: it does not show that 20 ms is a safe delay,
that the labels it keeps are right once drops are frequent, or that the mechanism works.
After the first drop essentially the whole window is flagged lost (about 99 %). G1b stays a
fail.

A real replacement would need all three of: a bounded-age pending policy (a sample is held at
most a fixed time, resolved or flagged by then, without stalling later samples); true abort and
invalidation semantics (a drop notice stops the scan, and marks every label from the point it
could have applied as invalid, including ones already published); and a fresh criterion fixed
before measuring it, since the committed G1b cannot be met by flagging. None of that is
implemented or measured here.

### Control, cancel and restoration (G4, G5)

1080p, final binary and two-pass reduction (the `cycles` phase, 100 cycles per kind; windows
start at a random place, 8x, with the control probe running):

| Kind | Exact restorations | Landing retries | Lost % A / B (flagged) | Unflagged | Pictures after pause ack (max per window) | Control `call()` ms p99 / max (starved) | Cancel→paused ms p50 / p99 / max |
| --- | --- | --- | --- | --- | --- | --- | --- |
| cancel | 100/100 | 0 | 0.12 / 0.19 | 0 | 0 (0) | 1.383 / 3.043 (0) | 5.527 / 11.879 / 12.635 |
| eof | 100/100 | 0 | 0.29 / 0.39 | 0 | 0 (0) | 1.322 / 2.280 (0) | n/a |
| error | 100/100 | 0 | 0.29 / 0.42 | 0 | 0 (0) | 1.363 / 2.275 (0) | n/a |

4K, same:

| Kind | Exact restorations | Landing retries | Lost % A / B (flagged) | Unflagged | Pictures after pause ack (max per window) | Control `call()` ms p99 / max (starved) | Cancel→paused ms p50 / p99 / max |
| --- | --- | --- | --- | --- | --- | --- | --- |
| cancel | 100/100 | 0 | 5.62 / 7.08 | 0 | 10 (4) | 19.549 / 91.785 (0) | 6.825 / 27.821 / 37.291 |
| eof | 100/100 | 2 | 6.23 / 8.47 | 0 | 0 (0) | 12.981 / 52.063 (0) | n/a |
| error | 100/100 | 0 | 6.78 / 8.56 | 0 | 15 (4) | 21.073 / 108.261 (0) | n/a |

The 8x control-responsiveness phase (10 windows of 60 s of media, 75 s of scanning per size,
two-pass, from the rerun): `call()` p50 / p99 / max in ms 0.014 / 1.34 / 2.5 at 1080p (7,067
calls) and 0.033 / 9.9 / 27.6 at 4K (6,814 calls), none starved (over 250 ms), 0.00 % lost on
both sides at both sizes, 8.0x achieved. 4K is the thin case: the short post-seek windows above reach 19.5, 13.0
and 21.1 ms p99 (cancel, EOF, error), one of them over the 20 ms limit, and the 8x steady-state
number is about half the limit. **At 16x the 4K p99 is 33 to 37 ms, which fails the criterion.**
Whether to accept a contract that scans at 8x only is an owner decision; this spike does not
make it.

**The restore order in the note fails in this harness.** Section 3.2 exits by restoring speed, then the audio
selection, then seeking to the saved landing. Done in that order, the landing seek goes to the
wrong picture (the core ends several seconds past its saved landing): 1 of 20 exact. Re-enabling
the audio track makes mpv re-seek on its own, and the explicit seek issued behind it loses. All
of these restored 20 of 20: seek first and re-enable audio after; wait 10, 25, 50, 100 or 200 ms
after re-enabling audio and then seek; or restore everything, seek, verify the landing and
seek again if it is wrong (every one of 20 cycles needed exactly one retry). The runs reported
here use: re-enable audio, wait for a restart event or 1 s (no restart event ever arrived, so
it always waited the full 1 s, which the `audio_settle` figure in the logs shows and which was
longer than needed), restore the rest, seek, verify the landing, redo it up to 3 times. Even
then, the 4K EOF cycles needed 2 retries, so landing verification is required, not optional.
This was measured in the spike's reduced control loop only; the product control path (audio-clock
reset, repair, hold) was not exercised, so whether it fails the same way is open, but the note's
exit should not assume the order is safe.

### Findings that change the design note

1. **A hierarchical reduction was required for the tested implementation and hardware.** The one
   fragment per block pass I wrote is a 1.9 ms GPU job at 1080p and 11.9 ms at 4K on this GPU,
   enough to stall the scan at 4K; a two-pass reduction costs 0.1 ms. Other single-pass
   implementations, or other hardware, were not tested.
2. **The exit order in 3.2 restored the wrong picture in this harness.** Audio had to settle, or
   the landing had to be verified and retried (see above).
3. **PTS labelling by (serial, drops) cannot tolerate VO drops**, and the drop-notice race is
   real (8 mislabels of about 3,500 under the note's own policy). `framedrop=no` does not rule
   drops out (mpv's `flip_page` 200 ms timeout), so the scan needs a drop policy that is not
   demonstrated here: a bounded-age pending policy and a real abort and invalidation, with a new
   criterion (see the G1b section). The 20 ms experiment is a candidate to test, not a rule.
4. **Unpaced versus paced made no difference on Linux** at 8x, with `video-timing-offset=0`.
   The reason for `unpaced = 1` is the Windows hold, which was not measured.
5. **Scan rate is the clock, not the decoder, up to the 4K ceiling.** 1080p reached 32x with
   0.15 to 0.40 % flagged loss. This is for low-entropy synthetic H.264; a real HEVC release may
   decode far slower, and the note's 80 pictures per second at 4K HEVC is untested.
6. Short windows that start with a seek lose more than steady state at 4K (5.6 to 8.6 % flagged
   against 0.00 to 0.31 %). Both sizes flag all of it by the owner's counters; these windows were
   not reconciled against source coverage.

### Not validated

- **Windows beyond one pass each.** One run per GPU, 8x (and 16x on one cell), on the earlier
  head, not reconciled, with coarse timer granularity (see the Windows section). G1b, G2c and
  the 4K and Intel verify were not measured there; `pauseQuiesce` and the product control path
  were not exercised.
- **Real material.** HEVC, high bitrate, HDR, interlaced and variable frame rate files; real
  decoder errors (the "forced error" is an error injected into the scan loop at a random point,
  which exercises the exit path and nothing about decoding).
- **The product control owner.** The harness is a reduced version of `run`'s control: no repair,
  hold, aligning or alignment-mode restoration; the stamp is published once per window through
  `call()` rather than after each landing; no `quiesce`. The "pictures after the pause
  acknowledgement" count (up to 4) is what a Windows quiesce would have to absorb.
- Signal quality: only the reduction against a CPU reference. Whether the signature recovers cuts
  from real pictures (T6 in the note) was not tested.
- Long soak, hot GPU, other programs competing for the GPU, visible (presenting) windows,
  fullscreen, resize during a scan.
- Repeatability: one run per cell (see above).
- Source-coverage reconciliation covers the rerun's cells, probe and verify windows only, not
  the `paced`, `drops` or `cycles` windows, and a drop-free scan configuration is not shown.

### Windows (PRISMA)

One pass per configuration on the owner's Windows laptop, run by the orchestrator at the
**earlier head `ee4a31da`**: before the source-coverage reconciliation and the error-path and
cancel-timer fixes, so "unflagged" here is the old, unreconciled counter (rendered minus
delivered minus flagged). Two-pass reduction, 8x, `defer_paced` off unless stated, software
decode, the same 24 fps H.264 fixtures, the optimus build on the NVIDIA GPU. Evidence level:
**runtime-windows**. Logs stayed on the laptop (`scanspike-win-gtx-1080`, `-gtx-4k`,
`-intel-1080`); the numbers below are as reported from them and I have not seen the raw files.

Hardware: **GTX 1070 Max-Q** (GTX) and **Intel UHD 630** (Intel).

**Timer caveat.** Windows timing is coarse here: values step by about 0.26 to 0.5 ms and the
no-op `call()` p50 reads 0.000, so every millisecond figure carries 1 to 3 steps of
uncertainty. The GTX 1080p p99 of 1.56 ms is still above the 1 ms limit as measured, but a
verdict near the limit is not precise.

| Measure | GTX 1080p | GTX 4K | Intel 1080p |
| --- | --- | --- | --- |
| Added owner ms p50 / p99 / max | 0.277 / 1.559 / 3.18 (8x cells 1.07 to 1.56; 16x cells 0.88 to 1.01) | 0.286 / 1.153 / 6.17 | 0.549 / 2.026 / 3.01 |
| Flagged loss A / B | 0 / 0 % | 0 / 0 % | **61.6 / 61.6 %** (GPU p99 about 14 ms per picture, ring of 4 full) |
| Unflagged loss (old counter) | 0 | 0 | 0 |
| Achieved speed at 8x (no-reduction baseline) | 8.001 (8.00) | 5.50 (5.45: software-decode ceiling) | 6.35 (7.04) |
| Achieved at 16x | 14.41 (default sync); 15.99 paced | not reported | not reported |
| Probe `call()` p99 / max / starved | 7.76 / 33.3 ms / 0 (cells and cycles about 19 to 28 ms; no-reduction 20.6) | 73.6 / 197 ms / 0 (no-reduction 78) | 62.0 / 101 ms / 0 (no-reduction 61) |
| Cancel to paused p50 / p99 / max (ms) | 7.0 / 23.2 / 35.8 | 34.6 / 86.7 / 90.3 | 30.2 / 89.9 / 137.2 |
| Restorations | 300/300 | 300/300 | 300/300 (1 landing retry, EOF) |

- **`defer_paced` on against off** (`paced` against `cells`): no measurable cost. GTX 1080p 8x
  p99 added owner time 1.073 ms paced against 1.559 ms default, and at 16x the paced scan
  reached 15.99x against 14.41x with the default. What the hold does to pictures in flight
  (`pauseQuiesce`) was not measured.
- **Control latency is mostly the platform.** At 4K and on Intel the no-reduction baseline has
  about the same `call()` p99 (78 and 61 ms) as the scan with reduction (73.6 and 62.0 ms), so
  the G4a failures are playback load on these machines, not the readback. At GTX 1080p the
  baseline is 20.6 ms and the scan 19 to 28 ms in cells and cycles (7.76 ms in the probe
  phase): a thin pass, over the 20 ms line in some phases.
- **Intel loses most pictures** because the reduction is a 14 ms GPU job per picture there and
  the ring of 4 fills; it also falls short of 8x (6.35x, baseline 7.04x). That is flagged loss,
  not unflagged.
- **GTX 4K at 5.5x** is a software-decode ceiling (the baseline without reduction is 5.45x), so
  it fails G3 for lack of speed, not because of the readback.

Verdicts per GPU (Windows; the committed criteria, unchanged):

| Gate | GTX 1080p | GTX 4K | Intel 1080p |
| --- | --- | --- | --- |
| G1a PTS resolvable | pass (inferred: the verify run printed nothing, which means no gaps, repeats or mismatches) | unknown | unknown |
| G1b Late VO-drop notice | unknown | unknown | unknown |
| G2a Added owner time | **fail** (p99 1.56 ms against 1 ms) | pass (1.15 ms against 3 ms) | **fail** (2.03 ms against 1 ms) |
| G2b Loss at 8x | pass | pass | **fail** (61.6 % lost, limit 1 %) |
| G2c Reduction correct | unknown | unknown | unknown |
| G3 Maximum scan speed | pass | **fail** (5.5x at 8x, below 0.9 x 8) | **fail** (6.35x) |
| G4a Control latency | pass, thin | **fail** (p99 74 ms, platform load) | **fail** (p99 62 ms, platform load) |
| G4b Cancel | pass | pass | pass |
| G5 Restoration | pass | pass | pass |

What this changes. G2a fails on Windows on both 1080p GPUs, which is a gate on its own, and
G2b, G3 and G4a fail on at least one. On Linux G1b already fails. The overall outcome is
unchanged and stronger: **passive measurement only**. The single-pass-versus-two-pass finding
also becomes hardware-dependent: on Intel UHD 630 even the two-pass reduction does not fit the
picture period at 8x, so a reduction that works on a discrete GPU may not on integrated
graphics.

Limits of the Windows data. Earlier head, so not reconciled against source coverage and
without the error-path fixes (which do not touch the normal path); one pass per configuration;
coarse timer; G1b and G2c not run; the `paced` comparison is one GPU at 8x and 16x; the
Intel run was 1080p only. Nothing here has been rerun on the head.

### Windows: how it was run

At the earlier head, in an MSYS2 UCRT64 shell, with the owner's OK to open (hidden) windows:

```sh
go test -tags 'mpvgl scanspike' -c -o scanspike.test.exe ./internal/render
export FRANKENMUX_SCANSPIKE_DIR=<a scratch directory outside the repo>
for size in 1080 4k; do
  FRANKENMUX_SCANSPIKE=cells,paced,verify,probe,cycles FRANKENMUX_SCANSPIKE_SIZE=$size \
    FRANKENMUX_SCANSPIKE_SPEEDS=8,16 FRANKENMUX_SCANSPIKE_VERIFY_EVERY=0 \
    ./scanspike.test.exe -test.run TestScanSpike -test.v -test.count=1 -test.timeout 150m | tee scanspike-win-$size.log
done
```

`VERIFY_EVERY=0` keeps the scan at speed during `verify` (burned-in IDs only). `cells` is the
scan contract (`defer_paced = 0`), `paced` keeps the hold on (`unpaced = 0`, `defer_paced = 1`).
A rerun on the head would add the source-coverage reconciliation; the `scanspike` tag then
compiles with the terminal error paths (not compiled on Windows by me).

### Reproduce on Linux

```sh
FRANKENMUX_SCANSPIKE=cells,verify,probe,drops,paced,cycles FRANKENMUX_SCANSPIKE_SIZE=1080 \
  FRANKENMUX_SCANSPIKE_DIR=<scratch> go test -tags 'mpvgl scanspike' ./internal/render \
  -run TestScanSpike -v -count=1 -timeout 150m     # SIZE=4k for 4K
```

Other switches: `FRANKENMUX_SCANSPIKE_SECONDS` (fixture length, default 600),
`..._SPEEDS=4,8,16,32`, `..._CYCLES=100`, `..._KINDS=cancel,eof,error`,
`..._VERIFY_EVERY=8` (0: burned-in IDs only), `..._RESTORE=a|b|c|r|w10|w25|w50|w100|w200`
(the restore-order experiments; unset is the protocol reported above), `..._DEBUG=1`.
