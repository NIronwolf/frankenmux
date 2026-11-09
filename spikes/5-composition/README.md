# Spike #5: wipe composition and sync (throwaway)

Measurement harness for issue #5. **Not product code; not merged.** Findings are in
the issue comment. This is a separate Go module (cgo against system libmpv, GLFW 3.5
and GL), so the root `go vet ./...` / `make check` never see it.

Requirements (Linux): libmpv (client API ≥ 2.5), GLFW 3.4+, OpenGL 3.3, ffmpeg with
libx264/libx265, `pkg-config`. It writes only to `-dir` (fixtures are generated with
`internal/testmedia`).

```sh
go build -o /path/to/scratch/spike5 .
cd /path/to/scratch                     # CLI screenshots use a short relative IPC socket
./spike5 -dir . sync                    # frame identity after seek/step/pause (A2 and B)
./spike5 -dir . -only B sync            # two-core approach only
./spike5 -dir . drift                   # 55 s playback, 60 Hz composite sampling
./spike5 -dir . -only follow [-visible] drift   # B with follower aligned at start
./spike5 -dir . color                   # B / A2 / libplacebo vs single-core render-API refs
./spike5 -dir . -only cli [-xopt hdr-compute-peak=no] color   # render API vs mpv CLI shots
./spike5 -dir . [-hwdec nvdec] perf     # serialized render cost, 1080p and 4K
./spike5 -dir . wipe                    # in-graph wipe movement (vf-command / graph rebuild)
```

Files: `gl.c` (GLFW hidden window, FBOs, nearest-texel wipe shader, GL timer queries,
mpv render-context glue), `mpv.go` (minimal libmpv bindings, argument-array commands),
`timeline.go` (content-time alignment model), `rig.go` (two-core and lavfi-stack
rigs), and one file per experiment.

`-only cli` opens short-lived standalone mpv windows on the current session.
