# Design note: auto-suggested viewing alignment

- **Status:** Accepted by the owner on 2026-11-20, with the decisions recorded at the
  end of section 14. Implementation starts with spike S1 (section 15).
- **Issue:** #21 (related: #18 anchors and sync modes, #17 mixed-rate sync)
- **Date:** 2026-11-19 (revised after the review on PR #62)
- **Brief:** [05 playback comparison](../brief/05-playback-comparison.md); renderer
  context in [ADR 0002](../decisions/0002-gui-rendering-architecture.md)

This note is a design only. It does not satisfy issue #21's criteria 2–7. Those are
implementation, fixture and validation work that comes after acceptance.

## 1. What this is

Two releases rarely start on the same picture. Hard cuts, flashes and fade edges happen at
the same content moments in both. We detect those moments on each side, match the two
sequences, and **suggest** an alignment. The user inspects the matched events and accepts or
dismisses. Accepting sets the alignment through #18. Nothing is applied automatically.

> **2026-12-25:** opening a pair now syncs it by itself, by a different and much faster
> method (#103, `internal/quicksync`, [ADR 0004 amendment](../decisions/0004-scoped-alignment-no-matching-frame.md#amendment-2026-12-25-automatic-sync-covers-the-whole-film)).
> This note describes the older watch-and-measure suggestions (`--suggest-alignment`),
> which still work as written here.

In scope: viewing alignment only. Out of scope: normalising or compensating the displayed
picture, audio-based sync, applying any offset to a combined output, track retiming,
frame-rate conversion, merging. A suggestion never authorizes any of those (brief 05:
"Viewing offsets must not silently authorize track retiming, frame-rate conversion or
merging").

Claims about robustness and accuracy below are **hypotheses and targets**, each tied to a
named test (section 12). Anything that depends on a measurement we have not made is marked
**unmeasured**. Numeric thresholds are starting values for tuning on fixtures and then on an
owner pair, not claims.

## 2. Shape of the solution

```
 pictures (per side) -> Sample{PTS, 16x9 block luma}   measured (section 3)
   -> Detect  -> Events{PTS, kind, strength}            pure Go (section 4)
   -> Match   -> hypotheses, then pieces              pure Go (section 6)
   -> Judge   -> per-piece gates, confidence          pure Go (section 7)
   -> Suggestion{pieces, pairs, ranges, confidence}   reviewed in the app (section 10)
```

- New package `internal/autoalign`, pure Go, no cgo and no UI imports. It uses
  `internal/sync` for `Source`, `Timeline` and alignment types. Only the sample source is
  platform code: the GL measurement lives in `internal/render` and feeds
  `autoalign.Sample` values. The detector and matcher are unit-testable headless.
- Timestamps are always source PTS (packet-index frame starts and the playback cursor),
  never frame numbers or fps arithmetic.
- Detection uses the **change** between pictures, not the absolute level. Hypothesis H1:
  this keeps events recoverable across a different grade, range or SDR tone mapping.
  H1 is not an invariance. A nonlinear grade rescales changes unevenly, clipping can erase a
  flash, and a different crop changes which blocks contain an edge object. We therefore use
  only event **times** to match, treat missing weak events as normal, and rely on
  independent gates (section 7) so that missing events cannot produce a confident wrong
  answer.

## 3. Where the brightness signal is measured

The owner's earlier constraint was: no separate ffmpeg decode. Options 1 and 2 add **no
additional decoder**. Option 2 does decode the *requested windows again* with the existing
two decoders, at higher speed. Options 3 and 4 add a decoder.

| # | Option | Extra decoder | Coverage and speed | Costs and risks |
| --- | --- | --- | --- | --- |
| 1 | **GL, passive**: measure each picture the two playback cores already render | none | Only what the user plays, at playback speed | Cheapest. A suggestion needs minutes of overlapping viewing. Coverage is patchy after seeks. Fallback: report "insufficient coverage" plainly |
| 2 | **GL, scan-by-playing**: same two cores, unsynced, run at 8–16x through chosen windows with composition suspended, then restore | none (windows re-decoded) | Chosen windows; limited by decode plus GL render rate (**unmeasured**) | Needs the scan contract in 3.2. A plausible approach, **not an established frame-exact extraction path** until spike S1 shows it |
| 3 | A third and fourth libmpv core on a small FBO | +2 decoders (4K PQ was about 1.5 GB working set per pair) | Fastest GL path | Amends ADR 0002 (two cores). More contexts on the render owner. Rejected |
| 4 | `ffmpeg` subprocess: `scale=16:9:flags=area,format=gray` rawvideo, frame PTS from the packet index | one extra full decode per file | Whole file in the background | Process isolation, runs the same code as the test extractor. Violates the owner's constraint. Measures decoded Y, not the displayed picture |
| 5 | Packet sizes and keyframe flags from the existing index (no decode) | none | Whole file, instant | Encoder-dependent, so two releases disagree. Cannot see fades or flashes. Rejected as a signal |

**Recommendation:** options 1 and 2 are the product path, and passive-only (option 1) is the
valid fallback if S1 fails. Option 4 is **not** used in the app unless the owner grants an
exception (open question 1). In tests, ffmpeg serves only as an independent reference
extractor (tests already need it for fixtures).

### 3.1 Nonblocking readback and handoff

One render owner thread services both panels and every control task, so no step may wait on
the GPU or on a consumer. Per rendered new picture, on the render owner:

1. **Reduction.** One small pass averages the panel FBO into a 16x9 RGBA8 target, one output
   pixel per block, into a slot of a ring of **K = 4 slots** (tunable). The pass reads every
   source pixel (about 8 MB per 1080p picture, 33 MB at 4K); only the *readback* is 576
   bytes. If S1 shows the GPU cost is too high, the fallback is a sparse-tap reduction (for
   example 4x4 taps per block).
2. **Async copy and fence.** `glReadPixels` into a pixel-pack buffer bound to the slot, then
   `glFenceSync`. Nothing maps the buffer yet.
3. **Poll, never wait.** Each owner tick polls pending fences with `glClientWaitSync` at
   timeout 0 (one initial flush). A signalled slot is mapped (the data is ready, so the map
   does not wait), 576 bytes plus tags are copied out, and the slot is freed. At most 2 slots
   are drained per tick, so a burst cannot starve control tasks. There is no `glFinish` and
   no blocking map anywhere.
4. **Bound and loss.** A slot is never reused until drained. If all K slots are pending when
   a picture renders, that picture is **not measured**: the owner records a `lost` span for
   that PTS and moves on. Latency of one picture is therefore not assumed to be enough.
5. **Handoff.** Drained samples go into a bounded single-producer queue (capacity 256 per
   side, about 145 KB) read by a detector goroutine. The owner does a nonblocking send. When
   the queue is full the **newest** sample is dropped and a `lost` span is recorded. The owner
   never waits on the detector.
6. **Loss policy.** Detection never differences across a `lost` span: the first sample after
   one has no valid predecessor and is not an event candidate, and any event within 1 picture
   of a lost span is `Approx` (weight 0, excluded from every gate). A cut inside a lost span
   is simply not seen. That reduces recall, never corrupts a timestamp.
7. **Generation tags.** Every sample and slot carries the panel generation at draw time. The
   generation increments on every seek, scan entry/exit, window change, cancel and
   restore. A slot polled after a bump is discarded and counted, so a late readback cannot
   cross a seek or be attributed to the wrong picture.
8. **Ownership and PTS.** The render owner does only GL work and
   `mpv_render_context_*` calls, as today. It never issues mpv client commands and never
   waits on the control owner (the owner of synchronous mpv commands). The control owner
   publishes an **immutable stamp** per panel (`gen`, cursor PTS, cursor serial, cursor drop
   count, validity) by enqueuing a render-owner task after each verified landing, seek or
   scan-state change, the same way `unpaced` and `defer_paced` are published today. The
   render owner labels each drained sample with `(gen, serial)` from its own render counter
   and the stamp current at draw time. It never reads the mutable Go core. The consumer
   resolves PTS from the stamp with `Cursor.AtSource` over the packet index. A serial the
   cursor cannot resolve (a withheld present, or a drop count that moved) becomes a `lost`
   span. Every scan seek ends in a verified landing and rebases the cursor ("rebase after
   every seek"). Whether a late VO-drop notification can change a PTS that was already
   resolved is an **S1 gate** (section 15), not something this note assumes away.

The existing synchronous `glReadPixels` readback is measurement-only and is not the model.

> **As built (issue 87, passive only).** Differences from the list above:
>
> - The reduction has two passes (S1 finding 1).
> - PTS are not resolved at draw time. A measurement is stored as "picture n of the run that
>   began at this verified landing" and gets its exact PTS from the packet index when the
>   samples are handed over. Without a packet index nothing is handed over.
> - A measurement is kept only 0.5 s after it was read back. If a drop is reported in that
>   time, everything waiting is discarded and measuring on that side pauses until the next
>   verified landing. A seek also discards what is still waiting.
> - A pause without a seek does not start a new generation. A step does, so stepped pictures
>   count as coverage but show no change between them.
> - Measuring switches itself off for the session when playback drops 3 pictures within a
>   minute or cannot keep up, or when in two successive windows of 480 pictures more than 1 %
>   cost over 3 ms or more than 5 % were skipped.
> - Readback buffers stay mapped (GL 4.4 or `ARB_buffer_storage`); without that they are
>   mapped for each read.
>
> **Change to an accepted value:** the HD limit is 3 ms at p99, not the 1 ms of section 15,
> S1 gate 2. 4K stays at 3 ms. On the GTX 1070, HD playback was unharmed (same picture
> counts and repairs, no warnings) while the cost was over 1 ms at p99: 8 to 9 ms, and
> 2.4 ms with persistent mapping. Stopping on dropped pictures or "cannot keep up" is what
> protects playback.

### 3.2 Scan contract (option 2)

`panel_draw` renders with `BLOCK_FOR_TARGET_TIME = !unpaced` and, on Windows, holds paced
frames until their target is near (`defer_paced`). Suspending composition alone removes
neither wait. The scan therefore sets explicit state and restores it exactly.

**Entry** (control owner, Go side; refused unless both cores are settled, with no control,
repair or hold in flight): save, per core, the verified paused landing, pause state, speed,
audio track selection, `unpaced`, `defer_paced`, and the alignment/sync mode; then
increment the generation. During the scan:

- Panels run with `unpaced = 1` (render with `BLOCK_FOR_TARGET_TIME = 0`, so the owner never
  parks in mpv's target-time wait) and `defer_paced = 0` (no Windows hold, as
  `disarmDeferral` does). Frame availability is then limited only by mpv's playback speed
  and decode.
- **Audio:** the audio track is deselected on both cores for the scan (they are already
  muted by the comparison profile). Without audio there is no audio clock to constrain
  speed and no pitch-corrected tempo processing at 8–16x. Restored on exit.
- `speed` is set to the scan speed (start 8x; S1 decides the maximum and whether
  `video-sync=desync` is needed); `framedrop=no` from the profile stays on.
- Composition is suspended; the strip shows progress and the keys that still work. All
  playback, seek and step input is ignored except **Cancel** and quit. Resize and expose
  are still serviced by the owner tick.

**Per window:** seek to the window start (exact, `hr-seek` is in the profile),
verified landing, cursor rebase, generation bump, `pause=no`, measure until the cursor's PTS
passes the window end or EOF, then `pause=yes`.

**Exit** (normal, cancel, EOF, error all take the same path). In order: pause both cores,
generation bump (pending slots are discarded), restore `speed`, restore the audio selection
(and reset both audio clocks to the common frame origin as the existing control path does),
restore `unpaced`/`defer_paced`, seek each core to its saved landing through the normal
control path with landing verification and cursor rebase, restore the alignment and sync
mode, resume composition. If a landing fails, both cores stay **paused** at the nearest
verified landing and the strip says so. A scan never leaves a core playing.

- **Cancel** (Esc): pauses both cores at once, then runs Exit. Coverage keeps the intervals
  measured so far. Cancel is not an error.
- **EOF** inside a window ends that window; coverage ends at the last measured picture.
- **Decoder or core error:** abort, run Exit, mark that side `scan unreliable`.

**Responsiveness (targets, unmeasured):** control task latency through `call()` p99 under
20 ms during a scan; Cancel to both cores paused under 250 ms; zero control tasks starved
over a 60 s scan. S1 measures these, and the cost numbers below.

## 4. Signal, events, thresholds, fades, flicker

**Signal per picture n** (from 144 block means B, luma
`0.2126 R + 0.7152 G + 0.0722 B` of the display codes, 0–255):

- `M_n` = mean over blocks of |B_n[k] − B_(n−1)[k]| (mean absolute block change)
- `D_n` = mean(B_n) − mean(B_(n−1)) (signed global change)
- `V_n` = the 144-vector B_n − B_(n−1), with `c_n` = cosine(V_n, V_(n−1))

`M` registers a cut between two shots of equal mean brightness. `D` gives direction for
flash classification. `V` and `c` give *consistent spatial direction* for gradual events.
HDR sources are measured after tone mapping with `tone-mapping=clip` (flashes may saturate),
and flagged in the result.

**Candidate edges.** Picture n is a candidate when
`M_n ≥ max(T_min, median + 8 · 1.4826 · MAD)`, with median and MAD of `M` over the
surrounding ±5 s of measured pictures, excluding the 2 pictures after a `lost` span or
window start. `T_min = 6` code values (a palette-neighbour cut in the fixtures is about 24–30;
compression and grain noise on 16x9 block means is expected to stay below 2, **unmeasured on
real material**).

**Flashes first, by look-ahead over the samples.** A flash is a displacement of the global
level that comes back. At a candidate edge n with `|D_n| ≥ max(T_min, 0.5 · M_n)` (a mostly
global shift, so a cut between two equal-mean shots, where `D` is near zero, is never a
flash), look ahead over the underlying **`L` samples**, not only over other candidate edges.
Let `Δ = |D_n|` and `base = L_(n−1)`. A flash is either of two shapes, tested separately:

- **Plateau with a sharp return** (k ≤ 6): the level stays at least `0.5 · Δ` away from
  `base` for pictures n … n+k−1, then is within `0.25 · Δ` of `base` at picture n+k.
- **Decay** (k ≤ 24): from picture n the displacement never grows by more than `0.1 · Δ`
  from one picture to the next, and is within `0.25 · Δ` of `base` by picture n+k. It is
  allowed to pass through the 25–50 % band on the way, so an ordinary linear decay such as
  `0, 100, 80, 60, 40, 20, 0` (within the 25 % threshold at k = 4, though it reaches the baseline only at k = 5) is a
  flash.

The return may be below the candidate threshold, so a weak falling edge still closes the
flash. The earliest candidate starts it, with the shape and shortest k that fit (plateau
first). It consumes the candidate edges in n … n+k, so they never become cuts. Rise and fall
need not be equal. A **dark dropout** is the same rule with the **first edge falling**
(`D < 0`) and the return rising. **Timestamp = the PTS of the first edge** (rising for a
flash, falling for a dropout).

**Cuts.** Candidates not consumed by a flash chain into a cluster when at most 2 pictures
apart. Each cluster is one `cut`, with no peak suppression:

1. **Timestamp = the first changed picture:** the earliest picture in the cluster, extended
   back by one picture if the picture before it has `M ≥ 0.25 ×` the cluster's peak `M` (a
   blended cut whose first mixed picture is below the threshold). A cut blended over two
   pictures is therefore one event at its first picture.
2. **Ties.** Event time never depends on which edge in the cluster is strongest, so equal-`M`
   ties cannot move a timestamp. Strength is the cluster's peak `M`; equal strengths order
   by PTS.

Two cuts 3 or more pictures apart are two events, **unless the global level comes back**. A
short shot whose global level returns to the previous level is classified as a flash. That
checks only the global level, not that the picture is the same shot, so a genuine pair of
close cuts can be consumed. This is a documented recall tradeoff, and both outcomes are
tested. Two cuts 1–2 pictures apart merge into one cut at the first (counted as `merged` in
diagnostics).

**Adaptation.** The local median/MAD floor lets a noisy scene raise its own bar. If a side
yields fewer than 12 hard events in its scanned span, the detector re-runs once with factor
5 and `T_min = 4`, and records the relaxation. The gates in section 7 do not relax. A
low-contrast grade lowers `M` everywhere, so weak cuts may be missed on one side. That is
safe only because the remaining matches must pass the gates on their own.

**Gradual events (fades, dissolves).** A ramp is a run of at least 8 pictures that contains
no hard event, where each picture has `M_n` above a noise bound (`max(0.3, 3 · MAD(M))`) and
`c_n ≥ 0.5` for at least 80 % of the run, and the cumulative mean-absolute block change from
the first to the last picture is at least 20. The consistent-direction test replaces a
sign-of-`D` test, so a **dissolve between two shots of equal mean brightness** (where `D`
stays near zero) is still a ramp, because its blocks keep moving the same way. A uniform pan
or a slow zoom could also pass; pans are expected to produce at most soft events, and
section 12 tests that they never produce hard ones. Event time = the **midpoint** PTS; weight
0.5; tolerance `max(1 picture, 0.25 · duration)`. Gradual events contribute to scoring only.
They never count toward G1/G2, never enter the residual gate G4, and never set the final
anchor. Their tolerance applies per pair in assignment (the larger of the two events'
tolerances) and spreads their vote across the bins it covers. It does not widen the hard-event
window `τ`.

**Flicker and strobing.** A span is `flicker` when hard-event density is at least 4 per
second for at least 2 s, or when at least 8 consecutive hard events have a gap CV below 0.2.
Events inside are removed before matching and the span is reported. If flicker covers more
than 30 % of either side's scanned time, nothing is proposed. The regular-events rule can
also remove slowly paced, regular editing (for example eight cuts exactly 4 s apart);
section 12 tests it at differing rates, and this is a deliberate loss of recall for safety.
Periodic GOP-boundary pumping in low-bitrate encodes looks like evenly spaced small events
and is caught by G5.

> **Proposed amendment (PR #92), pending owner acceptance.** Detector rules added by the implementation:
>
> - The median absolute deviation behind the candidate threshold is at least 0.25 code.
> - A cluster longer than 8 pictures is motion, not a cut.
> - A flash also consumes its settling tail.
> - Strobing is also looked for **before** the adaptive threshold, which a dense strobe
>   raises. A change is a *break* when it is at least the candidate floor and lands within a
>   quarter of itself of a picture shown two to four pictures earlier, or is at least 20
>   codes and does not carry on in the direction of the previous change that large. A 2 s
>   window with at least 8 breaks, making up at least 40 % of its changes, is `flicker`.
>   This identifies some strobing, not all of it.
> - **Busy.** Time is `busy` where an ordinary cut would not have been seen: the change an
>   edge needed there was more than half the file's typical cut (the median strength of its
>   cuts), or change went on too long to make any event. It is a label that keeps a stretch
>   from being `Consistent`, never a refusal. Both values are starting values.
> - The first measurable transition of a run may be emitted as `Approx` (not matched).

## 5. How much is scanned, coverage, and cost

Scans are per file. Each side keeps a **signature**: `Scanned` intervals (coverage mask),
`Lost` spans (inside scanned intervals), and events. Two kinds of gap are kept apart
everywhere:

- **Hole:** time that was never scanned. Never a failure. It only limits what the result can
  claim.
- **Lost:** pictures that were scanned but not measured (sample loss, handoff overflow,
  generation discard, unresolved PTS). Counted by G8.

Staged plan (stops as soon as the result is decided). The cap is the smaller of 30 % of `dur`
and 45 minutes of media per side, **except that a file of 10 minutes or less is scanned whole
and the cap does not apply to it** (its cost is bounded by 10 minutes). For longer files,
window lengths scale with duration so the plan fits the cap: `L_head = min(6 min, 0.15·dur)`,
`L_verify = min(3 min, 0.075·dur)`, `L_spread = min(4 min, 0.10·dur)`. Windows are planned in
order and each is truncated to the remaining cap.

1. **Passive:** everything the user plays is measured (option 1).
2. **Head:** `L_head` from the start of each side. B's window is padded by the largest
   opening difference accepted (default 3 minutes), because B's content may start later.
3. **Verify:** if the head decides a piece, two `L_verify` windows near 50 % and 85 % of A,
   placed on B by that piece's mapping (±30 s), to test for drift and edits. About 12
   minutes per side on the success path for a long film.
4. **Spread:** if the head cannot decide (too few events, ambiguous), six evenly spaced
   `L_spread` windows on A, with B's windows from the duration ratio padded by ±3 minutes.
5. At the cap with no decision, report and stop. A "scan whole file" action lifts the cap.

Expected cost (estimates, **unmeasured** until S1):

- Wall time ≈ pictures scanned ÷ scan rate. 12 minutes at 24 fps is 17,280 pictures: about
  45 s at 400 pictures per second (1080p software decode through GL), about 4 minutes at 80
  (4K HEVC). Both cores share one render owner thread, so assume the two sides add rather
  than overlap until S1 says otherwise.
- Memory: a few hundred KB of rings and queues, plus about 100 KB per file signature.
- Detect plus match plus the null search (section 7) is **unmeasured**. Budget: seconds, not
  minutes, for roughly 3,000 events per side. If the null search is too slow, it is
  restricted to the candidate pieces' intervals (which it already is, section 7).
- **Persistence:** session-only in the first version. A persisted GL signature would have to
  key on file identity (ADR 0003: path, size, mtime) **and** the measurement profile,
  panel dimensions, and the detector and measurement implementation versions. That is a
  later decision with its own schema migration.

> **Proposed amendment (PR #92), pending owner acceptance.** Sample handling (sections 3 to 5):
>
> - A picture missing inside one generation counts as lost, so every seek must bump the
>   generation.
> - A picture one generation measured twice with different values is excluded and counted as
>   lost. A sample with non-finite luma is excluded and counted as unresolved.
> - A change that no single generation observed (a *seam* between visits) is unknown:
>   `unseen change`, kept apart from `lost`.
> - A lost stretch of at most 1 s still does not break the succession of events.

## 6. Matching, segmentation, offset, ratio

Model for one piece: B's PTS `u = r · t + o` for A's PTS `t`. Nominal ratios:
`r = 1` (timestamp correspondence: same wall time, any frame rates, including a 25 fps
native or resampled file against a 23.976 file) and `r = fpsA / fpsB`, which is
`FrameAlignment.Speed()` (picture-for-picture correspondence, for example PAL speed-up,
`0.959` for A 23.976, B 25). The set is `R = {1, fpsA/fpsB}` (one value if the rates are
equal). Frame rates alone do not prove which cadence a pair has, so both are tried and the
**events decide**.

**6.1 Hypotheses.** For each `r ∈ R`, vote every event pair within the scanned offset range
into a histogram of `o = u_j − r · t_i`, bin width `τ`, smoothed over 3 bins. `τ` is one
picture period of the slower grid. Hard pairs weigh 1; a gradual event spreads weight 0.5
over the bins its tolerance covers. Keep up to 16 peaks with at least 6 hard pairs. A peak
within 2τ of a stronger peak **of the same ratio** is the same alignment and is dropped.
Hypotheses of different ratios are all **kept**. Whether two of them are equivalent is
decided **per piece, on that piece's own A interval** (6.3 onward): over that interval they
are equivalent if their predicted `u` differ by at most `τ` everywhere in it. For that piece
only, keep the one with the smaller sum of absolute residuals, and on a tie keep `r = 1`
(the weaker claim). G6 uses these per-piece sets, so nothing a different piece needs is
discarded. The vote costs about pairs per ratio (roughly 3,000 events times about 600 in
the offset window), **unmeasured**.

**6.2 Order-preserving assignment.** For hypothesis `h`, a pair `(i, j)` is eligible when
`|u_j − (r · t_i + o)|` is within tolerance (`τ` for hard pairs, the larger of the two events'
tolerances for gradual pairs), and only inside the overlap of the two coverage masks
projected through `h`. Matches form a **strictly increasing chain**: both `t` and `u`
strictly increase, which also makes them one-to-one. A dynamic program over the eligible
pairs sorted by `(t, u)` maximizes total weight minus 2 per hypothesis switch. **There is no
distance limit in the assignment**: it returns one chain, and every break in it comes from
the splitting rule below. Ties break by fewer switches, then smaller sum of absolute
residuals, then the chain that starts earlier in A, so the result is deterministic.
Unmatched events on either side are ignored, not penalised, which is what makes a different
opening, credits or an extra scene a subsequence match.

**6.3 Splitting rule.** The chain says which pairs match, not where a piece ends. One
explicit rule runs **once, after the chain and before any gate**. Walk consecutive matched
pairs, and let the *scanned gap* be the A time between them inside the compared overlap
(holes excluded):

- **Hypothesis switch:** split. The stretch between the two pieces is an **uncertain
  boundary**.
- **Long gap:** a scanned gap longer than `Q_max = 2 min` splits, whatever its cause: a
  static scene, a credits roll, or an ordinary long take. This is a deliberately
  conservative v1 rule that refuses more rather than bridging a stretch no event can speak
  for. Gaps up to `Q_max` are **bridged**; those longer than `max(30 s, 6 × the median gap
  between hard events in the overlap)` are labelled `quiet`, which is information only.
- **Holes never split.** They are bridged and labelled `hole`.

Every break is an explicit split, and its stretch lies outside both neighbouring Ranges.
Each piece's interval runs from its first to its last matched event, and **governs its gates
(section 7) and its Range (section 9)**. Resegmentation: a piece that fails its gates is
retried once, split at its largest internal gap, and each half is judged on its own. If
neither half passes, the piece is dropped to diagnostics. Passing neighbours with the same
hypothesis are not re-merged after a split.

> **Proposed amendment (PR #92), pending owner acceptance.** Matching and splitting:
>
> - Gradual events pair only with gradual events.
> - Pieces also split where the events between two matches contradict the alignment: two
>   neighbouring contrary events on each side that agree on another offset, four on each
>   side, or five on one side. An event is *contrary* when the other side's changes were
>   observed for two pictures either side of where it should be and no event there, gradual
>   included, explains it.
> - No matched hard pair is dropped: each is in a proposed or a rejected piece.

**6.4 Fit and drift estimate.** Per piece, `r` stays **nominal**; only the offset is fitted
(median of `u − r·t` over matched hard events). The least-squares slope `s` of the residuals
against time, with standard error `σ_s = σ_res / √Σ(t − t̄)²` (`σ_res` floored at `τ/√12`
because residuals sit on a picture grid), is shown as a **statistical estimate** of drift
relative to nominal and used for the `drift` label. It is **not** an error bound and nothing
else relies on it. Off-nominal ratios are not discovered in the first version.

**6.5 Range and residual envelope (conservative).** Model: within a piece the mapping
`u = r_nom · t + o` holds at the matched events, and is **assumed** to hold between them
(consecutive matched events are at most `Q_max` of scanned time apart, excluding holes). That is an estimate, not a
guarantee, and the UI wording says "estimated".

- **Range = the hull of the piece's matched hard events**, first to last, with **no
  extrapolation beyond it**. It does not depend on the anchor.
- **Envelope rule.** Against the mapping the user would actually get, the line through the
  anchor pair `(t_a, u_a)` with slope `r_nom`, `pred(t) = u_a + r_nom · (t − t_a)`, every
  matched hard residual `u − pred(t)` must be at most `τ` (at most `0.5 τ` for ordinal
  cadence), **and** there is no local excursion: for every run of 5 consecutive matched
  pairs, the median residual of the run differs from the median of all by at most `0.5 τ`.
  A deviation that breaches the envelope or the local-excursion test (a broad excursion, a
  nonlinear drift, a drift larger than the envelope, a wrong ratio) refuses the piece, after
  the 6.3 retry. The slope estimate never rescues it. **Small deviations, and any divergence
  inside a hole or a bridged gap, are not observable** from matched events and are covered
  only by the stated assumption.

**6.6 Anchor selection, in order.** (1) The **provisional anchor** is the median matched
hard pair by A time (ties: the earlier). The suggestion and its gates are evaluated with it,
and that is what is shown. (2) When the user accepts, the **landing anchor** is the matched
**hard** pair nearest the playhead (every matched hard pair is inside the Range). The envelope rule is
re-run against it. If it fails, the provisional anchor is used instead and the user is told.
(3) `Apply` lands the frames and re-checks the envelope against the **actual landed anchors**
once. If that fails, `Apply` returns an error and the alignment is unchanged. There are at
most these three evaluations and no loop. Anchors are real frame starts, the first picture of
each event. Target (hypothesis, to be tested): within 1 picture of the slower grid. A
picture-for-picture conversion should give 0 pictures; a conversion that resamples by
duplicating or dropping can place a cut one target picture off.

> **Proposed amendment (PR #92), pending owner acceptance.** Applied evidence (sections 6.5, 6.6 and 8):
>
> - At every landmark of an ordinal cadence the mapping must name the exact B packet index.
> - What is unverified is computed picture by picture through the applied mapping, B pictures
>   passed over included. A landing repeats that and the clean gate.
> - Coverage and landmark agreement support an **estimate**. An edit with no detected event
>   between two landmarks is not observable, so agreement is not a claim about every picture.
> - Landmarks are matched **timing**: times at which both sides changed. They are not
>   observed picture correspondences. Only the user's review confirms pictures.
> - **The picture selected, not only the time.** The 6.5 residual bounds the calculated time
>   on the other side. Playback shows the picture holding that time, which starts earlier,
>   so it can be one picture further from the match. At every landmark the selected B picture
>   must start within one slower-grid picture of the matched B time (plus the 1.1 ms
>   timestamp tolerance). This holds for the provisional anchor and for every landing, which
>   is refused with the reason otherwise. A matched cut can still show the previous shot for
>   that one picture.
> - **Equal rates, rounded timestamps.** A millisecond of rounding can put a pair's time
>   offset on the wrong side of a picture boundary. When more than half of the landmarks
>   agree on a picture-index offset, the provisional anchor is the landmark nearest the
>   median whose mapping keeps it on every picture of the piece. If none does, it is the two
>   frame starts that far apart, nearest the median, that do (not necessarily a detected
>   event). If nothing does, the median stays and the affected pictures are unverified. The
>   landing anchor passes over landmarks whose mapping does not keep the offset, and anchors
>   that would newly break it are refused. Stretches next to a landmark off the offset are
>   `contradicted`.
> - At different rates there is no constant picture offset to keep. When the median pair is
>   inside the envelope but selects a wrong picture at some landmark, the anchor is the
>   nearest pair that does neither. The landing anchor passes over such pairs too.
> - Anchors with the same time offset as the piece's own land with the same warnings it
>   carries. A successful landing is not a confirmation.

**6.7 Kind.** The hypothesis picks the alignment kind (section 9) and never invents one:
`r = 1` gives **timestamp offset** (also when the frame rates differ); `r = fpsA/fpsB ≠ 1`
gives **ordinal cadence**; equal rates with `r = 1` give timestamp offset.

## 7. Confidence and when nothing is proposed

A suggestion is shown only for a piece for which **every** gate passes. Gates run **per
piece** (after 6.3), never once globally, with denominators restricted to that piece's own A
interval and the compared overlap (coverage masks intersected through its mapping). The
gates, not the confidence number, decide.

| Gate | Condition (starting values, experimental) | Failure message |
| --- | --- | --- |
| G1 events | at least 8 hard events on each side inside the piece's compared overlap, after flicker removal | too few events |
| G2 matches | at least 8 one-to-one matched hard events | too few matches |
| G3 inliers | matched hard events ≥ 60 % of the smaller count of hard events **inside the piece interval and overlap** | most events do not line up |
| G4 residual | hard events only: RMS residual ≤ 0.4 τ against the fitted line, and every residual ≤ τ against the **applied** mapping (6.5) | residuals too large |
| G5 spread | matched events span at least 60 s of A, and the gap CV of matched A times ≥ 0.35 | too short a span, or too evenly spaced |
| G6 unique | every competing hypothesis that is **not equivalent on this piece's own interval** (6.1; any offset or ratio, including other pieces' hypotheses) scores at most half this piece's score on that interval | ambiguous (more than one plausible explanation) |
| G7 null | this piece's score at least 2x the best null score (below) | no better than chance |
| G8 clean | `Lost` pictures at most 2 % of the overlap's pictures; flicker at most 30 % of each side's scanned time there; decoded count equals packet-index count | strobing, or scan unreliable |
| G9 stable | no local excursion (every run of 5 consecutive matched pairs has a median residual within 0.5 τ of the overall median), and for ordinal cadence every residual ≤ 0.5 τ (6.5) | residuals not stable: drift or a local excursion |
| G10 valid | the alignment passes the kind-specific, range-scoped validation in section 9 | alignment not valid for this kind |

**Null (G7) comparability.** Each null trial repeats the identical pipeline on the same
inputs with B's gaps shuffled: the same ratio set `R`, offset range, bins `τ`, tolerances,
deduplication, assignment, and coverage restrictions, over the **piece's A interval and its
projected B interval**. Gaps are shuffled **within each scanned interval** of B, preserving
the event count per interval and the gap multiset, with a fixed seed derived from the file
identities and the detector version (so reruns agree). The null score is the best
single-hypothesis assignment weight on that interval. 500 trials. A metronome shuffles to
itself, so G7 and G5 both fail. A repeated sequence gives two non-equivalent equal peaks, so
G6 fails. A long static scene fails G1 and G5.

**Confidence value.** For each gate, `margin = value / (2 × threshold)` (inverted for upper
bounds; pass/fail gates count 1 or 0), capped at 1. `confidence = min over gates`, so
`confidence ≥ 0.5` exactly when every gate passes, and the number reads as how far past the
bar. When a gate fails the UI says **"Low confidence, nothing proposed: <first failing
message>"**, and still shows the detected events and best candidates as diagnostics, labelled
as not a suggestion. There is no randomness and no best-guess path.

Known limits: ambiguity is only visible in the data scanned, so a sequence repeated outside
the scanned windows cannot be detected. No synthetic trial establishes a false-positive rate
on real releases; the owner's verification includes unrelated pairs (section 12).

> **Proposed amendment (PR #92), pending owner acceptance.** Gates:
>
> - G5 also needs at least 5 gaps, counting only gaps observed throughout on both sides.
> - G6 also votes on the piece's own events against all of B's, with no 6-pair minimum. G7
>   has no minimum either, shuffles within the compared scanned intervals, and may stop once
>   the piece has failed.
> - G9 also includes the check of the selected pictures (amendment to 6.5 and 6.6).
> - Unresolved measurements have no position; they are judged once against the whole file.
> - G8 goes through the applied mapping: loss is a share of pictures, flicker a share of
>   time. A side that flickers for over 30 % of its whole scanned time proposes nothing.
>
> Input bounds: picture rates from 1 to 1,000; packet intervals finite, ordered and of
> positive length; the offset histogram at most 2^22 bins (about 48 hours of event span on
> the two sides together at 24 fps). Over any of these, nothing is proposed, with the reason.

## 8. Drift, edits, boundaries

Pieces from 6.3 are labelled:

- `edit`: adjacent pieces with the same ratio and an offset step of at least 2τ. The step
  size is reported (B has extra content, or A does).
- `drift`: a piece whose slope estimate has `|s| − 2σ_s > 0`, or a series of short pieces
  whose offsets move monotonically. Shown as an **estimate** (6.4); the envelope rule (6.5)
  decides whether it is proposed.
- Other regions: `long gap` (over `Q_max` of scanned time, excluding holes, such as a long take, a dialogue scene or a credits
  roll), `unmatched` (events present, none lines up: different content), `hole` (not
  scanned).

**One rule for boundaries.** Every uncertain boundary and every split stretch (a gap over
`Q_max` of scanned time, excluding holes, the stretch between two hypotheses) lies **outside every Range**. A Range is one
piece's hull and so can never contain one. Inside a Range only `hole` and `quiet` stretches
remain (bridged gaps of at most `Q_max` of scanned time), and the mapping applies there flagged
`UNVERIFIED`, because the same alignment holds on both sides. Outside the Range there is no
mapping (section 9).

A piece-wise result cannot be expressed as one global assertion, so accepting applies one
piece with its Range. Only when one piece covers every scanned window, including both
verification windows, does the result read "consistent across the scanned parts of the
file". That is evidence, not proof: an unscanned stretch could hide an edit, and a
same-duration replacement is invisible by construction.

## 9. Alignment kinds, validation, application, and the interface needed from #18

The current `FrameAlignment` is one global **cadence assertion** (picture-for-picture,
constant rate, no inserted or repeated content). `Validate` checks the **whole** supplied
grid and allows only 1.1 ms of accumulated error, so it rejects variable frame rate and any
drift, and it is wrong for wall-time variants. Resetting the grid origin to a range start
does not remove drift: 200 ppm is about 12 ms over 60 s, and the note does not claim the
existing validator accepts it. This feature therefore needs two kinds, a range, and an
explicit rule for drift per kind. The kinds and range are `internal/sync` changes that
overlap #18's files, so they are a requirement on #18 or a coordinated separate change
(open question 2).

**Kind A: timestamp offset** (`r = 1`, including native or resampled 25 fps against 23.976,
where ordinal mapping would be wrong). Content time maps by PTS plus the offset (the
existing `Source.Offset` model): a mapping, no cadence assertion. Drift is tolerated **only
as far as the 6.5 envelope allows**, and the Range is the matched hull with no
extrapolation. Validation: finite values, anchors are frame starts (the existing 1.1 ms
tolerance), and the Range lies inside **source timeline coverage** (each file's packet-index
timeline), not inside measurement coverage, because holes are allowed. No grid-uniformity
check, so a VFR timeline is fine.

**Kind B: ordinal cadence** (`r = fpsA/fpsB ≠ 1`). The existing assertion. **Drift is
refused:** the envelope rule applies at `0.5 τ`, and the existing grid checks must pass over
the Range: `Validate` scoped to frames whose start lies in the Range on each side (B's
Range is A's Range projected through the mapping, ±1 s), with the ordinal origin at the
first frame in the Range and the 1.1 ms tolerance unchanged. A file whose own timestamps
drift or go variable over the Range (an F4 variant on a retimed pair) therefore fails G10
and nothing is proposed. The unscoped path is unchanged for manual anchors.

```go
type Alignment struct {
    Kind     Kind        // TimestampOffset or OrdinalCadence
    Anchors  [2]float64  // landed frame starts, both kinds
    Cadences [2]float64  // OrdinalCadence only, from the packet index
    Range    [2]float64  // one A interval where the mapping is defined; zero = unscoped (manual)
    Verified []Interval  // A intervals backed by matched events in scanned windows (status only)
    Drift    float64     // estimated slope in ppm, display only (Kind A)
}

type AlignControl interface {
    Apply(a Alignment) error              // validates, lands both cores on the anchors,
                                          // replaces the alignment atomically; on error the
                                          // previous alignment is unchanged
    Preview(aPTS, bPTS float64) error     // seek both cores, paused, to one pair without
                                          // changing the committed alignment
    CancelPreview()
    Revert() error                        // restore the alignment before the last Apply
    State() AlignState                    // kind, anchors, range, paused PTS per side
}
```

**Outside the Range.** A real scoped contract, not a warning string: `Target` and `Matches`
return `valid = false` for A positions outside `Range`, including every uncertain boundary
and split stretch. That is ADR 0002 item 4's "no matching frame" state, extended from
missing coverage to a missing alignment: B holds the nearest boundary frame, the strip says
`NO MATCH OUTSIDE ALIGNED RANGE`, and the position is never counted as a sync match.
Playing from outside into the Range re-engages the mapping at the first picture inside it.
Inside the Range, a `hole` or `quiet` stretch maps and shows `UNVERIFIED`. The user can
re-run the scan from the new position or accept another piece, which replaces the first
(`Revert` restores it). Reconciling this with ADR 0002 item 4 is open question 7.

What #18 must provide (requirements, not shapes):

1. Anchor setting from explicit anchor PTS (not only the current paused pictures), for
   timestamp offset and ordinal cadence, with cadences from the packet index (overridable).
2. Exact landings: the applied anchors are the actual landed frame starts (the existing
   "anchors = actual" step).
3. A non-committing preview and a one-level revert.
4. The two kinds, the Range, `valid = false` outside it, and range-scoped validation.
5. Read access to packet-index frame timelines and native rates.

**Nothing applies automatically.** A scan completing never calls `Apply`. The only caller is
the user's accept action (test T7).

> **Proposed amendment (PR #92), pending owner acceptance.** Labels and naming (sections 8 and 9): the field sketched as `Verified` is `Consistent`
> (measured and landmark-consistent, not picture-exact). Besides `hole` and `quiet`, stretches
> inside a Range can be `unbacked`, `lost`, `unseen change`, `flicker`, `contradicted` or
> `another picture` or `busy`. One contrary event on each side, or two on one side, labels a stretch
> `contradicted` without splitting.

## 10. In-app evidence before accepting

The widget layer is provisional (ADR 0002 item 7), so this uses the existing GL strip, which
draws rectangles and a fixed bitmap glyph set. **Review mode** opens when a scan ends and is
the only way to reach Accept, so the evidence is always on screen:

- **Event timeline (graphical, no font).** Two rows in the strip, A above and B below, over
  the scanned time range. Event ticks: hard events solid, gradual events dim. Matched pairs
  are joined by a line coloured by piece, unmatched events are dim, holes and `quiet`
  stretches are hatched, uncertain boundaries and split stretches are marked as outside any
  Range, the Range is bracketed, the current pair is highlighted.
- **Pair navigator.** Left/Right (or `[` and `]`) step through matched pairs, with a
  preview seek (`Preview`) of both cores, paused, to that pair. The user sees the actual
  pictures at each matched event in the normal wipe, A/B or side-by-side surface, which is
  the strongest evidence available.
- **Readout (bitmap glyphs).** For the current pair: kind, A time, B time, residual in
  pictures, and a piece marker; and a line for confidence, matched count, span, ratio
  label, drift estimate in ppm (marked as an estimate), Range, and the first failing gate
  when there is no suggestion. The strip grows for review mode and the glyph table needs a
  few more characters (`: / + %` and some letters). Neither touches the panel FBO sizes.
- **Keys.** Enter accepts the piece under the playhead (or the highlighted one), Esc
  dismisses and restores positions, `Tab` cycles pieces. A text table of the same data goes
  to `--debug` output as well, but it is secondary, not the evidence view.

When the widget layer lands, this view is replaced by a table with the same data.

> **First version (#88).** Text only, in the existing strip: the graphical event
> timeline is left out. Keys are S (suggest, next suggestion), N and P (cuts), Enter
> (accept) and Backspace (go back); Escape still quits.

## 11. Synthetic fixtures needed

`internal/testmedia` already has: shot lists with hard cuts, dissolves, fades through black, a
single-picture flash, a pan trap, a `Near` cut (24 levels), `Only`/`TrimB` edits,
rate-independent timing in seconds, `Truth`, and `CadenceVariant` (retimed25 and resampled25).
New, all generated at test time and never committed:

| # | Fixture | Purpose |
| --- | --- | --- |
| F1 | `Grade` on `ShotList` (gamma, contrast, brightness, full vs limited range, optional letterbox pad and a crop that removes an edge object), applied before the code band so IDs stay decodable | different grade and crop. The generator hash already covers the whole list |
| F2 | An opening shot with `Only` set at index 0, and an A-only tail (confirm `plan` accepts it; fix if not) | different openings and credits |
| F3 | Pattern lists: metronome (equal gaps), sparse (at most 4 cuts in 10 min), static (one long shot, 2 events), strobe (alternating pictures at 8 Hz for 20 s), repeated (a 5-minute pattern twice), slow regular editing (a cut every 4 s) | the no-proposal cases and the regular-events rule at differing rates |
| F4 | `DriftVariant`: a **re-encode** (ffmpeg `setpts` is a filter, so the output is rewritten, FFV1 as `CadenceVariant` does) where timestamps from picture K onward run at `(1+d)`, VFR timeline; d = 0.02 % and d = 0.2 %, each applied to a wall-time pair and to a retimed pair | drift per kind: bounded Kind A, refusal, and Kind B refusal |
| F5 | A stream-copy remux with `-output_ts_offset` (nonzero container start) | offsets are in PTS |
| F6 | Unrelated lists (different looks and timings) | false-positive trials |
| F7 | Flash variants: a flash of 1, 2 and 3 pictures; a bright look (small rise, large fall) and a dark look (large rise, small fall); a return edge below the candidate threshold; a linear decay (`0, 100, 80, 60, 40, 20, 0`) and a plateau-then-decay; a dark dropout | plateau and decay rules, section 4 |
| F8 | Close cuts: pairs of cuts 3, 2 and 1 pictures apart, with and without the level returning; a cut blended over two pictures with a weak first picture | cluster and flash boundary |
| F9 | `Twin` looks: two shots with equal mean luma and strongly different layout (halves swapped), joined by a hard cut and by a dissolve | equal-mean cut and dissolve |
| F10 | Edit lists: two 5-minute halves joined with a 1 s insertion (equal-strength pieces); a 50/50 split; two matching halves under one offset separated by 3 minutes, by 150 s, by 100 s, and by 45 s of event-free static; two pieces with different offsets separated by event-free static | splitting, `quiet`, and boundaries |

The grade-and-rate pair for the main test is A at 24000/1001 and B from the same list with
F1 grade, at 25 fps in three ways: native 25 fps generation and `CadenceVariant` resampled
(wall-time correspondence, `r = 1`, timestamp offset), and `CadenceVariant` retimed
(picture-for-picture, `r = (24000/1001) / 25`, about 0.959, ordinal cadence). Unit-test
lists use small frames (160x90 minimum) and 5–10 minutes. Real-size runs use the existing
`FRANKENMUX_LONG_DIR` convention.

## 12. Test plan

Evidence levels per [validation](../validation.md).

- **T1 detector unit tests**, no ffmpeg: synthetic sample streams. A hard cut; a blended cut
  with a weak first picture (timestamp is the first changed picture); a flash of 1, 2 and
  **3 pictures**; flashes with **equal** and **unequal** rise and fall, in both orders, and a
  flash whose return edge is **below the candidate threshold**; a linear decaying flash (`0, 100, 80, 60, 40, 20, 0`) and a plateau-then-decay; a dark
  dropout (timestamp is its **first, falling** edge); cuts 3 pictures apart where the level
  does not return (two cuts) and where it does (one flash, as documented); cuts 2 and 1
  pictures apart (merged, with the `merged` count); an equal-strength tie; a fade; a
  dissolve; an **equal-mean dissolve** (found as a gradual event) and an equal-mean hard cut
  (a cut, never a flash); noise at several sigmas; a static scene; flicker; regular editing
  at 3 rates; a `lost` span (no differencing across it, adjacent events `Approx`); the relax
  step; and coverage-mask and generation bookkeeping.
- **T2 matcher unit tests**, event lists only, seeded: recovers the piece's offset for pure
  offset, both nominal ratios, a subsequence (60 s extra at each end, 20 % of events
  dropped per side, 5 % spurious), ±1-picture jitter. **Assignment:** a chain that must
  skip crossing candidate pairs stays strictly increasing and one-to-one, with the stated
  tie-breaks (run twice for determinism), and has no distance limit. **Hypotheses:** two
  adjacent bins of one ratio merge; two 24 vs 23.976 hypotheses are equivalent on a short
  piece and not on a long one, evaluated per piece, so a hypothesis one piece needs is not
  discarded by another; a repeated sequence still trips G6. **Splitting:** two
  equal-strength edit pieces (a 1 s insertion; G6 passes per piece and the global peaks do
  not reject); a 50/50 split (G3 per piece); **eight strong matches, a 3-minute event-free
  stretch, eight more under the same hypothesis** (split, both pieces propose, the stretch
  is outside both Ranges); the same with a **45 s** stretch (one piece, `quiet`, `UNVERIFIED`
  inside, one Range); **an ordinary 150 s take with matching events on both sides under one
  hypothesis** (an explicit split at `Q_max`, two pieces, the take outside both Ranges) and
  a 100 s take (bridged, one piece); and a piece that fails and is resegmented once.
  **Staged coverage:** three windows with holes, one hypothesis, no G8 failure, `hole`
  labels and `Verified` intervals correct; `lost` pictures injected inside a window counted
  by G8 and not confused with holes. **Envelope (Kind A):** a hull of about 160 s with 200
  ppm drift is accepted (every residual within τ of the applied mapping) and the slope is
  shown as an estimate; a hull of 600 s with the same drift is refused; a **smooth,
  symmetric excursion with zero fitted slope** and a **local excursion** (five consecutive
  matched pairs shifted by 1.5 τ, and another run shifted by 0.7 τ) are refused by G4/G9;
  0.2 % drift is refused; Range equals the matched hull exactly, never beyond it. **Kind
  B:** the same drift on a retimed pair gives no proposal, and a 0.7 τ residual is refused
  at `0.5 τ`. **Anchor order (6.6):** the provisional anchor is the median pair; a playhead
  **near an endpoint** picks the endpoint pair, the envelope is re-run, and when that pair's
  residual makes another pair exceed τ the median anchor is used and reported; when the
  landed anchors fail the re-check, `Apply` errors and nothing changes. A no-proposal table
  has one case per gate G1–G10, asserting no suggestion and the reason. A loop of 1,000
  seeded unrelated pairs must give 0 false proposals. That bounds the false rate only to
  about 0.3 % (rule of three), and the test name says so.
- **T3 fixture end to end** (`unit-tested`): the section 11 pair. A test-only reference
  extractor (ffmpeg gray 16x9 rawvideo, PTS from the packet index) feeds the same detect and
  match code. Assertions: against **Truth**, detected hard events equal `Truth.Cuts` and
  `Truth.Flashes` exactly (including `Near`, the `Twin` cut, and F7/F8 cases; pan trap and
  gradual ranges produce **no hard events**); the anchor pair's burned-in IDs, decoded with
  `DecodeFrameIndex`, correspond within **one picture of the slower grid**; the fitted
  `r` is `1` for the native-25 and resampled variants (kind: timestamp offset) and
  `fpsA/fpsB` **only** for the retimed variant (kind: ordinal cadence); each of grade
  gamma 0.8, contrast 0.85, limited range, letterbox and the crop passes; F5's container
  offset does not change the result.
- **T4 negatives end to end:** metronome, sparse, static, strobe, repeated, slow regular
  editing, and unrelated lists each give no suggestion with the expected gate.
- **T5 edits and drift:** `Only`/`TrimB` mid-file gives two pieces with the offset step
  within one picture. **Drift per kind:** F4 d = 0.02 % on a **wall-time pair** (native or
  resampled 25 fps against 23.976) is accepted as Kind A for a short hull and refused for a
  hull long enough that a residual exceeds τ; d = 0.2 % on the same pair is refused; F4 on a
  **retimed pair** is refused for Kind B (G10 on the grid, or G9), and a retimed pair
  **without** drift and with uniform grids is accepted as Kind B. An opening-only
  difference gives one piece with an `unmatched` region.
- **T6 GL measurement** (`runtime-linux`, existing GUI harness): play the fixtures through
  the native renderer at 1x and at scan speed. Both extractors are compared **against
  Truth** (the extractor sees decoded Y, the GL path sees display codes, so sample
  equivalence is not presumed). The two are also compared with each other with stated
  allowed differences: every hard event with `M` at least twice the threshold must appear in
  both at the same picture (±1 picture only inside a blended-cut cluster); events within 20 %
  of the threshold, gradual events, and clipped HDR flashes may differ. At scan speed the
  GL path may lose pictures only as flagged `lost` spans. **Scan stress:** while a scan runs,
  issue a stream of control calls and a Cancel, and record `call()` latency, Cancel to paused
  latency, restoration to the saved landing, an EOF window, and a forced decoder error.
  Record the S1 cost numbers. Repeat on Windows (`runtime-windows`, including the
  `defer_paced` path).
- **T7 acceptance path** (unit, fake `AlignControl`): a completed scan never calls `Apply`;
  accept calls it once with the chosen piece's kind, anchors and Range; an error leaves
  state unchanged; `Revert` restores it. **Range semantics:** `Target` and `Matches` return
  `valid = false` one picture before the Range start and after its end, and on every
  uncertain boundary and split stretch; they return `valid = true` on the first and last
  picture inside; playing from outside into the Range re-engages the mapping at the first
  picture inside it (and not before); inside a `hole` or `quiet` stretch they are valid and
  flagged `UNVERIFIED`; an unscoped (manual) alignment behaves as today.
- **T8 owner-verified** on a real pair, including a PAL speed-up pair, by stepping the matched
  pairs in review mode; and on **deliberately unrelated pairs** (different films) to
  confirm nothing is proposed. Synthetic trials do not establish a real-release
  false-positive rate.

## 13. Out of scope

- The picture is never normalised, brightness-matched or otherwise adjusted for display.
- A suggestion never authorizes retiming, frame-rate conversion or merging. It sets only
  the viewing alignment.
- Audio-based sync; applying offsets to staged or combined output; a free speed-ratio search
  (first version, section 6.4).

## 14. Open questions for the owner

Proposed defaults, accepted by approving this note: staged windows with a "scan whole file"
action (section 5); session-only signatures in the first version, with a persisted version
keyed on the measurement profile, dimensions and implementation versions later; flagged HDR
suggestions allowed when enough unclipped landmarks survive the gates (no HDR brightness or
accuracy claim); conservative flicker and montage exclusion, including slowly paced regular
editing, tested at differing rates.

1. **Measurement constraint.** The product path uses the two existing playback cores, with
   no additional decoder: passive measurement, plus scan-by-playing, which re-decodes the
   requested windows at speed. If spike S1 shows scan-by-playing cannot run fast or
   frame-exact enough, should the feature fall back to passive measurement only (reporting
   insufficient coverage plainly), or do you grant an exception for a background `ffmpeg`
   low-resolution scan (a second decode)?
2. **Scoped alignment contract.** Piece-wise results and drift need `internal/sync` to carry
   an alignment kind (timestamp offset or ordinal cadence), one Range outside which the
   mapping is "no matching frame", and range-scoped grid validation. Timestamp offset tolerates
   drift only while every matched residual stays within one picture of the applied mapping, with
   no extrapolation beyond the matched events. Ordinal cadence refuses drift (half a picture)
   and any non-uniform file grid.
   Do you accept that contract, and should it land inside #18 or as a separate coordinated
   change? If not, the alternative is to refuse piece-wise and drifting results entirely and
   propose only when one alignment covers every scanned part.
3. **Unverified stretches inside a Range.** A Range is the matched hull. It may contain holes in the
   scan, and gaps of up to 2 minutes of scanned time between matched events, when the same alignment holds on
   both sides. Those stretches
   map but are flagged UNVERIFIED. Any longer gap of scanned time (holes excluded), even an ordinary long take, and any
   hypothesis change split the result and lie outside every Range. Is that the right
   trade, or should a Range stop at every unverified stretch (safer, but then a staged scan
   rarely yields a usable Range)?
4. **Thresholds.** The gate values (8 matched hard events, 60 s span, 2x over chance, 2:1
   over the runner-up), the 2-minute gap limit, and the residual envelope (one picture for
   timestamp offset, half a picture for ordinal) are experimental. Do you agree to treat them as starting values, fix them
   after the fixture runs, and require your review of the tuning results (including
   unrelated real pairs) before the feature is enabled by default?
5. **Speed ratios.** The first version tries only `1` and `fpsA/fpsB` and refuses everything
   else, showing a slope as a diagnostic only. Frame rates alone do not tell a retimed pair
   from a wall-time one, so the events decide. Do you have pairs whose speed differs for
   another reason (a pitch-corrected slow-down, a different telecine) that this would
   refuse?
6. **Review view.** Is the strip-based view acceptable until the widget layer lands: a
   graphical two-row event timeline, a pair navigator that previews both cores at each
   matched pair, and a bitmap-glyph readout, with a larger strip in review mode and a few
   added glyphs?
7. **ADR.** Scan state, threading and restoration are recorded in this note, and using the
   same two cores does not by itself amend ADR 0002. The scoped alignment (question 2)
   changes the validity semantics of ADR 0002 item 4 ("no matching frame"): an outside-Range
   position is the same state, now caused by a missing alignment as well as missing
   coverage. Do you want ADR 0002 amended, or the decision recorded in #18's PR?

### Decisions (owner, 2026-11-20)

The proposed defaults above are accepted, and the questions are decided as follows.

1. **Measurement constraint:** no second decoder. If S1 shows scan-by-playing cannot run
   fast or frame-exact enough, the feature falls back to passive measurement only and reports
   insufficient coverage plainly. A background `ffmpeg` scan can be reconsidered later with
   S1's numbers.
2. **Scoped alignment contract:** accepted as written. #18 has already merged, so it lands
   as a separate coordinated change in `internal/sync`, with its own issue (risk/high).
3. **Unverified stretches:** accepted. Gaps of scanned time up to 2 minutes stay inside a
   Range and are flagged UNVERIFIED; longer gaps and hypothesis changes split the result.
4. **Thresholds:** starting values only. They are fixed after the fixture runs, and the
   owner reviews the tuning results, including unrelated real pairs, before the feature is
   enabled by default.
5. **Speed ratios:** the first version tries only `1` and `fpsA/fpsB`. A private audit of
   about 660 real mixed-rate pairs (kept out of the repo) found that about 97% are
   23.976/24, 23.976/25, 24/25, or film against 29.97/30 telecine. All of those fall under
   one of the two ratios. The remainder are mostly uncommon rates (for example an 18 fps
   silent-era transfer against 29.97, or 23.81 and 24.4 fps encodes). The first version
   refuses them with the slope diagnostic. A few of them become tuning cases for question 4.
6. **Review view:** the strip-based view is accepted until the widget layer (#51, #52)
   lands.
7. **ADR:** ADR 0002 item 4 is amended through its own ADR change, which gets the owner's
   approval and the contrarian review. It is not recorded only in an implementation PR.

## 15. Implementation slicing and the first spike

Each slice is its own issue, risk/high where it touches sync or native code, and starts only
after the owner marks it ready.

- **S1 spike (first, gates the product path):** GL reduction pass with fence-polled readback
  and bounded handoff; the scan contract in 3.2; scan speed, dropped and lost pictures at
  8x and 16x; render-owner stall; **control responsiveness and cancellation under scan**; the
  Windows `defer_paced` path. Output is an evidence doc, not product code. It is a plausible
  spike, not yet an established extraction path.
- **S1 gates.** These cannot be settled on paper. The product path (options 1 and 2 with
  scan-by-playing) is not accepted until S1 shows each one; any failure sends the feature to
  passive measurement only, or to question 1:
  1. Every rendered picture at 8x has a resolvable PTS or is flagged `lost`, and a late
     VO-drop notification never changes a PTS that was already resolved (or resolution is
     delayed until stable).
  2. The ring size (K = 4) and the fence polling meet **acceptance criteria fixed in the S1
     issue before any measurement**, so a bad result cannot satisfy the gate. Proposed
     values: added render-owner time per measured picture at most 1 ms at 1080p and 3 ms at
     4K (p99); at 8x, at most 1 % of rendered pictures lost at 1080p and zero unflagged
     losses at either size; the same on the Windows path with the deferral disabled. The
     measured numbers are recorded beside the criteria. (For passive measurement the 1 ms
     is changed to 3 ms: see "As built" in section 3.1.)
  3. A maximum scan speed with no unflagged lost pictures at 1080p and 4K, and whether
     `video-sync=desync` is required.
  4. Control latency and Cancel-to-paused latency meet the section 3.2 targets.
  5. 100 repeated scan, cancel, EOF and forced-error cycles restore both cores to their
     saved landings exactly.
- **P1 fixtures:** F1–F10 and their verification tests (`internal/testmedia`).
- **P2 core:** `internal/autoalign` detect, match, split, judge, with T1, T2 and the pure
  parts of T4.
- **P3 end to end:** the reference extractor and T3–T5.
- **P4 render:** the S1 measurement path, scan control, T6.
- **P5 alignment contract and app:** the kinds, Range and scoped validation (with #18),
  review mode, accept via #18, T7 and T8.
