# Settings (`settings.json`)

Implemented by `internal/settings` and `frankenmux settings` (issue #46). Design: brief 04
and [ADR 0003](decisions/0003-local-persistence.md) item 5. The settings screen waits for
the widget layer (ADR 0002 item 7); until then the CLI is the editor.

## File

- Location: `settings.json` in the per-user config directory (Linux `$XDG_CONFIG_HOME` or
  `~/.config`; Windows `%LOCALAPPDATA%\frankenmux\config`; macOS
  `~/Library/Application Support`; each in a `frankenmux` directory). Override with
  `--config-dir` or `FRANKENMUX_CONFIG_DIR`. Tests always use a temp directory.
- Top level: `schema` (required whole number, currently 1; the name ADR 0003 gives it, with
  no alias), `preferences_revision`,
  `preferences_hash`, then one object per group: `preservation`, `comparison`, `storage`,
  `output`. Only keys the user has set are written; the rest use built-in defaults.
  Unknown keys and unknown groups are kept when the file is saved.

## Rules

- **Damaged file** (not JSON, a wrong shape, a value fails its validator, staging inside a
  media root): reading (`show`, `get`, `validate`, `path`, and `Store.Load`) reports each
  problem with the key named, runs on the defaults, and never changes or moves the file.
  A write (`set`, `reset`; `Store.Modify`) applies the change to the defaults and, only if
  that succeeds, moves the damaged file to `settings.json.broken-<UTC time>` and writes a
  new one, as ADR 0003 item 5 says. The move happens under the lock, after checking that
  the file still has the content that was judged damaged. The preferences revision
  continues from the old file's when it can be read, plus one. The lock is advisory: an
  editor that does not take it can still change the file between that check and the move.
- **Problems with the machine are not damage.** A settings file that cannot be read, or a
  configured path whose real location cannot be resolved (an error other than "does not
  exist": access denied, a stale network handle, a path through a file), is reported and
  the file is never moved for it. Overlap between staging, cache and the media roots is
  not certified for an unresolved path: it is a validation error that names the key. Path
  checks never walk to a parent after such an error. A hung network mount can still block
  the operating system call itself; staging (M5) must check again before it writes.
- **Newer `schema`**: defaults are used, the file is read-only (no set, no reset, nothing
  moved aside), and nothing is rewritten. Only `schema` is read for this decision, so a
  future file is never judged by today's rules.
- **Saving**: every change is a read-modify-write under an exclusive lock on
  `settings.lock` (`internal/filelock`). The lock is taken before the file is loaded, so
  the change is always applied to the current file, never to an earlier snapshot; two
  instances changing different keys both keep their change. This is the equivalent of
  ADR 0003's "check size and hash, reload, re-apply the changed keys" for writers that use
  the lock. Then: validate, write a temp file in the same directory, fsync, replace the
  file atomically (`rename` on Unix; `MoveFileEx` with replace-existing and write-through
  on Windows), and keep the previous file as `settings.json.bak`. A change that leaves
  the file as it was writes nothing. Readers take no lock: the replace is atomic.
- **Direct edits of the group structs** inside `Store.Modify` are held to the rules of
  `Set`. After the callback every field goes through its validator and the normalized
  value replaces it (`English`, `en` become `eng`); every field whose value changed is
  written as an explicit setting; the revision and hash are computed from the normalized
  values. An acknowledged edit is therefore always persisted, and a reload gives the same
  revision and hash. An edit that normalizes back to the loaded values writes nothing.
- **List order**: language lists are sets. Order never matters for what is kept or
  discarded, so they are stored sorted and de-duplicated, and reordering one is not a
  change (no new revision, no write). `storage.media_roots` is not part of the preferences
  hash; it keeps the order given, minus duplicates.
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
