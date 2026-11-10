# Issue 6 threading, decoder and allocation gates

The implementation below supersedes the historical audit/plan that follows.
See [ownership evidence](issue6-ownership-evidence.md) for results and limits.

## Implemented boundary (2026-11-10)

`cmd/frankenmux-wipe/main.go` calls `render.Main(run)` on the process startup
thread, pinned by package initialization. `TestMain` uses that same dispatcher.
A C thread-local startup marker is bound in package initialization; `Main` and
window initialization reject any other thread. The standalone C probe binds its
actual main explicitly. Calling `Run` without the `Main` dispatcher is unsupported. This prototype has
one window/run at a time. This is a concrete ownership split, not the async
state-machine alternative.

```text
process main / Main (GLFW, input intent, window lifecycle)
    ^ main task/ack from control; callbacks never wait for control/render
    |
control / Run (both client handles, event consumption, exact reads, sync state)
    | render task/ack, snapshots and guarded pair publication
    v
pinned renderer (only GL context, both render contexts, autonomous 1ms service)
    -> libmpv render API (no unsafe client calls, no control/main wait)
```

The unbuffered task channel is selected alongside the independent render ticker;
it is never an unconditional render-owner receive. Control may wait for render
work; rendering never waits for client/control work. During synchronous client
reads/commands, debug option dumps, probes, loads and shutdown preparation, the
renderer continues pumping both active contexts. Its task closures contain only
GL/render operations, bounded snapshot/publication work and local formatting.
Main callbacks copy framebuffer geometry/dirty state through C atomics. They do
not acquire the GL context or call the Go control dispatcher, including Windows
modal sizing. Renderer swaps/composites the last published pair autonomously.

The only client submission from main is a safety gate using the installed
header-explicit safe `mpv_set_property_async`: hold-start generation validation
and release/focus/quit pause are serialized with physical callbacks. This small
exception makes RELEASE outrank queued/in-flight controls without reentering
control or waiting for it. Errors from immediate submission and property replies
propagate to control. Main never makes a synchronous handle-taking client call.

Setup: main creates window/shaders with its context current, then detaches;
renderer attaches once. Control configures/initializes BOTH clients before any
render context is created, then requests both render contexts, then loads. On
all exits main detaches the input safety handle; renderer disables autonomous front redraw, frees BOTH contexts
and all panel/GL resources, detaches and exits; control destroys BOTH clients;
main destroys the window and terminates GLFW. Nil/partially-created resources
are tracked independently. A failed load never certifies alignment. Advanced
render control remains disabled; native Windows lifecycle/modal runtime remains
unverified. Shader/window initialization occurs before context transfer; shader
error and actual device-loss recovery have not been fault-injected.

Control snapshots include render serial, revision and decoded identity. Before
publication a render-owner transaction checks BOTH current serials, then copies
the validated pair without another render interleaving. Redraw-only revisions
can advance without changing identity; the transaction uses their current
revision. Front-revision metadata survives snapshot refresh. The transaction
never substitutes new decoder pixels under stale serials. All identity and
composed-content assertions remain enabled. Independent alignment/reanchor,
`target-peak=auto`, Linux video timing, libdecor policy, GPU copy baseline and
availability-polled GPU timers remain. No rotation/brightness alignment added.

### Current unsafe-call inventory, including diagnostics

| API | Current owner/lifecycle |
| --- | --- |
| `mpv_command`, property string setters/getters, typed exact `time-pos` read | Control only: all follow/step/seek/repair/startup/diagnostic call sites |
| `mpv_set_option_string`, `mpv_initialize` | Control, both before render contexts |
| `dump_options`: property-node and OSD-string reads, node/string frees | Control, renderer autonomously services requests throughout dump |
| `mpv_terminate_destroy` | Control, after BOTH render contexts and renderer have exited |
| color probe setup/teardown | C process main, initialization before render context, destroy after free; no unsafe call during active render lifetime |
| `mpv_command_async`, observe/get-property-async, wait-event(0) | Control; single event consumer per client |
| `mpv_set_property_async` safety gate | Main callback/gate, explicitly safe in installed client.h; no blocking wait |
| render create/update/info/render/free | Pinned GL owner; original context current; advanced control off |
| create/error-string/free/client-version | No-handle header rule; no renderer dependency on unsafe calls |

The installed `/usr/include/mpv/render.h` and `client.h` were read directly.
The safe list in the historical audit remains exact; no inference that every
async-looking function is safe. No nonzero mpv event waits were introduced.
Application timer sleeps and settlement loops live on control, never renderer.
Driver swap/render calls and OS logging can still stall their own owner; no
claim of hard real-time scheduling or native driver correctness is made.

### Forward-key semantics

Press `.` steps A once; Shift+`.` steps B once, pausing both. At 180ms from
the press, if still held, its tap has been dequeued/dispatched, and the landing is complete,
only the captured side
plays. Release/focus loss/quit/EOF cancels it and leaves both paused in manual
alignment. Space subsequently reanchors/resumes the selected relation as before.
The choice is the same whether initially playing or paused. Backward controls
are unchanged. OS repeats are ignored for forward; Shift changes cannot retarget
a held press. The separate bounded press FIFO precedes the repeat queue. A short tap
released before dispatch still steps once. Release bypasses that FIFO and
queue, directly submitting safe async pause. No queued play can pass the main
generation/down gate after release. Multiple short taps retain individual press-side entries. Overflow of the
separate 255-entry tap FIFO fails explicitly rather than silently losing taps.
Physical human input/Windows modal tests remain required.

## Historical pre-implementation audit


Implementation audit at 2306cfa, 2026-11-10. Proposed implementation plan,
not an accepted ADR. No substantial UI work until the gates below pass.
Original unexplained initial-landing failure remains open; preserve the first
failing trace, never substitute a passing retry.

## Contracts and exact call classification

Versioned primary contracts: [mpv v0.41 render.h](https://github.com/mpv-player/mpv/blob/v0.41.0/include/mpv/render.h),
[client.h](https://github.com/mpv-player/mpv/blob/v0.41.0/include/mpv/client.h).
Installed Linux headers report API 2.5. mpv reports 0.41.0-dirty;
versioned sources define the contract, not proof of identical installed internals.
[GLFW 3.4 threading](https://www.glfw.org/docs/3.4/intro_guide.html#thread_safety)
and [context ownership](https://www.glfw.org/docs/3.4/context_guide.html#context_current)
require initialization, window creation/destruction and event processing on main.
Context must be detached before moving it, current on only one thread; terminate
only after other context users finish. LockOSThread inside Run pins a goroutine;
it does not prove the caller is the process main thread. Establish that at entry.

Inventory (Go references refer to internal/render/render.go unless named):

| API / callers | Classification and required action |
| --- | --- |
| mpv_command: core.command(false), all cmd users including load, pause/control/follow | Not render-safe. Move to control owner or convert completely to tracked async operations, including reply errors and ordering. |
| mpv_set_property_string: core.set(false), pause/speed/repair/coverage | Not render-safe. Same migration; replacing calls without reply settlement is insufficient. |
| mpv_get_property/string: core.pts/get; startup duration/start, complete/rebase, landingDiagnostic, control/follow/repair, titles; native.c dump_options | Not render-safe. Observations cannot blindly replace exact landing reads without validating serial/PTS association. Move exact reads and diagnostics to control owner. |
| mpv_set_option_string, mpv_initialize | Handle-taking setup calls, not marked render-safe. Currently core B setup overlaps active A render-context lifetime. Future control owner configures/initializes both before rendering starts. |
| mpv_terminate_destroy: native panel_close | Blocking lifecycle operation, not render-safe. Current defer destroys B before freeing A render context. Split GL cleanup from client destruction for both cores. |
| mpv_command_async: core.request | Explicitly safe. Request ID 1 plus one pending bool is not sufficient for future overlapping requests. |
| mpv_observe_property: core.observe | Explicitly safe, including new decoder observations. Copy event strings before next event poll. |
| mpv_wait_event(handle,0): core.pump | Explicitly safe only at timeout zero, one consumer per handle. color_probe.c formerly used .005; this commit uses zero-timeout polling and a checked async load reply. Its setup/teardown are still in the audit scope. |
| mpv_create, error_string, free, free_node_contents, client_api_version | No handle: render-safe under header rule. |
| mpv_render_context_create/update/get_info/render/free | Same-context GL operations, serialized with original GL context current. Free of another core/context is a documented exception requiring lifecycle care. |

Other explicitly marked client APIs (not all used): command_node_async,
set_property_async, get_property_async, unobserve_property, get_time_ns
(get_time_us is its documented equivalent), event_to_node, request_event, wakeup.
Do not generalize this list to all async-looking APIs. No mpv wakeup/render-update
callbacks are currently registered; polling services events. Advanced control is
not enabled and must remain off until the dependency proof is complete.

## Current ownership and dependency graph

One pinned Run thread owns GLFW, both clients, both render contexts, all GL
textures/FBOs and pair validation. probe worker owns ffprobe, sends to buffered
index channel; ordinary loop uses nonblocking receive, measurement waits on index.

The same main-thread restrictions remain in the inspected current
[GLFW header](https://github.com/glfw/glfw/blob/master/include/GLFW/glfw3.h)
(identifies itself as 3.6); installed is 3.5.1, not that moving master.
Rendering/swap may run off main with context ownership; event/window functions
must remain main. Context transfer is a lifecycle operation, not just a Go lock.

Current cycle: GL/event thread -> synchronous client call -> mpv core/VO ->
render servicing on GL/event thread. Timeout escape does not make it safe.
settle -> poll/pump/render + sleep until command/restart/frame; it monopolizes
control dispatch, though quit callbacks are polled. There are no application
mutexes protecting this cycle. Callback graph: GLFW refresh/size -> C policy ->
Go refresh -> service/present (Windows modal path). That path can reach unsafe
client calls too. GLFW callbacks may happen inside window API calls, not only poll.
No callback may synchronously wait for a new control owner. Error stdout/stderr,
ffprobe setup, GL render target waits and swap can also stall current event thread.

## Migration stages and ownership

1. Main-thread entry owns GLFW init/window/event/title/fullscreen/destroy only.
   Dedicated pinned render owner gets the detached context before render creation.
   Control owner creates/configures/initializes both clients; render owner creates
   both render contexts, then publishes readiness without waiting on unsafe calls.
   Control owner starts loads only after readiness. No render->control wait.
2. Control owner alone consumes client events and issues sync or tracked async
   commands, publishes immutable bounded snapshots with generation/request IDs.
   Render owner only consumes snapshots without blocking, renders, validates and
   publishes pair serials. Control waits for render acknowledgements, never reverse.
   Exact landing PTS must be associated with restart/new-frame serial and content
   oracle; don't weaken assertions to get cached observations passing.
   Main sends desired control state through nonblocking/coalescing mailbox.
   Locks, channels and callbacks must have no path render -> unsafe-client wait.
3. Windows refresh callback only requests redraw; renderer continues independently
   during modal move/resize. Geometry is copied from main, GL viewport/swap owned
   by renderer. Main never steals current context in callback. Validate platform
   resize/swap behavior and teardown during modal operation on native Windows.
4. Shutdown: latch quit/cancel on main; reject new work; control requests stop while
   renderer still services mpv; renderer frees BOTH contexts and GL objects with
   context current, detaches, signals done; control destroys BOTH clients; main
   joins finished owners then destroys window/terminates. Partial init tracks each
   resource. Errors preserve first cause and invalidate comparison; no blocking
   join from renderer to control, including failed load/shader/context paths.

Alternative all-safe async client/render owner needs complete state-machine
conversion of setup, exact-read dependencies, errors and teardown. Do not split
only commands into a worker that renderer awaits. This commit does not claim a
threading fix; the above migration is a separately reviewable next stage.

## Controls after the boundary passes

Preserve exact target-peak=auto and manual A/B alignment. Next separate edit:
tap '.' or Shift+'.' steps A/B once; HOLD forward plays captured press-side until
release. Use press timestamp/state, not GLFW repeat or queued frame steps.
Release/focus loss atomically clears hold intent outside saturated work queues;
control prioritizes pause, supersedes stale play with generation tokens. Test
release during seek, queue saturation, side/modifier changes, focus loss, EOF,
shutdown and Windows modal drag; backward unchanged. Require stop acknowledgement
and no post-release queued play. Brightness-fingerprint auto-align is future
proposal only, not authorized implementation.

## Measurable pre-UI gates

- Static call inventory covers production AND diagnostics; zero unsafe client
  calls/wait paths on renderer after migration. Main-thread entry proven.
  Partial-init failures, async errors, queue overflow, shutdown each exercised.
- Production profiling: readbacks OFF; allocs/bytes per second, GC count/total/max
  pause, RSS separately (native/driver memory absent from Go stats), command arg
  construction and status formatting cost. Record loop/dispatch/render/swap worst
  gaps. Target event gaps p99 <16 ms, max <50 ms outside documented OS transitions;
  release-to-pause <=50 ms absent decoder failure; report misses, no blanket pass.
- GPU queries use availability polling and later resolution, bounded query pool;
  no glFinish or immediate RESULT waits. Record commit copy count/bytes/submit and
  GPU elapsed separately from composition. Keep correctness readbacks in separate
  runs. Candidate optimization requires >=1 ms/pair p95 copy cost or >=5% frame
  budget before adding ownership complexity; otherwise retain copies.
- Current four RGBA8 textures cost 4*w*h*4 bytes total: 31.64 MiB at 1080p,
  126.56 MiB at UHD, excluding mpv/driver/decode/window resources. Each full pair
  copy writes 2*w*h*4 bytes (15.82/63.28 MiB); traffic also reads source.
  These are reused GPU textures, not full-frame Go copies. Status/args still
  allocate. Rotation experiment needs candidate/back/front ownership per side,
  immutable last-validated pair while decoder advances/repair; no reuse until
  sampling complete. Measure extra retained memory and fences; compare with copy
  baseline before adopting. Do not rotate away last good pair.
- Status changes use observations plus periodic asynchronous refresh (one second),
  because mpv documents observation changes can be omitted/coalesced. Unavailable
  is explicitly reported, not assumed software. Snapshots can be partial during
  initialization; decoder events identify their core.
- HW default remains software. Explicit no/auto selection reports actual per-core
  hwdec-current, video-codec and video-params/pixelformat, including NONE/unavailable
  and fallback changes. Requested auto alone proves nothing.
- Generated H264, HEVC8 and HEVC10: no/auto matrix, repeated seek/backstep/EOF,
  manual pair, resize/fullscreen, repair, embedded sync IDs; software vs hardware
  SDR ramp/critical-color byte equality separately (not display approval).
  A truly unavailable device/backend must fall back observably. Unsupported codec
  or driver is reported, never labeled hardware success.
- Before default HW change: both supported native platforms pass matrix, no
  content/color regression, no latency/memory regression; native Windows,
  owner color approval and cross-family review remain pending.

## Call-site checklist for the next implementation

Search in render.go for .cmd/.set/.get/.pts (line numbers intentionally omitted
because the next stage will move them). Unsafe read dependencies: command's
adjacent-picture normalization; complete; landingDiagnostic; startup duration,
startPTS and rebase; startup effective-options print; follow reference and landing;
step and manual-step selection/rebase; repairTargets and repair release;
scripted/manual callback target/expected IDs; boundary tests; injected-offset seek.
Unsafe writes: init options, loadfile; follow follower seek; pause both cores;
shared seek/step; independent manual command/seek-picture; coverage pause/resume;
repair hold/resume; boundary harness seeks; injected fault pause/seek/resume;
exit speed reset. dump_options is a separate native synchronous property loop.
No occurrence is exempt just because --measure/--debug gates it.

After migration, the acceptance review must re-run this search and inspect each
remaining client API directly. Observed decoder status in this scoped change
adds only explicitly safe observe/get_property_async calls. It deliberately
does not convert the synchronous control/landing dependencies above.

GPU timing follows [ARB_timer_query](https://registry.khronos.org/OpenGL/extensions/ARB/ARB_timer_query.txt):
resolve only after RESULT_AVAILABLE; skip timing when bounded pool is full.
Samples pending at exit are reported without a blocking drain. Copy and compose
are separate nonoverlapping elapsed queries. The previous synchronous
composite_GPU_ms_total field is removed; use profile copy/compose resolved totals.
