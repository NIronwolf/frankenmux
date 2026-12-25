# 0004 — Scoped alignments and "no matching frame"

- **Status:** Accepted (owner, 2026-11-21, after the cross-family and contrarian reviews on
  PR #77). Amends item 4 of [ADR 0002](0002-gui-rendering-architecture.md).
- **Issue:** #68 (design note: [auto-alignment](../design/auto-alignment.md), section 9,
  decision 7; the contract itself is decision 2, implemented under #67)
- **Date:** 2026-11-21
- **Amended:** 2026-12-25, see [Amendment: automatic sync covers the whole film](#amendment-2026-12-25-automatic-sync-covers-the-whole-film)
  and [Note: scoped alignments removed](#note-2026-12-25-scoped-alignments-removed)

## Context

ADR 0002 item 4 says a "no matching frame" state is shown, never counted as a match. Today
it has one cause: A's position has no picture in B's timeline (B is shorter, or has a gap).

The auto-alignment design note accepts a **scoped alignment**: an alignment carries one
Range of A time where its mapping is defined. A piece-wise result (a release with an extra
scene, an edit, or a drift the alignment cannot cover) can only be applied for the piece
that was matched. Outside that Range there is no mapping, so no B picture can be named for
A's position. That is a second cause of the same state, and it changes what item 4 means.

## Decision

Item 4 is amended as follows. Everything else in item 4 is unchanged, except where
point 3 names an exception.

1. **"No matching frame" has two causes.** A's position has no picture in B's timeline
   (missing coverage, as before), **or** A's position is outside the active alignment's
   Range (missing alignment).
2. **It is the same state with the same handling.** The position is never counted as a sync
   match or a mismatch, and it is not part of the ±0 / e = 0 budget. In `internal/sync`,
   `Target` and `Matches` return `valid = false` for both causes. Point 5 says who else
   must follow, and point 6 says what is held and when the mapping resumes.
3. **What does not change, and the one validation exception.**
   - Unscoped alignments (manual anchor, the existing cadence assertion) carry a
     whole-file Range, so they never see the new cause. Their semantics and
     `FrameAlignment.Validate` are unchanged, and it still checks the whole supplied grid.
   - Timestamp and anchored semantics are the same, and drift is still refused for ordinal
     cadence.
   - Coverage, identity, bounded repair (one paired transaction per episode), the playback
     budget, A as the reference clock, and "never step both" are untouched.
   - **Exception: scoped ordinal assertions.** The accepted contract (design note
     [section 9](../design/auto-alignment.md), decision 2; implemented under #67)
     validates a scoped ordinal alignment only over the frames inside its Range (B's side is
     A's Range projected through the mapping, ±1 s, with the ordinal origin at the first
     frame in the Range). A scoped assertion may therefore be accepted for files that the
     whole-grid check rejects, when the non-uniform part lies outside the Range. Drift
     refusal inside that validated span is unchanged. Timestamp-offset alignments have no
     grid-uniformity check, as in the design. This ADR does not change that contract. It
     records that "validity rules unchanged" holds for unscoped modes only.
4. **How the UI tells the causes apart.** One state, one label family, a more specific
   reason. The existing `NO MATCH` / `B: no matching frame` text stays for missing coverage.
   Outside the Range the strip adds the reason: `NO MATCH OUTSIDE ALIGNED RANGE`. The
   counters keep one "No matching frame samples" column, because neither cause is a sync
   result. Inside a Range, a hole or quiet stretch still maps and is flagged `UNVERIFIED`.
   That flag is separate from this state.
5. **Every consumer must apply the same Range gate.** Changing `Target` and `Matches` is not
   enough. These paths compute coverage on their own today, and #67 must route each through
   the Range:
   - **Budget and pair health** (`BudgetMatches`, `BudgetGate`, `PairHealth.Observe`): an
     outside-Range position returns `valid = false` and is excluded from the budget
     numerator and denominator, as missing coverage is.
   - **Measurement** (render sampling, truth timelines and offsets): an outside-Range
     sample, even one B has a picture for, is counted only as "no matching frame". It is
     never scored as a match or a mismatch.
   - **Counters:** the sample goes to the one no-match counter and to no other.
   - **Presentation:** the follower holds and shows the outside state (point 6) instead of
     seeking toward a covered picture.
   - **Repair and follower control:** an outside-Range position never triggers repair, and
     it does not start, extend or consume an episode. A repair already running keeps its
     bounded stages and its limit, but it must not seek the follower to or past the held
     boundary frame, or clear the hold, while A is outside the Range.
   - **Not merged:** invalid IDs, reference-control failures and identity mismatches are
     still reported on their own. Being outside the Range does not hide them, and they do not
     count as no-match samples.
6. **Boundary behavior of the follower.**
   - The Range is a closed interval of A frame starts, `[Range[0], Range[1]]`. The first
     and last matched picture are both inside, compared with the existing 1.1 ms
     frame-start tolerance.
   - Outside the Range, B **holds the mapped picture of the nearest active Range endpoint**:
     the mapping of `Range[0]` before the Range, of `Range[1]` after it. It is not a file
     endpoint, and it is not a picture extrapolated from the outside A position. `valid =
     false` alone cannot pick it, because existing targets clamp to B's file coverage, so
     the hold is a separate rule.
   - When A enters the Range, the mapping re-engages at the first in-Range picture, and B
     moves from the hold to that picture's mapping. When A leaves it, B holds the mapped
     last picture (the mapping of `Range[1]`).
   - Re-entry and exit must go through the same hold and re-entry rules as any other
     seek or play-through. Today's re-entry seeks and unpauses asynchronously, so it must
     not unpause the follower into the outside state, and it must not show a picture other
     than the held or the first mapped one.
   - #67 needs a playback test that crosses both edges: B holds outside the Range, resumes
     with the first mapped picture when A enters, and holds the mapped last picture when A
     leaves.

## Alternatives considered

These rationales are this ADR's analysis. The owner chose the scoped contract (design
note, decision 2) and an ADR change (decision 7).

- **Refuse piece-wise and drifting results entirely**, proposing only when one alignment
  covers every scanned part. Item 4 would then need no change. Not selected: the owner
  accepted the scoped contract. In our analysis it would give nothing for releases with an
  extra scene, or with a drift of at most one picture.
- **Record the change only in the implementation PR.** Not selected: the owner chose an
  ADR amendment. Item 4 is a validity rule the sync budget depends on, and a reader of
  ADR 0002 alone would not find the second cause.
- **A new, separate state for "outside the alignment".** Not selected. A distinct state
  would not by itself need its own counters or budget rule, since both could share one
  policy. It would add a state for consumers to handle, while the user-visible handling is
  identical. A single state with a more specific reason covers it.

## Consequences

- The "no matching frame" sample count can now rise because of an alignment choice, not only
  because of file content. A reader of a run's evidence must check the alignment's Range
  before reading a high count as a coverage problem.
- Accepting a piece makes the rest of A "no match" until the user accepts another piece,
  which replaces the first (`Revert` restores it). This is intended, and it costs the user
  one extra step on edited releases.
- `Target` and `Matches` need the Range in their input. Budget, pair health, measurement,
  counters, presentation, repair and follower control must also gate on it (decision
  point 5). Tests for #67 must show that outside-Range samples enter only the no-match
  count, neither budget denominator nor repair trigger, and that invalid-ID and
  reference-control failures are still reported. They must cover both causes, the boundary
  pictures (first and last matched frame, and the stretch between pieces) and the
  two-edge playback crossing in point 6.
- The implementation is a separate change, #67 (risk/high), touching `internal/sync` and
  the render consumers above.
  This ADR records the semantics only. No code changes with it, and nothing here has been
  validated at runtime.
- To revisit: if the single label proves confusing in the owner's review of the strip view,
  split the counters then. That would be a new amendment.

## Amendment 2026-12-25: automatic sync covers the whole film

Decided by the owner on 2026-12-25 for issue #103. A pair that is opened is synced by
itself within seconds. Four things change:

1. **A second decoder is allowed for short background reads.** The app may run ffmpeg
   next to the two playing cores to decode short, small stretches of both files. It
   only reads. Playback and controls never wait for it. ADR 0002's two playing cores and
   one GL context are unchanged.
2. **A confident sync is applied without asking.** Backspace undoes it, and a sync set
   by hand always wins over an automatic result that arrives later. When the pictures at
   the places compared do not support a sync, nothing is applied and the window says so.
   Suggestions from watched cuts (`--suggest-alignment`) are still reviewed first.
3. **It covers the whole film.** For this sync, points 5 and 6 above no longer hold B
   outside a matched Range: there is no such outside. The alignment (kind `WholeFilm`)
   carries a `TimeMap`: one speed, and a list of segments that each say from which A time
   on which offset applies. B follows from one segment to the next.
4. **B still shows no match where it has no picture:** before its start, after its end,
   and inside material only A has. That is the original meaning of the state in ADR 0002
   item 4, with the same handling (never scored, never repaired, B holds). One exception
   keeps playback smooth: over less than half a second of A-only material B is not held;
   the next repair puts it right.

Unchanged: scoped alignments (an accepted suggestion) keep their Range and points 1 to 6,
A is the reference clock, and a correction is one paired repair per episode. A repair is
also how playback follows a change of offset, so a change costs a short hitch.

The `TimeMap` is in seconds, not pictures, and is stored per pair of files, so later code
can place audio, commentary or subtitles of one release on the pictures of the other
(`render.LoadPairSync`). Preparing pairs ahead of time is not part of this decision.

## Note 2026-12-25: scoped alignments removed

Issue #106, approved by the owner on 2026-12-25, removed suggestions from watched cuts and,
with them, the only source of scoped alignments. "No matching frame" is back to one cause:
B has no picture for A's position. Points 1 to 6 no longer apply to a matched Range. What
stays is the handling of the state: never scored, never repaired, and B holds and re-enters
only after its seek has landed (point 6). Points 1 to 4 of the amendment above still hold,
except its mentions of `--suggest-alignment` and accepted suggestions.
