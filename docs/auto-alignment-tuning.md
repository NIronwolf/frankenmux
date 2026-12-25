# Auto-alignment tuning report

> **Superseded 2026-12-25:** quick sync (#103) replaced this and #106 removed the code; kept as a record.

Issue #86, for the owner review required by decision 4 of the
[design note](design/auto-alignment.md). No gate value changes here.

## In short

- On the F1-F10 fixtures there was **no wrong proposal**. Every related pair long enough to
  judge was proposed; every unrelated and patterned pair was refused, except one repeated
  case (below) where the proposal was correct.
- The fixtures are kind to the matcher: their 23.976/25 pairs pass. Over many random pairs,
  **mixed-rate pairs at wall time are mostly refused** when both sides' cut times are rounded
  to pictures, as real detection rounds them.
- Raising the G4 limit from 0.40 to **0.45** is safe on this evidence but recovers little on
  its own. Gate G9 then refuses the same pairs.

## What was run

`internal/autoalign/e2e_test.go` renders the fixtures at 160x90, decodes them with ffmpeg
(extractor, `extractor_test.go`: full-range gray, frame-code band
cropped, 16x9 block means, packet times), runs the core with default values and judges each
proposal by the burned-in frame IDs. "Error" is the largest distance, in pictures of the
slower rate, between the content of an A picture and of the B picture shown for it, over the
anchors, matched events and pictures called consistent. Over 1.05 fails.

Limits of this evidence: every picture is measured (the app only measures what was played),
the samples are decoded luma and not the renderer's readback, and no real media is involved.

```
go test ./internal/autoalign -run TestEndToEnd -v                      # CI: under 30 s on four cores
FRANKENMUX_E2E=all go test ./internal/autoalign -run TestEndToEnd -v   # every row below
FRANKENMUX_TUNING=1 go test ./internal/autoalign -run TestTuningG4 -v  # the G4 table, over 10 minutes
```

## Fixtures

| Fixture | Result | Why | Error (pictures) |
| --- | --- | --- | --- |
| F1 same file, B starts 10 s later | proposed | | 0.00 |
| F1 grades: gamma, contrast, brightness, full range, letterbox, crop | proposed (all six) | | 0.00 |
| F1 native 25 fps, graded | proposed, timestamp offset | | 0.99 |
| F1 resampled 25 fps, graded | proposed, timestamp offset | | 1.00 |
| F1 retimed 25 fps, graded | proposed, ordinal cadence | | 0.00 |
| F2 opening and tail only in A | proposed, offset -45 s | | 0.00 |
| F3 metronome, strobe, slow regular (also 24 against 25) | refused | G8: strobing or regular montage | |
| F3 sparse, static | refused | G1: too few events | |
| F3 one copy of the pattern against two | refused | G6: ambiguous | |
| F3 two copies against one | proposed | G6 only looks for rivals in B; one of the two right answers is offered | 0.00 |
| F4 resampled 25, drift 0.02 % and 0.2 % | proposed up to where the drift starts; 0.02 % also over the first 200 s | the drifted rest is not proposed | 1.00 |
| F4 retimed 25, drift 0.02 % and 0.2 % | proposed up to where the drift starts | the drifted rest is not proposed | 0.00 |
| F5 nonzero container start | proposed, offset 0 | | 0.00 |
| F6 unrelated, six pairs | refused | G1 or G2: too few events or matches | |
| F7 flashes (2 min) | refused | G7: score 20, best by chance 11, needs 2x | |
| F8 close cuts (85 s) | refused | G8: its shot lengths are near enough to even to count as montage | |
| F9 twins (28 s) | refused | G1: too few events | |
| F10 1 s insertion; 50/50 split; two offsets | proposed, two pieces | | 0.00 |
| F10 static 180 s and 150 s | proposed, two pieces | longer than the 2 minute gap limit | 0.00 |
| F10 static 100 s and 45 s | proposed, one piece | bridged | 0.00 |

Detection against truth:

- F2, F7 and F9 match exactly. F8 matches `CloseCase.Want` on all 14 events **with the
  montage rule switched off in the test**; with defaults the rule drops the whole list.
- F1 finds 49 of 50 events in every grade. The miss is the cut that ends the slow pan: half
  of the surrounding pictures are moving, which raises the local threshold above the cut.
  The test pins this one miss.

## G4: the RMS limit

A detector reports the first picture at or after a cut. At two rates both sides round, and
the difference of the two roundings has an RMS of about 0.40 picture (23.976/25) or 0.41
(23.976/24). The limit is 0.40.

Random related pairs (160 per cell, 7 minutes, fully measured) and unrelated pairs (2000 per
limit). "Both rounded" is the detector's timing; "one side rounded" moves A's rounded times
onto B's grid and is the easier model.

| G4 limit | 23.976/24 both | 23.976/25 both | 24/25 both | one side rounded (three rates) | unrelated proposed |
| --- | --- | --- | --- | --- | --- |
| 0.40 (now) | 11 | 50 | 57 | 160, 158, 158 | 0 |
| 0.42 | 12 | 59 | 64 | 160, 158, 158 | 0 |
| 0.45 | 12 | 63 | 68 | 160, 158, 158 | 0 |
| 0.50 | 12 | 63 | 69 | 160, 158, 158 | 0 |
| 0.60 | 12 | 63 | 69 | 160, 158, 158 | 0 |

No related proposal in any cell was wrong. Zero of 2000 bounds the false rate only to about
0.15 %, and unrelated pairs fail on match counts long before G4, so this says G4 is not what
protects against them.

**Recommendation: 0.45.** It is just above the rounding noise, and nothing is gained higher.

### Why detector-style timing gets so few

The earlier figure of 37 of 160 (`TestSeededSearch`, family `wall/first picture`, 23.976
against 24 and 25) reproduces. The cause is the two independent roundings: pair residuals
spread over up to two pictures instead of one. That trips G4, and also both halves of G9
(`FrameAlignment.CheckMatches` in `internal/sync`):

1. Every matched event must be within one picture of the line through the **anchor**, which
   is the median pair by time. If that pair happens to sit at one edge of the noise, pairs at
   the other edge are up to two pictures away. This is most of the refusals.
2. No run of 5 pairs may have a median more than half a picture from the overall median.
   With this much noise and about a hundred pairs, some run does by chance.

### Simplest fix (measured, not included)

At G4 0.45, with temporary local edits:

| Change | 23.976/24 | 23.976/25 | 24/25 | unrelated |
| --- | --- | --- | --- | --- |
| none | 12 | 63 | 68 | 0 of 2000 |
| at different rates, anchor on the pair whose residual is nearest the median | 44 | 111 | 110 | 0 of 2000 |
| the same, and the excursion run 9 pairs instead of 5 | 138 | 154 | 156 | 0 of 2000 |

No wrong proposal in either. The anchor change is a few lines in
`internal/autoalign/judge.go` and loosens nothing. The longer run does loosen a check: it
could let through a short local excursion (a few events shifted by under a picture), and the
core and `internal/sync` tests were not run against it. It needs its own issue.

## Smaller things, not worth work now

- G6 does not check B for a second match (two copies against one, above).
- A cut at the end of a slow pan can be missed.
- Evenly paced editing is dropped as montage; this is the designed tradeoff (F8 shows it).

## Still open for decision 4

Unrelated and related **real** pairs, run by the owner or locally on owner media, never
committed. Nothing here says anything about real releases.
