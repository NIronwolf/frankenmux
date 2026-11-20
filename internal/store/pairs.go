// SPDX-License-Identifier: GPL-3.0-or-later

package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/sqlitex"
)

// Source is one row of sources: a media file that was seen, and what it looked
// like then (size and mtime) so a later difference can be noticed.
type Source struct {
	ID                   int64
	Path                 string
	Size                 int64
	MTimeSec, MTimeNsec  int64
	FingerprintAlgorithm string // empty when no fingerprint was computed
	Fingerprint          string
	FirstSeen, LastSeen  time.Time
}

// Pair is one row of pairs with both of its sources.
type Pair struct {
	ID         int64
	A, B       Source
	Title      string
	Created    time.Time
	LastOpened time.Time // zero if never opened
	Archived   bool
}

// Opened reports whether the pair was ever opened.
func (p Pair) Opened() bool { return !p.LastOpened.IsZero() }

const pairSelect = `
	SELECT p.id, p.title, p.created, p.last_opened, p.archived,
	       a.id, a.path, a.size, a.mtime_sec, a.mtime_nsec, coalesce(a.fingerprint_algorithm, ''), coalesce(a.fingerprint, ''), a.first_seen, a.last_seen,
	       b.id, b.path, b.size, b.mtime_sec, b.mtime_nsec, coalesce(b.fingerprint_algorithm, ''), coalesce(b.fingerprint, ''), b.first_seen, b.last_seen
	FROM pairs p
	JOIN sources a ON a.id = p.source_a
	JOIN sources b ON b.id = p.source_b`

type scanner interface{ Scan(dest ...any) error }

func scanPair(r scanner) (Pair, error) {
	var p Pair
	var created, archived int64
	var opened sql.NullInt64
	var af, al, bf, bl int64
	err := r.Scan(&p.ID, &p.Title, &created, &opened, &archived,
		&p.A.ID, &p.A.Path, &p.A.Size, &p.A.MTimeSec, &p.A.MTimeNsec, &p.A.FingerprintAlgorithm, &p.A.Fingerprint, &af, &al,
		&p.B.ID, &p.B.Path, &p.B.Size, &p.B.MTimeSec, &p.B.MTimeNsec, &p.B.FingerprintAlgorithm, &p.B.Fingerprint, &bf, &bl)
	if err != nil {
		return Pair{}, err
	}
	p.Created, p.Archived = time.Unix(created, 0).UTC(), archived != 0
	if opened.Valid {
		p.LastOpened = time.Unix(opened.Int64, 0).UTC()
	}
	p.A.FirstSeen, p.A.LastSeen = time.Unix(af, 0).UTC(), time.Unix(al, 0).UTC()
	p.B.FirstSeen, p.B.LastSeen = time.Unix(bf, 0).UTC(), time.Unix(bl, 0).UTC()
	return p, nil
}

// ListPairs returns every pair, archived ones included, ordered by id (the
// order they were added), from one consistent snapshot.
func (s *Store) ListPairs(ctx context.Context) ([]Pair, error) {
	var out []Pair
	err := s.read(ctx, func(q sqlitex.Querier) error {
		out = out[:0]
		rows, err := q.QueryContext(ctx, pairSelect+` ORDER BY p.id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			p, err := scanPair(rows)
			if err != nil {
				return err
			}
			out = append(out, p)
		}
		return rows.Err()
	})
	return out, err
}

// GetPair returns one pair, or ErrNotFound.
func (s *Store) GetPair(ctx context.Context, id int64) (Pair, error) {
	var p Pair
	err := s.read(ctx, func(q sqlitex.Querier) error {
		var err error
		p, err = scanPair(q.QueryRowContext(ctx, pairSelect+` WHERE p.id = ?`, id))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	})
	return p, err
}

// AddPair records the pair of two different files and returns it. If a pair of
// the same two paths already exists, in either order, archived or not, that pair
// is returned unchanged (created is false) and nothing is written: the title
// given now is ignored.
//
// A source that is already known keeps the identity it was recorded with, so a
// file that changed since then still reads as changed for every pair that uses
// it; only a source seen for the first time gets the identity in a and b. The
// check and the insert are one write transaction, so two instances adding the
// same pair at once get one pair.
func (s *Store) AddPair(ctx context.Context, a, b SourceInput, title string) (p Pair, created bool, err error) {
	return s.AddPairMatching(ctx, a, b, title, nil)
}

// SameSource decides whether a source that is not stored under exactly the
// spelling of want is nevertheless the same file as the one stored at stored.
// It is only asked about rows whose path is not an exact match.
type SameSource func(want SourceInput, stored string) bool

// AddPairMatching is AddPair with a fallback for sources that have no row under
// their exact path: same is asked about every stored path, lowest id first, and
// the first one it accepts is reused, with the spelling it was recorded with,
// instead of inserting a second row for the same file (case-insensitive volumes
// need this). A nil same means exact spelling only. Both sources resolving to
// one row is an error.
func (s *Store) AddPairMatching(ctx context.Context, a, b SourceInput, title string, same SameSource) (p Pair, created bool, err error) {
	if a.Path == "" || b.Path == "" {
		return Pair{}, false, errors.New("source path is empty")
	}
	if a.Path == b.Path {
		return Pair{}, false, errors.New("a pair needs two different sources")
	}
	now := s.now().Unix()
	var id int64
	err = s.x.Write(ctx, func(tx *sql.Tx) error {
		created = false
		ids := [2]int64{}
		for i, in := range []SourceInput{a, b} {
			if same != nil {
				id, err := matchSource(ctx, tx, in, same)
				if err != nil {
					return err
				}
				if id != 0 {
					ids[i] = id
					continue
				}
			}
			if err := tx.QueryRowContext(ctx, `
				INSERT INTO sources(path, size, mtime_sec, mtime_nsec, first_seen, last_seen)
				VALUES(?, ?, ?, ?, ?, ?)
				ON CONFLICT(path) DO UPDATE SET path = path
				RETURNING id`, in.Path, in.Size, in.MTimeSec, in.MTimeNsec, now, now).Scan(&ids[i]); err != nil {
				return err
			}
		}
		if ids[0] == ids[1] {
			return errors.New("a pair needs two different sources")
		}
		err := tx.QueryRowContext(ctx,
			`SELECT id FROM pairs WHERE (source_a = ? AND source_b = ?) OR (source_a = ? AND source_b = ?) ORDER BY id LIMIT 1`,
			ids[0], ids[1], ids[1], ids[0]).Scan(&id)
		if err == nil {
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		created = true
		return tx.QueryRowContext(ctx,
			`INSERT INTO pairs(source_a, source_b, title, created) VALUES(?, ?, ?, ?) RETURNING id`,
			ids[0], ids[1], title, now).Scan(&id)
	})
	if err != nil {
		return Pair{}, false, err
	}
	p, err = s.GetPair(ctx, id)
	return p, created, err
}

// matchSource returns the id of the stored source that same accepts for in, or
// 0. An exact path match is never overridden: it is left to the insert.
func matchSource(ctx context.Context, tx *sql.Tx, in SourceInput, same SameSource) (int64, error) {
	var exact int64
	err := tx.QueryRowContext(ctx, `SELECT id FROM sources WHERE path = ?`, in.Path).Scan(&exact)
	if err == nil {
		return exact, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT id, path FROM sources ORDER BY id`)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var path string
		if err := rows.Scan(&id, &path); err != nil {
			return 0, err
		}
		if same(in, path) {
			return id, nil
		}
	}
	return 0, rows.Err()
}
