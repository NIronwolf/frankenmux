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
1.78), with square pixels. The HDR10 fixture uses synthetic 10-bit HEVC with
BT.2020/PQ signaling, mastering display and content light metadata; it is not a
reference for visually correct HDR luminance. No visual color claim is made.
Without libx265 HDR10 returns ErrUnsupported. Other variants prefer libx264 and
fall back to FFV1. Missing drawtext only omits human-readable text. Untagged
yuv420p codecs may report the codec's default limited range; primaries, transfer and matrix
remain unspecified. All requested explicit tags are checked with ffprobe.

Cache names hash the complete Spec and ffmpeg version's first line. Changing
installed fonts, encoder build configuration without changing that line, or the
generator implementation requires clearing the disposable cache. Tests use fresh
temporary directories. Concurrent identical requests can do redundant encoding;
only finished files are renamed into the cache.
