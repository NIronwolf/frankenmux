# Issue 6 ownership and forward hold evidence

2026-11-10, implementation from local 3bbbae8. Generated inputs only; no owner
media, application installation, push, merge, publication or accepted ADR.
Linux native Wayland, NVIDIA RTX 3090 Ti, installed libmpv API 2.5 / mpv
0.41.0-dirty, GLFW 3.5.1. Native Windows remains unverified. Cross-family review,
remote CI, physical keyboard/scanout and owner visual color approval are pending.
See [implemented ownership graph](issue6-threading-plan.md).

## Preserved failures and startup counterexample

The original HEVC10 software failure is retained in the prior hardware evidence.
No passing retry replaces it. Its signature (unchanged A serial 1/ID 0/PTS 0,
FPS becoming 24, mapped 1/24; B serial 2/ID 0/mapped 0) has a deterministic
cursor counterexample: a startup drop notification delivered after the initial
anchor adds one to A's inferred frame ordinal without a new rendered picture.
`TestPausedInitialFollowEventOrder` reproduces that mapping for both FPS event
orders, then checks that the settled paused baseline maps both ID0 pictures to
zero and still advances an actual next serial to 1/24. The old trace did not log
drop counts, so the exact original drop event is inferred, not independently
observed. Diagnostics now include current/anchor drops. Follow drains settlement
and rebases unchanged paused A from its exact actual landing and current counters,
as it already does for B. No arbitrary content-request tolerance was changed.

First new HEVC10 software run failed with a cgo pointer-layout panic: embedding
panel storage alongside Go pointers was rejected. Panels now have separate pure
C-layout allocations. Second failed at rapid forward publication: a redraw-only
revision had advanced while identity/serial remained unchanged. Publication now
validates both serials and uses current redraw revisions in one GL transaction.
The third HEVC10 software run passed all controls/identities. These are fixes to
concrete failures, with separate original logs, not repeated unchanged attempts.

First `make check` failed formatting; the second failed SPDX placement after
`gofmt` moved a build tag. Blank-line/header placement was fixed. Third passed.
All logs remain in ignored `local/issue6-ownership/`. The first lifecycle run
briefly overlapped the first matrix's UHD preparation/run; no timing inference is
made from that overlap. A subsequent expanded test had a duplicate Go variable declaration; that
compile failure affected its color/hold commands and is retained separately from
runtime/color results. The expanded paused-input test then found its identity
hook was entered while the normal measurement warm-up was playing. The hook now
explicitly pauses before that test; the assertion and production path are
unchanged. Both failures remain in the intermediate validation logs. A final
sequential validation is recorded below.

## Input and lifecycle coverage

`TestForwardHold` drives real native callback -> production input/dispatch, for
A/B and separate GPU readbacks OFF/ON runs. It also checks two short taps
before dispatch and a held tap waiting behind an earlier seek. It checks quick taps, captured side,
held playback, a saturated backward-repeat queue, ignored forward repeats,
modifier changes, release, focus loss, in-flight seek release, EOF and quit during
seek. Main serializes the safe async play/pause gate with callback events.
Production pause-property readbacks confirm the stop; logs distinguish callback
release-to-confirmation from control-to-confirmation. EOF cancellation is a
separate metric, never reported as release latency. This is synthetic callback
delivery and client pause acknowledgement, not physical input-to-scanout latency.

`TestOwnerLifecycle` injects failure after each core initialization, each render
context creation, and load submission; exercises an incomplete FBO and a missing
input; then repeats healthy startup with exact ID0 decoded/composed checks.
Native shader compile failure, device loss, Windows modal drag and repeated
long-duration RSS/resource accounting remain review/validation areas.

## Color isolation

The existing strict software/auto SDR byte-equality gate remains failing with
maximum delta 1; thresholds are unchanged. Added software decode followed by an
explicit libavfilter NV12 (8-bit) / P010 (10-bit) conversion. In all three generated
compressed fixtures, the converted-software composite equals the auto-hardware
composite byte-for-byte, while differing from the planar-software baseline.
This isolates a sufficient pixel-format/conversion/render-path difference for
these fixtures; it is not a direct raw decoder-plane comparison, general decoder
parity proof, perceptual approval or calibration. Hardware default remains `no`.
Actual observed requested/backend/pixel-format status is now also visible in the
window title; console details and periodic async refresh remain.

The color probe's active-context lifetime uses only header-safe async/poll APIs;
initialization precedes render creation, and core destruction follows context
free. `dump_options` stays on control with the renderer running independently.
GPU timer availability polling, separate copy/compose queries and readback-mode
separation remain. No rotation optimization is justified by prior .056ms/copy.

## Validation results

Final local results (including the last supplemental native rebuild/check):

| Check | Result |
| --- | --- |
| `make check`, `make wipe`, native render tests and tagged vet | Passed |
| Startup-thread rejection regression | Passed (worker cannot enter `Main`) |
| Seven GUI sync modes | All passed: identical, bframes, mixed, missing, uhd, cadence, cadence-trim |
| Six software/auto decoder controls | All passed; three auto cases observed nvdec/cuda on both cores |
| Lifecycle failures/partial FBO/missing file/repeated startup | Passed; final native repetition passed |
| Expanded callback hold suite | Final passed; separate race-enabled GUI run passed |
| Existing SDR/chroma/sRGB/target-peak color regression | Passed |
| Strict software/auto byte equality | FAILED unchanged; 2232/2400/128 bytes differ, max delta 1 |
| Deliberately unavailable VAAPI-copy device | All three fell back to software with baseline-equal bytes |
| Production `--debug` option dumps, startup and shutdown | Passed; both actual option dumps completed while renderer serviced requests |
| `git diff --check` | Passed |

The seven acceptance playback runs had zero invalid/mismatched composed IDs:
5317/5322/5198/5267/4772/5339/5313 samples respectively in the listed mode order.
The known cadence-trim timestamp interval gap remains 458ms in all 5313 samples;
its independent embedded content identities match. This gap is not reclassified
or hidden. Missing coverage and injected repair remain explicitly reported.

Final normal callback run: five release/focus confirmations with GPU readbacks
OFF, maximum .055ms; separate identity run five confirmations, max .047ms.
Race-enabled repetition: .081ms OFF / .086ms ON maxima. These are small scripted
samples and upper bounds to a synchronous confirming property read after the
callback, not physical delivery, continuous OS-load guarantees, or scanout.
Release safety during an in-flight seek and repeat flood is asserted; physical
release during a driver swap stall/modal drag remains unvalidated.

The intermediate production collection omitted the moved main-dispatch report
because C stdout was not flushed at exit. The explicit flush fix was followed by
a separate final collection; earlier logs were retained. Final sequential native
CLI profiles: generated 1080p24 testsrc2, five seconds per no/auto path, resize and
fullscreen stress, no GPU readbacks and no concurrent GUI tests/encoding.
Desktop OS load remained uncontrolled, one run per path, no statistical claim.

| Path | Main dispatch max ms / gaps >16ms | Render max / swap max ms | Go allocs / bytes | GC max ms | CPU s / RSS KiB |
| --- | --- | --- | --- | --- | --- |
| no | 2.161 / 0 | 3.499 / 63.152 | 121443 / 4692544 | .160 | 1.269 / 786664 |
| auto (nvdec/cuda) | 3.158 / 0 | .682 / 51.615 | 128124 / 4948368 | .398 | .696 / 616200 |

Both production runs: zero repairs/synchronous property reads; 238 pair-side
commits, 1,974,067,200 destination bytes, 33,177,600 texture bytes, all 238 copy
queries resolved, zero pending/skipped. Copy GPU maxima .039/.023ms, compose GPU
totals 7.456/7.594ms. No immediate timer-result wait or glFinish was introduced.
Main dispatch stays responsive in these samples (its p99 is bounded by these
maxima, exact percentile uncomputed), but the >50ms swap stalls are retained
latency misses on the GL owner. There is no claim of complete latency-gate pass.

Ownership channels/snapshots and the autonomous renderer add allocation cost:
roughly 24–26k allocations/s and .94–.99MB/s here, above the prior 11–12k and
.28–.30MB/s baseline. Native/GPU allocations are not included in Go counters;
RSS is process high water. This is a material remaining performance review area,
not a justification for texture rotation or for enabling hardware by default.
No long-duration leak/RSS or native Windows performance proof is claimed.

## Required review and native Windows follow-up

Review the wait graph (especially all render-task closures), startup-thread guard,
C atomics, candidate/front serial transactions, partial-initialization cleanup,
reply/error propagation, and callback hold generation/dequeue gate. The render
owner must never gain a synchronous property read, option dump, client destroy,
control join or main-task wait. The diagnostic C probe is part of this inventory.

On native Windows, build the cgo renderer and repeat all seven sync modes, the
software/auto codec/control matrix and strict color gate. Test press/release and
Shift changes while dragging/resizing/maximizing/minimizing, focus loss mid-hold,
close during load/seek/drag and repeated open/error/close. Check that modal
callbacks never make the GL context current or reenter control, that the last
validated pair redraws, and that hardware/fallback status stays visible. Record
actual backend/GPU and retain failures. No Windows runtime or owner approval is
claimed from portable stub cross-builds.
