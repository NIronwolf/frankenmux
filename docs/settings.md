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
- **Schema versions.** The version changes only when an existing key changes meaning or
  layout; that needs a migration (older files are migrated in memory on load and
  rewritten, with a `.bak`, on the next save) and tests. Adding a key that has a default
  does not change the version: a file without the key reads as the default, and a binary
  from before the key keeps it as an unknown key. `comparison.vsync` (#76) was added this
  way, so the schema is still 1 and there is no migration to run.

## Rules

- **Invalid values are not damage.** A file that is valid JSON, an object, with a usable
  `schema` and groups that are objects, but with a value a key does not allow (an unknown
  language, an unknown enum value), a JSON type the key cannot take (text for a true/false
  key, a number inside a list of languages, `null`), a path that is not absolute, a
  cross-key conflict (staging or cache inside a media root, staging inside the cache), or
  a path whose real location cannot be resolved (access denied, a stale network handle, a
  path through a file), is read as far as it goes (`Store.Load` gives `StatePartial`):
  every valid key is used, each invalid key is at its default, and each is named in the
  problems. A wrong JSON type on one key is only that key's problem. Nothing is moved or
  reset. A cross-key conflict is laid on the key from the file it names (the staging
  directory that is inside a media root, the media root that cannot be resolved). A
  media root is **never** given up to make room for a default: if the OS default staging
  or cache directory (the key is absent, empty, invalid or was set aside) is inside,
  equal to or around a media root, that directory is **unusable**. `Settings.StagingDir`
  and `Settings.CacheDir` return an error naming the key to set,
  `Settings.UnusableDirs` and `Store.Load`'s problems list it, `Validate` does not pass
  it, and `settings show` marks it NOT USABLE. Readable preferences stay in use and
  unrelated saves and repairs are not blocked; a change that would *introduce* such an
  overlap (a new root over a default, or a reset to a default inside a root) is refused.
  The repair is `settings set storage.cache_dir DIR` (or `storage.staging_dir`) with a
  directory outside every media root.
  - A write that changes some other key **keeps each invalid value in the file exactly as
    the user typed it** (whitespace inside the value may be compacted; every token is
    kept) and warns, naming the keys and the fix. We chose keep-and-warn over refusing
    the write: a refusal would make an unrelated preference change wait on a repair, and
    the raw text is already in hand, so nothing needs to be guessed.
  - `set KEY VALUE` or `reset KEY` (or `reset GROUP`, `reset`) on an invalid key replaces
    what the file held, so the user never has to edit the file by hand. A media root that
    is gone is removed with `settings set storage.media_roots ""` or
    `settings reset storage.media_roots`.
  - The preferences revision and hash are those of the settings in use (defaults for the
    invalid keys), so an invalid key never changes them by itself. An invalid key outside
    the `preservation` group cannot; one inside it counts as the default, which is what
    decisions are made under.
  - `preferences_revision` and `preferences_hash` that cannot be read are bookkeeping, not
    preferences: they are named and ignored, and the next write records the revision and
    hash of the settings in use (they are not kept as typed).
  - **`storage.media_roots` is judged entry by entry.** The usable entries stay in use;
    only the entries that are not usable (not text, not an absolute path, a filesystem
    root, a location that cannot be resolved) are left out. The whole list, as typed, stays
    in the file until `set` or `reset` replaces it. If the value is not a list at all
    (text where a list belongs), nothing is in use.
  - **An invalid media root is still protected.** An entry that is left out keeps its
    location off limits: staging and cache from the file are set aside, and `set` is
    refused, if they are inside it, equal to it or contain it. The comparison is lexical
    when the root cannot be resolved: the entry's cleaned path (also with surrounding white
    space removed, since a stray space is the likeliest reason an entry stops being
    absolute), case-folded on Windows and macOS like every other overlap check; a
    relative entry is cleaned but not made absolute, since what it is relative to is
    unknown. So the media inputs cannot be opened to staging by a typo in the list: fix
    the media root first (`set` or `reset` it), then the directory. There is no
    exception: an entry that contains a default staging or cache directory stays
    protected, and the default is unusable instead (see above).
  - While a media root is left out it is not in use for anything else, and a resolved
    overlap check cannot be made for it. Staging (M5) must check again before it writes,
    as below.
- **Damaged file** (ADR 0003 item 5: "a file that cannot be read"): not JSON, not an
  object, no usable `schema`, a group that is not an object, or larger than 1 MiB. (A
  wrong JSON type on a single key is not damage; see above.)
  Reading (`show`, `get`, `validate`, `path`, and `Store.Load`, `StateInvalid`) reports
  each problem with the key named, runs on the defaults, and never changes or moves the
  file. A write (`set`, `reset`; `Store.Modify`) applies the change to the defaults and,
  only if that succeeds, moves the damaged file to `settings.json.broken-<UTC time>` and
  writes a new one. The move happens under the lock, after checking that the file still
  has the content that was judged damaged. The preferences revision continues from the
  old file's when it can be read, plus one. The lock is advisory: an editor that does not
  take it can still change the file between that check and the move.
- **Problems with the machine are not damage.** A settings file that cannot be opened is
  reported and never moved. A path that cannot be resolved is an invalid value (above):
  overlap between staging, cache and the media roots is not certified for it, so it is
  not accepted. Path checks never walk to a parent after such an error. A hung network
  mount can still block the operating system call itself; staging (M5) must check again
  before it writes.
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
  The final values are reconciled with `Reset`: a key that is not explicit and ends at a
  value other than its default is written (so a `Reset` followed by an edit persists the
  edit, whether it equals the original value or not), and a reset survives only when the
  final value is the default.
- **Every command that opens the cache or writes outside the config directory checks the
  directory first** with `Store.CheckWritableDir(dir)` (or `Settings.CheckWritableDir`):
  not inside, equal to or around a protected media root (roots in use and invalid entries
  that are left out), whatever chose the path (flag, environment, settings, OS default).
  `frankenmux probe`, `recommend`, `pair show`, `pair open` and `queue probe` do this for their cache
  (`openCache`, `cmd/frankenmux/cachecheck.go`): if the
  directory is in a root, the cache is off for that run with a warning naming
  `--cache-dir` or `FRANKENMUX_CACHE_DIR`. Damaged or newer settings only warn, because
  the roots are then unknown. `queue probe` has nothing to do without the cache, so it
  stops with exit 1 and the same warning; the other commands run without it. These
  commands read the settings from `--config-dir`, else
  `FRANKENMUX_CONFIG_DIR`, else the OS default, like `frankenmux settings`. It does not
  read `storage.cache_dir` yet.
- **List order**: language lists are sets. Order never matters for what is kept or
  discarded, so they are stored sorted and de-duplicated, and reordering one is not a
  change (no new revision, no write). `storage.media_roots` is not part of the preferences
  hash; it keeps the order given, minus duplicates.
- **Preferences version**: `preferences_revision` goes up by one on every save that
  changes the content of the `preservation` group. `preferences_hash` is the SHA-256 of the
  group's canonical JSON (`Preservation.Canonical`: compact, fields in declaration order,
  lists sorted). Editing the file by hand is detected through the hash and counts as one
  change. `frankenmux decide` records both, and a snapshot of the group, with every decision (`Settings.Preferences()`; see [schema.md](schema.md), version 2), and `queue` flags decided pairs whose proposal a later change of this group would alter.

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

- `comparison.vsync` (`auto`, `on`, `off`, `adaptive`; default `auto`): the swap interval of
  the comparison window, the same four values as `frankenmux-wipe --vsync`. Read when the
  window starts; the flag overrides it for that run. Set it with
  `frankenmux settings set comparison.vsync off`. A wrong value in the file is that key's
  problem alone: the window starts on `auto` and prints one warning naming the key. See
  [vsync.md](vsync.md#the-vsync-setting).
