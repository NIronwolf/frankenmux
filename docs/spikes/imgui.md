# Dear ImGui as the widget layer: spike findings, Linux half (#51)

Status: **Linux half only, partly blocked, revised after review of a302be36.** Windows is not
run (the orchestrator arranges it). Several GUI checks could not be finished because the GPU
filled up mid-spike (see [Not validated](#not-validated-and-why)). Date: 2026-11-20. Owner
approval for the `cimgui-go` dependency and the docking/multi-viewport requirement: comments on #51.

**Review revision.** A review found the viewport results were taken with a GL-context bug (the
prototype could draw the main window's draw data, and take its screenshot, with a secondary
window's context current). That is fixed in the code (see [Threading and context
ownership](#threading-and-context-ownership)) but **every viewport run, screenshot and timing
row below was taken before the fix** and the viewport-creation check has not been repeated
(the GPU had 0.26 GiB free). Timing statements are now observations, not verdicts.

This is a spike: the prototype is behind the `imgui` build tag and is not product code.
Default builds, `make check` and the Windows cross-build are unchanged (evidence below).

## Verdicts

Evidence level per row: **R** = observed at runtime on Linux by this spike, **S** = read from
the vendored source only, **–** = not run. Nothing was run on Windows.

| Criterion | Verdict | Level | Evidence |
| --- | --- | --- | --- |
| ImGui drawn in our GL context, over the video, from our own GLFW window | **pass** | R | Panels render over the composite on native Wayland, single window, no viewports ([screenshot method](#reproduce)); mpv's contexts and FBOs untouched. Not re-checked with viewports after the context fix |
| No second GLFW copy / duplicate symbols | **pass** (if `glfwbackend` is never imported) | R | `ldd`: one `libglfw.so.3`; no `glfw*` symbols defined in the binary; `impl/glfw` + `impl/opengl3` only |
| Docking build with multi-viewport API | **pass** | R | Dear ImGui `1.93.0 WIP` (19292) from the docking branch; `IMGUI_HAS_DOCK`/`IMGUI_HAS_VIEWPORT` defined |
| Render-owner timing, one in-window panel | **inconclusive** | R (1 run per row) | One run per condition, no noise distribution. Observations in the timing table; the idle-panel swap p99 (1.60 ms) is higher than main's (0.204 ms), measured and unattributed |
| Render-owner timing, UI redrawing at ~60 Hz | **inconclusive** | R (1 run) | Observed: 719 presents, swap p99 0.219 ms, overlay 0.123 ms/frame, 0 identity mismatches, 0 drops. No repeat |
| Render-owner timing with detached panels | **inconclusive** | R (1 run, pre-fix) | No matched comparator; see timing section. Do not read as a result for or against detachment |
| HiDPI / display scaling | **unknown** | R at scale 1.0 only | Only scale 1.0 was ever on screen. Behavior at scale ≠ 1 read from source only |
| Light/dark following the system | **partial (Linux startup only)** | R | Portal `color-scheme` read works on Linux and the UI came up dark; a live change was not exercised. **No Windows adapter exists in the prototype** |
| Keyboard navigation | **partial** | R (X11 only) | Tab → checkbox, Space toggles; Tab…Tab then Enter presses a button. Not checked: arrows in combo/table, reverse traversal beyond one `Shift+Tab` without assertion, native Wayland, input arbitration (below) |
| Unicode text input for a file path | **partial; IME unsupported/unknown** | R (X11 only) | Non-Latin text reached the buffer as valid UTF-8 (not every character: see Platform checks). Display needs a bundled font. GLFW 3.5.1 and `imgui_impl_glfw` have no preedit/IME API |
| Docking: dock, undock, re-dock in the window | **partial: dock observed once (X11); undock/re-dock unverified; native Wayland unverified** | R (X11, pre-fix) | A dragged panel became a tab (`docked=true`, `dockid=1`); the tab-out drag missed its target |
| Multi-viewport on native Wayland | **fail, by design** | R + S | `imgui_impl_glfw` clears `PlatformHasViewports` on Wayland (commit "[Docking] Disable multi-viewports under Wayland", 2025-04-26). Backend flags at runtime: 5150 (no 2048 bit) on Wayland, 7198 on X11 |
| Multi-viewport on XWayland (`GLFW_PLATFORM_X11`) | **partial, pre-fix** | R | Panels became separate X windows; one was dragged with real input to an X window position inside a second *virtual* monitor region of a nested compositor. Not repeated after the context fix. Not shown: a fullscreen comparison plus an interactive panel on another physical display, or mixed display scaling |
| Detached panel keeps working while the main window is fullscreen | **unresolved** | R, inconclusive | The fullscreen hotkey did not fire in my run (cause not found), so the case was not reached |
| Render owner creating/destroying platform windows | **not viable as built** | R (X11) + S | Worked on X11 without a crash, but GLFW requires the main thread and the locking has a deadlock path; see [Threading](#threading-and-context-ownership) |

**Reading.** Inside the comparison window, ImGui is a workable widget layer on Linux. Detached
panels are a different matter: they cannot exist on a native Wayland session with this backend,
and on XWayland they need the comparison window to run on XWayland too. The ADR's fallback
(a window that never overlays the video) is therefore not only for forms: it is the only way to
get panels onto a second display on the owner's Wayland session. Details and cost below.

## What was built

Everything is behind `-tags imgui` (plus `mpvgl`):

```sh
go build -tags 'mpvgl imgui' -o bin/frankenmux-wipe-imgui ./cmd/frankenmux-wipe
```

| File | Change |
| --- | --- |
| `internal/render/imgui_overlay.go` | New, `//go:build cgo && mpvgl && imgui`. Creates the ImGui context, drives `imgui_impl_glfw` + `imgui_impl_opengl3` against the existing GLFW window, builds four test panels (Settings with a UTF-8 path field, Queue, Components, Spike diagnostics), exports `frankenmuxOverlayFrame` |
| `internal/render/native.c` | `#ifdef FRANKENMUX_IMGUI` blocks only: overlay hook before `glfwSwapBuffers`, lock around `glfwPollEvents`, event callbacks that wake the retained compositor, keyboard/mouse gating, platform selection by env, screenshot helper, profile line |
| `internal/render/native.h` | Four declarations under the same `#ifdef` |
| `go.mod`, `go.sum` | `github.com/AllenDang/cimgui-go v1.6.1` (+2 `go.sum` lines). Module-graph pruning keeps the optional backends' packages and `go.sum` entries out, but not from the graph: `go list -m all` grows from 26 to 35 modules (9 more: cimgui-go, Ebitengine and its gomobile/hideconsole/purego, raylib-go, go-drm-egl, jupiterrider/ffi, golang.org/x/exp), none compiled, none license-audited here. Default builds still change the module graph/download surface |
| `docs/spikes/imgui-harness/` | The scripts used to drive a private nested Mutter ([Reproduce](#reproduce)) |

Environment switches (spike only): `FRANKENMUX_IMGUI_MODE=off|panel|dock|viewports`,
`FRANKENMUX_IMGUI_PLATFORM=x11|wayland`, `FRANKENMUX_IMGUI_ANIMATE=1` (UI frame every ~16 ms,
worst case), `FRANKENMUX_IMGUI_DETACH=1`, `FRANKENMUX_IMGUI_FONT=<ttf>`,
`FRANKENMUX_IMGUI_SHOT=<dir>` (+ `_SHOT_AT=<frames>` or a `trigger` file). One comparison per process: the overlay has no shutdown or reset (see Threading).

**Default builds are unchanged.** Every addition in `native.c`/`native.h` is inside
`#ifdef FRANKENMUX_IMGUI`. `gcc -E -P` of `native.c` without the define is byte-identical before
and after (5389 lines each, same flags; re-checked after the review fixes), so the Linux and Windows `mpvgl` builds compile the same
C. `go list -deps -tags mpvgl ./cmd/frankenmux-wipe` contains no `cimgui-go` package. On this
branch: `make check` passes (exit 0), `make wipe` builds, `go vet -tags 'mpvgl imgui'
./internal/render/` is clean, and `go-licenses check` with the `make licenses` flags passes with
the `imgui` tag too. `make wipe-windows-cross` could not run here (`x86_64-w64-mingw32-gcc` is not
installed on this machine); the argument for "unchanged" is the preprocessor result above.

## How cimgui-go fits our C-side GLFW

- **Version:** `github.com/AllenDang/cimgui-go v1.6.1` (tag of 2026-10-07, commit `7262edf`),
  bundling Dear ImGui `1.93.0 WIP` (`IMGUI_VERSION_NUM 19292`, `imgui` commit `11bd4e7`). It
  **is the docking branch**: `imgui.h` defines `IMGUI_HAS_VIEWPORT` and `IMGUI_HAS_DOCK`.
- **The GLFW code is not inside the ImGui library.** `lib/linux/x64/cimgui.a` (13 MiB,
  prebuilt by upstream CI) contains Dear ImGui, `imgui_impl_glfw`, `imgui_impl_opengl3`,
  `imgui_impl_sdl2` and the optional ImPlot/ImNodes/ImGuizmo/text-editor objects, but defines no
  `glfw*` symbol: `imgui_impl_glfw.cpp.o` only has *undefined* `glfw*` references. A separate
  `lib/linux/x64/libglfw3.a` (776 KiB, built with Wayland and X11) is linked **only** by the
  `backend/glfwbackend` package, which owns the window and the main loop itself.
- **We use `impl/glfw` and `impl/opengl3` directly and never import `backend/glfwbackend`.**
  Result in the linked binary (`readelf -d`, `ldd`, `nm`): a single `libglfw.so.3` (system
  GLFW 3.5.1, the same version the headers vendored by cimgui-go declare), `libstdc++.so.6`
  newly needed, **0** defined `glfw*` symbols, **0** ImPlot/ImNodes/ImGuizmo/TextEditor symbols
  (the linker drops the unused archive members). Importing `glfwbackend` as well would add a
  second, static GLFW and a second window loop; do not.
- **Our own window and context drive it.** `ImGui_ImplGlfw_InitForOpenGL(window, true)` on the
  existing `GLFWwindow*` (exported with a one-line getter), `ImGui_ImplOpenGL3_Init("#version
  330")` in the existing 3.3 core context. `install_callbacks=true` chains in front of our
  `on_key`/focus callbacks, so those keep working; the extra callbacks added for waking the
  compositor are installed *before* ImGui's so they are chained too.

## Threading and context ownership

The render owner (a pinned goroutine) owns the GL context; GLFW events are dispatched on the
startup thread (`glfwPollEvents` from `render.Main`). ImGui is not thread-safe, so the prototype
builds and renders the frame on the render owner, right before the swap (`composite()` →
`frankenmuxOverlayFrame`), with one mutex (`overlay_lock`) around `glfwPollEvents` (all GLFW
callbacks run under it) and around the CPU part of the ImGui frame
(`NewFrame` … `Render`) and around `UpdatePlatformWindows`.

### GL context (fixed after review, not re-verified at runtime)

Upstream `ImGui_ImplGlfw_CreateWindow` calls `glfwMakeContextCurrent(secondary)` and leaves it
current. The first version called `UpdatePlatformWindows()` *before* drawing the main window's
data and taking the screenshot, so on a frame that created a viewport the main draw data and
`glReadPixels` ran against a secondary window's context (black screenshots in viewport mode
are consistent with this). Now the order is: `Render()`; make the comparison context current
explicitly; `RenderDrawData(main)`; screenshot; save the current context;
`UpdatePlatformWindows()` (under the lock); `RenderPlatformWindowsDefault()`; restore the saved
context and make the comparison context current again. All earlier viewport visuals and timings
predate this and must be repeated.

### Problems with the locking design (not fixed)

1. **A lock across `glfwPollEvents` stalls the owner on Windows.** There the startup thread sits
   in the modal move/resize loop *inside* `glfwPollEvents`, holding the lock for the whole drag;
   the owner blocks at its next overlay frame. That defeats the design in which the owner keeps
   compositing during modal resize (`on_refresh`).
2. **Marshalling platform-window calls through `onMain` deadlocks with this lock.** The owner
   holds `overlay_lock` inside `UpdatePlatformWindows` and would wait synchronously for `onMain`;
   the startup thread can already be blocked acquiring `overlay_lock` in `poll_events`, so it
   cannot service `onMain`. (An earlier draft of this document proposed exactly that fix; it is
   withdrawn.)
3. **Callbacks are installed before the lock is held.** `ImGui_ImplGlfw_InitForOpenGL(window,
   true)` runs on the owner on the first overlay frame without `overlay_lock` while the startup
   thread is already polling, so callbacks can fire into a half-initialized ImGui. The same
   applies to the callbacks the backend installs on every secondary window it creates.
4. **Platform windows are created on the owner.** `UpdatePlatformWindows()` calls
   `glfwCreateWindow`/`glfwDestroyWindow`/`glfwSetWindowPos` from that thread; GLFW documents
   these as main-thread-only. Nothing crashed on X11/GLX in any run (up to 4 secondary windows).
   On Win32 a window's messages go to the thread that created it, so windows made on the owner
   would not be served by `glfwPollEvents` on the startup thread (dead input, move/size).
   **Not validated.**

**Consequence: this harness cannot produce valid Windows multi-viewport evidence.** Any Windows
run of the current prototype would measure these defects, not the backend. Windows
multi-viewport acceptance has to wait for the redesign below (or a different decision).

### Coherent redesign (design only, not built, not validated)

Ownership rule: the ImGui context and every `ImGui_ImplGlfw_*`/`ImGui_ImplOpenGL3_*` call belong
to the render owner; every GLFW window, and every GLFW call that touches window state, belongs
to the startup (event) thread; no lock is held across a GLFW call.

- **Initialization.** The owner initializes ImGui with `install_callbacks=false`, then
  publishes a ready flag. Until then the event thread's callbacks discard ImGui events; window
  size, focus and scale come from thread-safe getters at `NewFrame`.
- **Events.** For every window (main and secondary) the event thread installs its *own*
  callbacks, which push small POD events (kind, window id, arguments, time) into a bounded
  multi-producer queue; the lock inside the queue covers only the push/pop. The owner drains it
  at the start of each frame and replays into ImGui with the public
  `ImGui_ImplGlfw_*Callback` functions. Overflow: coalesce mouse-move and scroll, drop the
  oldest, count drops.
- **Secondary windows.** Replace `Platform_CreateWindow`/`DestroyWindow`/`ShowWindow`/
  `SetWindow{Pos,Size,Title,Focus,Alpha}` in `ImGuiPlatformIO` with wrappers that enqueue
  *commands* (asynchronous, never waiting) for the event thread, which creates the window with
  its context shared with the comparison window, installs the callbacks above, and publishes
  pos/size/focus into a small table. `Platform_Get*` read that table. A viewport whose window is
  not yet published is skipped when drawing. `MakeCurrent` and `SwapBuffers` for secondary
  windows stay on the owner.
- **Win32 modal loop.** Commands wait while the event thread is inside a modal move/size loop;
  callbacks still run from the loop's window procedure and feed the queue, and the owner keeps
  drawing. Whether detached windows behave acceptably during that wait is a Windows check.
  Sharing a context while another thread has the main one current must be checked per backend
  (WGL, GLX, EGL).
- **Shutdown.** Stop enqueuing; owner shuts down both backends and the context; event thread
  destroys the windows; reset the global overlay state. The prototype has none, so it supports
  **one comparison per process** (a second `window_open` would keep backend pointers to the
  destroyed window and leave the theme goroutine running).

## Render-owner timing

`frankenmux-wipe --measure --visible --profile --auto-exit 10 --fixture 1080`, vsync auto
(interval 0 on Linux), RTX 3090 Ti, 7680×2160 @ 120 Hz, GNOME/Mutter. **One run per row, 10 s,
no repeats and no noise distribution**, so none of this establishes "no disturbance" and no
difference below is attributed. Visible window because a hidden Wayland window gets no frame
callbacks (see [vsync.md](../vsync.md)). Every row: 0 identity mismatches, 0 drops,
`cannot_keep_up=false`. `mpv render` is the sum of `mpv_render_context_render` time over the
run, with the number of renders (`native_renders`) and the mean per render. `Swap` statistics
cover the **main window's** `glfwSwapBuffers` only: swaps of secondary windows are inside the
overlay time (and not in any swap statistic).

| Row | Presents | Swap p50 / p95 / p99 / max ms | mpv render: total ms / renders / mean ms / max ms | Overlay avg / max ms | Dispatch gap max ms | Forward burst fps A/B |
| --- | ---: | --- | --- | --- | ---: | --- |
| Wayland, main (no `imgui` tag) | 262 | 0.059 / 0.103 / 0.204 / 150.6 | 220 / 528 / 0.42 / 0.99 | – | 2.13 | 20.3 / 19.8 |
| Wayland, `imgui` tag, `MODE=off` (hooks compiled, no frames) | 270 | 0.055 / 0.104 / 3.84 / 135.6 | 235 / 527 / 0.45 / 1.08 | 0.009 / 0.018 | 2.13 | 21.3 / 20.3 |
| Wayland, panel idle (frames only on input) | 271 | 0.056 / 0.092 / 1.60 / 102.3 | 229 / 525 / 0.44 / 0.90 | 0.138 / 0.548 | 2.14 | 21.2 / 21.1 |
| Wayland, panel redrawing at ~60 Hz | 719 | 0.046 / 0.109 / 0.219 / 207.5 | 223 / 527 / 0.42 / 1.13 | 0.123 / 0.557 | 3.53 | 20.7 / 21.3 |
| XWayland, viewports on, nothing detached (pre-fix) | 274 | 0.127 / 0.150 / 0.553 / 2.92 | 215 / 528 / 0.41 / 6.58 | 0.348 / 1.26 | 13.0 | 17.9 / 17.8 |
| XWayland, viewports on, 4 panels outside the window from the first frame (pre-fix) | 707 | 0.008 / 0.031 / 0.047 / 2.15 (main window only) | 678 / 530 / 1.28 / 30.7 | 0.755 / 8.83 | 7.37 | 19.0 / 18.8 |

Observations, with what they do not show:

- The idle-panel row has a higher swap p99 (1.60 ms) than main (0.204 ms), and the hooks-only
  row has 3.84 ms. These are measured differences. I did not attribute them: with 262–271 swaps
  p99 is a handful of samples, the large maxima in the Wayland rows (102–207 ms) may include the
  window-mapping swap, but the XWayland rows have no such maximum, and I did not look at which
  swaps they were.
- The in-window panel's overlay cost was 0.12–0.14 ms per UI frame in these runs. Redrawing at
  60 Hz gave 719 presents against 262 (each UI frame forces a composite); that is a cost the
  overlay adds, not a free path. Whether an idle panel disturbs sync or swap cannot be said from
  one run.
- The detached row has **no matched comparator**: the only same-platform row is "viewports on,
  nothing detached", which had 274 presents against 707 here (the detached row redraws at 60 Hz
  because a secondary viewport exists), a different 10 s, and no repeat. Compared with it, mpv
  render mean per render was 1.28 ms against 0.41 ms and its max 30.7 ms against 6.58 ms, and the
  main-window dispatch gap max was *lower* (7.37 ms against 13.0 ms). I do not attribute any of
  this to detachment: the present counts differ, the context bug may have been active when a
  window was created, and each secondary window's `MakeCurrent`, draw and swap on the owner is
  invisible to the swap column. An X11 baseline without ImGui, a one-panel run and repeats after
  the fix are required (pending, GPU).
- The 13 ms dispatch gap with viewports on XWayland (2.1 ms on Wayland) is unattributed: it may
  be the platform, or the lock held across `glfwPollEvents` while the owner runs
  `UpdatePlatformWindows`.
- The retained-compositor design means ImGui needs its own redraw policy. The prototype redraws
  on any input event and at ≤ 60 Hz while the pointer is over a panel, a text field is active, a
  button is down, or a viewport is detached; without that the UI looked frozen.

## Platform checks

Environment: GNOME/Mutter 51.1, one 7680×2160 output at scale 1.0 (the owner's real session),
plus a private nested Mutter with two virtual 1280×720 monitors for real injected input
([Reproduce](#reproduce)). GLFW 3.5.1 (system).

- **HiDPI.** Only scale 1.0 was observed: `content_scale=1.00`, `fb_scale={1 1}`. From the source:
  `imgui_impl_glfw` always reports content scale 1.0 on Wayland and derives the framebuffer scale
  from `framebuffer size / window size`; on X11 it forces the framebuffer scale to 1.0 and reports
  `glfwGetWindowContentScale`. So on Wayland, text is crisp only if GLFW gives a larger buffer,
  and the *size* of widgets does not scale by itself: we must set
  `style.ScaleAllSizes(scale)` / `FontScaleDpi` from a scale we determine, on both platforms.
  **Unknown** until run at scale 2 (and 1.5, which GLFW's Wayland backend may not expose as
  fractional).
- **Light/dark (Linux only).** `busctl --user call org.freedesktop.portal.Desktop … Settings ReadOne ss
  org.freedesktop.appearance color-scheme` returned dark and the prototype switched
  `StyleColorsDark/Light` on it (polled once a second; a product build would subscribe to
  `SettingChanged` through a D-Bus library). **There is no Windows adapter:** `watchScheme`
  only runs `busctl`, never reads `AppsUseLightTheme` (it now returns immediately on other OSes),
  so follow-system cannot be exercised on Windows with this prototype. A live Linux change was **not** exercised because it would have changed the owner's
  desktop theme.
- **Keyboard navigation.** `NavEnableKeyboard` on, real key events through the GLFW X11 path:
  Tab from the text field reaches the checkbox and Space toggles it; Tab ×3 reaches Apply and
  Enter presses it. Arrow-key navigation inside combos/tables and `Shift+Tab` were not checked.
  **Input arbitration is unresolved and the prototype's rule is not exclusive.** With nav
  enabled, `WantCaptureKeyboard` is true almost whenever a panel exists, so gating the
  player's hotkeys (space, F, arrows, Q) on it kills them. The prototype gates on "text field
  active, or a panel has nav focus *and* the pointer is over a panel". Problems:
  (a) the decision follows the pointer, not focus: with a widget focused, moving the pointer
  over the video sends the next Space/arrow to **both** ImGui (its callbacks always see every key)
  and the player; (b) the decision is published after the frame, so the first click or drag
  started on a panel edge is owned by whoever read the previous frame's flag (wipe drag versus
  panel click); (c) a key *release* after the capture state flips is delivered to the other
  consumer than its press; (d) focus and capture in a detached window are not tracked at all.
  Needed before adoption: keyboard-only navigation (arrows in combo/table, `Shift+Tab` with
  assertions), pointer-over-video with widget focus, release-after-capture-change, wipe drag
  versus panel click, and detached-window focus. Whether Space reached the player under the
  rule was **not** confirmed (blocked); the fullscreen hotkey result stays unresolved.
- **Unicode path input.** Typed with real XTest key events (X11): the buffer held valid UTF-8
  for `ü` (`c3 bc`), CJK `本` (`e6 9c ac`) and Cyrillic `р` (`d1 80`). The tool dropped or
  repeated some characters (`xdotool` remaps spare keycodes and races the keymap change), so
  "every character arrived" is **not** claimed, only that non-Latin text reaches the buffer as
  valid UTF-8. Rendering: the default ImGui font has no CJK glyphs; the CJK part of the sample
  path drew as `?` in the screenshot. A product needs a bundled font (size and license to be
  decided; the font file is a bigger cost than ImGui itself) and `FRANKENMUX_IMGUI_FONT` is
  there to try one. **IME:** `imgui_impl_glfw` has no IME code, and GLFW 3.5.1's header has no
  preedit API, so composition (CJK input methods) cannot work through this stack on either
  Linux backend; plain compose/dead keys that arrive as committed characters can. Not testable
  in the nested session.
- **Docking inside the window (partial).** Dragging the Queue title bar onto the Settings body with real XTest
  input made it a tab: Queue reported `docked=true`, `dockid=1`, at Settings' exact position and size. A second drag (tab out) and a
  third (to the window edge) used coordinates that missed the tab; they moved other panels (one
  became its own viewport) but I did not confirm undock/re-dock, and no docking was run on native Wayland (nested Wayland
  input was unreliable). Dock layouts are stored in
  `imgui.ini`; the spike disables it (`SetIniFilename("")`). A product must give it a path in the
  settings directory.

## Multi-viewport

- **Native Wayland: not possible with this backend.** `ImGui_ImplGlfw_Init` sets
  `PlatformHasViewports` only when the GLFW platform is not Wayland, because Wayland clients
  cannot position their own top-level windows. Observed on every native Wayland run
  (`backend_flags=5150`, no `2048` bit). I did not run `MODE=viewports` on Wayland itself, so "panels stay inside the window" is the documented fallback behavior, not something I
  saw. Docking in the main window on native Wayland is **unverified** (it needs no platform
  windows, so it should work, but no run confirmed it).
- **XWayland (`FRANKENMUX_IMGUI_PLATFORM=x11`, GLFW built-in, no code changes; observed before the context fix):** viewport windows are created.
  `backend_flags=7198` (has `2048`). With `ConfigFlagsViewportsEnable`, a panel dragged past
  the window edge (real input) became its own X11 window. In the nested session, dragged to
  x = 1580 it was an X window at `Position: 1580,291` inside the second virtual monitor
  (`xdotool getwindowgeometry`, nested Xwayland spanning both monitors). That shows placement of
  an X window in a second virtual monitor's area; it does not establish a fullscreen comparison
  with an interactive panel on another *physical* display, nor mixed display scaling. Panels positioned with
  literal screen coordinates outside the window were created as separate windows from the first
  frame. Coordinates are **absolute desktop coordinates** when viewports are on; panel
  placement code must be relative to `MainViewport().Pos`.
- **What XWayland costs.** The comparison window itself must be created on X11
  (`glfwInitHint(GLFW_PLATFORM, GLFW_PLATFORM_X11)`), not just the panels. [vsync.md](../vsync.md)
  measured the same ~20 ms interval-1 swap under XWayland as on Wayland EGL, so the window's
  swap behavior is no worse. What changes: it is no longer a native Wayland surface (HiDPI
  scaling of X windows is compositor-dependent: untested here), and the by-design
  libdecor/fallback-decoration work for Wayland is bypassed.
- **Fullscreen with a detached panel: unknown.** Intended check: press `f`, confirm the main
  window geometry/state changes and the detached panel still renders and takes clicks. The
  detached-render half held (`viewports=2` and the panel logged after the F press), but the
  fullscreen request itself did not take effect in that run and the click check did not
  discriminate (the checkbox was already checked). Whether a detached viewport window stays
  above a fullscreen main window on the *same* monitor was not seen: ImGui does not make
  secondary windows top-most by default, so on one monitor most window managers would hide it.
  The owner's use case (fullscreen on one display, panels on another) is still unproven here.
- **Mechanism, not measured cost:** each detached window adds a `MakeCurrent`, a draw and a
  `SwapBuffers` on the render owner per frame (shared GL contexts, no separate thread); the cost
  is not established (see the timing section).

## Build impact

| | Without `imgui` | With `imgui` |
| --- | --- | --- |
| Cold build (`GOCACHE` empty), `-tags mpvgl` | 2.8 s wall (10.6 s CPU) | 93–100 s wall, 106–122 s CPU on 32 cores (C++ cgo of ~60 k lines of generated wrappers) |
| Cached rebuild after touching our code | ~1.5 s | ~1.5 s |
| Binary (`frankenmux-wipe`) | 5.36 MB | 10.23 MB (+4.9 MB) |
| Runtime libraries | mpv, GLFW, GL | + `libstdc++.so.6`, `libgcc_s` (already present on a GCC system; on Windows, ship or link statically) |
| `go.mod` | – | `cimgui-go v1.6.1`; `go.sum` +2 lines |

- **The GCC 16.2.1 on this machine crashed compiling `cimgui-go/imgui` in 3 of 5 cold builds**:
  `internal compiler error: Segmentation fault`, `during GIMPLE pass: isel`, in the generated
  cgo prolog of function `_cgo_…_Cfunc_wrap_ImGuiSelectionBasicStorage_Set_SelectionOrder`
  (`funcs.cgo2.c`). The other two cold builds succeeded with identical inputs, and cached
  builds are unaffected, so it is intermittent. Not understood (not memory: 17 GiB free at the
  time). A contributor with a fresh cache can hit it; CI would too. Worth pinning a GCC
  or carrying a retry before this goes into `make check`.
- `cimgui.a` is a prebuilt archive built by upstream CI. We do not compile Dear ImGui from
  source; our GPL source-offer obligation is unaffected (MIT code) but we cannot rebuild the
  blob ourselves. Upstream's README warns that newer versions fail to link on older glibc
  (built on the current GitHub Ubuntu runner). On Windows the archives are
  `cimgui.a`/`libglfw3.a` for MinGW; whether they match our MSYS2 UCRT64 toolchain (UCRT vs
  msvcrt) is **unknown**.
- Quality problems found in the v1.6.1 Go bindings, both worked around in the prototype:
  `DockSpaceOverViewportV(…, nil)` panics (nil `*WindowClass` is dereferenced; pass a zeroed
  `NewWindowClass()`), and `PlatformIO.Viewports().Slice()` returns elements with a nil handle
  (use `.Size` only; read per-window placement through `WindowViewport()`).

### Licenses (all GPL-3.0-compatible)

`go-licenses` classifies `cimgui-go` as MIT. In the module cache, in what the `imgui` build
links:

| Component | License | In our binary |
| --- | --- | --- |
| cimgui-go (Go bindings, wrappers) | MIT | yes |
| Dear ImGui, `imgui_impl_glfw`, `imgui_impl_opengl3`, embedded default fonts (ProggyClean, ProggyForever; Dear ImGui's `docs/FONTS.md` lists them under MIT) | MIT | yes |
| bundled `imstb_*` (stb_truetype, stb_rect_pack, stb_textedit) | public domain / MIT | yes |
| cimgui C API | MIT | yes |
| ImPlot, ImNodes, ImGuizmo, ImGuiColorTextEdit | MIT | not linked (0 symbols) |
| imgui_markdown | zlib (`License.txt`, header says zlib) | not linked |
| GLFW headers and static `libglfw3.a` | zlib/libpng | **no**: headers only; the static library is not linked; the system GLFW (already a dependency) is |
| SDL2 headers and `libSDL2.a` | zlib | no (SDL backend not imported) |

If this is adopted, `THIRD_PARTY.md` gets entries for cimgui-go and Dear ImGui (and the font).

## Not validated, and why

The orchestrator reported mid-spike that the GPU had about 22 of 23 GiB in use by an unrelated
process, and my next window run crashed in `panel_draw` (a NULL read in libmpv's render
path, the shape of a failed allocation). I stopped opening windows. After the review fixes I
checked again: 0.26 GiB free, so the viewport-creation recheck was **not** run. Still pending:

1. Viewport creation, drawing and screenshot after the GL-context fix (nothing in viewport mode
   has been re-verified).
2. HiDPI at scale 2 (and 1.5) on native Wayland, and initial/cross-monitor DPI.
3. Light/dark change while running.
4. Fullscreen main window + detached panel; whether Space/F reach the player.
5. Timing: X11 baseline without ImGui, one detached panel, repeats and longer runs, with a noise
   estimate; main-window swaps and secondary-window swaps separated.
6. In-window docking on native Wayland with real pointer input (nested Wayland input worked in
   two runs and did not arrive in six others, cause not found; X11 input via XTest was reliable).
7. Undock and re-dock inside the window, confirmed.
8. CJK rendering with a bundled font.
9. Input-arbitration checks listed under Platform checks.
10. Before/after GL-state check and composed-video identity with the overlay active: the
    ImGui OpenGL3 backend saves and restores many bindings, and the context is restored after
    secondary rendering, but that is not proof that mpv output or color is unchanged.
11. Everything on Windows (checklist below).

## Windows checklist (nothing here has been run)

Gate for any Windows evidence: the threading redesign above, or acceptance that results taken
before it only demonstrate its defects. Then:

- Platform-window creation and destruction thread; input and move/size on detached windows.
- Modal move/resize with the overlay active: render owner must keep compositing.
- **Theme adapter does not exist:** read `AppsUseLightTheme` and handle `WM_SETTINGCHANGE`
  ("ImmersiveColorSet"); the prototype's `watchScheme` is Linux-only.
- DPI: process DPI awareness, initial scale, `WM_DPICHANGED` and cross-monitor moves, mixed
  scaling for detached windows.
- IME composition: `imgui_impl_glfw` provides none; decide whether Win32 IME is required.
- Focus and fullscreen: detached window z-order against a fullscreen comparison window,
  `glfwSetWindowMonitor` interaction, focus loss with held keys.
- Input arbitration (same items as Linux) and wipe drag versus panel click.
- cimgui-go's Windows `cimgui.a`/`libglfw3.a` against our MSYS2 UCRT64 toolchain (UCRT versus
  msvcrt), and `libstdc++` linkage.
- GL-state and composed-video identity with the overlay active; swap behavior with the Windows
  default interval 1.

## Fallback if detached panels are required on Wayland

Detached panels cannot come from `imgui_impl_glfw` on native Wayland. Options, none prototyped:

| Option | What it is | Cost |
| --- | --- | --- |
| A. XWayland for the whole app (`GLFW_PLATFORM_X11`) | Keep ImGui viewports | Comparison window leaves native Wayland; HiDPI of X windows depends on the compositor; render owner pays one swap per detached window (mechanism; cost not established, see above); platform-window calls need the queue/ownership redesign above (not a synchronous `onMain`) |
| B. App-owned second top-level window | A second GLFW window (GLFW supports several on Wayland) with its own GL context shared with the main one, holding the panels; panels cannot be dragged between the two windows, the user opens the panel window explicitly | A second swap per dirty frame on the render owner (same cost class as a detached viewport); a second ImGui context or a viewport-free multi-window driver to write; no cross-window docking |
| C. Separate Wails window (the ADR's fallback) | Forms, settings and the queue in a web UI that never overlays the video | A second UI stack and an IPC layer between Go and the webview; no airspace problem; loses a single widget toolkit |

Docking inside the comparison window stays available in all three.

## Reproduce

Build and run the prototype on the owner's real session (a window opens; keep runs short):

```sh
go build -tags 'mpvgl imgui' -o /tmp/wipe-imgui ./cmd/frankenmux-wipe
FRANKENMUX_IMGUI_MODE=panel FRANKENMUX_IMGUI_SHOT=/tmp/shots FRANKENMUX_IMGUI_SHOT_AT=40 \
  /tmp/wipe-imgui --measure --visible --profile --auto-exit 10 --fixture 1080
magick /tmp/shots/shot-40.ppm /tmp/shots/shot-40.png
```

Screenshots are written by the application (`glReadPixels` of the back buffer before the
swap), so they show only the main window. A screen capture of the nested compositor (PipeWire
screencast) showed the window decorations but none of the GL content (cause not investigated),
so no compositor-level screenshot of detached windows exists.

Real input without touching the live desktop: `docs/spikes/imgui-harness/` starts a private
D-Bus session and a nested `mutter --wayland --devkit` with two virtual 1280×720 monitors,
injects pointer and keyboard events through `org.gnome.Mutter.RemoteDesktop`, and for X11
uses `xdotool` against the nested Xwayland.

```sh
S=<dir containing nm_harness.py, common.py, the scenarios, wipe-imgui and fx.mkv>
export S NM_CFG=$(mktemp -d) NM_OUT=$NM_CFG NM_MONS=1280x720,1280x720
dbus-run-session -- python3 "$S/nm_harness.py" "$S/sc_x11b.py"
```

`fx.mkv` is any H.264 clip; the spike used
`ffmpeg -f lavfi -i testsrc2=size=1920x1080:rate=24 -t 30 -pix_fmt yuv420p fx.mkv`. The nested
session briefly shows a Mutter devkit window on the desktop. Wayland-native input into it was
unreliable, as noted above.
