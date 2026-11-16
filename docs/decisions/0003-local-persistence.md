# 0003 — Local persistence: SQLite stores, JSON settings, file identity

- **Status:** Accepted (2026-11-16)
- **Issue:** #37
- **Date:** 2026-11-15 (revised after the cross-family and contrarian reviews on PR #39;
  clarified during implementation on PR #42)

## Context

M2 needs a persistent probe cache keyed by file identity, with staleness detection
([brief 07](../brief/07-inventory-queue-evidence.md)). M3 adds settings with a versioned
schema in OS per-user locations ([brief 04](../brief/04-interface-settings.md)). M4 adds
saved decisions, with their evidence and preference versions, that must survive upgrades
and must never be silently rewritten. The brief also requires: resumable caching;
recording tool and schema versions; no reliance on inode or device numbers; metadata
identity kept separate from content hashes; detecting missing or changed sources.

Constraints: Windows binaries cross-compile with `CGO_ENABLED=0` except the renderer
([ADR 0002](0002-gui-rendering-architecture.md)), and every dependency must be
GPL-3.0-compatible ([ADR 0001](0001-license.md)). Media often lives on network shares
and mapped drives; the data files themselves are kept off them.

## Decision

1. **Engine: SQLite through the pure-Go driver `modernc.org/sqlite`** (BSD-3-Clause,
   via `database/sql`). There is no cgo, so the Windows cross-build is unchanged.
2. **Three stores, kept apart by how replaceable they are.** Each path ends in a
   `frankenmux` directory. A flag or environment variable overrides each one.

   | Store | Linux | Windows | macOS | Lifetime |
   | --- | --- | --- | --- | --- |
   | `cache.db`: probes and expensive evaluations | `$XDG_CACHE_HOME`, else `~/.cache` | `%LOCALAPPDATA%\frankenmux\cache` | `~/Library/Caches` | disposable |
   | `frankenmux.db`: pairs, decisions, notes, overrides, evidence snapshots | `$XDG_DATA_HOME`, else `~/.local/share` | `%LOCALAPPDATA%\frankenmux\data` | `~/Library/Application Support` | irreplaceable |
   | `settings.json` | `$XDG_CONFIG_HOME`, else `~/.config` | `%LOCALAPPDATA%\frankenmux\config` | `~/Library/Application Support` | user-editable |

   On Windows, settings stay in the local profile rather than `%APPDATA%`, because
   paths such as staging directories are machine-specific and must not roam away from
   the decisions. The stores are supported on local disks only. The app warns when a
   configured location is a UNC path, a mapped network drive (`GetDriveType` reports
   remote), or a network filesystem on Unix (`statfs` reports NFS, SMB/CIFS, FUSE and
   similar). It never writes next to media.
3. **Connections and durability.**
   - Every connection sets its pragmas when it opens: a busy timeout and foreign keys.
     `synchronous` is FULL for `frankenmux.db` and NORMAL for `cache.db`. WAL mode is
     stored in the file, so it is set once, only after the file is confirmed to be ours.
   - A file is ours if it has no tables yet, or it has the expected `meta` table and an
     `application_id` of 0 or `0x46524D58` ("FRMX"). New databases get that
     `application_id`. Any other SQLite file is never changed.
   - Recovery from a damaged database (renaming it aside, then rebuilding) runs under an
     exclusive lock on a sibling `.lock` file. Under the lock the app checks the file
     again and moves it only if it is still damaged, so two instances cannot both
     recover it.
   - Write transactions use `BEGIN IMMEDIATE`, stay short, and are retried as a whole a
     bounded number of times on `SQLITE_BUSY`. When the retries run out, the write fails
     with an error the user sees, and the change stays pending in memory so the user can
     retry it. A write is never dropped silently.
   - Long reads never hold a transaction open across user interaction, so checkpoints
     can complete.
   - The WAL file has a bounded size:
     - SQLite's automatic checkpoint stays on (every 1,000 pages, about 4 MiB).
     - `journal_size_limit` is 64 MiB, so a WAL that grew during a burst is cut back
       after the next checkpoint instead of keeping its peak size.
     - When the WAL passes 64 MiB anyway (a reader blocked the checkpoints), the app runs
       a `TRUNCATE` checkpoint as soon as no transaction is open. It does the same when
       it closes.
     - A WAL that stays above the limit because another instance keeps a reader open is
       logged; it is not an error.
4. **Schema versions and migration.**
   - Each database has a `meta` table that records:
     - `schema_version`, the version written;
     - `min_reader` and `min_writer`, the oldest binary schema that may read or write it;
     - `write_seq`, which every write transaction increments.
   - Every write transaction reads `meta` and checks `min_writer` and `min_reader`
     against the versions compiled into the binary. Reads check `min_reader` the same
     way. If another instance migrated past what this binary supports, the write aborts
     and changes nothing, and the instance switches to read-only or refuses.
   - A binary that does not meet `min_writer` opens the database read-only, and only if
     it meets `min_reader`. Otherwise it refuses with a clear message and changes
     nothing.
   - Migration of `frankenmux.db` runs in five steps:
     1. take a `VACUUM INTO` backup named with the version and time;
     2. open the backup and check it: `integrity_check`, plus a matching `write_seq`;
     3. begin an exclusive transaction;
     4. confirm `write_seq` is unchanged since the backup, or redo it;
     5. run the ordered migration functions and set the new versions in the same
        transaction.

     A second instance that wants to migrate at the same time waits on the exclusive
     lock. Once it gets the lock, it re-reads `schema_version`, and skips the migration
     if the database is already current. A migration that fails rolls back as a whole,
     so the database is never left half-migrated.

     Recovery is manual and documented: with the app closed, replace the file with the
     backup. `cache.db` may instead be dropped and rebuilt.
5. **Settings file.**
   - It carries a `"schema"` field and is migrated in memory on load.
   - A file with a newer schema than the binary knows is not rewritten: the app runs on
     defaults and shows a warning.
   - A file that cannot be read is kept as `settings.json.broken-<time>`.
   - Writes go to a temporary file in the same directory, are synced, then replace the
     original: `rename` on Unix, `MoveFileEx` with replace-existing and write-through on
     Windows. The previous version is kept as `settings.json.bak`.
   - The whole read, check and write runs under an exclusive lock on a sibling
     `settings.lock` file, so two instances cannot both pass the check and then overwrite
     each other. Under the lock, the app checks that the file still matches the size and
     hash it loaded. If another instance changed it, the app reloads it and re-applies
     only the keys this instance changed.
6. **Probe rows are versioned documents.**
   - Each row has indexed identity columns, plus the `internal/media` model as a JSON
     column.
   - It also records the ffprobe version, `ProbeSchemaVersion`, and the probe time.
   - A model change bumps `ProbeSchemaVersion` and marks rows stale. It needs no SQL
     migration.
7. **Decisions keep their own evidence.**
   - A saved decision copies everything it relied on into `frankenmux.db`: the probe
     facts used, the tool and schema versions, the preference and comparison-profile
     versions, and the source identities.
   - Clearing the cache never removes evidence.
   - When preferences or sources change later, the affected decisions are flagged for
     reconsideration, never rewritten.
8. **File identity** is a cache-validity heuristic, not proof.
   - It consists of the exact absolute, cleaned path; the size; and the modification
     time as the OS reports it.
   - Paths are compared exactly. There is no case folding, because case-sensitive
     directories exist on Windows and macOS and shares need not follow the client's
     rules. Case or route variants of one file (a mapped drive vs UNC) are separate
     entries until path mappings exist (M6). That costs a duplicate probe, never a
     wrong match.
   - Any difference in size or time means stale.
   - Known blind spots: FAT has 2 s and exFAT 10 ms resolution, and a same-size
     replacement that keeps its timestamp goes undetected.
   - Mitigations:
     - The file is checked before and after each probe, and a result is discarded if
       the file changed meanwhile.
     - Lookups distinguish missing (not found) from unavailable (the volume or share
       cannot be reached).
     - A forced refresh is always possible.
     - Staging (M5) re-verifies its sources and never trusts the cache.
   - Inode, device and volume serial numbers are not used.
9. **Content fingerprint**: stored separately from file identity.
   - The partial fingerprint is computed automatically, in the background, the first
     time the user acts on a file: playing it, comparing it, choosing its tracks,
     saving a decision about it, or staging it. Listing or probing a file does not
     compute it. It reads 3 MiB per file, and it never delays playback.
   - It is recomputed whenever the file identity changes. A saved decision records the
     fingerprint of each source as part of its evidence.
   - The whole-file `sha256` is computed only on request.
   - `partial-sha256-v1` is SHA-256 over:
     1. the ASCII bytes `frankenmux-partial-v1\n`;
     2. the size, as an 8-byte big-endian integer;
     3. three 1 MiB chunks, in order: the start, the middle (offset
        `floor((size - 1 MiB) / 2)`) and the end.

     Files of 3 MiB or less are hashed whole, after the header and the size.
   - `sha256` is the whole file.
   - The file is checked before and after hashing, and the fingerprint is rejected if
     the file changed.
   - A fingerprint only proposes a "moved" candidate. Sampling misses changes between
     chunks, and moves are never relinked silently.
   - The implementation ships test vectors.

## Alternatives considered

- **SQLite via cgo (`mattn/go-sqlite3`)**: faster, but adds cgo and a C toolchain to every
  Windows build. The pure-Go driver is fast enough for thousands of rows, and the two
  are interchangeable behind `database/sql`.
- **bbolt (key-value)**: no queries or ad-hoc inspection, and one process holds the
  whole file, which blocks a second app instance.
- **JSON files only**: no transactions, no concurrent writers, no indexed lookups. Fine
  for settings, weak for a cache and for decisions.
- **One database for everything**: simpler, but clearing the cache would risk decisions,
  and backups would carry rebuildable bulk.

## Consequences

- **Evidence so far** (Linux, `modernc.org/sqlite` v1.62.0, SQLite 3.54.1, scratch test
  on 2026-11-15):
  - Windows amd64 cross-builds with `CGO_ENABLED=0`; the binary is about 10 MB.
  - Three processes wrote 6,000 rows into one WAL database at the same time without a
    busy error.
  - Windows runtime, migration and the settings write path are unverified.
- **Licenses**:
  - modernc.org/sqlite, libc and memory are BSD-3-Clause; libc bundles MIT musl code.
  - google/uuid and bigfft are BSD-3; go-humanize is MIT; x/sys is BSD-3.
  - `go-licenses` cannot classify `modernc.org/mathutil` v1.7.1, whose LICENSE is BSD-3
    text with a non-standard header. `make licenses` gets an exception pinned to that
    module and version, with a comment, and `THIRD_PARTY.md` keeps the inherited
    notices.
- **Costs**:
  - Each binary that opens a store grows by about 8 MB.
  - The data is binary, so `frankenmux export` (JSON) ships before M4 decisions do.
  - A store on a network drive is unsupported.
- **Not committed to**: decision table layout (M4), settings keys (M3), cache size
  limits.
- **Revisit** if a network-share data location becomes a requirement, or if the
  pure-Go driver's performance or maintenance becomes a problem.
