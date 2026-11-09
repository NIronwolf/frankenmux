# Validation

## Evidence levels (required in every PR)

State the highest level reached on each platform:

1. `compiled`: it builds (cross-compiling counts for this level only)
2. `unit-tested`: automated tests pass, with synthetic fixtures
3. `runtime-linux`: run in the GUI on Linux (state X11 or Wayland and the GPU)
4. `runtime-windows`: run on the owner's Windows laptop (state the GPU)
5. `owner-verified`: the owner confirmed it visually (required for color and wipe claims)

macOS: `compiled` at most unless stated otherwise. Write "unverified" honestly.

## Windows validation

The owner's Windows laptop runs T3 but is not always on.

- When it shows up in `t3_environment_links`, an agent can build and run there directly.
- When it does not, label the issue or PR `needs:windows-validation`, merge on lower
  evidence if the issue allows, and keep going. Before a milestone closes, every
  `needs:windows-validation` item must be resolved or explicitly deferred by the owner.
- Each `risk:high` PR includes a short Windows check script or checklist.

## Test media

- Generate media with ffmpeg at test time (`testdata/generated/`, gitignored). Cover:
  differing frame rates and start times, color tags (including missing tags), ranges,
  HDR metadata, aspect ratios, and multiple audio and subtitle tracks.
- Openly licensed clips (e.g. Blender open movies, CC-BY) are allowed only with
  attribution in `THIRD_PARTY.md`, and are fetched rather than committed when large.
- The owner's real files (`local/fixtures.md`) are optional, read-only, manual validation.
  Tests must never depend on them.
