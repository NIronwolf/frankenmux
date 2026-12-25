# Status glossary

What the words in the comparison window mean. Each term below is one the wipe
prototype (`bin/frankenmux-wipe`) actually shows or prints. Press H or ? in the
window to print the hotkeys and the path to this file.

Film analogy used throughout: a source file is a reel. Each picture is a frame
on that reel. The status strip is like the frame counter and footage counter on a
projector, except these counters are estimates until proven otherwise.

## Status strip (four lines in the window: A, B, the sync mode, and messages)

The first two lines read like
`A PTS 12.500 INDEX 300 PACKET SERIAL EST 23.976 FPS PLAYING 1.000x (= 23.976)`
and `B PTS 12.500 INDEX 300 PACKET SERIAL EST 25.000 FPS PLAYING 0.959x (= 23.976)`.
The third reads like
`SYNC ANCHORED UNEQUAL CADENCE A 23.976 B 25.000 FPS ANCHORS A 12.500 B 12.500`.

| Term | Meaning |
| --- | --- |
| A, B | The two sources. A is the reference; B follows it. |
| PTS | Presentation timestamp: the time, in seconds from the start of that file, at which the picture on screen is meant to be shown. Think of the timecode on a reel, not a clock on the wall. |
| N FPS | The source's own picture rate (its native frame rate), read from the file's picture list once that is ready and from the container before. `?` means unknown. `N MEAN FPS` means the file's pictures are not at one steady rate, so N is only the average. |
| PLAYING Sx (= E) | The speed that side plays at as reported by the player, and the picture rate that works out to (native rate times speed). In the example, B is a 25 fps file played at 0.959x, so it shows 23.976 pictures a second, the same as A. `PLAYING ?` means the speed is not known yet. The window title shows the same readout as `B 25.000 fps · playing 0.959x (= 23.976)`. |
| SYNCED B 21.563 S LATER | The two files were synced by themselves when you opened them: each moment comes 21.563 seconds later in file B, at the point of the film you are at. The number changes along the way when one release has something cut or added. `AT 0.959x SPEED` means B is played at that speed to run along with A. Backspace undoes it. |
| SYNC TIMESTAMP | B follows A by timestamp. `B OFFSET s` appears when the pair you last set moved B's timeline by `s` seconds. |
| SYNC ANCHORED SAME CADENCE | A and B share one declared rate and are tied together at the two anchor pictures. |
| SYNC ANCHORED UNEQUAL CADENCE | A and B have different declared rates (for example 23.976 and 25, a PAL speed-up) and are tied together at the two anchor pictures; B plays at the speed that makes the pictures line up. |
| ANCHORS A x B y | The local timestamps of the two pictures declared to be the same moment. Set with Enter, by switching mode, by resuming or seeking after stepping, or with the `--aligned-frame-*` flags. |
| (OVERRIDE A), (OVERRIDE B) | That side's rate was set by hand (the R key or an `--aligned-fps*` flag) instead of read from its picture list. |
| INDEX | The picture's number counted from the start of the file, like a frame counter. `?` means no number could be worked out. |
| PACKET SERIAL EST | INDEX was counted from the file's own list of picture timestamps. It is still an estimate (EST): it is not read from the picture itself. |
| CFR EST | INDEX was calculated as time times frame rate, assuming a steady frame rate (CFR, constant frame rate). Used until the file's picture list is ready, so it can be off if the file's timing is irregular. |
| ALIGNING (UNVALIDATED) | You stepped or sought one side on its own. The pair is deliberately out of step and the program is not checking that A and B show the same content. Space resumes comparison using the pair you chose; Enter adopts it as the anchor and stays paused. |
| PAIR WAIT | The window is holding the last good picture pair while a seek, step or correction settles. |
| NO MATCH | B has no picture matching A's position, for example when B is shorter. |
| NO MATCH OUTSIDE ALIGNED RANGE | The alignment in force covers only part of A (a scoped alignment), and A is outside it. There is no mapping there, so B holds the mapped picture of the nearest end of that stretch, and the position is never counted as a match or a mismatch ([ADR 0004](decisions/0004-scoped-alignment-no-matching-frame.md)). |
| RANGE A x-y | The stretch of A, in local seconds, that a scoped alignment covers. Shown after the anchors. Setting an anchor by hand replaces it with the whole file. |
| REVIEW | You are looking at a suggested alignment. The pictures shown are a matched cut; the sync you had is unchanged until you press Enter. |
| SUGGESTED: B 3.000 S LATER - A 0:00:03 TO 0:01:24 | (Replaces the sync line during a review.) What Enter would apply: each moment comes 3 seconds later in file B, for that stretch of A. `B AT 0.959x SPEED` means B is played at that speed, picture for picture, as for a PAL speed-up. `1 OF 2 (S: NEXT)` means there are more suggestions. |
| UNVERIFIED 0:12:01 (in a review) | How much of that stretch has no evidence behind it, mostly parts you have not played. The same alignment is assumed to hold there. |
| SCORE 0.62 | How clearly the suggestion passed its weakest check: 0.50 just passed, 1.00 is the most. It is not a probability that the pictures match. |
| CUT 3 OF 25 SAME PICTURE? | Which matched cut is on screen. Your eyes decide whether both sides show the same picture. |
| UNVERIFIED STRETCH | You accepted a suggestion and A is in a part of it without evidence. The pair follows it all the same. |
| PACKET INDEX FAILED: DECLARED CADENCE UNVERIFIED | The picture list could not be read and A and B have different frame rates, so the program keeps playing from the frame rates you declared on the command line without being able to check them. |

The fourth line carries messages. While the picture list (the packet index) is
being read it shows the progress; a key that was refused or did something other
than expected replaces it for 5 seconds.

| Message | What it means |
| --- | --- |
| SYNCING - COMPARING THE TWO FILES 4 S | The program is comparing short stretches of both files to find out how they line up. You can already play and jump. |
| SYNCED - B 21.6 S LATER - CHECKING THE REST | B has just been put in place. The rest of the film is still being checked, so far from the start B can still be a few pictures out. |
| SYNCED - B 21.6 S LATER (- CHANGES ONCE / 2 TIMES) | The whole film is checked. `CHANGES` means the offset is not the same throughout; B follows each change by itself. |
| NOT SYNCED - THE TWO DO NOT LOOK LIKE THE SAME FILM | The pictures did not agree at enough places. Nothing was changed; line the two up by hand if they are the same film after all. |
| NOT SYNCED - COULD NOT READ BOTH FILES | Reading or decoding one of the files in the background failed. Nothing was changed; the console says why. |
| CHECKING RATES 3 S - ANCHORED SYNC NEEDS IT | The program is reading short stretches of each file's picture timestamps to measure its rate. This takes seconds, not a full read of the file. Anchored sync (M, R) becomes available when it ends. |
| RATES MEASURED - ANCHORED SYNC AVAILABLE (UNVERIFIED) | The quick check finished. Anchored sync works from the measured rates; the full scan is still running to verify them. |
| FULL SCAN (B) 42 S - ANCHORED SYNC UNVERIFIED UNTIL DONE | The background full read of file B's picture list has run for 42 seconds. It runs at low priority and slows down while the pair plays. |
| FULL SCAN DONE - ANCHORED SYNC VERIFIED | The full scan agreed with the measured rates. |
| FULL SCAN: TIMING DOES NOT FIT - BACK TO TIMESTAMP SYNC | The full scan showed that the anchored relation does not hold (the pictures are not on one steady rate). The window returned to timestamp sync with the pair on screen as the offset; the console says why. |
| RATES SAMPLED - NO FULL SCAN WILL RUN / FULL SCAN FAILED - RATES STAY UNVERIFIED | The full scan was switched off (`--no-full-scan`) or failed. The measured rates are used as they are. |
| A LABEL 23.81 IS 23.976 | File A says it runs at 23.81 pictures a second but its timestamps run at 23.976. The measured rate is used. |
| A ODD RATE 23.986 (LABEL 23.81) | File A runs at a steady rate that is not a standard one, so it drifts against a standard copy over the running time. The measured rate is used. |
| B DROPPED PICTURES: 20 - FIRST AT 240 S | Whole pictures are missing from file B (about 20, the first at 240 seconds). Counting pictures from an anchor slips by one at each. |
| A TIMING VARIABLE OR SPLICED | File A's pictures are not on one steady rate (a variable-rate or spliced file). Anchored sync is off for it unless you give a rate with R. |
| DRIFT 11.5 MS OVER FILM VS 23.976 | (Console only.) A steady rate a hair off the standard one; the drift is under a quarter picture, so the file is usable. |
| (UNVERIFIED), (SAMPLED) on the sync line | The anchored mode runs on measured rates the full scan has not confirmed yet (UNVERIFIED), or will not confirm (SAMPLED). |
| INDEXING PACKETS (A) 12 S - ANCHORED SYNC NEEDS IT | The picture list of file A (or B) has been read for 12 seconds so far. Anchored sync modes (M, R) cannot start until it is done. There is no percentage: the reader does not report one. |
| INDEX UNAVAILABLE - ANCHORED SYNC OFF | Reading the picture list failed. Anchored modes stay unavailable. |
| PACKET INDEX READY - ANCHORED SYNC AVAILABLE | The picture list finished loading. |
| WAIT: STILL INDEXING - SYNC UNCHANGED | You pressed M or R before the index was ready. Nothing changed and nothing is queued: press the key again once indexing is done. |
| SYNC UNCHANGED - (mode): (reason) | No sync mode could be used, for example `A RATE UNKNOWN - PRESS R` or `RATE DOES NOT FIT PACKETS`. |
| ANCHORED ... - SKIPPED (mode): (reason) | M passed over a mode that cannot be used and chose the next one, for example SAME CADENCE when the two rates differ. |
| SKIPPED 2 RATES THAT DO NOT FIT PACKETS | R stepped over rates that do not match the file's picture timing. |
| BRIGHTNESS MEASURING OFF - (reason) | The program stopped measuring the brightness of the pictures you play (used for alignment suggestions) for the rest of this session, because playback dropped pictures or could not keep up, or the graphics card was too slow. Playback itself is unaffected and what was measured so far is kept. `--no-brightness` never starts it. |
| NO SUGGESTION YET - (reason) - WATCH MORE OF BOTH FILES | S found too few cuts that line up in what you have played. Keep playing and press S again. |
| NO SUGGESTION - (reason) - TRY ANOTHER PART | The cuts seen fit more than one alignment, fit only roughly, or are too regular (or flicker), so none is offered. |
| SUGGESTIONS ARE OFF - START WITH --SUGGEST-ALIGNMENT | S does nothing until the program is started with that option. |
| ACCEPTED ... / SUGGESTION NOT USED ... / SYNC UNDONE ... / NOTHING TO GO BACK TO | What Enter or Backspace just did. |
| ANCHOR NEEDS PAUSE ... / NO CHAPTERS IN REFERENCE / REFERENCE DURATION UNAVAILABLE | Enter, the chapter keys or the number keys had nothing to act on. |

## Window title

Example: `playing | A PTS 12.500 | B PTS 12.500 | decoder requested no A none/yuv420p B none/yuv420p | sync timestamp | A 23.976 fps · playing 1.000x (= 23.976) | B 25.000 fps · playing 1.000x (= 25.000)`

| Term | Meaning |
| --- | --- |
| playing, paused | Whether the pair is running or stopped. |
| A PTS, B PTS | Same as PTS above, for the picture currently shown from each side. |
| decoder requested | The decoder you asked for with `--hwdec`: `no` is software decoding, `auto` lets the player use the graphics card when it can. |
| A name/format, B name/format | What each side actually uses: the hardware decoder name (`none` for software) and the pixel format of the picture. A request alone does not prove hardware decoding was used. |
| sync MODE ... B speed S | The active sync mode, the declared rates of A and B, the factor S B is sped up or slowed by to stay in step (like running one projector at a slightly different speed), and the anchors. |
| A X fps · playing Sx (= E), B ... | The same per-source readout as in the status strip. |
| anchors | The two pictures, one in A and one in B, that you declared to be the same moment (Enter in the window, or `--aligned-frame-a`, `--aligned-frame-b`). Everything else is lined up from them. |
| cadence | The rate pictures are shown, for example 24 or 23.976 per second. Different cadence between A and B is why they drift unless one is retimed. |
| SDR comparison only — brightness not trustworthy | At least one source is HDR (high dynamic range). The window shows standard dynamic range, so brightness and contrast of HDR sources are not to be trusted. |
| waiting for matching pair | The window is waiting for A and B to show matching pictures after a seek or step. |
| B: no matching frame | Same as NO MATCH above. When A is outside a scoped alignment's range it adds `(outside aligned range)`. |
| indexing — approximate frame mapping | The picture list is still being read in the background. Controls work, but INDEX is the CFR estimate until it finishes. |
| packet index unavailable — approximate frame mapping | Reading the picture list failed. INDEX stays an estimate. |
| playback cannot keep up — comparison not frame-accurate | Health warning. Two checks in a row, two seconds each, showed fewer than 80% of the expected pictures or two or more dropped. Treat sync results as unreliable until you pause or seek, which clears it. Also printed to the console as `playback_warning=...`. |

## Console lines (stdout)

| Term | Meaning |
| --- | --- |
| repair, repairs | When B drifts from A and stays off, the program pauses both, re-seeks both to A's position and restarts them. Each such correction is one repair. Printed as `repair reference=... follower=...` and counted as `repair_count`. |
| cannot_keep_up | In a measurement run's final summary, `true` if the playback cannot keep up warning appeared. |
| control warning | A key press that could not be carried out, for example chapter keys when the file has no chapters. |
| packet-index installed / packet-index warning | The picture list finished loading, or failed (with the reason). |
