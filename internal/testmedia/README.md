# Synthetic fixtures

Use `Generate(ctx, Variants()["fps24"], stagingDir)` with a disposable directory
(e.g. `t.TempDir()` or the gitignored `testdata/generated/`). No owner media is
read or modified. ffmpeg must be on PATH; verification also needs ffprobe.
The implementation uses the Go standard library and local ffmpeg executables.

Source frame identities run from zero through Frames-1 (at most 262144, about
three hours at 24 fps).
StartOffset drops initial source frames, and CutStart/CutEnd removes a half-open
source interval. Both preserve burned-in source identity while output timestamps
are reset to zero. The cut variant removes identities 48–71 from 96 source frames.
The offset variant begins at identity 12. These are content offsets, not nonzero
container start timestamps. Text, when drawtext is installed, shows source number
and source PTS before selection; decoding never depends on a font.

The frame code is one band across the top of the picture. Its height is
`CodeHeight`: about 1/64 of the picture height, snapped down to whole 16 px
coding blocks and never below 16 px (16 px at 360p and 1080p, 32 px at 4K), so
its edges stay sharp and cheap to encode. The band holds 40 equal cells of
`Width/40`: an on/off guard pair, 18 identity bits (least significant first),
the same 18 bits again, then another on/off guard pair. Each half of the band
therefore carries a complete identity, which lets a 50% wipe read both sides.
Cells are mid-grey (on 0x999999, off 0x666666) to keep the band from strobing.
The decoder thresholds each half halfway between its own guards, so grey levels,
full or limited range and PQ pictures all decode the same way; guards with too
little contrast are rejected as "no code". Decode original-resolution frames;
arbitrary resizing or cropping is outside the decoder contract.

Color variants for `internal/media`: `untagged_hd` (1280x720), `untagged_ntsc`
(720x480) and `untagged_pal` (720x576) carry no color tags, at the sizes where
mpv's guess changes; `hdr10` (BT.2020/PQ, mastering display, content light),
`pq_no_static` (the same signaling without static metadata), `hlg` (BT.2020 with
the HLG transfer, no static metadata) and `hdr10plus` (static metadata plus
per-frame HDR10+ dynamic metadata, which needs libx265 built with HDR10+ and
otherwise returns `ErrUnsupported`). `tags_bt601`, `range_full` and the other
tagged variants already existed. None has Dolby Vision, which ffmpeg cannot
write; its tests use canned ffprobe output.

The aspect variants are 860x360 (approximately 2.39) and 640x360 (approximately
1.78), with square pixels. The hdr10 fixture converts BT.709 to BT.2020/PQ with zscale at 203-nit reference white. hdr10_mislabelled retains the retag-only case. The visual_sync variants alternate full-frame fields. HDR10 uses synthetic 10-bit HEVC with
BT.2020/PQ signaling, mastering display and content light metadata; visual appearance requires owner verification.
Without libx265 or, for converted PQ, zscale, the corresponding variant returns ErrUnsupported. Other variants prefer libx264 and
fall back to FFV1. Missing drawtext only omits human-readable text. Untagged
yuv420p codecs may report the codec's default limited range; primaries, transfer and matrix
remain unspecified. All requested explicit tags are checked with ffprobe.

File names are readable and end in a short hash, for example
`fps24-1920x1080-1680f-1a2b3c4d.mkv` (offsets, cuts, `pq`, `hdr10tag` and
`vsync` are added when set). The hash covers the complete Spec, the generator
version and ffmpeg version's first line. Changing
installed fonts, encoder build configuration without changing that line, or the
generator implementation requires clearing the disposable cache. Tests use fresh
temporary directories. Concurrent identical requests can do redundant encoding;
only finished files are renamed into the cache.

`CadenceVariant` derives 25fps fixtures from one already coded input, named
after it with `-retimed25` or `-resampled25` appended: wall-time
resampling duplicates/drops pictures; retiming preserves their ordered IDs and
changes their timestamps. `TestCadenceContentRelation` independently decodes both
cases and explicitly reports the current unit-slope retiming limitation. See
[the sync evidence](../../docs/issue6-retimed-cadence-evidence.md) for the opt-in
GUI diagnostic that must fail under current policy.

## Shot-list fixtures

`GenerateShots(ctx, list, variant, dir)` renders a `ShotList`: a timeline of
static, low-entropy looks (a tinted background at one of eight brightness
levels 30 apart, a faint grid and a box) with the frame code band on top. Shot
times are in seconds, so one list renders the same timeline at any rate. Each
shot is encoded separately as raw H.264 (small ffmpeg graphs, safe for Windows
command-line limits), the streams are concatenated byte for byte, and muxed
once to Matroska with exact frame timing (plus a FLAC sine track when
`Audio` is set). libx264 is required; without it the call returns
`ErrUnsupported`. A 30-minute 1080p side is about 64 MB and takes about a
minute.

Shots can start with a hard cut, a dissolve, or a linear fade through black,
and can carry traps that are not cuts: a single white flash picture, a slow
sideways pan, and `Near` (the previous look 24 levels brighter: a real cut with
little visible difference). Variant B is an edit of A: `Only` shots appear in
one variant, and `TrimB` shortens a shot's end in B. Frame IDs are positions
on the master timeline (all shots), so a removed shot shows up as a jump in IDs.

`ShotList.Truth(variant)` gives the ground truth in output picture numbers:
cuts (including edit joins), gradual ranges, flashes, pans, and spans of
consecutive IDs. `GenerateShots` writes it beside the video as JSON. Detection
tests must ignore the frame code band, which changes every picture.

`TestShotList` covers every case once in about a minute; `LongShotList` repeats
a 15-minute pattern to any length. With `edits`, the first repetition carries
the B edits, which leave a gap in variant A's IDs; playback measurement needs
the unedited list, because it assumes contiguous IDs.
`TestShots` checks every picture's ID and that a simple frame-difference
detector finds exactly the true cuts and none of the traps. `TestLongShots`
does the same for the 30-minute 1080p pair when `FRANKENMUX_LONG_DIR` is set.


## Auto-alignment fixtures (F1-F10)

These are the fixtures of section 11 of
[the auto-alignment design note](../../docs/design/auto-alignment.md). All are
generated at test time. Lists take a size and rate; tests use 160x90.

| # | Entry point | Content and ground truth |
| --- | --- | --- |
| F1 | `AlignmentList`, `ShotList.Grade`, `Grades()`, `GradeRatePair` | 6 min; A at 24000/1001, graded B at 25 fps native, resampled and retimed. `RatePair.Piece` and per-side event times |
| F2 | `OpeningTailList` | A-only 45 s opening and 60 s tail; `Pieces` |
| F3 | `PatternList` | metronome, sparse, static, strobe, repeated, slow regular |
| F4 | `DriftVariant`, `Drift.Time` | FFV1 re-encode, timeline runs (1+d) from picture K |
| F5 | `OffsetRemux` | stream copy with a nonzero container start |
| F6 | `UnrelatedList(seed)` | independent cut sequences from the same eight looks |
| F7 | `FlashList` | `FlashCase`: first picture and per-picture luma levels |
| F8 | `CloseCutList` | `CloseCase`: true changes and the events the detector should report |
| F9 | `TwinList` | equal-mean cut and dissolve |
| F10 | `EditFixtures`, `Pieces` | insertions, event-free stretches, two offsets |

`ShotTruth.HardEvents()` lists cuts and flashes (a dropout counts as a flash)
in picture numbers. `Flicker` holds strobing ranges, whose pictures are in
neither list. For `CloseCutList` use `CloseCase.Want`, not the truth: the design
merges cuts 1-2 pictures apart and reads a returning level as a flash. `Pieces`
gives content correspondence (`B = Ratio*A + Offset`, seconds); whether a long
event-free stretch should split a suggestion is the matcher's decision
(`EditFixture.Static` says where it is).

Grade conventions: `Gamma` is the exponent on normalized luma (0.8 lifts),
`Brightness` is in display codes, and grades never touch the frame code band.

**Ignore the frame code band when detecting.** At 160x90 it covers the top 16
of 90 rows, and where many ID bits flip at once (around picture 4096, 8192) it
alone changes the whole-picture 16x9 mean by about 6 codes, the detector's
floor. Crop `CodeHeight(height)` rows, or skip the top two block rows.

The F1-F10 tests add about 80 s on four cores. Real-size F1 files are opt-in:
`FRANKENMUX_LONG_DIR=... go test ./internal/testmedia -run TestLongGradeRatePair`.

## Stream-layout fixtures

`GenerateTracks(ctx, name, TracksVariants()[name], dir)` writes a three-second
Matroska file for tests that read stream metadata (`internal/media`), not
picture content: it has no frame code. `rich` carries six audio tracks (AC-3
5.1, PCM, FLAC) with languages, titles and dispositions, including a commentary
declared by its disposition bit and another that only the title says, six
subtitle tracks (SubRip, ASS, a bitmap VobSub, forced and hearing-impaired
bits), and three chapters. `bare` has no language, title or chapter tags.
`anamorphic` is 640x360 with 4:3 pixels. `dts` holds a DTS core track and
returns `ErrUnsupported` without ffmpeg's experimental `dca` encoder. The
bitmap subtitle is a hand-written one-picture VobSub, so no extra tool is
needed. Files are not cached; use a disposable directory.
