# frankenmux — product brief

> Frozen requirements: the original project prompt, minus owner-specific paths.
> Change it only through an issue and a PR. Decisions that refine it live in
> `docs/decisions/`. Owner-only fixture details are in `local/` (gitignored).

Build an independent, reusable desktop application for comparing alternate releases of
movies and television, choosing the best video/audio/subtitle components, and staging
a verified combined file. Use **Go for the application core**. Target **Windows and
Linux as first-class desktop platforms**, with an architecture that also supports macOS.

This is a new, independent project, not a feature of any existing tool.

## Sections

Read only the sections your issue touches.

| File | Covers |
| --- | --- |
| [01-boundaries](01-boundaries.md) | Independence from other projects; works offline with two local files; owner direction required for irreversible steps |
| [02-why](02-why.md) | Problem statement and the primary review loop |
| [03-gui-playback-packaging](03-gui-playback-packaging.md) | Go core, GUI options, libmpv rendering proof, Windows-first validation, dependencies |
| [04-interface-settings](04-interface-settings.md) | Main view, settings groups, initial preference defaults, settings storage and secrets |
| [05-playback-comparison](05-playback-comparison.md) | Wipe, A/B, side-by-side, sync, stepping, audio switching, alignment |
| [06-color](06-color.md) | Color metadata, assumptions, HDR limits, why metrics are not winners |
| [07-inventory-queue-evidence](07-inventory-queue-evidence.md) | Scanning, matching, caching, decisions, facts vs heuristics vs judgments |
| [08-combining-provenance](08-combining-provenance.md) | Merge plans, stream copy, staging, verification, provenance naming |
| [09-arr-integration](09-arr-integration.md) | Optional Radarr/Sonarr adapters and path mappings |
| [10-reference-code](10-reference-code.md) | The owner's prior prototype, as reference only |
| [11-owner-fixture](11-owner-fixture.md) | Owner's real-file validation case (details in `local/`) |
| [12-validation-deliverables](12-validation-deliverables.md) | Deliverables and the required test coverage |
| [13-resources](13-resources.md) | Official docs links |
