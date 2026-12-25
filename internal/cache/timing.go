// SPDX-License-Identifier: GPL-3.0-or-later

package cache

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Levels of a timing record. A sampled record comes from reading packet
// timestamps in a few short windows; a full record from reading every packet. A
// pair record says how two files line up (PairKey).
const (
	TimingSampled = 1
	TimingFull    = 2
	TimingPair    = 3
)

// maxTimingPayload bounds one record. A regular film needs a few hundred bytes;
// the cap exists so a bug can never turn this table into a per-picture store.
const maxTimingPayload = 64 << 10

// TimingKey names the file a timing record belongs to: its fingerprint and the
// identity (size and modification time) it was taken at, before anything was
// measured. A record is reused only at that identity. Reading file content costs
// at most 3 MiB, and none at all when the fingerprint is already stored for the
// file's current identity.
type TimingKey struct {
	Path string
	FP   FP
}

// TimingKey returns the key for path.
func (c *Cache) TimingKey(ctx context.Context, path string) (TimingKey, error) {
	fp, err := c.Fingerprint(ctx, path, AlgoPartial)
	if err != nil {
		return TimingKey{}, err
	}
	key, _ := Key(path)
	return TimingKey{Path: key, FP: fp}, nil
}

// PairKey is the key for something known about a and b together, in that order. A
// record under it reads as absent once either file has changed.
func PairKey(a, b TimingKey) TimingKey {
	id := b.FP.Identity
	a.FP.Value = fmt.Sprintf("%s+%s:%s:%d:%d.%09d", a.FP.Value, b.FP.Algorithm, b.FP.Value, id.Size, id.MTimeSec, id.MTimeNsec)
	return a
}

// GetTiming returns the payload stored for key at level, if it was written with
// payload schema schema for this file identity: the same fingerprint, size and
// modification time. A file edited in place (even outside the fingerprinted
// regions) has a new modification time and so reads as absent. Copies that keep
// the modification time share a record.
func (c *Cache) GetTiming(ctx context.Context, key TimingKey, level, schema int) ([]byte, bool, error) {
	var payload []byte
	found := true
	id := key.FP.Identity
	err := c.read(ctx, func(q querier) error {
		found = true
		err := q.QueryRowContext(ctx,
			`SELECT payload FROM timing WHERE algorithm = ? AND fingerprint = ? AND size = ? AND mtime_sec = ? AND mtime_nsec = ? AND level = ? AND schema = ?`,
			key.FP.Algorithm, key.FP.Value, id.Size, id.MTimeSec, id.MTimeNsec, level, schema).Scan(&payload)
		if errors.Is(err, sql.ErrNoRows) {
			found = false
			return nil
		}
		return err
	})
	if err != nil || !found {
		return nil, false, err
	}
	return payload, true, nil
}

// PutTiming stores payload for key at level. It first checks that the file still
// has the identity the key was taken at: a file that changed while it was being
// measured gets no record (ErrChangedDuringRead).
func (c *Cache) PutTiming(ctx context.Context, key TimingKey, level, schema int, payload []byte) error {
	if len(payload) > maxTimingPayload {
		return fmt.Errorf("timing record is %d bytes; the limit is %d", len(payload), maxTimingPayload)
	}
	if now, _, err := statIdentity(key.Path); err != nil || now != key.FP.Identity {
		return ErrChangedDuringRead
	}
	return c.write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx,
			`INSERT INTO timing(algorithm, fingerprint, size, mtime_sec, mtime_nsec, level, schema, computed_at, payload) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)
			 ON CONFLICT(algorithm, fingerprint, size, mtime_sec, mtime_nsec, level) DO UPDATE SET schema = excluded.schema,
			   computed_at = excluded.computed_at, payload = excluded.payload`,
			key.FP.Algorithm, key.FP.Value, key.FP.Identity.Size, key.FP.Identity.MTimeSec, key.FP.Identity.MTimeNsec, level, schema, time.Now().UnixNano(), payload)
		return err
	})
}
