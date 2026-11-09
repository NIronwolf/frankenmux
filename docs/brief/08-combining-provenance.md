# Combining and provenance

Generate explicit merge plans from selected components: exact sources, stream selections,
timing evidence, warnings, proposed filename and estimated staging space. Check that the
files still match their reviewed identities before processing and publishing a stage.

Use stream copying without re-encoding. Hold different cuts, uncertain sync or unsupported
retiming. Equal runtime is not sync proof. Existing sampled audio-alignment logic may be
adapted, but retain its sampling limitations and validate commentary/subtitle timing too.

Write only to a user-configured staging directory outside source/media roots, with
collision-safe temporary output and completion handling. Handle cancellation, restarts,
insufficient space and partial outputs. Verify copied stream payloads using a documented
method that accounts for legitimate container/bitstream representation changes. Let the
user play the staged output and inspect its plan and verification results.

Preserve video/audio/commentary/subtitle release-group provenance in appropriate names,
track/container tags and a machine-readable manifest. Keep the actual video group
distinct from donor groups. Handle unknown groups, re-encodes, repeat merges and later
upgrades without erasing original credit. Track evidence of unchanged streams rather
than trusting a filename. `MERGED` is provenance, never a positive quality bonus.

For example, an illustrative name might be:

`Title (Year) [MERGED][VideoGroup=GroupA][CommentaryGroup=GroupB]-MERGED.mkv`

Make templates configurable and validate Windows filename/path restrictions. Warn that
media managers may rename files or reinterpret release groups. Do not silently edit
app naming or scoring configuration to compensate.

