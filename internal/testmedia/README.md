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
