# frankenmux.db schema

`frankenmux.db` holds what the owner cannot rebuild: pairs, and the decisions, notes and
evidence saved about them ([ADR 0003](decisions/0003-local-persistence.md)). It is a SQLite file in the
per-user data directory, never next to media, with `synchronous=FULL` and WAL mode.
`cache.db` (the probe cache) is a different, disposable file; see the ADR.

| | Linux | Windows | macOS |
| --- | --- | --- | --- |
| Directory | `$XDG_DATA_HOME/frankenmux`, else `~/.local/share/frankenmux` | `%LOCALAPPDATA%\frankenmux\data` | `~/Library/Application Support/frankenmux` |

Override with `--data-dir` or `FRANKENMUX_DATA_DIR`. `frankenmux db path` prints the file name;
`frankenmux db check` reports versions and runs SQLite's integrity checks (like every command that opens
the file, it first upgrades an older schema, after a backup);
`frankenmux export` writes everything as JSON. The current schema is **2**.

## Rules that are not tables

- **Never repaired.** A damaged file, or a SQLite file that is not ours, is refused and left exactly as
  it is. It is never renamed aside or recreated. The message names the file and the newest backup.
- **Ownership.** A file is ours if it has no tables, or a `meta` table, the `sources` and `pairs` tables
  and an `application_id` of 0 or `0x46524D58` ("FRMX"). Every version has `sources` and `pairs`.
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
rows and the files on disk. The states `decided` and `needs reconsideration` come from an
`inventory.Decider`, which `internal/decision` implements over the tables of schema version 2 (below).

## Version 2: decisions

Added by migration 2 (`internal/store/migrate_v2.go`). It only creates tables and triggers: no version 1
table or row is changed. It runs through the migration framework like every version: a verified
`VACUUM INTO` backup of the schema 1 file first (`backups/frankenmux-v1-<UTC time>.db`), then one exclusive
transaction that rolls back whole on any failure. `min_reader` stays 1 and `min_writer` becomes 2: a
schema 1 binary can still read the file, and refuses to write it, because it cannot see the decisions its
writes would sit beside. If a schema 2 file has to be undone, restore the backup (see Restoring above);
decisions saved after the migration are only in the newer file.

**Append-only.** A saved decision is never updated or deleted. `BEFORE UPDATE` and `BEFORE DELETE`
triggers on every decision table abort the statement with "decisions are append-only". `INSERT OR REPLACE`,
`REPLACE` and an upsert would otherwise delete or rewrite the old row of a key collision without firing the
`DELETE` trigger (SQLite does that only with `recursive_triggers` on), so a `BEFORE INSERT` trigger on each
table also refuses an insert that collides with a saved row on any primary or unique key, including
`decisions (pair_id, seq)`. The rule holds for ordinary data writes from any program that opens the file,
whatever its pragmas, as long as the schema and these triggers are intact. It does not stop a writer that
changes the schema (drops a trigger or adds a unique index the guard doesn't know about); that is outside the
threat model, which is accidental rewrites, not a hostile writer. A later migration that must change a decision drops the triggers on
purpose, after a backup. A new decision for a pair is a new row that names the one before it in
`supersedes`; the pair's *current* decision is the row with the highest `seq`. Whether a decision is
current is worked out when it is read, never stored.

**Copies, not references.** A decision copies the identity, fingerprint and probe of both sources and the
preferences snapshot it relied on. Clearing `cache.db` removes none of it, and a later change to a
`sources` row, to `settings.json` or to a file cannot change what a decision says it was based on.

### `decisions`

| Column | Meaning |
| --- | --- |
| `id` | Primary key. |
| `pair_id` | Foreign key to `pairs.id`. |
| `seq` | 1 for the pair's first decision, then 2, 3... `UNIQUE (pair_id, seq)`; taken under the write lock. |
| `supersedes` | `decisions.id` of the previous decision; NULL exactly when `seq` is 1. |
| `created` | Unix seconds. |
| `outcome` | `merge`, `keep-both`, `restore-candidate`, `removal-candidate`, `unresolved` or `skip` (CHECK). |
| `target` | `A` or `B` for `restore-candidate` and `removal-candidate`, NULL for every other outcome (CHECK both ways). |
| `note` | Free text, may be empty. |

`restore-candidate` and `removal-candidate` are labels about the target release. Nothing deletes, moves or
replaces a file because of them, and the "automatic deletion" preference stays disabled.

### `decision_sources`: the two files as the decision saw them

One row per side, `PRIMARY KEY (decision_id, side)`.

| Column | Meaning |
| --- | --- |
| `side` | `A` or `B`. |
| `source_id` | Foreign key to `sources.id`. |
| `path` | Copy of the exact path. |
| `size`, `mtime_sec`, `mtime_nsec` | File identity when the decision was made. |
| `fingerprint_algorithm`, `fingerprint` | The partial fingerprint of the file at that identity. Never NULL: `decide` computes it when `sources` has none for the current identity (reading 3 MiB, never on the playback path), or refuses. |
| `ffprobe_version` | The ffprobe that produced the probe, empty if the probe did not say. |
| `probe_schema_version` | `media.ProbeSchemaVersion` of the probe. |
| `probe_json` | The full probe document (`media.Source`) the proposal and the selections were made from. |

### `decision_evidence`: what the decision relied on besides the files

One row per decision.

| Column | Meaning |
| --- | --- |
| `evidence_schema` | Layout version of this snapshot (`decision.EvidenceSchema`, now 1). |
| `frankenmux_version` | Build version of the binary that saved it. |
| `recommend_rules_version` | `recommend.RulesVersion`. |
| `preferences_revision`, `preferences_hash` | `Settings.Preferences()` at that moment ([settings.md](settings.md)). |
| `preservation_json` | Snapshot of the preservation group (`Preservation.Canonical`). |
| `comparison_profile_json` | `{"version", "settings", "recommend_rules"}`: the comparison settings group (empty in settings schema 1) and the rules version. |
| `original_language` | Normalized code the user gave, or empty. The proposal depends on it. |
| `recommendation_json` | The digest (`recommend.Digest`) of the proposal the user saw: disposition and role of every component, what keeping one source alone would lose, the merge suggestions. |

### `decision_selections`: components chosen for the merged file

One row per component, in the order given (`position`; the order is the intended track order).
`kind` is `video`, `audio`, `subtitle` or `chapters`; `side` is `A` or `B`; `stream_index` is ffprobe's
stream index, or -1 for chapters. Only a `merge` has selections; it has exactly one `video`. Each was
checked against the probe in `decision_sources` before the row was written.

### `decision_overrides`: user judgments

`kind` (`audio` or `subtitle`), `side`, `stream_index`, `field` (`language`: a normalized ISO 639-2/B code;
or `role`: one of the `recommend` role names) and `value`, in `position` order, at most one per stream and
field. They are recorded and shown as judgments, never as facts read from the file. They do not change the
probe documents the decision keeps, and do not change the proposal.

### Who writes version 2

`frankenmux decide` writes one decision with all its rows in a single transaction, and nothing else does.
`decision show`, `decision history`, `queue`, `pair show` and `export` only read.

### Reconsideration

Never stored: `queue` and `pair show` work it out on every run, from the current decision of each pair
(`decision.Decider`, plugged into `inventory.Build`), file metadata and `settings.json`. It needs no cache
and runs no ffprobe. A pair with a concluded decision (any outcome but `unresolved`) carries the flag, with
one reason per cause, when:

- a source file is **missing** (the queue state stays `source missing`; the flag rides along);
- a source's **identity changed**: its size or modification time is not the one the decision recorded, or,
  where the file matches the `sources` row, the row's fingerprint differs from the decision's. A file that
  cannot be reached right now (an unmounted share) is not a reason;
- the **preferences changed and the proposal for this pair now differs**. The decision's saved probes are
  proposed twice with the current rules: under the decision's preferences snapshot, and under today's
  preferences. The two digests are compared (dispositions, roles, losses, merge suggestions; wording is
  ignored). A change that leaves them equal flags nothing, so editing a key no rule reads for this pair, or
  reordering a language list, does not.

`unresolved` leaves the pair open in the queue (`opened`/`new`, still actionable) and is never flagged. A
new decision supersedes the flagged one and clears the flag.

## Export format

`frankenmux export` writes one JSON object: `export_schema_version`, `frankenmux_version`, `database`
(the `meta` values), `sources`, `pairs` and `decisions`, each ordered by `id`. Each decision carries its
`seq`, `supersedes`, `current`, outcome, target, note, selections, overrides, both sources (identity,
fingerprint, versions and the full probe) and its evidence (`internal/store/export_decisions.go`); adding the
list needed no `export_schema_version` bump. It has no export time, so exporting an
unchanged database twice gives identical bytes. Times are RFC 3339 UTC, except `mtime_sec` and
`mtime_nsec`, which are the exact integers. Version 1 of the export is described by the Go types in
`internal/store/export.go` and `export_decisions.go`.
