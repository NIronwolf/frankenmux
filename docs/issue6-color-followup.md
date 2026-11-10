# Issue 6: SDR brightness diagnosis

The comparison profile's forced `target-peak=100` changes SDR output values on
mpv 0.41.0. It is not just descriptive metadata for a 100-nit monitor. Restoring
`target-peak=auto` removes the measured brightness change. Keep the existing
BT.709 / BT.1886 comparison target, filtering, synchronization and resize path.
This is a correction to the spike profile, not an accepted output architecture.

## Controlled evidence

Linux, Wayland, NVIDIA GeForce RTX 3090 Ti; standalone mpv reports
`v0.41.0-dirty`, libmpv pkg-config reports 2.5.0 (client ABI, **not** the player
release), GLFW 3.5.1. The synthetic fixture is a single losslessly encoded frame:
256×64, limited-range 8-bit YUV420, BT.709 matrix, horizontal luma ramp. Its
transfer/primaries are initially unspecified. No source file difference, frame
selection difference or scaling is involved. Tests also cover explicit BT.709
transfer/primaries and a second band of chroma patches.

Readback of red-channel codes from the app's render FBO:

| Source column | 32 | 64 | 128 | 192 | 224 | 240 | 254 | 255 |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| Automatic transfer and peak | 28 | 60 | 124 | 188 | 220 | 237 | 251 | 253 |
| BT.1886, automatic peak | 28 | 60 | 124 | 188 | 220 | 237 | 251 | 253 |
| Automatic transfer, peak 100 | 38 | 79 | 164 | 211 | 234 | 247 | 255 | 255 |
| Original BT.1886, peak 100 | 38 | 79 | 164 | 211 | 234 | 247 | 255 | 255 |

The old profile collapses the last four columns of this synthetic ramp to full
RGB white; the automatic reference does not. This demonstrates loss of highlight
code distinctions in this fixture, **not** clipping in the reported movie image.

Standalone `/usr/bin/mpv`, paused on that same frame at 256×64, was tested with:

- Normal user configuration enabled, with audio/OSC/OSD disabled for measurement.
- `--no-config` with the same measurement options.
- `--no-config --vo=gpu` (libmpv uses the GPU renderer, whereas this standalone
  installation automatically selects `gpu-next`).
- `--no-config --vo=gpu` plus the original comparison target/filter options.

IPC queries of the first two runs gave automatic target transfer/primaries/peak,
ICC profile empty, ICC auto disabled, target colorspace hint automatic, tone
mapping automatic. Their window screenshot pixel arrays agreed exactly. Each was
within one code value per channel of the automatic-peak libmpv FBO, over the whole
frame. The standalone `gpu` reference also agreed within one code value. Forcing
the original profile in standalone reproduced the brightened ramp (mid-gray red
164 instead of 123–124). This is measured effective configuration for these new
runs, not a claim that all possible user/system configuration is absent, nor a
query of an existing owner's player instance.

The initial libmpv FBO and composed backbuffer agreed exactly (accounting for
vertical orientation). `GL_FRAMEBUFFER_SRGB` was disabled after libmpv rendering
in these runs. Deliberately enabling it before composition changed mid-gray red
124 to 185 before the fix. The compositor now explicitly disables this conversion
because the RGBA8 textures already contain encoded output values. The injected
state test now preserves every pixel. Thus the observed normal run does **not**
implicate an actual libmpv state leak; the reset guards a separately demonstrated
hazard.

## Reproduce

On a Linux desktop with the native dependencies and ffmpeg installed:

```sh
FRANKENMUX_GUI_COLOR=1 go test -tags mpvgl ./internal/render -run TestColorOutput -v -count=1
```

The test generates the fixtures in a temporary directory, compiles a small C
harness against the production native compositor, and passes it the actual Go
profile. It checks FBO versus composed pixels, automatic target reference,
inherited sRGB state, and the original 100-nit negative control. It uses hidden
GLFW windows; it needs desktop OpenGL and is deliberately opt-in. It does not
establish native display accuracy.

For an independent standalone check, use the same generated ramp and native-size
window, pause at its only frame, and compare `screenshot-to-file <output> window`
via mpv IPC. Repeat with normal user configuration, `--no-config`, `--vo=gpu`,
and the comparison profile. Query `current-vo`, `video-params`,
`video-out-params`, `options/target-trc`, `options/target-peak`,
`options/target-prim`, `options/icc-profile`, `options/icc-profile-auto` and
`options/target-colorspace-hint`. Window captures measure renderer code values;
they are not measurements of emitted display light. The test harness captures
its backbuffer immediately before swap and asserts the compositor's orientation.

The installed 0.41 manual agrees with the primary
[mpv target-peak documentation](https://mpv.io/manual/master/#options-target-peak):
peak limits output signal levels, can insert tone mapping, and normally should
not be set for SDR. The installed manual specifies an automatic SDR peak of 203.
Do not generalize the numeric results to other versions without rerunning the
fixture. The current upstream manual describes additional output capabilities;
the presence of an option is not proof of backend/protocol support here.

## Limits and remaining owner validation

This fixes a repeatably demonstrated SDR value change. It does not establish a
calibrated output contract. No display ICC blob is supplied through the libmpv
render API, and GLFW surface color signaling has not been validated against
standalone mpv's native Wayland signaling. Equal render/readback values do not
prove equal compositor transforms or display light. Monitor configuration was
not changed. No owner media, screenshots or private playback records are part of
these tests or this evidence.

The original report compares differently sized images and potentially different
sources/frames. Its precise cause cannot be assigned from that screenshot alone.
For critical evaluation, the owner must repeat the comparison with the corrected
build and **the same file and decoded frame**, at matching native size, first
against their effective normal mpv and then the reproducible no-config reference.
Record source range/matrix/primaries/transfer (including inferred values), output
VO/configuration, monitor/output and ICC/color signaling. Compare native-size and
scaled views separately. A residual difference should be investigated as an
output/ICC/scaling issue, not tuned away by eye.

HDR remains outside this spike's trustworthy brightness comparison; changing
SDR peak handling does not validate HDR or authorize a new color pipeline ADR.
Linux evidence is GPU readback on Wayland, not owner-verified color. Windows
native render/runtime and owner visual verification remain pending. Windows
checklist: build the native `mpvgl` target with supported libmpv/GLFW dependencies;
repeat the same-file/frame SDR ramp and highlight comparison against effective
normal/no-config mpv; confirm resize/wipe/pause/step behavior; record GPU, backend,
ICC/output state and owner result. The default Windows cross-build is only the
non-native stub and supplies no native color evidence.

## Checks for this change

| Check | Result |
| --- | --- |
| `make check` | Passed; Windows cross-build is non-native only |
| `go test -tags mpvgl ./internal/render` | Passed (opt-in GPU tests skip without their environment flags) |
| `FRANKENMUX_GUI_COLOR=1` color regression | Passed for both transfer variants, including chroma patches and injected sRGB state |
| Remove sRGB reset, repeat color regression | Failed as intended on injected state; reset restored afterward |
| `FRANKENMUX_GUI_SYNC=identical` | First corrected-profile run failed `initial matching frame landing unconfirmed`; original-profile comparison run passed; corrected-profile retry passed |

The successful sync retry exercised seeks, stepping, manual boundary controls,
repair, fullscreen/resize and matched composed identities with zero invalid IDs
or mismatches. The initial startup failure's cause was not established; the retry
alone does not demonstrate startup reliability or prove the failure unrelated to
this change. Parent review should retain this qualification. Cross-family review,
Windows native runtime and owner verification remain pending.

## Sync diagnostic follow-up at prepared `2fc76d9`

The original corrected-profile startup failure above remains unresolved evidence.
Independent review subsequently passed matched startup but failed `hotkey modifier
dispatch mismatch`. Neither failure is erased by later passes, and neither is
attributed to color. `target-peak=auto` and the approved framebuffer-sRGB reset
remain unchanged.

A six-run sequential diagnostic batch passed, but its first run recorded a real
physical Space press (GLFW key 32, scancode 57, action press, modifiers zero)
entering the automated queue while controls polled events. Thus physical input
contamination is demonstrated in this environment, not merely hypothesized.
It does not identify the input responsible for the earlier review failure.

A controlled negative trial disabled only measurement's physical-input guard,
then placed a physical-callback Space immediately before an injected period.
The actual callback → queue → input → production-dispatch assertion failed:
expected key 46/side 0, actual key 32/side 0; queue head 1, tail 2, count 1,
next 46. This reproduces the modifier-error mechanism without assigning it to
color. The negative trial is a deliberate failure, excluded from passing checks;
its temporary edits were restored.

Automated measurement now rejects physical keyboard and mouse control changes
while continuing to poll window events. Injected press/repeat/Shift events still
use the actual callback, queue, input and production dispatcher; the saturated
repeat-queue/q assertion remains enabled. A regression explicitly sends physical
Space, shifted repeat and q through that callback boundary and requires no queued
input or close flag. Ordinary interactive mode keeps physical controls. The
measurement flag is explicitly set and cleared for each Run, including a return
to ordinary mode. A new window also resets its redraw flag and composed identity
sentinels, so repeated startup checks cannot certify a previous window's cached
readback.

Errors now include expected and actual key/side, action/modifiers, queue indices,
count/next item, last callback and close state; image-dispatch errors include both
decoder/composed IDs and the fixed-side expectation. Startup measurement prints
both sides' actual synchronous and observed PTS, rendered PTS, mapped PTS, start,
FPS, decoded ID, render/new-frame serial, restart/seeking/completion state and
cursor anchor, before and after initial follow, with the follower target.

The focused startup test reuses generated media for forty initializations and
requires frame-zero decoder and composed identities, separate from the full
control suite. An initial forty plus five batches of forty (240 initializations)
passed without reproducing the original landing failure. These traces include
late FPS observations and initial playback restarts still outstanding before
follow; they do not establish either as the earlier failure's cause. No speculative
startup tolerance, content acceptance or retry was added. The original startup
failure remains unexplained and should be investigated using the richer trace if
it recurs; these bounded passes are not a claim of a startup-race correction.

Final-code startup repetition after the window reset passed another forty
initializations with fresh composed identity sentinels (280 focused decoder
initializations overall). The earlier 240 preceded that reset and cannot alone
establish a fresh composed readback for every reopened window. Reproduce the
focused check with:

```sh
FRANKENMUX_GUI_SYNC=identical go test -tags mpvgl ./internal/render -run '^TestInitialLanding$' -v -count=1
```

Final local checks on Linux Wayland / NVIDIA RTX 3090 Ti:

| Check | Result |
| --- | --- |
| `make check` | Passed; Windows is non-native cross-build only |
| `make wipe` and native renderer unit tests | Passed |
| Color regression, two repetitions | Both transfer variants/chroma/sRGB passed each time; mid-gray 124 versus negative-control 164 |
| Final focused startup test | 40/40 passed with fresh composed readbacks |
| Final full sync/control suite | All ten runs below passed |
| `git diff --check` | Passed |

| GUI case | Repetitions | Playback samples per repetition |
| --- | --- | --- |
| identical | 3 | 6966, 7024, 7029 |
| bframes | 1 | 7130 |
| mixed | 1 | 7044 |
| missing | 1 | 6976 |
| cadence | 1 | 6914 |
| cadence-trim | 2 | 7134, 7014 |
| uhd | 1 | 6379 |

All final synchronized phases had zero invalid/mismatched content IDs, matching
final composed/decoder playback identities, zero drops and no throughput warning.
Both-side independent controls, boundary no-ops/recovery, selected-picture resume,
five-second seeks, 48-picture held-control bursts, callback Shift/repeat dispatch
and flooded-queue quit remained enabled. These are scripted manual-control
assertions, not physical keyboard delivery. Identical retained resize/fullscreen
and injected repair stress; UHD retained resize/fullscreen stress. Trimmed cadence
retains its known 458 ms timestamp-interval gap while its independent burned-in
content oracle matches; that timestamp gap is not hidden or reclassified.

The six diagnostic and six pre-window-reset isolated full runs also passed; they
are distinct from the ten final-code runs above. Full original/negative/final
logs remain ignored locally, not committed. The original startup failure and
review modifier failure remain recorded. No new startup/content tolerance,
error suppression or passing retry substituted for a failing assertion.

Highest evidence is Linux GUI submitted-buffer runtime on generated media.
Physical scanout/keyboard delivery, owner same-file/frame visual color approval,
native Windows and cross-family review remain pending. Remote CI has not run
for this local commit. No monitor configuration, installed application or owner
media was changed; no push or merge was performed.
