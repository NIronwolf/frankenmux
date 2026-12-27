# 0006: How a built file is checked before it counts

- **Status:** Accepted (2026-12-26)
- **Issue:** #174 (built in #150)
- **Date:** 2026-12-26

## Context

Once a built file is in its place, its originals may be deleted
([ADR 0005](0005-cleanup-of-originals.md)). A mistake in the file would then be permanent.
[Brief 08](../brief/08-combining-provenance.md) asks for a documented check of the copied
streams.

## Decision

A file counts as built only after all of this. If one step fails, the new file is deleted and
the person is told why. The originals are only read. [merge.md](../merge.md) has the details.

1. **Layout:** the right tracks in the right order, with their languages, titles, chapters,
   fonts and color information.
2. **Content:** the originals and the new file are read whole again. Every piece of picture,
   sound and subtitles that belongs in the new file must be identical to the original (by MD5),
   with nothing missing or added.
3. **Times:** every piece is within 2 ms of where the plan puts it.
4. **Playing:** three seconds are decoded at the start, middle and end, and around each cut in
   the sound. A complaint counts unless the original gives the same one.
5. **Damaged originals:** the build is refused if an original has errors in its structure or
   stops more than 2 seconds before its stated length.

## Alternatives considered

- **Only compare lengths and sizes:** quick, but misses lost or shifted pieces.
- **Decode the whole film:** takes much longer, and the content is already known to be identical.
- **SHA-256 instead of MD5:** protects against attackers. This check is about accidents.

## Consequences

- Each build reads all of its originals once more, which takes time on a network share.
- The check proves that the file follows the plan. It does **not** prove that the plan is right:
  if the sync is wrong, the file passes and is out of sync. A person has to look and listen.
- Damage inside a piece that keeps its length is copied and not reported. In a `.ts` file, which
  states no length, a cut at the end or small losses can also go unnoticed.
- Changing what is checked needs a new decision.
- Evidence still missing: builds on Windows, and a person listening to a built film.
