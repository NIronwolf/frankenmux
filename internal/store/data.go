// SPDX-License-Identifier: GPL-3.0-or-later

package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/sqlitex"
)

// ErrNotFound is returned when a row asked for does not exist.
var ErrNotFound = errors.New("not found")

// SourceInput is what the caller knows about a media file. Path is stored
// exactly as given (no case folding, ADR 0003 decision 8); callers pass the
// absolute, cleaned path. Fingerprint fields are empty when not computed yet.
type SourceInput struct {
	Path                 string
	Size                 int64
	MTimeSec, MTimeNsec  int64
	FingerprintAlgorithm string
	Fingerprint          string
}

// UpsertSource records that a file was seen now, and returns its id. A known
// path keeps its id and first_seen; its identity and last_seen are updated. A
// stored fingerprint survives only while size and mtime are unchanged, or is
// replaced by the one given: a fingerprint of an older version of the file is
// never kept.
func (s *Store) UpsertSource(ctx context.Context, in SourceInput) (int64, error) {
	if in.Path == "" {
		return 0, errors.New("source path is empty")
	}
	if (in.Fingerprint == "") != (in.FingerprintAlgorithm == "") {
		return 0, errors.New("source fingerprint needs both an algorithm and a value")
	}
	var algo, fp any
	if in.Fingerprint != "" {
		algo, fp = in.FingerprintAlgorithm, in.Fingerprint
	}
	now := s.now().Unix()
	var id int64
	err := s.x.Write(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `
			INSERT INTO sources(path, size, mtime_sec, mtime_nsec, fingerprint_algorithm, fingerprint, first_seen, last_seen)
			VALUES(?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(path) DO UPDATE SET
				fingerprint_algorithm = `+keepFingerprint("fingerprint_algorithm")+`,
				fingerprint = `+keepFingerprint("fingerprint")+`,
				size = excluded.size, mtime_sec = excluded.mtime_sec, mtime_nsec = excluded.mtime_nsec,
				last_seen = excluded.last_seen
			RETURNING id`,
			in.Path, in.Size, in.MTimeSec, in.MTimeNsec, algo, fp, now, now).Scan(&id)
	})
	return id, err
}

// PairInput names the two sources of a pair and gives it an optional title.
type PairInput struct {
	SourceA, SourceB int64
	Title            string
}

// CreatePair records a new pair of two different, existing sources.
func (s *Store) CreatePair(ctx context.Context, in PairInput) (int64, error) {
	if in.SourceA == in.SourceB {
		return 0, errors.New("a pair needs two different sources")
	}
	now := s.now().Unix()
	var id int64
	err := s.x.Write(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx,
			`INSERT INTO pairs(source_a, source_b, title, created) VALUES(?, ?, ?, ?) RETURNING id`,
			in.SourceA, in.SourceB, in.Title, now).Scan(&id)
	})
	return id, err
}

// MarkPairOpened sets the pair's last_opened to now.
func (s *Store) MarkPairOpened(ctx context.Context, id int64) error {
	now := s.now().Unix()
	return s.updatePair(ctx, `UPDATE pairs SET last_opened = ? WHERE id = ?`, now, id)
}

// SetPairArchived archives or restores a pair. Nothing is ever deleted.
func (s *Store) SetPairArchived(ctx context.Context, id int64, archived bool) error {
	a := 0
	if archived {
		a = 1
	}
	return s.updatePair(ctx, `UPDATE pairs SET archived = ? WHERE id = ?`, a, id)
}

func (s *Store) updatePair(ctx context.Context, query string, args ...any) error {
	return s.x.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, query, args...)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		return nil
	})
}

// read runs fn in a short read transaction (see sqlitex.DB.Read).
func (s *Store) read(ctx context.Context, fn func(q sqlitex.Querier) error) error {
	return s.x.Read(ctx, fn)
}

func (s *Store) now() time.Time {
	if s.clock != nil {
		return s.clock()
	}
	return time.Now()
}

// keepFingerprint is the SQL for one fingerprint column of an upserted source:
// a fingerprint given now wins; otherwise the stored one is kept only while the
// file's size and mtime are unchanged.
func keepFingerprint(col string) string {
	return `CASE WHEN excluded.fingerprint IS NOT NULL THEN excluded.` + col + `
		WHEN sources.size = excluded.size AND sources.mtime_sec = excluded.mtime_sec AND sources.mtime_nsec = excluded.mtime_nsec THEN sources.` + col + `
		ELSE NULL END`
}
