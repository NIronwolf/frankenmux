# Issue 6: unequal cadence is a different alignment relation

Prepared from bd30478, tests/documentation only. No default sync policy, input
behavior, installed app, owner media or alignment API changed. No push/merge.

## Cause and scope

`Source.Target` maps content = local PTS + constant offset. Both playback clocks
run at speed 1. `FrameAlignment` asserts one cadence and rejects unequal FPS.
Neither represents the same ordered pictures retimed from 24000/1001 to 25.
A constant offset can align one selected pair but cannot remove accumulating
slope error. Installing a packet index improves timestamp accuracy, not content
correspondence. Repairing B toward equal PTS repeatedly enforces the wrong relation
for this case. A timestamp-interval match can therefore coexist with wrong pictures.

The prior `mixed` GUI fixture generates independent 25fps testsrc pictures and
codes, and its oracle checks timestamp containment. It remains useful for that
contract, but never established same-picture retiming support. FPS alone proves
neither retiming nor picture correspondence. This reproduction explains a class
of rapid divergence/end-jump failures; it does not diagnose an owner's release
from metadata alone. No private inventory or owner pictures were used here.

## Independent synthetic reproduction

`CadenceVariant` takes one generated, already coded sequence and either resamples
it to 25fps at unchanged wall time, or changes its picture timestamps to 25fps.
The test decodes every output picture's guards and ID independently of sync code,
checks every retimed ID against the original, and probes actual presentation PTS.
Fixture generation contains no call to the mapping under test. Audio is omitted
from these derivatives; this does not certify retimed audio behavior.

Run:

```sh
go test ./internal/testmedia -run TestCadenceContentRelation -v -count=1
FRANKENMUX_GUI_SYNC=retimed-unanchored go test -tags mpvgl ./internal/render -run '^TestComposedSync$' -v -count=1
FRANKENMUX_GUI_SYNC=mixed go test -tags mpvgl ./internal/render -run '^TestComposedSync$' -v -count=1
```

The first command passes only if the documented limitation is reproduced. It is
explicitly named/logged EXPECTED-LIMITATION: seven late-jump, adjacent backward/
forward and near-EOF requests mismatch for retimed pictures, both before and after
packet installation. The resampled case has zero mismatches against the original
picture present at each selected B timestamp. Sampling has a frame-grid phase:
it need not show the newly advanced A picture until the next B sample. This is
not an assertion that arbitrary resampling preserves every picture.

The second command **must fail** under current policy and is excluded from passing
sync coverage. All existing GUI controls remain enabled: shared/independent seeks,
steps, near EOF, selected-picture resume, pause, eight seconds of playback, delayed
index installation and post-index controls. The independent equal-picture oracle
is enabled rather than computing expected IDs from equal timestamps.

Final generated Linux native GUI negative: 4077 invalid/mismatched/stale samples;
playback had 4049 samples, all content mismatches, zero invalid IDs and zero
interval gaps. Pause also mismatched; post-index controls had 12 mismatches of 18.
The index installed during playback. This is submitted-buffer evidence, not
physical scanout, keyboard or color validation. A preceding writer revision also
failed (4230 samples); it is not substituted for the final result.

During fixture development the rawvideo decoder's default frame synchronization
changed frame count; passthrough decoding corrected the test harness. A trial CFR
encoder configuration conflicted with passthrough, and another trial expanded the
timebase excessively and was stopped. Final fixtures use filter-established 25fps,
1/25 encoder timebase and passthrough; the full decoded-count/identity assertions
pass. No production workaround or acceptance tolerance was added.

## Bounded proposal requiring parent/owner decision

For an explicit assertion of the same unedited ordered pictures, store two local
anchors and two cadences, validate each packet grid separately, and map
`B = anchorB + (A - anchorA) * fpsA/fpsB`. With A at speed 1, B must run at
`fpsA/fpsB` (about .95904 here); reversing the reference reverses the ratio.
Native speed 1 on both sides diverges immediately after any anchor. Unit evidence
checks an interior anchor, zero elapsed time (paused), and one/eight seconds after
resume; the proposed clock model matches decoded identities while unit-slope
clocks diverge. This model is test-only and is not a validated renderer feature.

For seeks/steps, use the anchor-relative picture ordinal and each source's actual
packet start. Revalidate on index installation without replacing selected pictures.
Coverage, cuts, VFR, duplicate pictures, unmatched openings and audio need explicit
handling; unequal rates must never silently select this policy. A second independently
matched distant pair can support a slope hypothesis and expose edits; it cannot
prove every intervening picture matches. Viewing retiming must not authorize merge
or track retiming. Preserve current held-key behavior in this work.

Next implementation acceptance should run a positive explicitly declared retimed
GUI mode through the same controls and clock/index transitions, retain this default
negative, and keep resampled/mixed positives. This work deliberately leaves that
policy decision to the parent/owner. Native Windows, physical scanout, owner release
correspondence and independent review remain pending.

Final local validation: `make check` passed (format, vet, Go tests, Linux build,
pure-Go Windows cross-build and license check); `git diff --check` passed.
Existing `mixed` GUI regression passed with 4234 playback samples, zero invalid
IDs/content mismatches and zero interval gaps. The new expected-limitation unit
regression passed. The native retimed GUI diagnostic failed as required above.
These are local results only; remote CI and reviews have not run for this commit.

## Explicit two-cadence implementation (2026-11-10)

The parent authorized the bounded opt-in above for this prototype. The historical
negative evidence and proposal remain above as a record of the cause, not as a
claim about the implemented mode. `FrameAlignment.Cadences` declares both local
rates; the existing `FPS` shorthand remains same-cadence only. Combining them,
partial declarations, nonfinite/nonpositive rates and absent anchors are rejected.
No container rate selects this relation. Each local packet-start grid is checked
independently against its declared cadence, including incomplete/duplicate timing.
Complete grids can establish CFR even when container FPS is unavailable. Timing
validation cannot establish content correspondence or detect same-duration edits:
the caller explicitly asserts unedited, same ordered pictures.

Targets use anchor-relative ordinals and B's own packet PTS. Before packet
installation they use the declared local grid; installation revalidates without
replacing anchors or selected pictures. Each cursor uses its own declared rate.
A runs at 1; B runs at fpsA/fpsB, retained through repair, seek, manual reanchor,
pause/resume and final diagnostic controls. The old trailing diagnostic speed=1
reset was removed: each run destroys its clients, so no reset command is needed
in teardown. New property application stays on control. Rendering never makes
unsafe client calls or waits for control; ownership and staged destruction remain.

The A/B bottom status strip displays the confirmed typed `speed` observation as
`RATE 1.00000x` / `RATE 0.95904x`, or `RATE ?` while unavailable. Pause does not
change that configured multiplier. Rate appears before the existing index/estimate
provenance so it remains visible in narrower windows. The bitmap font now includes
lowercase x. The title also names declared cadences and the requested clock ratio;
the bottom strip is the actual observed configuration, not that request.

Manual forward hold keeps its captured source/release safety gate. In explicit
retimed mode standalone A hold runs at 1 and standalone B hold retains fpsA/fpsB:
it advances only the selected source at its configured comparison clock rate.
Intentional independent selection remains open until resume reanchors the pair.
The future tap-while-playing preference is unchanged. No new shortcuts, automatic
content matching, viewing-to-merge authorization, color or hardware-default change.

Synthetic retimed derivatives now carry PCM audio transformed with atempo
25/(24000/1001). An independent PCM decode checks duration and the duration ratio;
GUI positives therefore exercise mpv with source audio present, rather than a
video-only follower. This does not validate owner soundtrack correspondence,
audibility, pitch quality, or physical audio/video latency.

Generic launch (anchors identify the same picture in both sources):

```sh
bin/frankenmux-wipe --aligned-fps-a 23.976023976023978 --aligned-fps-b 25 --aligned-frame-a 0 --aligned-frame-b 0 release-a.mkv release-b.mkv
bin/frankenmux-wipe --aligned-fps 23.976023976023978 --aligned-frame-a 0 --aligned-frame-b 0 release-a.mkv release-b.mkv
```

The second command retains the same-cadence shorthand. Reverse retiming declares
A=25 and B=23.976023976023978 with their independently identified anchors.
Default PTS mapping remains appropriate for resampled/shared-time comparisons;
retimed-unanchored remains an explicit failing limitation test.

Development failures preserved in ignored local logs: the added interval-duration
check rejected a synthetic last interval extending to fixture End; the unknown-FPS
check rejected an independently complete packet grid. Validation now checks finite
intervals and strict packet-start CFR, allowing complete grids to establish rate.
Neither failure was hidden with weaker content-ID tolerances.

Native Windows work running independently from bd30478 does not validate this
changed implementation: the changed head needs a Windows retest. Owner real-media
correspondence, physical scanout/color approval, remote CI and independent review
remain unconfirmed. No owner files were used, modified or made test dependencies.

### Validation for this implementation

Linux native Wayland / NVIDIA RTX 3090 Ti, generated fixtures only. Positive
retimed GUI runs passed with exact independently decoded/composed content IDs:

| Mode | Playback samples | Invalid IDs / mismatched IDs | Repairs |
| --- | ---: | ---: | ---: |
| retimed, delayed index | 5296 | 0 / 0 | 0 |
| retimed-reverse (25 to 24000/1001) | 5312 | 0 / 0 | 0 |
| retimed-immediate, interior picture-120 anchors | 5296 | 0 / 0 | 0 |
| retimed-repair, injected follower offset | 5208 | 0 / 0 | 1 |

These runs include initial/interior/late/near-EOF seeks, forward/back steps,
selected-picture resume, independent A/B controls and reanchor, eight seconds of
playback, pause and post-index controls. Post-index checks retain exact picture
identity, not a widened time tolerance. Equal local timestamp intervals are not
an oracle for retimed content; positive equal-PTS gaps are expected here. The
repair run recovered once and did not oscillate/reset its content relation.
Composed sampling also requires each typed observed speed to equal its intended
clock rate; unknown or incorrect observations count as measurement failures.

`TestObservedRate` passed configured B rate .959040959 -> 1, observer confirmation,
manual selection, captured B hold/release, resume and pause at both rates.
`TestForwardHold` passed with readbacks off/on, and `TestOwnerLifecycle` passed.
Those verify callback injection and client acknowledgement, not physical keyboard
or scanout latency. The existing full positive sync matrix passed: identical,
bframes, mixed, missing, uhd, cadence and cadence-trim. The default negative
retimed-unanchored failed as required: 5398 invalid/mismatched/stale samples,
including 5370 playback samples with mismatched content. This remains a deliberate
limitation outside positive coverage, not an unexplained green-suite exclusion.

Pure tests cover forward/reverse/same rates, interior and shifted anchors, targets
before/after index, local-grid corruption/missing/duplicate/VFR timing, reanchor,
missing opening/end coverage, unknown/invalid rates and bounded clock ratios
(.01 through 100). Independent decoded PCM duration verification passed.
Unequal-cadence packet-index failure is fatal: the provisional assertion cannot
silently continue after grid validation becomes unavailable.

Final local gates: `make check`, `make wipe`, native `go vet -tags mpvgl ./...`,
native `go test -tags mpvgl ./...` and `git diff --check`. Native GUI results are
submitted-buffer/content evidence. Windows cross-build is compiled-only;
native Windows changed-head retest, owner real-media confirmation, color/scanout,
remote CI and required cross-family review remain pending. No push or install.

Native CLI checks also rejected mixed shorthand/per-source flags and an omitted
B anchor with exit 1 and explicit errors. The previously documented strict
software/auto color parity delta-1 failure was outside this cadence change and
was not rerun or declared resolved; color configuration is unchanged.
