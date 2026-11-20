# frankenmux.db schema

`frankenmux.db` holds what the owner cannot rebuild: pairs, and later decisions, notes and
evidence ([ADR 0003](decisions/0003-local-persistence.md)). It is a SQLite file in the
per-user data directory, never next to media, with `synchronous=FULL` and WAL mode.
`cache.db` (the probe cache) is a different, disposable file; see the ADR.

| | Linux | Windows | macOS |
| --- | --- | --- | --- |
| Directory | `$XDG_DATA_HOME/frankenmux`, else `~/.local/share/frankenmux` | `%LOCALAPPDATA%\frankenmux\data` | `~/Library/Application Support/frankenmux` |

Override with `--data-dir` or `FRANKENMUX_DATA_DIR`. `frankenmux db path` prints the file name;
`frankenmux db check` reports versions and runs SQLite's integrity checks;
`frankenmux export` writes everything as JSON.

## Rules that are not tables

- **Never repaired.** A damaged file, or a SQLite file that is not ours, is refused and left exactly as
  it is. It is never renamed aside or recreated. The message names the file and the newest backup.
- **Ownership.** A file is ours if it has no tables, or a `meta` table, the `sources` and `pairs` tables
  and an `application_id` of 0 or `0x46524D58` ("FRMX").
- **Backups.** Before a migration of an existing database, `VACUUM INTO` writes
  `backups/frankenmux-v<schema>-<UTC time>.db` next to the database. The copy is opened and
  integrity-checked before the migration starts. Backups are never pruned automatically.
- **Restoring.** With frankenmux closed, move `frankenmux.db` and its `-wal` and `-shm` files aside, then
  copy a backup to `frankenmux.db`.
- **Versions.** `meta.schema_version` is the version written. `min_reader` and `min_writer` are the oldest
  binary schema that may read or write the file. A binary below `min_reader` refuses; below `min_writer`
  it opens read-only.
- **Times** are Unix seconds, UTC. A file's mtime is exact seconds plus nanoseconds.
- **Paths** are stored exactly as given: absolute, cleaned, no case folding.

## Adding a version

Append a `migration` to `internal/store` (`migrations`), with its `migrateVN` function and the
`min_reader` and `min_writer` it needs. Never edit an entry that has shipped. Update this file and
`Export`; bump `ExportSchemaVersion` only if the JSON layout changes incompatibly.

## Version 1

### `meta`

Key/value integers: `schema_version`, `min_reader`, `min_writer`, and `write_seq`, which every write
transaction increments (the migration uses it to notice a write between its backup and its lock).

### `sources`: a media file that was seen

| Column | Meaning |
| --- | --- |
| `id` | Primary key. |
| `path` | Exact path, unique. |
| `size`, `mtime_sec`, `mtime_nsec` | File identity when last seen. |
| `fingerprint_algorithm`, `fingerprint` | Content fingerprint, or both NULL when not computed. Dropped when a re-seen file's size or mtime changed. |
| `first_seen`, `last_seen` | Unix seconds. |

### `pairs`: two sources being compared

| Column | Meaning |
| --- | --- |
| `id` | Primary key. |
| `source_a`, `source_b` | Foreign keys to `sources.id`; must differ. |
| `title` | Free text, may be empty. |
| `created` | Unix seconds. |
| `last_opened` | Unix seconds, NULL if never opened. |
| `archived` | 0 or 1. Pairs are archived, never deleted. |

### Who writes version 1

`frankenmux pair add` inserts sources and pairs (a pair of the same two sources, in either order, is
never inserted twice); `pair open` updates a source's identity and fingerprint and sets
`pairs.last_opened`; `pair archive` and `unarchive` set `pairs.archived`. Nothing is deleted. A queue
state (`new`, `opened`, `source missing`, ...) is never stored: it is worked out on every run from the
rows and the files on disk. The states `decided` and `needs reconsideration` come from a
`inventory.Decider`, which the decisions work implements over its own tables (schema version 2).

## Export format

`frankenmux export` writes one JSON object: `export_schema_version`, `frankenmux_version`, `database`
(the `meta` values), `sources` and `pairs`, each ordered by `id`. It has no export time, so exporting an
unchanged database twice gives identical bytes. Times are RFC 3339 UTC, except `mtime_sec` and
`mtime_nsec`, which are the exact integers. Version 1 of the export is described by the Go types in
`internal/store/export.go`.
