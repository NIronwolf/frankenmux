# Inventory, queue, decisions and evidence

Support manual file pairs and optional scanning of configured library/recycle roots.
Offer an adapter for the prior prototype's review output (see [10](10-reference-code.md)), but define an independent,
versioned project schema. Avoid rescanning whole libraries unnecessarily.

Match conservatively using available identifiers and episode sets, then title/year and
other evidence. Handle multi-episode files, edition/cut ambiguity and multiple current
copies. Do not turn an ambiguous match into a removal recommendation.

Cache probes and expensive evaluations persistently and resumably, recording tool/schema
versions and file identity. Avoid relying on inode/device identities on platforms or
network shares where they are unavailable or unstable. Separate metadata identity from
optional content hashes. Detect missing or changed sources and stale evidence.

Show concise reasons and potential losses, not just scores. Let users choose preferred
video, main audio, commentary and subtitles, or mark keep-both, restore candidate,
removal candidate, unresolved and skip. Save notes, overrides, source identities,
evidence and preference versions. Resume the queue, filter actionable cases, and show
progress. Long jobs must be cancellable without freezing the interface.

Distinguish verified facts, heuristics and user judgments. Higher bitrate may help, but
encoding settings/mastering can dominate. More genuine discrete audio channels can be
valuable, but a filename such as DTS-ES is not proof of an extra discrete channel or
lossless audio. Downloaded x265 does not prove a direct master encode. Tdarr provenance
is useful context, not a universal quality verdict.

