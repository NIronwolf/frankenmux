# Issue 6 Windows runtime evidence

Revalidated 2026-11-09 on Windows 11 at `ebc53c9`, sequentially using only
synthetic 70 s / 24 fps fixtures. Evidence: **runtime-windows**, not
owner-verified color or scanout. This replaces the f9dc681-era measurements.

Intel UHD 630 driver 25.20.100.6444; GTX 1070 Max-Q driver 32.0.15.8228.
UCRT64 GCC 16.2, GLFW 3.5.1, mpv 0.42 / API 2.6, FFmpeg 9.0.2, Go 1.27.3.
Default (`mpvgl`) and `mpvgl optimus` builds and both `--diag` calls passed.
Diagnostic libmpv path still names the executable/import thunk, not the DLL.
Renderers: `Intel(R) UHD Graphics 630` and
`NVIDIA GeForce GTX 1070 with Max-Q Design/PCIe/SSE2` respectively.
No GPU preferences changed. Both cores used software decode, muted audio
clocks, video-sync=audio, interpolation=no and framedrop=no.

## Sequential measurements

Each row ran 60 s with `--measure --profile`. PQ is real converted PQ / HEVC
10-bit with HDR10 metadata. Resize and fullscreen windows were visible; other
measurement windows were hidden. No builds, fixture encoding, tests or other
validation playback overlapped playback. Desktop load was uncontrolled.

| GPU/source | Different IDs/samples | Repair transactions | Invalid IDs | Drops A/B | CPU s | Peak working set KiB | Compositor GPU ms |
| --- | --- | --- | --- | --- | --- | --- | --- |
| GTX 1080p | 0/1441 | 0 | 0 | 0/0 | 48.609 | 386472 | 737.748 |
| GTX 4K PQ | 0/1441 | 0 | 0 | 0/0 | 164.609 | 1558932 | 501.608 |
| GTX visual_sync resize | 0/1383 | 0 | 0 | 0/0 | 30.688 | 376564 | 799.546 |
| GTX visual_sync fullscreen | 0/1392 | 0 | 0 | 0/0 | 22.344 | 487596 | 710.612 |
| Intel 1080p | 0/1440 | 0 | 0 | 0/0 | 61.281 | 458036 | 666.064 |

All four seek samples, three step samples and final pause matched on every run.
No invalid IDs, positive interval gaps, unresolved episodes or headroom warnings.
All final IDs were 1539/1539. Cached clock max offsets were 42 ms on GTX and
83 ms on Intel despite matching pixel IDs. Resize performed 29 changes through
960x540, 1280x720 and 1600x900. Fullscreen performed 19 transitions, reaching
3840x2160; transition calls took approximately 82-125 ms.
Playback profiles recorded zero synchronous property reads, 219-220 titles and
1440-1441 presents (including resize/fullscreen callbacks).

CPU versus the previous Windows evidence fell for 1080p, resize and Intel.
4K CPU rose from 155.781 to 164.609 s (5.7%); peak memory fell from 1665876 to
1558932 KiB. The correctness regression did not recur (previously one transient
4K mismatch). These single uncontrolled runs do not isolate the 4K CPU increase;
no validated performance fix is claimed.

## Injected-offset repair: target still missed

Three separate 12 s GTX 1080p runs injected a 250 ms follower offset after 3 s.
Each completed exactly one mismatch episode with one paired repair transaction:
**two repair seeks total, one per core**, excluding the injected fault seek.
The printed repair counter counts transactions, not individual seeks.

| Trial | Different IDs/samples | Episode ms | Repair seeks | CPU s | Peak working set KiB |
| --- | --- | --- | --- | --- | --- |
| 1 | 81/362 | 404 | 2 | 11.938 | 374332 |
| 2 | 122/399 | 534 | 2 | 14.891 | 380360 |
| 3 | 110/392 | 444 | 2 | 12.797 | 372340 |

Episode median/p95/max: **444/534/534 ms** (nearest-rank p95).
All final pauses matched; invalid IDs, raw drops, unresolved episodes and
headroom warnings were zero. Maximum clock offsets were 375/375/417 ms;
maximum interval gaps were 334/334/375 ms. No later oscillation occurred.
Recovery is substantially better than the previous 11-seek oscillation, and
meets the two-seek cap, but **fails the <250 ms duration target**.
Episode times span first differing embedded-ID sample to next matching sample,
not physical scanout; repeated hold samples inflate mismatch counts.

Diagnosis: baseline logs show roughly 190-210 ms before hold while the injected
seek is busy, followed by roughly 210-320 ms between paired seek and settlement.
Windows-only exploratory trials did not establish a fix: smaller audio buffer
424 ms, two decoder threads 678 ms, hardware-copy decode 1235 ms (hold deadline
expired), superseding the busy stale seek 261 ms. All were reverted; no source
policy change is included. Decode/driver contributions remain unisolated.

## Checks, artifacts and limits

MSYS2 UCRT64 `make check`, native tagged render/sync tests and tagged vet passed.
Linux CLI and wipe-stub cross-builds passed: compiled evidence only, no Linux
runtime exercised here. No dependencies added. Rebuilt owner executables retain
scratch names `wipe-nvidia.exe` and `wipe-intel.exe`. Full logs, trial binaries
and generated fixtures stay in owner-only scratch storage, outside Git.

Readback/GPU queries perturb timing. GPU times cover composition only; CPU and
working set include native allocations and final pause settling. GPU allocations,
physical scanout and color are unmeasured. Owner HDR/color/aspect/wipe validation,
paused fullscreen profiling, manual modal drag/minimise/restore/focus loss,
Intel 4K, differing rates/cuts, VFR and long drift remain unverified. Programmatic
fullscreen transitions passed; this does not establish the cause of the owner's
historical fullscreen stall. Repair latency and the observed 4K CPU increase
remain open; no universal recovery or performance guarantee is claimed.

## Mixed frame rates (6f271c3)

2026-11-09, Windows 11, GTX 1070 Max-Q, synthetic fixtures, sequential runs.
The `mpvgl optimus` build and `--diag` passed; the selected GL renderer was
NVIDIA GeForce GTX 1070 with Max-Q Design. Mixed pairs used five seconds of
measure-mode playback, including retained EOF; regression runs used 60 seconds.
Content-time mismatch counts compare the reference time against the follower's
frame interval. Missing coverage is counted separately.

| A / B or regression | Playback mismatches / samples | No matching frame samples | Repairs | Resizes |
| --- | ---: | ---: | ---: | ---: |
| 23.976 / 24 | 0 / 192 | 0 | 0 | 0 |
| 24 / 25 | 26 / 209 | 0 | 1 | 0 |
| offset12 / 24 (`--offset-a=.5 --identity-a=12`) | 0 / 242 | 0 | 0 | 0 |
| 24 / shorter 24 (3 s / 1.5 s) | 0 / 197 | 161 | 0 | 0 |
| 1080p, 60 s | 0 / 1440 | 0 | 0 | 0 |
| visual_sync, visible resize, 60 s | 0 / 1383 | 0 | 0 | 29 |

Completed runs reached their requested timer and exited normally, with zero
invalid IDs, raw drops, or headroom warnings. Four seek, three step, six EOF
control and final-pause samples had zero mismatches where coverage existed. For
the shorter follower, missing coverage was 2/4 seeks, 3/3 steps, 6/6 EOF
controls and 1/1 final pause. Reference EOF was held and aligned in the short
pairs. The 24/25 run had a 37 ms maximum positive interval gap and its last
mismatch at 2.926 s; the longest episode was 1.865 s, including EOF alignment.
The first 24/25 attempt was stopped manually before final pause after its
playback report; the repeated run above completed normally. These checks do not
establish perfect mixed-rate synchronization, physical scanout, or owner color
verification. The resize test was programmatic, not a modal drag.

## Owner-thread stall at 533587f, fixed (2026-11-10)

Windows 11, GTX 1070 Max-Q (`mpvgl optimus`) and Intel UHD 630 (default),
same toolchain, synthetic fixtures, one run at a time. Evidence: **runtime-windows**.

**Cause.** At 7ea33a0/54e8309 every Windows run stalled (`composed_pair_stalled`,
about 30 presents per 60 s). This was real playback, not only the harness: an
ordinary visible 20 s session presented 6 times while each core rendered about
484 frames (the owner also saw the picture freeze). Bisect: d45bbde, efe83fd and
9122ddb were good; cba2779..2306cfa fail earlier (startup landing). 3bbbae8 with
that check bypassed presented 741/30 s. **First bad: 533587f** (separate render
owner). Context ownership was correct. The single owner sat in mpv's
`BLOCK_FOR_TARGET_TIME` wait (up to `video-timing-offset` per panel, about 85% of
wall time), so control/snapshot/present tasks waited behind draws. `present`
then rejected nearly every pair because a serial had advanced between tasks.
The late frames also leaked into controls: a picture queued before pause landed
after `settle`, which broke the hotkey, resume and final-pause checks.

**Fix (Windows only; Linux code paths unchanged).**
- During steady playback, a panel update stays pending until its target time is
  within 1 ms. libmpv 2.6 reports `target_time` on the `mpv_get_time_ns` clock.
  Pause, control, alignment, hold and repair turn this off, and `settle` waits
  until no deferred frame remains.
- `present` re-snapshots a core whose serial advanced instead of skipping it.
- `pause(true)` from playback waits for 100 ms without new frames (1 s cap).
  It then exact-follows B if the paused pair is covered but mismatched.
- The C harness tests skip their non-Win32 compile on Windows hosts (MinGW
  rejects it; this failure predated the fix).

| Run (GTX unless noted) | Result | Presents | Repairs | Notes |
| --- | --- | ---: | ---: | --- |
| Visible ordinary 20 s, 54e8309 / fixed | stall / pass | 6 / 479 | 2 / 0 | 1080p fixture |
| Visible visual-sync 30 s, shipped exe GTX / Intel | pass / pass | 717 / 718 | 0 / 0 | owner reproduction case |
| 1080p measure 60 s | pass | 1461 | 1 | composed = decoder 1485; 0 mismatches; clock 83 ms; CPU 103 s |
| visual_sync visible resize 60 s | pass | 1517 | 1 | 29 resizes; 0 mismatches |
| GUI sync: identical, uhd, bframes, mixed, missing, cadence, cadence-trim | pass | | | `TestComposedSync`, 8 s playback, all control phases |
| GUI sync: retimed, -reverse, -immediate, -repair | pass | | | 23.976/25 identity oracle |
| `TestForwardHold`, `TestObservedRate`, `TestOwnerLifecycle` | pass | | | hold, step, resume and rate |
| CLI mixed 3 s pairs, CLI retimed 24/25 | fail (harness) | | | see below |
| Intel 1080p measure 60 s | pass, degraded | 298 | 12 | 0 mismatches; `cannot_keep_up`; 839 loops |

The single startup repair (about 0.1 s) appears on most runs, also at 3bbbae8.
The CLI pairs from the mixed-rate section are 72-picture/3 s fixtures. Rapid
forward then needs 48 more pictures than exist (expects ID 72), and the short
follower lacks coverage. The CLI has no identity oracle, so retimed content
cannot pass its PTS oracle (680 mismatches with anchors 0/0); the GUI retimed
modes above cover it. Intel measure mode is starved by per-draw readbacks on the
owner; ordinary Intel playback presents at full rate.

MSYS2 `make check`, tagged render/sync tests, tagged vet and CGO-off Linux
cross-builds passed. The native Linux renderer was not rebuilt or run here.
CPU in measure mode rose (1 ms control loop now runs at full rate).
**Owner-verified** at 4f3fc13 on the GTX build, with a real retimed pair
(23.976/25, explicit anchors): smooth playback, color, HDR warning, aspect,
wipe, fullscreen and modal resize. Horizontal tearing is visible because the
swap interval is 0 (no vsync); that predates 533587f. #20 adds `--vsync`
(default `auto`: interval 1 on Windows); its Windows validation is open, see
[vsync.md](vsync.md).
Not verified: physical scanout timing, 4K PQ, `--hwdec=auto`, and the Intel
measure-mode starvation fix.

## Loop stalls while B is held, fixed (#82, 2026-12-24)

Windows 11, GTX 1070 Max-Q (`mpvgl optimus`) and Intel UHD 630 (default), 60 Hz
panel, synthetic 1080p24 H.264 pair, ordinary visible window, keys injected through
the GLFW callback, temporary timers (not committed). One run per cell; background CPU
load was 8-34 % before each run (66 % before the first GTX auto run). Evidence:
**runtime-windows**.

**Paused is not slow.** With both cores paused, the main loop ticks every 8 ms (its
deliberate sleep), and present and service cost about nothing, on both GPUs with
`--vsync auto` and `off`:

| Loop period p50 / p95 ms | Paused | Playing, matched pair | Swap p99 ms (whole run) |
| --- | --- | --- | --- |
| GTX auto | 8.1 / 9.5 | 1.2 / 3.7 | 0.7 |
| GTX off | 8.1 / 9.3 | 1.1 / 3.6 | 0.3 |
| Intel auto | 8.1 / 9.2 | 1.1 / 8.4 | 5.2 |
| Intel off | 8.1 / 9.0 | 1.1 / 8.2 | 1.9 |

**The stall is A playing while B is held** (no matching frame, or A outside a scoped
alignment's Range), and any forward hold (`.` kept down). The hold path above was
switched off for *both* cores in those states, so each picture of the playing core
parked the render owner in mpv's target-time wait (about 40 ms at 24 fps) and every
service, present and control task queued behind it. Linux does not wait there
(`video-timing-offset=0`). Swap interval, readback, sleeps and timer resolution are not
the cause: the median swap stayed under 1 ms while the draw took about 40 ms, `off` stalled
like `auto`, and the interactive app does no readback.

**Fix:** deferral is decided per core (`deferPaced`): a playing core defers outside
controls, a paused core never does. The loop still sleeps 1 ms playing, 8 ms paused.

| `--offset-b 20` (A plays, B has no match) | GTX auto | GTX off | Intel auto | Intel off |
| --- | --- | --- | --- | --- |
| Draw A p50 ms, before / after | 39.7 / 1.0 | 39.3 / 0.7 | 34.1 / 0.6 | 34.8 / 0.6 |
| Loop p95 ms, B held, before / after | - / 2.0 | 170 / 1.9 | - / 2.2 | 170 / 2.1 |
| M while playing, key to present ms | 738 / 280 | 442 / 244 | 858 / 233 | 349 / 258 |
| Forward hold: loop p95 ms | 168 / 10 | 167 / 10 | 131 / 14 | 163 / 14 |
| Forward hold: presents in 1.8 s (about 40 pictures) | 23 / 41 | 23 / 41 | 26 / 40 | 24 / 41 |

"-": the first two runs did not separate this state; their loop over a phase that also
contains paused time had p95 204 ms on both GPUs. What remains of the key latency is the
control itself (settle and the 100 ms pause quiesce). Key latencies are single samples
and depend on when in a picture the key arrives.

Not fixed or not explained: in the hidden-window Range test, B's queued pictures still
block for about 40 ms each around a Range edge (one 250-300 ms loop when B is released).
The GTX build shows one 215-340 ms present right after startup in each of its six
interactive runs; cause not isolated. With Intel `auto`, swaps in the B-held run now wait
for the blank more often (p95 12 ms, max 15 ms), as the known partial wait in
[vsync.md](vsync.md); with `off` p95 is 0.9 ms.

GUI checks after the fix (one process at a time; not the full smoke tier):

| Test | Result |
| --- | --- |
| `TestAnchorsInApp/retimed`, `TestComposedSync` `retimed`, `TestScopedAlignmentInApp/ordinal` (GTX) | pass |
| `TestComposedSync` `mixed` (GTX) | **fails intermittently**: 2 fails (11 and 16 budget violations, no identity mismatch), 1 pass; 1 pass before the fix. In the passing run the old and new deferral decisions were compared on every loop (about 20,900): none differed in effect, so this pair's playback is not changed by the fix |
| `TestForwardHold` (Intel) | **fails on Windows before and after** (`rapid taps coalesced`): the pause quiesce moves the second tap to the backlog, which the test does not read |
| `TestForwardHold`, local edit to pass that point | failed once at `EOF retained hold` (not paused 300 ms after the seek; not reproduced), then passed with a longer wait before and after the fix. 32 alternating trials each in one window: end-of-file to pause median 46 ms old, 41 ms new, max 120 / 142 ms |
