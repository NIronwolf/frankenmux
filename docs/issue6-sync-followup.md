# Issue #6: pair publication and quantized seek follow-up

Prepared base: `9122ddb`, PR #14. Implementation only; no push or merge. All
fixtures in this evidence were generated. No owner media or private inventory
was used. Cross-family review remains outstanding (Claude weekly limit).

## Findings and change

The old loop could swap a window containing A's new frame and B's previous
frame. This is a real submission fault, not just an intermediate FBO difference.
A diagnostic base build added only identity readback of the composed backbuffer
before `glfwSwapBuffers`; a ten-second 24000/1001 Matroska identity/audio run
submitted four mismatches, in 2–3 ms episodes, with no repair or drops. Its
23.976 fps Matroska packets alternate millisecond-rounded frame intervals.
The earlier uninstrumented-base measurement also recorded six mismatches.
These episodes are not acceptable identical-pair correctness at 120 Hz.

The renderer now keeps separate, source-sized display textures. Decoder pumps
continue independently, but only a validated pair is copied into those textures
before composition. All copies and composition run in order on the existing GL
thread; no event dispatch or swap occurs between the two commits. Resize/expose
uses the last committed pair. A previously committed follower frame can be
reused when it still covers the new reference PTS, including mixed-rate grids.
Missing source coverage advances with the existing explicit no-match label;
covered mismatches keep pumping and use the bounded repair state machine.
Waiting for a pair is labeled, and throughput health counts published frame
changes rather than private decoder renders. Intentional missing coverage resets
that throughput window. No repair logs or repair thresholds were suppressed.

There are also concrete timestamp defects independent of publication:

- Before packet metadata, frame identity used an audio-clock observation. It now
  follows new-render serials from the completed paused landing, on the nominal
  CFR grid. Observed millisecond-rounded timestamps are assigned to the nearest
  CFR frame; arbitrary content requests still use strict half-open intervals.
  Unit coverage rejects either adjacent frame. This is not an enlarged matching
  tolerance.
- A requested seek timestamp could become the serial anchor at restart, even
  though the decoded landing differs. Completion now rebases from the actual
  landing after command/restart/new-frame checks, for async repairs as well as
  synchronous controls. For example a nominal .041708333 request is before a
  Matroska .042 boundary; its actual .042 landing is frame one, not frame zero.
- Quantized actual EOF could be just below the nominal last frame and cause
  forward stepping to await a nonexistent frame. EOF checks use the observed
  frame identity too.

A `--index-delay` diagnostic separates the packet truth used by measurement from
installation into the renderer. Identical and B-frame GUI cases run initial
controls and several playback seconds without installed metadata, then install
it and repeat controls. This simulates metadata unavailability, not the CPU/I/O
load of a real thirty-second index scan. The UI labels fallback mapping as
approximate. CFR inference cannot establish arbitrary VFR, mixed-start or
mixed-grid packet boundaries; strict mixed-rate and offset GUI cases use the
packet index. A delayed-index non-frame-aligned offset trial did expose incorrect
EOF landings in that approximation; it is not counted as passing coverage.

The owner's recurring .500/.501 repairs were **not** reproduced in the local
unindexed baseline eight-second run (zero repairs). The quantization/anchor
counterexamples are covered, and actual pair-submission wobble is reproduced,
but this is not proof of diagnosing every cause in the owner's different releases.
Owner logo/stepping and long playback confirmation remain required.

## Reproducible native regression

On a Linux desktop with the native dependencies:

```sh
make check
make wipe
go test -tags mpvgl ./internal/render
FRANKENMUX_GUI_SYNC=identical go test -tags mpvgl ./internal/render -run TestComposedSync -v -count=1
```

Run the same opt-in test with `bframes`, `mixed`, `missing`, or `uhd`.
Each uses disposable generated media. The measurement returns an error for
invalid/mismatched identities. It also checks that the composed reference has
not fallen more than one frame behind the decoder at the end of playback.

Playback identity is decoded from forty code-cell pixels of the **actual window
backbuffer before swap**, with separate payloads and guards on each half.
Each swap can therefore be attributed to a concrete pair, instead of inferring
it from the latest private textures. This is submitted-buffer evidence, not a
Wayland presentation-feedback timestamp, scanout capture or physical display
observation. Readback adds GPU synchronization in measurement only. Initial
seek/step/EOF phases check decoder landings; the final pause and post-index
controls check composed identities as well.

Final cases use six paused seeks (including the reported 11.094416365 and
12.387374663 requests, bounded by fixture duration), eight forward/backward
steps, two playing seeks, six EOF controls, final pause and nine post-index
seek/step submissions. The playing-seek checks pause after the seek before
checking the exact landing; they do not establish input-to-photon latency.

## Evidence

Linux GNOME Wayland, NVIDIA RTX 3090 Ti, existing 7680×2160/120 Hz desktop.
No display mode was changed. Synthetic identity/code media is 640×360 with a
1280×720 canvas unless stated otherwise. Eight seconds of playback per case.

| Case | Actual composed playback identities | Progress and repair |
| --- | --- | --- |
| Identical 24000/1001, PCM audio, index installed after 5 s; discrete resize/fullscreen and 250 ms injected follower displacement | 7,108 samples, zero invalid/mismatched IDs | Final composed 188/188; one repair, settled; three resize requests; zero drops/warning |
| Same rate, reencoded with 3 B-frames, AAC, video PTS shift 17 ms and audio delay 37 ms; delayed index | 7,206 samples, zero invalid/mismatched IDs | Final composed 190/190; zero repairs/drops/warning |
| 24000/1001 versus 25 fps, indexed | 7,188 samples, zero invalid/mismatched IDs | Final composed 190/198, correct packet-interval mapping; zero repairs/drops/warning; EOF intentionally outside B coverage |
| Offset B +1 s, indexed | Zero invalid/mismatched covered pairs; explicit missing samples during opening | 7,178 samples, continued into coverage and reached A/B 186/162; two settled repairs, zero drops/warning, no deadlock |

Full-resolution UHD regression: generated 3840×2160/24000/1001 SDR identity/audio,
3840×2160 canvas and both display textures, actual fullscreen 7680×2160. All
six seeks, eight steps, two playing seeks, six EOF controls, final pause and nine
post-index controls passed. Playback had 6,481 samples with zero invalid or
mismatched composed IDs, final composed 189/189, zero repairs/drops/warning.
Dispatch max 22.373 ms (one gap over 16 ms), callback→swap max 21.263 ms. This
is full-resolution identity evidence, not visual color approval.

A local diagnostic build also injected `5, 0, 9, Space, period, comma, 9,
period, comma` through the actual GLFW key callback at 10 ms spacing while
controls polled events; q followed at six seconds. It completed four seeks
(83.102/42.407/88.323/79.431 ms), processed the intervening pause/step queue,
exited zero on q, and reported no control warnings/repairs. This is callback/queue
coverage, not physical keyboard delivery or frame-identity coverage for each
queued input. An Xwayland xdotool attempt did not reliably deliver the keys
(the app reached its auto-exit); that attempt is not counted as passing hotkey
evidence. A separate q-during-controls attempt exited zero with the expected
`control interrupted by quit` warning.

`make check`, `make wipe`, `go test -tags mpvgl ./internal/render`, all five
opt-in GUI modes, and `git diff --check` passed. The final identical test was
repeated after the initial-pair validation guard was added. Checks are local;
remote CI has not run for this unpushed implementation.

The deliberate 250 ms request lands on an available source frame; quantization
and time elapsed during settlement can make the observed displacement exceed
250 ms by a frame. It remains a real multi-frame error that triggers repair.
Zero submitted interval gaps here mean the old correct pair was retained during
repair, not that the private decoders never diverged.

A separate app-local continuous resize A/B uses prepared base versus this fix,
source-sized 1920×1080 FBOs, no measurement readbacks, the same upscaled synthetic
23.976 fps source, 2560×1440 initial window, eight-second phases. Poll dispatch
requests near-UHD sizes at most 60 Hz for six seconds with repeated triangular
reversals: width 3200–3840, height 1800–2123. Diagnostic source copies and logs
remain ignored locally; there is no shipped continuous-resize driver.

| Wayland phase | Resize-bearing swaps, base → fix | Dispatch max ms, base → fix | Callback→swap max ms, base → fix |
| --- | --- | --- | --- |
| Paused | 351 → 350 | 47.922 → 50.875 | 39.752 → 42.557 |
| Playing | 348 → 348 | 58.859 → 43.879 | 57.573 → 42.805 |

Each run had one dispatch gap over 16 ms, includes initial window growth, and
reported zero repairs. Paused process CPU was .248 → .263 s; playing was
1.187 → 1.145 s. This supports retaining the libdecor responsiveness improvement;
it does not prove physical border-drag smoothness. The GL shader, color options,
Linux timing-offset fix, libdecor hint, digit/q handling and Windows modal refresh
policy remain in place. Display textures add two RGBA8 buffers and GPU copies
(~16 MiB at 1080p, ~63 MiB at UHD for the pair); there is no canvas downscaling or
new color conversion. RGBA8 remains the prototype's existing SDR comparison path.

Windows evidence is pure-Go cross-compilation only. Native cgo compilation,
modal resize, hotkeys, fullscreen, color and sync runtime remain unverified.
Windows follow-up: repeat identical/mixed-rate seeks and comma/period stepping,
EOF and rapid digit/q controls, play/pause while dragging, fullscreen transitions,
and missing-coverage recovery. Owner visual color/wipe approval and cross-family
review remain required before merge; no such approval is claimed here.

## Anchored cadence follow-up (after cba2779)

The interval oracle above was insufficient for alternate encodes: it derives its
expected content pair from the same containment rule as the implementation.
A new independent oracle compares the actual burned-in content IDs, preserved
through transcode/trim. Post-index controls now check both decoder IDs and the
submitted pair, and require the submitted reference to reach the controlled
reference. An old correct pair is no longer a passing control result.

New `cadence` and `cadence-trim` GUI modes use an alternate x264 encode with three
B-frames, unchanged PCM audio, and video packet timestamps shifted by exactly
1 ms (asserted on the generated packets). The latter trims twelve pictures and
anchors A's picture twelve to B's first picture. Neither oracle uses PTS to
establish content correspondence. Both exercise initial seeks, stepping in both
directions, EOF, playback across delayed packet-index installation, and fresh
post-index control submissions. `cadence-unanchored` is an intentional negative
diagnostic: timestamp containment can select an adjacent ID, while publication
can retain an old pair. It must not be counted as a passing regression.

An explicit opt-in `FrameAlignment` relation maps relative ordinals from two
identified corresponding pictures. CLI: `--aligned-fps 23.976023976023978
--aligned-frame-a <local-PTS> --aligned-frame-b <local-PTS>`. All three are
required. This is a caller assertion of matching constant *content* cadence
throughout the span, without insertions/deletions/repeats. Container FPS does
not enable it. Different first ordinals and trimmed coverage are supported.
Packet arrival validates the declared cadence and anchor coverage, allowing
1.1 ms timestamp quantization but rejecting missing timestamps, VFR excursions
and accumulating drift. Inconsistent indexed timing stops the run rather than
silently changing policy. Timing validation cannot detect same-duration edits;
content correspondence still requires explicit owner identification. Before
index arrival the declaration is provisional, as the existing approximate label
states. The exact declared cadence also avoids a rounded container FPS shifting
a computed target backwards when it is quantized a second time.

Separately, observed decoded landing timestamps can be 1 ms below an indexed
packet boundary (including mux/start-time normalization). Cursor rebasing now
identifies the nearest packet start only within 1.1 ms, just as unindexed
observations already identify their nearest nominal grid point. It does not
round arbitrary content requests or change half-open timestamp containment.
Adjacent picture starts remain distinct and are explicitly rejected by tests.
This prevents an observed landing from becoming the previous packet's serial
anchor when metadata arrives. No matching tolerance across adjacent frames or
new mixed-rate policy is introduced.

Linux Wayland / NVIDIA RTX 3090 Ti: `make check`, `make wipe`, native render
unit tests, and GUI modes `cadence`, `cadence-trim`, `identical`, `bframes`,
`mixed`, `missing` passed. The two new positive modes had zero invalid or
mismatched IDs, with index installation after five seconds; trimmed playback
used one settled coverage-recovery repair. The negative run before the indexed
observation fix failed eighteen post-index decoder/submission samples. This is
submitted-buffer and decoded synthetic content evidence, not physical scanout,
owner confirmation, or a demonstration that equal FPS implies equal content.
Windows remains cross-compiled only. Cross-family review remains pending.

Owner follow-up: identify a corresponding picture in each release, verify that
constant content cadence holds over the reviewed span, and use those anchors;
then repeat forward/backward steps and playback. With no explicit alignment the
existing timestamp policy remains, including its known alternate-encode
containment limitation. These changes do not establish an automatic alignment
policy or resolve different-FPS product decisions.

## In-window diagnostics (separate change)

A fixed forty-framebuffer-pixel strip below the media now shows the committed
A/B PTS and zero-based source-local indices. `CFR EST` means nominal inference;
`PACKET SERIAL EST` means a packet grid advanced from a landing/serial anchor,
not a decoded content ID. `?` preserves unknown coverage. `PAIR WAIT` / `NO MATCH`
make a retained pair distinguishable from decoder progress. The strip does not
query mpv, depend on a window title, write source/display textures, cover code
cells, or change source image coordinates. The media fits proportionally in
the remaining viewport. Bitmap glyph runs draw only on swaps; unchanged paused
status retains the existing redraw suppression. Narrow windows can clip text.

With the strip enabled, Linux Wayland / RTX 3090 Ti `cadence-trim` passed with
zero invalid/mismatched IDs and fresh post-index submissions. `identical` passed
resize/fullscreen/repair stress with 7,043 playback samples, zero invalid or
mismatched IDs, one settled injected repair, three resize requests, zero drops
and no throughput warning. Maximum dispatch gap was 21.841 ms (one over 16 ms),
maximum resize-to-swap 20.696 ms. This is discrete resize evidence, not proof of
physical continuous border-drag smoothness. Native render tests, `make check`
and `make wipe` passed. Final `cadence-unanchored` intentionally failed 4,014
content/submission samples, including adjacent decoded IDs after controls; the
new oracle does not certify this known default-policy limitation. No final
negative diagnostic failure is counted as a passing test.

Windows native/readout rendering and physical text readability remain unverified.
Owner follow-up: confirm the strip is accessible without revealing window chrome,
record both displayed PTS and the estimate/index state while stepping in each
direction, and repeat resizing and digit/q shortcuts. Existing shortcut handling
and libdecor policy were not changed. Cross-family review and owner visual
approval remain pending; these commits were neither pushed nor merged.

## Review correction: incomplete packet timing

Probing retains an incomplete-timing flag when missing/nonfinite or duplicate
packet timestamps are filtered. Explicit cadence validation rejects that flag,
including boundary omissions which leave an otherwise uniform retained grid.
Ordinary timestamp mapping still uses its existing best-effort index. Regression
coverage passes complete grids and rejects missing first/last timestamps and
duplicates after parsing; the information survives into renderer source mapping.

## Intermittent retained-pair failure after incomplete-timing correction

The first parent `cadence-trim` run at `541fdc4` failed after about twelve seconds
with one measurement failure, despite zero per-phase invalid/mismatched IDs.
It reported two repairs, `cannot_keep_up=true`, 6,734 positive interval-gap
samples (maximum 458 ms), and 482 missing-coverage samples. Its composed-final
line was truncated; final post-control decoder IDs 297/297 do not recover that
missing playback evidence. The immediate parent repeat passed. Neither result
cancels the other.

A local initial repeat passed (playback composed and decoder IDs 189/189).
A subsequent baseline batch reproduced a stalled 64/64 submission while decoders
reached 186/187. A briefly overlapping diagnostic batch was stopped and excluded;
the interrupted baseline batch is not counted as a clean complete series.
A separate, sequential diagnostic series of four runs then gave PASS, FAIL,
FAIL, PASS. The failures retained 64/64 and 57/57 respectively, with decoder
IDs 186/187 in both, and the existing `composed_pair_stalled` guard fired.
Every per-phase content mismatch count was zero: matching retained content alone
was insufficient evidence of playback progress.

The trace located a repair-target defect before packet installation, rather than
an index-installation reset. A paused A observation of 2.711 s denotes nominal
frame 65 (2.711041667 s). The reference repair passed raw 2.711 through strict
absolute-seek containment and landed on frame 64 (2.669 s observed), while the
explicitly aligned follower normalized the observation first and landed on
content ID 65. Both commands restarted and rendered, so settlement was true but
content remained one picture apart. After two attempts the bounded repair budget
was exhausted. The renderer correctly retained the old validated pair, but
stopped publishing new pairs. Index installation preserved the divergence;
its diagnostic cursor transitions did not create it. At other quantization
phases the second repair happened to land both sides on the same picture,
explaining a pass on an immediate repeat.

Repair now normalizes the paused reference observation once and constructs both
seek targets from that picture. The requested repair target is no longer
installed as a cursor anchor before completion; actual completed landings remain
the anchors. Strict containment of arbitrary user seek requests, explicit caller
alignment semantics, retry budget, progress guard, and chrome/readout behavior
remain intact. Pure-Go regression tests cover the failing observations .792,
.834 and 2.711, provisional and indexed grids, untrimmed and twelve-frame-trimmed
anchors, and ordinary mixed-rate offset mapping. Measurement-only diagnostics
record actual content IDs, cursor anchors and mappings at repair release/index
installation, plus retained state on a progress failure. Final pause now also
requires a fresh composed reference ID, as post-index controls already do.
The error message explicitly includes stale samples.

After the target fix, eight sequential `cadence-trim` repetitions passed. Each
had 7,061–7,135 actual composed playback samples with zero invalid/mismatched
content IDs, composed and decoder final playback IDs 189/189, one settled
coverage-recovery repair, zero drops, and `cannot_keep_up=false`. All repair
landing IDs agreed between A and B, including quantized observations below the
nominal boundary. This series preceded the stronger final-pause assertion; the
additional final-code runs below include that assertion. The existing playback
progress guard was enabled in every run, including the reproduced failures.

Final-code GUI checks, run sequentially on the same Linux Wayland / RTX 3090 Ti
desktop with generated media:

| Case | Playback samples | Final composed A/B | Repairs | Result |
| --- | --- | --- | --- | --- |
| `cadence-trim`, four repeats | 7,028–7,168 per run | 189/189 each | 1 each | All pass, including fresh final pause and post-index controls |
| `cadence` | 7,126 | 190/190 | 0 | Pass |
| `identical`, resize/fullscreen and injected repair | 7,071 | 189/189 | 1 | Pass, three resize requests |
| `bframes` | 6,923 | 191/191 | 0 | Pass |
| `mixed` | 7,040 | 187/194 | 2 | Pass, correct interval mapping; decoder B at 195, retained B at 194 still covers A |
| `missing` | 7,082 | 189/165 | 1 | Pass, explicit opening missing coverage |

All positive cases above had zero invalid/mismatched submitted content samples,
zero drops, and no throughput warning. The trim's 458 ms maximum timestamp gap
remains expected: its explicit content alignment relates different local PTS.
This metric is reported unchanged and is not the content oracle.

The final `cadence-unanchored` negative diagnostic intentionally failed with
3,990 invalid/mismatched/stale samples (3,971 playback content mismatches),
despite zero reported interval gaps. It is excluded from passing coverage and
confirms that timestamp containment alone does not certify the independent
burned-in content relation.

`make check`, `make wipe`, native `go test -tags mpvgl ./internal/render`, and
`git diff --check` passed locally after the final code changes. Full logs are
retained under ignored `local/issue6-repair-evidence/`; no media is committed.
The controlled reproductions diagnose the local retained-pair defect; the
parent's truncated first run is consistent with it but cannot be attributed
conclusively without its composed-final/landing trace. Twelve successful trim
repetitions are bounded synthetic evidence, not a guarantee against every
scheduling fault. UHD was not repeated in this correction. Windows remains
pure-Go cross-compiled only; native/runtime Windows, physical scanout, owner
visual/color confirmation and cross-family review remain outstanding. No
installed application was replaced, and no push or merge was performed; remote
CI has not tested these unpublished commits.

## Manual picture selection (owner follow-up)

Comma/period step A backward/forward; Shift+comma/period step B. Left/right
seek A by minus/plus five seconds; Shift+left/right seek B. Every independent
control pauses both clocks and enters `ALIGNING (UNVALIDATED)`. Publication in
this state copies both actual decoder images, bypassing the normal relation
validator and retained-follower substitution. Automatic repair is inactive while
paused. The other side receives no seek or step. The strip reports the selected
actual PTS with the existing honest ordinal estimates, not a content-match claim.

Space adopts the selected actual picture starts before releasing clocks. With
explicit FrameAlignment it reanchors both pictures, preserving the caller's
same-content-cadence assertion and validation. Otherwise it updates B's timestamp
offset relative to A; mixed rates remain timestamp interval mapping, not an
assertion of equal content cadence. No speed change or retiming is introduced.
Ordinary pause no longer calls follow or changes the relation. Shared digit
review jumps adopt a pending selection then seek using that relation. Fullscreen,
quit and Escape retain their existing behavior. Shift is stored at press time
in the native queue, independently of later key release; other modifiers do not
change the selected side. GLFW codes never pass through raw character aliases.

Regression additions exercise modifier dispatch and a compiled C queue harness
(short Shift taps, unrelated modifier bits, ordering and ring wraparound). GUI
measurement separately checks both independently stepped sides against actual
composed content IDs, fixed-side preservation, and resuming a deliberately
changed selection without replacing its pictures. It restores the synthetic
fixture relation before ordinary synchronization measurement; intentional manual
mismatches never count as passing synchronized pairs. These checks run from a
covered interior position, separately from existing shared EOF/backstep tests.
Independent EOF/backstep assertions now run for both sources; the unresolved
trimmed failure is recorded below. Physical keyboard delivery still needs
focused owner/runtime follow-up; Windows native/runtime and cross-family review
remain pending. Ten owner test-set inventories are unchanged and remain private.

Implementation handoff limitation: the added independent EOF regression exposes
an unresolved trimmed-cadence failure: A's end content ID is 719 and a completed
backstep still publishes 719 (fixed B remains 48). The assertion requires exactly
718 and remains enabled. Mixed-rate independent EOF passed in a bounded run;
this does not certify trimmed EOF. An attempted seek fallback timed out and was
removed, as was an ineffective repeated-backstep workaround. Earlier intermediate
GUI runs passed identical, mixed and cadence interior selection, but a prior
cadence run failed after restoring the oracle without a shared seek; restoration
now explicitly uses shared seek. These intermediate results are not claimed as a
complete final-code GUI suite. Some development runs overlapped or allowed user
keyboard interaction; they are exploratory evidence only. Final automated
make/native checks are reported separately in the implementation handoff.

Windows checklist: check short Shift taps and queued controls, both sides at EOF
and frame zero, selection while playing and paused, Space in each alignment mode,
packet arrival during selection, digit jumps, quit/fullscreen and resize. Physical
color/wipe confirmation, mixed-rate owner correspondence and cross-family review
remain outstanding. No installed app, media inputs or private inventory changed.

## EOF predecessor and held-frame controls correction

This follow-up starts at `40a8d9f`; the failures recorded above remain part of
its evidence. The enabled trim assertion reproduced A end=719, actual=719,
fixed B=48, composed=719/48. Instrumentation read the encoded ID after the
render call: a new-frame serial was issued for **decoded 719**, not decoded 718
hidden behind a retained 719. A restart and new-frame notification therefore
proved a completed render, but did not prove backward movement. The last seek
request was 29.988291667 while the muxed video start was 29.988. mpv's backstep
uses a strict playback-time cutoff and can save/redisplay the same last frame
when that cutoff is above the last packet PTS.

There is a second boundary: container duration can include an audio tail. An
unindexed last-frame estimate then names a position one video frame beyond the
actual last image. mpv time-pos can retain that seek request even after a restart.
An exploratory predecessor-only correction fixed trimmed A but exposed trimmed
B forward-at-end timeout. eof-reached stayed false because paused audio had not
ended; accepting EOF as an alternate completion did not fix it and was removed.
The original 20-second completion timeout remains an error. Another exploratory
suite failed identical, bframes, cadence and UHD backward-at-end assertions;
mixed, missing and trimmed cadence passed that version. They are not final-code
successes. New five-second assertions also exposed rational-grid/packet rounding
in cadence, and an attempted global packet remap failed the resume-picture
assertion. Those failures are retained in ignored diagnostic logs. No failing
existing assertion was removed or relaxed.

Backward selection now seeks the normalized presentation predecessor. Available
video packet bounds clamp an audio-tail seek request to the actual last video
start. The packet bounds are usable for controls as soon as probing finishes;
installation into the playback cursor/relation can still occur later. Independent
five-second seeks use their selected packet target directly, without a second
approximate CFR quantization. Forward stepping keeps mpv's native next-frame
operation in the interior and uses a bounded seek near the last picture. Every
seek still requires a fresh rendered serial and playback restart. No same-picture
render is claimed as backward movement: the independent decoded/composed-ID
assertion requires exactly end-1. Boundary no-ops also normalize the selected
cursor, so an audio-tail request cannot become the adopted manual anchor.

The GLFW callback previously discarded all GLFW_REPEAT events. It now accepts
repeat only for comma, period and the left/right arrows. Each repeat queues its
own Shift state, just like a press. Active controls no longer incur the paused
8 ms idle-poll delay; idle paused windows retain that delay. Forward controls do
not seek the other source or run follower repair. Native next-frame pacing is
retained; holding a key uses the desktop's repeat delay/rate, not a new playback
clock or a speed change.

The compiled queue harness now checks 12 bursts of 200 mixed frame/seek events,
including Shift plus unrelated modifiers, queued before dispatch and crossing
ring wrap. GUI checks additionally require exact +/-1 interior IDs for both
sources, both five-second seek directions against independently probed packets,
719->718->719 (359->358->359 for UHD), repeated end-forward no-op, frame-zero
backward no-op and next-frame recovery, with the other decoded/composed source
fixed. After packet installation, each side advances 48 consecutive pictures
with every composed ID checked, then steps backward and forward independently.
Intentional selections remain outside synchronized-content passing counts.
Playback's full eight-second measurement now starts after the preliminary
manual checks, so the extra controls cannot shorten repair/throughput coverage.
EOF assertions and the actual selected-picture resume assertion remain enabled.

Manual rendering also disables target-time blocking only for the selected
paused control and restores it on return. A separate UHD check passed but did
not establish a throughput improvement from that change (20.5/19.9 fps versus
21.3/19.8 fps in the preceding run). Native stepping still has its own pacing;
there is no claim that held UHD stepping achieves 24 fps. The repeat acceptance
and removal of the extra idle delay are concrete input-path fixes, not a claim
of unlimited stepping throughput.

Limits: packet bounds are available in these GUI control checks even when
playback index installation is deliberately delayed. Before probing supplies
bounds, controls retain the existing approximate CFR fallback; exact VFR or
audio-tail EOF identity in that interval is not certified by this suite. VFR
predecessor mapping has unit coverage only. These checks validate generated
picture codes in decoder/composed buffers, not physical scanout, keyboard repeat
delivery, input-to-photon latency or color. Physical Shift/repeat testing and
owner visual/color confirmation remain pending. Windows is pure-Go
cross-compiled only; native Windows and cross-family review remain pending.
The installed application and original media inputs were not changed. All test
media was generated; no owner media or private inventory is a test dependency.
No push or merge was performed, and remote CI has not tested this local head.

Final-code sequential GUI evidence on Linux Wayland / RTX 3090 Ti, generated
media, libmpv 0.41.0 development build:

| Case | Playback samples | Final composed A/B | Repairs | Independent forward fps A/B |
| --- | --- | --- | --- | --- |
| identical (run 1) | 7045 | 237/237 | 1 | 22.9/22.7 |
| bframes (run 2) | 7126 | 238/238 | 0 | 22.9/23.1 |
| mixed (run 3) | 7035 | 235/245 | 2 | 22.7/24.1 |
| missing (run 4) | 7077 | 237/213 | 1 | 23.0/23.1 |
| cadence (run 5) | 7112 | 238/238 | 0 | 22.8/23.2 |
| cadence-trim (run 6) | 7080 | 238/238 | 0 | 22.3/23.0 |
| uhd (run 7) | 6359 | 238/238 | 0 | 20.7/19.1 |
| cadence-trim (run 8) | 7114 | 238/238 | 0 | 23.0/23.0 |
| cadence-trim (run 9) | 7041 | 238/238 | 0 | 22.8/23.1 |

All nine runs passed, including both-side EOF/first-picture checks, selected-pair
resume, five-second controls, post-index independent directions and 48-picture
forward bursts. Every synchronized seek/step/play/pause/post-index phase had zero
invalid IDs and zero content mismatches. All had zero drops and
`cannot_keep_up=false`. Identical included one injected repair and three resize
requests; UHD included three resize requests. The trimmed explicit content
relation still reports a 458 ms maximum timestamp gap, unchanged and distinct
from its zero-mismatch burned-in ID oracle. Final composed playback IDs agree
with the decoder IDs in every run.

`make check`, `make wipe`, native `go test -tags mpvgl ./internal/render`
and `git diff --check` passed after the final code change. Full final and
exploratory logs remain under ignored `local/issue6-eof-evidence/`; no media or
private log is committed. Earlier development runs that overlapped GUI tests
are exploratory only; the nine runs above were sequential, with no other GUI
test running.

The final `cadence-unanchored` negative diagnostic failed as intended with
4,210 invalid/mismatched/stale samples. Its explicit content oracle therefore
still rejects unasserted correspondence; it is excluded from passing coverage.

## Hotkey-dispatch review correction

The queue regression now overfills the 255-event ring with 1,024 events over
four wrap cycles, asserting retained FIFO modifiers and dropped-newest overflow.
Native GUI measurement injects events into the actual GLFW callback, reads them
through `input`, and invokes the same control dispatcher used by the main loop.
Press and repeat events with Shift select the correct side; comma/period and
arrow assertions check decoded and composed identities and that the other side
stays fixed. A saturated repeat queue followed by q must set the close flag and
make input return Escape before dequeuing work. The hook is gated by measurement
mode and has no CLI shortcut. This proves callback/dispatch behavior, not physical
keyboard delivery or operating-system repeat timing. Trimmed-cadence and mixed-rate GUI modes passed
with these assertions after the review correction. Final make check, make wipe,
native renderer tests and diff checks also passed. Cross-family review and native
Windows validation remain pending.

## Color handoff: input isolation and startup diagnostics

The later corrected-color startup failure and review modifier-dispatch failure
are retained in [the color follow-up](issue6-color-followup.md#sync-diagnostic-follow-up-at-prepared-2fc76d9).
A physical Space callback was observed entering an automated run, and a deliberate
physical-Space/injected-period trial reproduced the exact dispatch mismatch with
queue evidence. Measurement now isolates physical controls while retaining the
real injected callback/queue/production dispatch and all Shift, held-repeat,
fixed-side, EOF and flood/quit assertions. This is automated callback coverage,
not proof of physical keyboard delivery. The earlier review failure's exact event
is unknown. Initial-landing diagnostics and repeated generated-frame startup
checks were added; the original startup failure has not been reproduced or
claimed fixed. See that follow-up for final validation and remaining limits.
