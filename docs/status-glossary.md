# Status glossary

What the words in the comparison window mean. Each term below is one the
program (`bin/frankenmux`) actually shows or prints. Press ? in the
window to show the keys.

Film analogy used throughout: a source file is a reel. Each picture is a frame
on that reel. The status strip is like the frame counter and footage counter on a
projector, except these counters are estimates until proven otherwise.

## Status strip (four lines in the window: A, B, the sync mode, and messages)

Only a build without the `imgui` tag and `--measure` runs show this strip. The ordinary window has
no strip: I shows the useful part of it in plain words in the lower corners of the picture, and
messages about a key appear over the picture. The terms below also explain those messages.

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
| SYNCED B 21.563 S LATER | The two files were synced by themselves when you opened them: each moment comes 21.563 seconds later in file B, at the point of the video you are at. The number changes along the way when one version has something cut or added. `AT 0.959x SPEED` means B is played at that speed to run along with A. Backspace undoes it. |
| SYNC TIMESTAMP | B follows A by timestamp. `B OFFSET s` appears when the pair you last set moved B's timeline by `s` seconds. |
| SYNC ANCHORED SAME CADENCE | A and B share one declared rate and are tied together at the two anchor pictures. |
| SYNC ANCHORED UNEQUAL CADENCE | A and B have different declared rates (for example 23.976 and 25, a PAL speed-up) and are tied together at the two anchor pictures; B plays at the speed that makes the pictures line up. |
| SOUND 3 OF 11 FROM VERSION 1 - DELAY 20.510 S | (Second line, in the sound panel.) The selected sound track, and how much later than its own file's time it is played, in seconds, nudge included. Negative is earlier. `NOT HEARD` means it is silent at the moment; the panel says why. |
| SUBTITLES 4 OF 5 FROM VERSION 2 - DELAY -3.000 S, SUBTITLES OFF | (Second line, in the subtitles panel.) The same for the selected subtitles. `NOT SHOWN` means there are none over the picture at the moment; the panel says why. |
| ANCHORS A x B y | The local timestamps of the two pictures declared to be the same moment. Set with Enter, by resuming or seeking after stepping, or with the `--aligned-frame-*` flags. |
| (OVERRIDE A), (OVERRIDE B) | That side's rate was set by hand (an `--aligned-fps*` flag) instead of read from its picture list. |
| INDEX | The picture's number counted from the start of the file, like a frame counter. `?` means no number could be worked out. |
| PACKET SERIAL EST | INDEX was counted from the file's own list of picture timestamps. It is still an estimate (EST): it is not read from the picture itself. |
| CFR EST | INDEX was calculated as time times frame rate, assuming a steady frame rate (CFR, constant frame rate). Used until the file's picture list is ready, so it can be off if the file's timing is irregular. |
| ALIGNING (UNVALIDATED) | You stepped or sought one side on its own. The pair is deliberately out of step and the program is not checking that A and B show the same content. Space resumes comparison using the pair you chose; Enter adopts it as the anchor and stays paused. |
| MOVING (NOT MATCHED) | The position bar is being dragged. Each side shows a picture near that place that is quick to reach, and the two can be different moments. Let the bar go and both sides match again. |
| PAIR WAIT | The window is holding the last good picture pair while a seek, step or correction settles. |
| NO MATCH | B has no picture matching A's position, for example when B is shorter or lacks a scene. B holds its last picture until it has one again. |
| PACKET INDEX FAILED: DECLARED CADENCE UNVERIFIED | The picture list could not be read and A and B have different frame rates, so the program keeps playing from the frame rates you declared on the command line without being able to check them. |

The fourth line starts with the size of the picture: `100%` is one screen pixel for each
pixel of file A. Messages follow. While the picture list (the packet index) is
being read it shows the progress; a key that was refused or did something other
than expected replaces it for 5 seconds.

| Message | What it means |
| --- | --- |
| SYNCING 40% (over the picture) | The program is comparing short stretches of both files to find out how they line up; 40% of the places are done. You can already play and jump. Once the third line says SYNCED, B is in place, but far from the start it can still be a few pictures out. |
| SYNCED - B 21.6 S LATER (over the picture) (- CHANGES ONCE / 2 TIMES) | The whole video is checked. `CHANGES` means the offset is not the same throughout; B follows each change by itself. |
| NOT SYNCED - THE TWO DO NOT LOOK LIKE THE SAME VIDEO | The pictures did not agree at enough places. Nothing was changed; line the two up by hand if they are the same video after all. Shown over the picture until you press a key, as is the next one. |
| NOT SYNCED - COULD NOT READ BOTH FILES | Reading or decoding one of the files in the background failed. Nothing was changed; the console says why. |
| CHECKING RATES 3 S | The program is reading short stretches of each file's picture timestamps to measure its rate. This takes seconds, not a full read of the file. |
| RATES MEASURED | The quick check finished. The full scan is still running to verify them. |
| FULL SCAN (B) 42 S | The background full read of file B's picture list has run for 42 seconds. It runs at low priority and slows down while the pair plays. |
| FULL SCAN DONE | The full scan agreed with the measured rates. |
| FULL SCAN: TIMING DOES NOT FIT - BACK TO TIMESTAMP SYNC | The full scan showed that the anchored relation does not hold (the pictures are not on one steady rate). The window returned to timestamp sync with the pair on screen as the offset; the console says why. |
| RATES SAMPLED - NO FULL SCAN WILL RUN / FULL SCAN FAILED - RATES STAY UNVERIFIED | The full scan was switched off (`--no-full-scan`) or failed. The measured rates are used as they are. |
| A LABEL 23.81 IS 23.976 | File A says it runs at 23.81 pictures a second but its timestamps run at 23.976. The measured rate is used. |
| A ODD RATE 23.986 (LABEL 23.81) | File A runs at a steady rate that is not a standard one, so it drifts against a standard copy over the running time. The measured rate is used. |
| B DROPPED PICTURES: 20 - FIRST AT 240 S | Whole pictures are missing from file B (about 20, the first at 240 seconds). Counting pictures from an anchor slips by one at each. |
| A TIMING VARIABLE OR SPLICED | File A's pictures are not on one steady rate (a variable-rate or spliced file). Anchored sync is off for it unless you give its rate with `--aligned-fps`. |
| DRIFT 11.5 MS OVER VIDEO VS 23.976 | (Console only.) A steady rate a hair off the standard one; the drift is under a quarter picture, so the file is usable. |
| (UNVERIFIED), (SAMPLED) on the sync line | The anchored mode runs on measured rates the full scan has not confirmed yet (UNVERIFIED), or will not confirm (SAMPLED). |
| INDEXING PACKETS (A) 12 S | The picture list of file A (or B) has been read for 12 seconds so far. There is no percentage: the reader does not report one. |
| INDEX UNAVAILABLE | Reading the picture list failed. Anchored modes stay unavailable. |
| PACKET INDEX READY | The picture list finished loading. |
| SYNC UNCHANGED - (mode): (reason) | No sync mode could be used, for example `A RATE UNKNOWN` or `RATE DOES NOT FIT PACKETS`. |
| RIGHT: LOADING 3, LEFT: LOADING 3 | (Over the picture.) Version 3 of the list is being opened for that side. The old picture stays until it is there. |
| RIGHT: 3 OF 8, LEFT: 3 OF 8, SWAPPED - RIGHT: 3 OF 8 | (Over the picture, only while the panel with the versions is hidden.) What is on that side now, or that the two changed places. |
| PICKED: 3 OF 8, PICK REMOVED | (Same.) You marked that version with G, or took the mark away. |
| SOUND 3 OF 11: VERSION 1 FRENCH - 10 MS LATER - KEPT | (Same, in the sound panel.) The sound track you selected, its nudge if it has one, and whether you keep it. |
| SUBTITLES 4 OF 5: VERSION 2 GERMAN - KEPT, SUBTITLES OFF | (Same, in the subtitles panel.) The subtitles you selected, or none. |
| SOUND OFF, SOUND ON, VOLUME 80% | (Over the picture.) M, - or = was pressed. |
| COULD NOT OPEN VERSION 3 | (Over the picture.) The file did not open, so the side shows what it showed before. |
| SYNC UNDONE - IT IS AS IT WAS BEFORE | (Over the picture.) Backspace took back the automatic sync, or the one you locked. |
| SYNC LOCKED - B 3.042 S LATER | (Over the picture.) You locked the pair on screen in manual sync mode. It holds for the whole video and is used again next time. |
| SYNC LOCKED - BUT NOT STORED FOR NEXT TIME | (Over the picture.) The lock holds now, but could not be saved. |
| B 3 pictures later (0.125 s) | (Between the manual sync buttons.) File B's picture is 3 pictures further on than the sync before would show. "Not moved" is that sync. |
| Both at 23.976 fps - picture for picture | (Same place, when the two picture rates differ.) The videos are matched picture by picture and both play at that rate, chosen with S or K. "Each video at its own speed" means they are matched by time instead. |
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
