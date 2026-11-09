# Validation and deliverables

Implement in useful milestones, beginning with the playback/rendering risk. Deliver:

1. A separate Go project with clear architecture and reproducible build instructions.
2. A working comparator, settings, persistence and queue workflow.
3. Explicit component plans and verified staging, without production media changes.
4. Optional integration/import adapters separated from core functionality.
5. Meaningful tests using small redistributable/synthetic media fixtures.
6. Windows/Linux build checks and documented actual runtime verification; record macOS
   status honestly. No claim of cross-platform playback based on compilation alone.
7. Concise user documentation, dependency diagnostics and known limitations.

Tests should cover sync after seeks/steps, differing frame rates/cuts/start times, color
tags/ranges/unknowns, unsupported HDR, aspect ratios, settings migrations, changed sources,
cache invalidation, path mappings, Windows/Unicode/hostile filenames, merge selection,
provenance, cancellation and source immutability. Validate representative playback in
the GUI; unit tests are insufficient for color/rendering claims. Use the owner's files
only as optional read-only validation, never test dependencies.

Inspect dependencies and relevant official documentation before choosing versions.
Report implementation, tests, actual platform validation and material gaps. Do not
describe the entire recycle backlog as solved merely because this application works.

