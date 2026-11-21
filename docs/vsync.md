# Vsync and the render owner (#20)

The comparison window used `glfwSwapInterval(0)` unconditionally since 5a65572, so
the owner saw horizontal tearing on Windows (GTX 1070 Max-Q build). This records
what swap synchronization costs the render owner, and what the window now does.

## The constraint

One render-owner thread services both libmpv render contexts, the composite and every
control task (see `issue6-threading-plan.md`, 4f3fc13). `glfwSwapBuffers` runs on that
thread, so a swap that waits for a vertical blank parks the owner for the wait. On
Windows with DWM active, GLFW's WGL backend does not use the driver's swap interval at
all: with interval ≥ 1 it calls `DwmFlush()` before each `SwapBuffers`, which also
blocks the caller until the next DWM composition. The cost is therefore the same kind
of wait.

## Options considered

| Option | Verdict |
| --- | --- |
| (a) interval 1, swap only when a new composite exists | Already how the loop works (`composite` returns early when nothing changed), so this is just "interval 1". Measured below: it parks the owner for ~20 ms per swap on this machine. Rejected as a default where measured. |
| (b) adaptive (`*_EXT_swap_control_tear`, interval -1) | Still waits for the blank when the frame is on time; it only avoids a *second* wait when late. It does not unpark the owner. Exists only on WGL/GLX; on Wayland EGL (and with GLFW's Windows DwmFlush path, which treats ±1 the same) it is interval 1. Kept as an option, not a default. |
| (c) present from a dedicated thread/context | The only design that removes the stall for good. It needs a second GL context sharing the mpv/compose textures, an offscreen composite target with fence hand-off, a presenter that owns the window's context, and a different place to read back composed pictures (the readback and the colour probe currently read the real back buffer before swap). That reworks the context-ownership model validated in the issue 6 series, on a platform (Windows) this change cannot be run on. Not done; recommended follow-up if Windows shows the wait matters (see "If Windows fails"). |
| (d) `--vsync auto|on|off|adaptive`, and (#76) the `comparison.vsync` setting | **Chosen.** Default `auto`: interval 1 on Windows, 0 elsewhere. |

Why `auto` is "on only on Windows": Wayland (and X11 under a compositing manager)
presents each committed buffer atomically, so a client cannot tear; interval 1 there
only throttles, and measured as a pure cost. Windows is where the tearing was observed.
`--vsync on` forces interval 1 everywhere (for compositor-less X11 or experiments).

## The vsync setting

(#76) The owner checked the `pan` fixture on Windows: with vsync on there was no tearing,
with it off there was. So the mode is also a user setting, `comparison.vsync`, in the
versioned `settings.json` ([settings.md](settings.md)), with the same four values as the
flag and the same default, `auto`:

```sh
frankenmux settings set comparison.vsync on     # edit
frankenmux settings get comparison.vsync        # prints: on
frankenmux settings reset comparison.vsync      # back to auto, key removed from the file
```

Where the mode comes from, highest first:

1. `--vsync MODE` on `frankenmux-wipe`, for that run only. The flag has no default of its
   own: it is "unset" unless given, so a flag that names the same mode as the setting
   still counts as the flag. A bad value is an error.
2. The `comparison.vsync` setting, read once at start. The file comes from `--config-dir`,
   else `FRANKENMUX_CONFIG_DIR`, else the OS per-user config directory, like
   `frankenmux settings`. `--measure` and fixture runs read it too, so pin a measurement
   with `--vsync` (or point `--config-dir` at an empty directory).
3. `auto`.

Reading never stops the app and never writes or moves the file. A file that cannot be read,
or one from a newer frankenmux, runs on `auto`, as does an invalid `comparison.vsync`
(for example `"sometimes"`); each prints one `settings:` warning on stderr. When `--vsync`
is given the file is not read at all.

The startup line shows the effective mode, where it came from and the swap interval the
window actually got:

```text
vsync: mode=on source=setting swap_interval=1
```

`source` is `flag`, `setting` or `default`. `swap_interval` is the applied value: 0, 1, or
-1 for adaptive where the tear extension exists. (`--profile` still prints `vsync_mode=` and
`interval=` in its last line.) Changing the setting while the window is open has no effect;
the next start reads it. The settings panel will edit the same key once the widget layer
exists (ADR 0002 item 7).

## Linux measurements (Wayland, GNOME/Mutter, RTX 3090 Ti, 7680×2160 @ 120 Hz)

Visible window (`--visible`), because a hidden Wayland window gets no frame callbacks
and its swap never blocks. `swap_*` is time inside `glfwSwapBuffers` as the owner sees
it (`--profile` now also prints p50/p95/p99 and counts over 4 / 8.5 / 16.9 / 33.4 ms).
Percentiles are nearest-rank (value at rank ceil(p·n) of the sorted samples) over the
first 131072 swaps; the threshold counts cover every swap and `swap_overflow` reports
swaps beyond the stored samples. The logic is `swap_stats.h`, unit tested in
`testdata/swap_stats.c` (small sets, strict threshold boundaries, overflow). The
tables below were produced at d1802e2, whose percentile rounded `p·(n-1)` instead;
with several hundred samples the two differ by at most one sample's rank.

| Run (30 s, visible) | Interval | Swaps | Swap p50 / p95 / p99 / max ms | Time in swap | Render-loop wall ms | Max clock offset ms |
| --- | --- | ---: | --- | ---: | ---: | ---: |
| 1080, `--vsync off` (= main) | 0 | 742 | 0.059 / 0.093 / 0.130 / 143.1 (first swap) | 0.37 s | 5453 | 42 |
| 1080, `--vsync on` | 1 | 746 | 20.112 / 20.145 / 20.240 / 20.3 | 14.95 s | 19137 | 42 |
| mixed 24/25, `--vsync off` (= main) | 0 | 789 | 0.075 / 0.123 / 0.184 / 113.4 | 0.34 s | 3445 | 72 |
| mixed 24/25, `--vsync on` | 1 | 771 | 20.113 / 20.172 / 20.221 / 21.7 | 15.47 s | 17337 | 73 |
| visual_sync + resize stress, `--vsync on` | 1 | 761 | 20.110 / 20.203 / 20.231 / 21.9 | 15.27 s | 19096 | 42 |

With interval 1 every swap blocks about 20 ms (2.4 refreshes, constant: NVIDIA EGL
Wayland waits for the frame to be presented, not just for the previous callback), so
the owner spends about half its wall time parked, the manual forward-burst control ran
at 14.8 fps instead of 21 fps, and the render-loop wall time rose 3.5–5×. The same
20.06 ms appears under XWayland (GLX), so it is not specific to the Wayland backend.
Sync correctness did not break (0 identity mismatches throughout; no drops), but this
is the stall class 4f3fc13 removed, which is why `on` is not the Linux default.
Dispatch gaps stay under 3.4 ms in every run (main thread is not involved).

The large first-swap maximum (100–290 ms) is present at interval 0 on main too (window
mapping), not caused by this change; resize runs show 108–175 ms maxima on both main
and this branch (see the repeat table in the PR).

Tearing itself cannot be seen by a headless run; no by-eye check was made on Wayland by
the agent. The claim "no tearing on Wayland" rests on compositor behaviour, to be
confirmed by the owner with the `pan` fixture below.

## Measure runs (60 s, hidden window, new default vs origin/main)

`--vsync auto` is interval 0 on Linux, so these confirm the instrumentation and flag
changed nothing else.

| Run | Binary | Identity mismatches | Invalid | Drops A/B | Repairs | Max clock offset ms | Dispatch max / >16 ms |
| --- | --- | ---: | ---: | --- | ---: | ---: | --- |
| 1080 | main | 0 | 0 | 0/0 | 0 | 42 | 2.263 / 0 |
| 1080 | this branch | 0 | 0 | 0/0 | 0 | 42 | 2.173 / 0 |
| mixed, `--readback-every 8` | main | 0 | 0 | 0/0 | 2 | 72 | 3.325 / 0 |
| mixed, `--readback-every 8` | this branch | 0 | 0 | 0/0 | 6 | 72 | 2.225 / 0 |

Repair counts in the mixed run vary run to run on both binaries (main: 2, 4, 4, 10, 9;
this branch: 6, 17, 6, 12, 2 over five alternating runs): that is existing behaviour of
the 24/25 fixture, not a difference between the binaries.

## Tearing check by eye: the `pan` fixture

`frankenmux-wipe --fixture pan` generates (ffmpeg, at run time, deleted on exit) a
1920×1080 60 fps pair: a full-height white bar on black moving 24 px per picture
(1440 px/s, wrapping). Without `--measure` it opens an interactive window; press
Space to play. A swap that lands mid-scanout shows the bar cut into two horizontally
offset pieces for a frame. Compare `--vsync off` (control, should tear where tearing
is possible) with `auto`/`on`. The wipe split can be moved with the mouse.

## Windows measurements (PRISMA, d1802e2)

All runs `--visible --measure --profile`: 60 s on the 1080 and mixed fixtures, 30 s on
`pan`. Build: `-tags "mpvgl optimus"` for the GTX, default `-tags mpvgl` for Intel.
`auto` applied interval 1 on both. `off` is `--vsync off` (the previous behavior).

| GPU | Run | auto vs off |
| --- | --- | --- |
| GTX 1070 Max-Q | all | Swap p99 1.8-2.9 ms (auto) vs 2.0-3.8 ms (off); no swap over 16.9 ms. Presents equal (1461 vs 1461 on 1080); forward burst 17.5 vs 17.9 fps; wall-time differences within run-to-run noise. auto: 0 identity mismatches, 0 drops. |
| Intel UHD 630 | 1080, pan | auto and off equal, p99 about 1 ms. |
| Intel UHD 630 | mixed | **auto: p95 10.8 ms, p99 14.1 ms, max 21.2 ms; 108 swaps over 8.5 ms vs 1 with off.** The run ended with `composed_pair_stalled`. |

Reading:

- On the GTX the interval-1 wait is not visible in swap time (p99 under 3 ms): no
  render-owner stall was measured.
- On Intel with the 24/25 mixed pair, interval 1 is a **known partial wait to watch**:
  about 108 swaps waited more than half a 60 Hz refresh and the measured tail reaches
  21.2 ms (about 1.3 refreshes; a measured maximum, not a guaranteed bound). It is not
  the 20 ms-per-swap parking seen on Linux, and no mismatch or drop is attributed to
  it, but it is the one place the owner measurably waits on Windows. A pause or seek
  that arrives during such a swap waits for it.
- Intel starves in measure mode on every run with either setting (`cannot_keep_up`).
  `pan` with `--vsync off` also hit `composed_pair_stalled`, so that symptom also
  happens without vsync, but this does not show that vsync cannot contribute to the
  stall in the mixed `auto` run. Telling the two apart needs a matched reproduction
  on the mixed fixture.
- One GTX mixed run with `--vsync off` failed once with 100 identity mismatches and
  passed on repeat (existing flake; not an `auto` result).

Decision: `auto` stays interval 1 on Windows. `--vsync off` remains the documented
escape hatch (it restores the previous behavior exactly): use it if Intel mixed
playback shows stalls, or to A/B any suspected wait. The next step, if the Intel wait
matters in real use, is the dedicated presenter in option (c). Windows is still not
owner-verified: the by-eye `pan` check below is open.

## Windows validation (by eye, owner)

Build per [build.md](build.md) in MSYS2 UCRT64, both variants:

```sh
go build -tags mpvgl -o bin/frankenmux-wipe-intel.exe ./cmd/frankenmux-wipe
go build -tags "mpvgl optimus" -o bin/frankenmux-wipe-gtx.exe ./cmd/frankenmux-wipe
```

Run each step with the GTX build (on the GTX 1070 Max-Q) and with the Intel build
(on the UHD 630), 60 Hz panel as it is. Record `profile swap_samples=...` lines.

1. Control, tearing visible: `bin/frankenmux-wipe-gtx.exe --fixture pan --vsync off`,
   Space, watch the bar for ~20 s, Esc.
2. Default: `... --fixture pan` (auto = interval 1). Expect a solid bar, no cut.
   Also try `--vsync on` and `--vsync adaptive`; note any difference.
3. Stall measurement, new default vs control (same machine, one after another):
   `--measure --visible --profile --auto-exit 60 --fixture 1080` and
   `--measure --visible --profile --auto-exit 60 --fixture mixed --readback-every 8`,
   each with `--vsync off` and with the default.
4. Resize: `--measure --visible --resize-stress --profile --auto-exit 30 --fixture visual_sync`,
   default vs `--vsync off`; also drag-resize and move the window by hand during
   `--fixture pan` playback (modal loop) and check it still redraws and recovers.
5. Pass criteria: `identity_mismatch=0` everywhere, `drops_A=0 drops_B=0`,
   `cannot_keep_up=false`, no `repair` increase beyond what `--vsync off` shows,
   `dispatch_gaps_over16ms` unchanged, swap p99 no more than about one refresh
   (~17 ms at 60 Hz) and `max_clock_offset_ms` within one frame of the `--vsync off`
   run on the mixed fixture.

If Windows fails the stall criteria while the bar is solid, the next step is (c), a
dedicated presenter, not a different interval. If the bar still tears with `auto`,
report whether `--vsync on` / `adaptive` change it; do not close #20 until the owner
confirms by eye on both GPUs.
