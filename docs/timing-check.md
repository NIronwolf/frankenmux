# Picture timing: the sampled check and the full scan

Anchored sync needs to know each file's picture rate and where its pictures sit.
Reading every packet of a two-hour file takes about 200 s over Wi-Fi (11-19 s on a
10 Gbps link), so the window does not wait for it. Two reads feed the same result,
a compact `Grid` (`internal/sync/grid.go`):

| Read | Cost | Gives |
| --- | --- | --- |
| **Sampled check** (`internal/render/sampled.go`) | a few seconds, a few percent of the file's bytes | measured rate, grid origin, drift, a late first picture, whole-picture gaps seen inside the windows, a dropped-picture estimate when the container states a picture count |
| **Full scan** (background) | the whole file | the exact picture count, every gap and irregular interval with its position, the packet list for exact stepping and the measurement oracle |

## The sampled check

`ffprobe -read_intervals` reads 96 packets at 0 %, 10 % ... 90 % of the duration (the
0-9 jump positions) and everything in the last 4 seconds. A file under 40 s is read
whole. Each window starts at the keyframe before its position, so the cost per
window is the run-up plus about 4 seconds of picture, not the file.

- **Rate.** Each window is fitted on its own (gaps counted in whole pictures, a late
  first picture left out). The windows' rates must agree within 0.025 %. Then the
  windows are unwrapped onto one grid, nearest first, which turns the precision of a
  4-second window (about 0.003 %) into the precision of the whole file (about
  0.00001 % on a feature). The rate is snapped to a standard rate only when the whole
  sample sits within a quarter picture of it, or when it fits the sample as well as the
  rate found: the windows are evenly spaced, so a rate one picture per window spacing
  off fits almost as well as the true one. The advertised label is never used for
  anything but the comparison.
- **Tolerance is in pictures.** A file is usable for anchored sync when every measured
  picture is within a quarter picture of its grid point at the rate used
  (`sync.PictureTolerance`; 10.4 ms at 24 fps). `FrameAlignment.Validate` and
  `DetectRate` use the same rule. The 1.1 ms snap (`ObservedStart`) remains, for
  matching an observed picture time to a packet start; it is not a usability gate.
- **Short and trimmed files.** The tolerance is a quarter picture over the file's own
  span. A physically trimmed or short file is judged over its shorter span, so a rate
  that is a little off can fit it: over a 10 s clip 24 fits a 23.976 file (10 ms of
  drift against a 10.4 ms limit). When a declared rate differs
  from the measured rate by more than 0.05 %, the window says so
  (`B SET TO 24 - MEASURED 23.976`).
- **What it cannot see.** Whole pictures dropped *between* windows leave the grid
  intact, so the sample sees them only through the container's picture count
  (`nb_frames`, or mkvmerge's `NUMBER_OF_FRAMES` tag) when there is one. A file with a
  rare irregular interval between windows looks regular. The full scan finds both.
  A phase step of up to about half a picture between windows (a splice that keeps
  the rate) is not detected as such: a slightly different rate can absorb it, and
  the file is accepted provisionally, with the drift only a console note, until the
  full scan, which sees the step as an irregular interval. Sampling is not a
  reliable splice detector.

## What the window says

The fourth status line shows the work in progress (`CHECKING RATES 3 S`, then `FULL SCAN
(B) 42 S - ANCHORED SYNC UNVERIFIED UNTIL DONE`) and rotates warnings, three seconds
each: `A LABEL 23.81 IS 23.976`, `A ODD RATE 23.986 (LABEL 23.81)`, `B DROPPED PICTURES:
20 - FIRST AT 240 S`, `A TIMING VARIABLE OR SPLICED`. The console prints the same in
full (`timing-check ...`, `full-scan ...`). Notes that are not warnings (late first
picture, drift of a few milliseconds over the video) are console-only.

The sync line carries `(UNVERIFIED)` while the full scan runs, `(SAMPLED)` when none
will (`--no-full-scan`, or it failed), and nothing once it agreed.

## What waits for the full scan

| Feature | Sampled check | Full scan |
| --- | --- | --- |
| Anchored modes, rate used | yes | verifies; rates then come from the gap-aware grid, so files with a gap or late start stay usable |
| Timestamp mode on constant-rate files | yes (grid mapping) | exact per-packet mapping |
| Exact stepping and picture index (`PACKET SERIAL EST`) | grid estimate (`CFR EST`) | yes |
| Variable-rate or edited files in timestamp mode | approximate | needed |
| Locating dropped pictures (count and where) | only with a container count | yes |
| Measurement oracle (`--measure`) | not used | always read first, in the foreground |
| Anchored sync across dropped pictures | maps by grid, warned | maps by grid, warned |

When the full scan arrives it replaces the estimates. If an anchored relation is in
force and the file turns out not to be on one grid (variable timing), the window says
so and returns to timestamp mode, with the pair on screen as the offset. A file that
is on its grid but has gaps or a late first picture keeps the anchored relation and is
mapped by the grid (a packet index would be off by the missing pictures); the warning
names them.

## The full scan in the background

It runs at low priority (nice 19 / idle class) and yields to playback: while the pair
plays it is stopped for three quarters of every second (SIGSTOP/SIGCONT, or
NtSuspendProcess on Windows), while paused it runs flat out. `--no-full-scan` skips it:
the sampled rates stay, and the rows above that need it stay unavailable.

## Cache

Compact records, keyed on the file's partial fingerprint (`partial-sha256-v1`, at most
3 MiB read, none when the fingerprint is stored for the file's current identity) *and*
the identity it was measured at (size, modification time), live in `cache.db` (schema
version 2, table `timing`: algorithm, fingerprint, size, mtime, level 1 sampled / 2
full, payload schema, JSON payload, at most 64 KiB). A record is read only at the
identity it was written for, because the partial fingerprint does not see an in-place
edit outside its three hashed regions; the identity is re-checked before writing as
well. A copy that keeps the modification time shares the record. A regular file's record is
about 250 bytes. Raw per-picture lists are never stored. A cached full-scan record is
used in place of the sampled check, so warnings with exact counts appear at once; the
full scan itself still runs each session, because the packet list is not cached. The
cache is disposable (ADR 0003): deleting it only costs the re-measuring.

## Evidence harness

`FRANKENMUX_EVIDENCE_SAMPLED=1 go test ./internal/render -run SampledAgainstFullScanEvidence -v`
serves a synthetic Matroska file over loopback HTTP with a byte counter and a link
speed limit, and prints bytes read and time for the sampled check against the full
scan (`FRANKENMUX_EVIDENCE_FILE`, `FRANKENMUX_EVIDENCE_RATES` in MB/s). It never reads
real media.
