# Status glossary

What the words in the comparison window mean. Each term below is one the wipe
prototype (`bin/frankenmux-wipe`) actually shows or prints. Press H or ? in the
window to print the hotkeys and the path to this file.

Film analogy used throughout: a source file is a reel. Each picture is a frame
on that reel. The status strip is like the frame counter and footage counter on a
projector, except these counters are estimates until proven otherwise.

## Status strip (three lines in the window: A, B, and the sync mode)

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
| PACKET INDEX FAILED: DECLARED CADENCE UNVERIFIED | The picture list could not be read and A and B have different frame rates, so the program keeps playing from the frame rates you declared on the command line without being able to check them. |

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
| B: no matching frame | Same as NO MATCH above. |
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
