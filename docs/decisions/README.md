# Decisions (ADRs)

One page per hard-to-reverse decision. Use [0000-template.md](0000-template.md). Only
the owner moves a status to Accepted.

| # | Decision | Status |
| --- | --- | --- |
| [0001](0001-license.md) | GPL-3.0-or-later; bundle mpv/FFmpeg on Windows; DCO | Accepted |
| [0002](0002-gui-rendering-architecture.md) | Two libmpv cores in one GLFW/GL context; SDR-only comparison; ImGui provisional | Accepted |
| [0003](0003-local-persistence.md) | SQLite (pure-Go driver) for cache and decisions; JSON settings; path + size + mtime identity | Accepted |
| [0004](0004-scoped-alignment-no-matching-frame.md) | Scoped alignments add a second cause of "no matching frame" (amends 0002 item 4); amended 2026-12-25: automatic sync covers the whole film, and scoped alignments are removed | Accepted |
| [0005](0005-cleanup-of-originals.md) | The app may mark and delete originals when the person asks; the last good release stays | Accepted |
| [0006](0006-check-of-a-built-file.md) | A built file is compared piece by piece with its originals before it counts | Accepted |
