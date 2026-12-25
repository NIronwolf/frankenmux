# 0002 — GUI framework and rendering architecture

- **Status:** Accepted (owner, 2026-11-11; accepted before the cross-family and contrarian reviews ran)
- **Issue:** #7 (evidence from #4, #5, #6 / PR #14)
- **Date:** 2026-11-11
- **Amendment:** item 4 ("no matching frame") is amended by [0004](0004-scoped-alignment-no-matching-frame.md)
  (accepted 2026-11-21).
- **Proposed amendment (2026-12-25, #109; not accepted):** item 7, see the end.

## Context

The comparison surface is the riskiest part of the product ([brief 03](../brief/03-gui-playback-packaging.md),
[05](../brief/05-playback-comparison.md), [06](../brief/06-color.md)). It needs two
sources in one surface with a draggable wipe, frame-exact pause/seek/step, measured
playback sync, and color that matches normal mpv. The libmpv render API offers only
OpenGL, software, and (from mpv 0.42) D3D11 backends. It has no Vulkan or Metal backend,
and a webview cannot display its output (#4). Linux uses the system mpv (0.41 on
the dev machine). Windows bundles mpv 0.42 ([ADR 0001](0001-license.md)).

## Decision

1. **Composition: two libmpv cores, one GL context, our own compositor.** Each source
   gets its own mpv core and render context, which renders into an equal-sized FBO. A
   nearest-texel shader composites the wipe, A/B and side-by-side views, with no color
   math and `GL_FRAMEBUFFER_SRGB` disabled. Each core interprets its own source's color,
   so the composite cannot inherit one source's tags (the brief-06 failure).
2. **Window and context: GLFW owns the window and the GL 3.3 core context.** A pinned
   render owner thread services both render contexts, and a separate control owner runs
   synchronous mpv commands. GLFW event dispatch stays on the startup thread.
3. **Renderer and backend: the OpenGL render API on Linux and Windows.** The D3D11
   backend is deferred (see Consequences for when to revisit). FBOs are RGBA8 for now.
4. **Sync: our code drives sync from decoded presentation timestamps.** We never use fps
   arithmetic. A is the reference clock. Seeks go to computed frame-start PTS. Stepping
   moves A and then seeks B to A's mapped PTS; we never step both. Repair is bounded (one
   paired transaction per episode), and a "no matching frame" state is shown, never
   counted as a match. The budget from #5 applies: ±0 frames when paused; while playing,
   e = 0 for ≥ 99 % of output frames over 60 s and ≤ 1 slower-source frame for all of
   them. Identity mismatches, clock offset, interval gap and invalid IDs are reported
   separately.
5. **HDR policy: SDR comparison only, with a persistent warning.** Both cores tone-map
   to the same BT.709 / BT.1886 target with identical settings. HDR sources show
   "SDR comparison only, brightness not trustworthy". We never imply a trustworthy HDR
   brightness comparison. Native HDR output is a separate later decision (see below).
6. **A reproducible comparison profile.** It is applied identically to both cores and
   printed (`D` key, `--debug`): `config=no`, `vo=libmpv`, `target-prim=bt.709`,
   `target-trc=bt.1886`, `target-peak=auto` (100 measurably brightens SDR),
   `hdr-compute-peak=no`, `tone-mapping=clip`, bilinear scalers, `interpolation=no`,
   `deband=no`, `dither-depth=no`, `framedrop=no`, `hwdec=no` by default (`auto` is
   opt-in). Later overrides (tags, scalers) must also be applied per core and recorded
   with each saved decision.
7. **Widget layer: Dear ImGui (via cimgui-go, MIT) in the same GL context. This is
   provisional.** Nothing in the prototype validates it, since the prototype has no
   widget toolkit, only the title bar. An M3 spike must show HiDPI, light/dark, full
   keyboard navigation, and Unicode text input for paths on both platforms. If it fails
   for forms, settings and the queue move to a **separate** Wails window. That window
   never overlays the video, so it sidesteps the airspace problem.

## Alternatives considered

- **One core with `--lavfi-complex` (A1/A2):** one clock, but color interpretation
  moves into hand-written filters that never matched mpv (mean Δ ≈ 2 even when the tags
  agreed). Alignment changes need a graph rebuild (≈ 0.5 s at 1080p), and the in-graph
  wipe cannot move while paused. A2 plus a shader wipe remains a fallback.
- **libplacebo filter inside lavfi (C):** it showed the wrong frame after an exact seek.
  Rejected pragmatically, not exhaustively.
- **Wails hybrid overlay (webview over a native GL surface):** never prototyped. It
  carries airspace and transparency risk on WebView2 and WebKitGTK, and Wayland has no
  reparenting. Kept only as the separate-window fallback above.
- **Fyne / Gio:** no supported way to hand them a GL context (Fyne would need a
  Linux-only reflection hack).
- **`wid` child-window embedding:** upstream advises against it.
- **D3D11 backend now:** mpv 0.42 only. cimgui-go has no DX11 backend, and it would
  double the render code before GL has been shown to be insufficient.

## Consequences

**Evidence reached** (headless pixel identity is not display correctness):

| Platform | Level | Notes |
| --- | --- | --- |
| Linux | runtime-linux | Native Wayland, RTX 3090 Ti, mpv 0.41. Sync/control suite passes (identical, bframes, mixed, missing, cadence, UHD). B is bit-identical to single-core renders (sampled frame), including HDR next to SDR. SDR FBO within 1 code value of standalone `mpv --vo=gpu` and `--no-config`. A +2 s container start time matched. X11 not run |
| Windows | runtime-windows, owner-verified at 4f3fc13 (GTX) | Windows 11, GTX 1070 Max-Q and Intel UHD 630, mpv 0.42 GL path, software decode. 60 s runs at 0 mismatches. The owner confirmed smooth playback, color, HDR warning, aspect, wipe, fullscreen and modal resize on a real 23.976/25 pair |
| macOS | unverified | GL via CGL is the only render-API path and is deprecated by Apple. No build attempted |

**GPU requirements:** OpenGL 3.3 core. Software decode is the validated baseline.
`--hwdec=auto` worked on Linux (nvdec, vdpau-copy), but its output differed from
software decode by up to 1 code value. Windows GL hwdec needs ANGLE or interop and is
unvalidated.

**Committed to:** two decoders per comparison (about 2× decoder memory; 4K PQ peaked at
≈ 1.5 GB working set on Windows), a sync controller we own, and a GL-only render path.
Linux follows the system mpv version, so renderer behavior can change underneath us. On
0.41, `vo=libmpv` uses the `gpu` renderer, not the `gpu-next` default. Its HDR→SDR
output does not match default standalone playback. Whether 0.42 uses `gpu-next` is
**unverified** (the docs do not say). The profile must state which renderer "normal
mpv" means.

**Revisit the D3D11 backend** if Windows needs hardware decode at 4K, or native HDR
output (a DXGI swapchain).

**Criteria before a native-HDR comparison is trusted** (needs its own issue, ADR
amendment, and the owner's Linux HDR display): float or 10-bit FBOs for both cores
rendered to the same PQ/linear target with identical tone mapping; a surface that signals
its colorspace (Wayland color management; DXGI HDR on Windows); measured code values
that match standalone mpv HDR output on the same display; owner verification.

**Still unvalidated (required before M1 closes or explicitly deferred):** VFR runtime,
open GOP, back-step at EOF in edge cases (audio-tail duration, a cutoff above the last
packet), arbitrary cuts, long (≥ 20 min) drift with a real audio clock, Intel 4K,
`hwdec` on Windows, vsync without stalling the render owner (#20), the Windows render-
owner follow-ups (#25), repair latency (444 ms median vs the < 250 ms target), semantics
for tagged and untagged exported stills, and owner same-file/frame color comparison
against their effective standalone mpv on Linux.

## Proposed amendment, 2026-12-25 (#109): Dear ImGui in the normal build

**Proposed, not accepted.** The buttons of manual sync mode are drawn with Dear ImGui
(cimgui-go, item 7) inside the comparison window, and the `imgui` tag becomes part of the
normal player build on Linux and Windows. The selection panels would use the same layer.

- ImGui gets no keyboard input, and the mouse only on its own buttons. Text entry, keyboard
  navigation between widgets, themes and windows of its own are not decided by this.
- Measured on Linux (1080p, 24 fps, NVIDIA RTX 3090 Ti, Wayland, two 10 s runs each): about
  0.06 ms per drawn frame, the same number of presents and the same CPU time as without it, and
  up to 18 ms once for the first frame.
- Costs: a C++ compiler, about 90 s more for a first build, a binary 4 MB larger (17 MB
  here), the C++ runtime on Windows, and a prebuilt `cimgui.a` we do not compile ourselves. GCC
  16.2 crashed on some first builds during the spike.
- Item 7 stays provisional for forms, settings and the queue. Windows is compiled only until
  the laptop has run it.
