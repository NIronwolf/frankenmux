# 0005: The app may mark and delete originals when asked

- **Status:** Accepted
- **Date:** 2026-12-25
- **Note:** the owner's decisions, in an agent's wording.

## Context

Until now nothing in the project was allowed to rename or delete a media file. The goal of
the app, though, is cleaning up: a person compares the releases of a film, keeps the best
parts, and no longer needs the rest.

## Decision

1. The app never changes what is inside a media file.
2. It renames or deletes a file only when the person asks for that exact file.
   *Added 2026-12-26, the owner's decision (issue 181):* one click may mark all files that are
   listed by name beside the button. Each is still checked by itself against the rules below; one
   that cannot be marked is named with the reason, and the others are marked.
3. **Marking** adds `.deleteme` to the end of the name. It can be undone, and a script
   outside the app can sweep marked files later.
4. **Deleting** is only possible for files already marked, from a separate list with the
   total size and one confirmation, never from the comparison screen.
   *Added 2026-12-26, the owner's decision (issue 181):* the comparison and the list of builds
   have a button that opens this list, limited to one title. Deleting itself stays there.
5. **One good release stays.** The last release of a film cannot be marked. A combined
   file made by the app counts as one, once it is built, checked and in its place; then
   all originals may go.
6. A file in a main library folder can only be marked once its replacement is built,
   checked and in place. Files in other folders, such as a recycling folder, can be
   marked during review.
   *Added 2026-12-25, the owner's decision (issue 123):* a version that wins as it is goes to
   the main library by a move, by copy and compare only when a move is not possible, and
   never over an existing file. It then counts as the replacement.
7. A file that an unfinished build still needs cannot be marked.
   *Added 2026-12-25, the owner's decision (issue 123):* that is every version something is
   kept from (its picture, a sound track, subtitles, commentary), from the moment it is chosen
   until the final file is built. Taking the choice back makes it markable again. It can be
   moved to the main library, and the choice goes with it.

## Consequences

- This replaces "never modify, move or delete media inputs" for the app, and the entry
  "Automatic deletion: disabled" in brief 04 stays true: nothing is deleted by itself.
- Library managers and media servers see a renamed file as missing. That is why point 6
  puts the replacement first.
- Agents and tests still never touch the owner's media. Clean-up is tested on generated
  files only.
