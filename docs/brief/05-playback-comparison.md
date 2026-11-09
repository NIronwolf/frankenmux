# Playback comparison

Implement:

1. A shared review timeline with explicit source alignment.
2. A draggable vertical wipe over matching image coordinates, instant full-frame A/B,
   and side-by-side mode.
3. Shared play/pause, accurate seeking, forward/backward stepping, speed and short loops.
4. Matching zoom/pan and native-pixel inspection. Do not stretch differing aspect ratios
   or hide cropping/alignment differences to make releases look artificially equivalent.
5. Clear source labels, with optional blind labels.
6. Audio switching at the same review timestamp; only one soundtrack audible at a time.
7. Commentary and subtitle inspection, with optional comparison-only loudness matching.
8. Useful shortcuts and saved representative timestamps/notes.

Expose alignment offsets, differing frame rates, dropped/repeated frames and uncertainty.
Use source presentation timestamps rather than assuming matching frame numbers. Define
and measure acceptable synchronization error. Pause/seek/step behavior must be tested,
not inferred from a shared position slider. Account for differing openings, edits,
credits, frame rates and drift. Viewing offsets must not silently authorize track
retiming, frame-rate conversion or merging.

