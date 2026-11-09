# Clean interface and settings

The main view should be the comparison, with a concise queue and a collapsible component
selection panel. Keep development details out of the normal review flow. Make common
actions obvious and keyboard-accessible. Support light/dark system appearance and
display scaling. Avoid a wall of technical checkboxes on first launch.

Provide a simple settings interface with sensible grouping, short explanations, reset
to defaults, validation, and an optional advanced section. Settings should cover:

- **Preservation preferences:** main audio languages, preserve original-language audio,
  commentary, lossless audio, subtitle languages, forced/SDH tracks, chapters and alternate
  cuts. Explain how unknown languages are handled.
- **Comparison:** playback defaults, shortcuts, blind A/B labels, audio comparison
  loudness matching, color assumptions/overrides and performance settings.
- **Files and storage:** staging location, cache location/limit, concurrency, dependency
  paths and optional media/recycle roots. Defaults must come from the user's OS, not
  personal paths from this prompt. Stage outside media inputs.
- **Integrations:** optional Radarr/Sonarr connections, test connection, recycle roots,
  path mappings and import/export. Never require an API key merely to open local files.
- **Output/provenance:** filename template, track/container provenance and manifest options,
  plus a preview that validates the resulting filename on the target platform.

Use the initiating owner's choices as **editable initial preference defaults**:

| Preference | Initial default |
| --- | --- |
| Main audio | Preserve English and a film's original language |
| Commentary | Preserve, in any language |
| Lossless English audio | Preserve; propose merging where practical |
| Subtitles | Preserve English, including forced and SDH variants |
| Other-language dubs/subtitles | Do not preserve solely because they exist |
| Chapters | Do not preserve solely because they exist |
| Alternate cuts | Preserve separately; never silently collapse |
| Unknown or ambiguous tracks/original language | Hold for review; do not discard by inference |
| Blu-ray versus WEB | Evaluate individually; no universal source winner |
| Automatic deletion, replacement or installation | Disabled; not part of initial release |
| Release group/codec/bitrate preferences | Advisory context; no hard-coded quality winner |

These are user preferences, not universal truths. A new user must be able to change
languages and retention choices easily. Changing preferences should recompute
recommendations from cached evidence without rescanning unchanged media. Preserve past
decisions and identify those needing reconsideration; do not silently rewrite them.

Store settings in OS-appropriate per-user locations with a versioned schema. Keep API
secrets in an OS credential store where available; redact secrets from logs and normal
exports. Do not send telemetry or media anywhere by default.

