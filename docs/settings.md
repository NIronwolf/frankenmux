# Settings (`settings.json`)

Implemented by `internal/settings` and `frankenmux settings` (issue #46). Design: brief 04
and [ADR 0003](decisions/0003-local-persistence.md) item 5. The settings screen waits for
the widget layer (ADR 0002 item 7); until then the CLI is the editor.

## File

- Location: `settings.json` in the per-user config directory (Linux `$XDG_CONFIG_HOME` or
  `~/.config`; Windows `%LOCALAPPDATA%\frankenmux\config`; macOS
  `~/Library/Application Support`; each in a `frankenmux` directory). Override with
  `--config-dir` or `FRANKENMUX_CONFIG_DIR`. Tests always use a temp directory.
- Top level: `schema_version` (required, currently 1), `preferences_revision`,
  `preferences_hash`, then one object per group: `preservation`, `comparison`, `storage`,
  `output`. Only keys the user has set are written; the rest use built-in defaults.
  Unknown keys and unknown groups are kept when the file is saved.
- ADR 0003 names the version field `"schema"`; the file uses `schema_version`, as issue
  #46 specifies.

## Rules

- **Damaged file** (not JSON, a value fails its validator, staging inside a media root):
  load reports each problem with the key named, the app runs on defaults, and the file is
  never overwritten. `settings reset` (no argument) moves it to
  `settings.json.broken-<UTC time>` and starts over.
- **Newer `schema_version`**: defaults are used, the file is read-only (no set, no reset),
  and nothing is rewritten.
- **Saving**: every change is a read-modify-write under an exclusive lock on
  `settings.lock` (`internal/filelock`): read the file as it is now, apply the change,
  validate, write a temp file in the same directory, fsync, replace the file atomically
  (`rename` on Unix; `MoveFileEx` with replace-existing and write-through on Windows),
  and keep the previous file as `settings.json.bak`. A change that leaves the file as it
  was writes nothing. Readers take no lock: the replace is atomic.
- **Preferences version**: `preferences_revision` goes up by one on every save that
  changes the content of the `preservation` group. `preferences_hash` is the SHA-256 of the
  group's canonical JSON (`Preservation.Canonical`: compact, fields in declaration order,
  lists sorted). Editing the file by hand is detected through the hash and counts as one
  change. M4 records both with every decision (`Settings.Preferences()`).

## Languages

Language rules store ISO 639-2/B codes plus the tokens `original` and `any`. Input may be
a 2-letter code, a 3-letter 639-2/B or /T code, or an English name; all become the /B code
(`en`, `eng`, `English` → `eng`; `fra` → `fre`). The built-in table has about ninety
common languages, not the full ISO 639-2 list and no ISO 639-3 (so no Cantonese `yue`);
anything else is a validation error, never a guess. `und`, `mul`, `mis` and `zxx` cannot
be named in a rule. At match time (`settings.MatchLanguage`) a track whose language is
missing or `und` is never matched, even by `any`: it is held for review.

## Keys

`frankenmux settings show` lists every key with its default and explanation; the table in
the PR that introduced them is the reviewed list.
