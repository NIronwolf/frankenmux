# Synthetic fixtures

Use `Generate(ctx, Variants()["fps24"], stagingDir)` with a disposable directory
(e.g. `t.TempDir()` or the gitignored `testdata/generated/`). No owner media is
read or modified. ffmpeg must be on PATH; verification also needs ffprobe.
The implementation uses the Go standard library and local ffmpeg executables.

Source frame identities run from zero through Frames-1 (at most 65536).
StartOffset drops initial source frames, and CutStart/CutEnd removes a half-open
source interval. Both preserve burned-in source identity while output timestamps
are reset to zero. The cut variant removes identities 48–71 from 96 source frames.
The offset variant begins at identity 12. These are content offsets, not nonzero
container start timestamps. Text, when drawtext is installed, shows source number
and source PTS before selection; decoding never depends on a font.

The top two rows each have twenty cells: WB guards, eight identity bits repeated
twice, then WB guards. Row zero holds bits 0-7, row one bits 8-15. White means one, least significant bit first. Decode original
resolution frames; arbitrary resizing or cropping is outside the decoder contract.
The pattern uses limited-range luma endpoints and a mid-gray decoder threshold,
so decoding tolerates both full and limited range interpretations.

The aspect variants are 860x360 (approximately 2.39) and 640x360 (approximately
1.78), with square pixels. The hdr10 fixture converts BT.709 to BT.2020/PQ with zscale at 203-nit reference white. hdr10_mislabelled retains the retag-only case. The visual_sync variants alternate full-frame fields. HDR10 uses synthetic 10-bit HEVC with
BT.2020/PQ signaling, mastering display and content light metadata; visual appearance requires owner verification.
Without libx265 or, for converted PQ, zscale, the corresponding variant returns ErrUnsupported. Other variants prefer libx264 and
fall back to FFV1. Missing drawtext only omits human-readable text. Untagged
yuv420p codecs may report the codec's default limited range; primaries, transfer and matrix
remain unspecified. All requested explicit tags are checked with ffprobe.

Cache names hash the complete Spec and ffmpeg version's first line. Changing
installed fonts, encoder build configuration without changing that line, or the
generator implementation requires clearing the disposable cache. Tests use fresh
temporary directories. Concurrent identical requests can do redundant encoding;
only finished files are renamed into the cache.

`CadenceVariant` derives 25fps fixtures from one already coded input: wall-time
resampling duplicates/drops pictures; retiming preserves their ordered IDs and
changes their timestamps. `TestCadenceContentRelation` independently decodes both
cases and explicitly reports the current unit-slope retiming limitation. See
[the sync evidence](../../docs/issue6-retimed-cadence-evidence.md) for the opt-in
GUI diagnostic that must fail under current policy.
