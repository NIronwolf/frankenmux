// SPDX-License-Identifier: GPL-3.0-or-later

package cache

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"time"
)

// Fingerprint algorithms. The partial fingerprint is the default; the whole-file
// hash is computed only on explicit request.
const (
	AlgoPartial = "partial-sha256-v1"
	AlgoFull    = "sha256"
)

const (
	partialHeader = "frankenmux-partial-v1\n"
	chunk         = 1 << 20
	wholeLimit    = 3 * chunk // files up to this size are hashed whole
)

// PartialSum computes partial-sha256-v1 (ADR 0003 decision 9) over the size
// bytes readable from r: SHA-256 of the ASCII header "frankenmux-partial-v1\n",
// the size as an 8-byte big-endian integer, then either the whole file (3 MiB
// or less) or three 1 MiB chunks in order: the start, the middle (at offset
// floor((size - 1 MiB) / 2)) and the end. It returns the lowercase hex digest.
//
// ctx is checked between 1 MiB reads, so a cancelled caller waits for at most one
// read, not for the whole file.
func PartialSum(ctx context.Context, r io.ReaderAt, size int64) (string, error) {
	h := sha256.New()
	h.Write([]byte(partialHeader))
	var n [8]byte
	binary.BigEndian.PutUint64(n[:], uint64(size))
	h.Write(n[:])
	if size <= wholeLimit {
		if err := hashRange(ctx, h, r, 0, size); err != nil {
			return "", err
		}
	} else {
		for _, off := range []int64{0, (size - chunk) / 2, size - chunk} {
			if err := hashRange(ctx, h, r, off, chunk); err != nil {
				return "", err
			}
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// hashRange feeds exactly n bytes at off into h; a short file is an error (it
// shrank after it was statted).
func hashRange(ctx context.Context, h hash.Hash, r io.ReaderAt, off, n int64) error {
	got, err := hashStream(ctx, h, io.NewSectionReader(r, off, n))
	if err != nil {
		return err
	}
	if got != n {
		return fmt.Errorf("%w: read %d of %d bytes", ErrChangedDuringRead, got, n)
	}
	return nil
}

// hashStream feeds r to h until EOF in reads of at most chunk bytes, checking
// ctx before each one. It returns the number of bytes hashed.
func hashStream(ctx context.Context, h hash.Hash, r io.Reader) (int64, error) {
	buf := make([]byte, chunk)
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		n, err := io.ReadFull(r, buf)
		h.Write(buf[:n])
		total += int64(n)
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			return total, nil
		}
		if err != nil {
			return total, err
		}
	}
}

// fullSum is the SHA-256 of the whole file, read in chunks that ctx can interrupt.
func fullSum(ctx context.Context, r io.Reader, size int64) (string, error) {
	h := sha256.New()
	got, err := hashStream(ctx, h, r)
	if err != nil {
		return "", err
	}
	if got != size {
		return "", fmt.Errorf("%w: read %d of %d bytes", ErrChangedDuringRead, got, size)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// fpFile is the part of an open file the fingerprint needs.
type fpFile interface {
	io.Reader
	io.ReaderAt
	io.Closer
	Stat() (os.FileInfo, error)
}

// fpOps is how ComputeFingerprint reaches the file system. Tests replace it to
// change the file while it is being read.
type fpOps struct {
	open func(path string) (fpFile, error)
	stat func(path string) (os.FileInfo, error)
}

var osOps = fpOps{
	open: func(path string) (fpFile, error) { return os.Open(path) },
	stat: os.Stat,
}

func identityOf(fi os.FileInfo) Identity {
	mt := fi.ModTime()
	return Identity{Size: fi.Size(), MTimeSec: mt.Unix(), MTimeNsec: int64(mt.Nanosecond())}
}

// ComputeFingerprint hashes the file at path. The identity belongs to the bytes
// read: it is taken from the open handle (not the pathname) before and after
// hashing, and the result is rejected (ErrChangedDuringRead) if size or
// modification time changed, or if path no longer names the file that was
// opened (it was replaced, even if later put back). It returns the identity it
// was computed at. Cancelling ctx stops the hashing within one 1 MiB read and
// returns ctx's error.
func ComputeFingerprint(ctx context.Context, path, algo string) (value string, id Identity, err error) {
	return computeFingerprint(ctx, path, algo, osOps)
}

func computeFingerprint(ctx context.Context, path, algo string, ops fpOps) (value string, id Identity, err error) {
	if algo != AlgoPartial && algo != AlgoFull {
		return "", Identity{}, fmt.Errorf("unknown fingerprint algorithm %q", algo)
	}
	// Look at the pathname first only so that opening a FIFO or device cannot
	// block; the identity is taken from the handle below.
	if pre, err := ops.stat(path); err != nil {
		return "", Identity{}, err
	} else if !pre.Mode().IsRegular() {
		return "", Identity{}, errors.New("not a regular file")
	}
	f, err := ops.open(path)
	if err != nil {
		return "", Identity{}, err
	}
	defer f.Close()
	before, err := f.Stat()
	if err != nil {
		return "", Identity{}, err
	}
	if !before.Mode().IsRegular() {
		return "", Identity{}, errors.New("not a regular file")
	}
	id = identityOf(before)
	if algo == AlgoPartial {
		value, err = PartialSum(ctx, f, id.Size)
	} else {
		value, err = fullSum(ctx, f, id.Size)
	}
	if err != nil {
		return "", Identity{}, err
	}
	after, err := f.Stat()
	if err != nil {
		return "", Identity{}, err
	}
	if identityOf(after) != id {
		return "", Identity{}, ErrChangedDuringRead
	}
	named, err := ops.stat(path)
	if err != nil {
		return "", Identity{}, err
	}
	if !os.SameFile(after, named) {
		return "", Identity{}, ErrChangedDuringRead
	}
	return value, id, nil
}

// FP is a fingerprint of a file at its identity.
type FP struct {
	Algorithm string
	Value     string
	// Identity is the file identity the value is valid for: the one it was
	// computed at, or the one the stored value matched. It is never read again
	// after the hashing, so it cannot belong to a different version of the file.
	Identity Identity
	// FromCache is true when the stored value was still valid (the identity
	// did not change) and no file content was read.
	FromCache bool
	// MovedFrom lists other paths with the same fingerprint whose files are now
	// gone: candidates for "this file moved". Never relinked.
	MovedFrom []string
	// CacheErr is a non-fatal failure to read or store the fingerprint.
	CacheErr error
}

// Fingerprint returns the fingerprint of path, computing it only if none is
// stored for the file's current identity. The value is stored in its own table,
// apart from the probe entry. Reading file content costs at most 3 MiB for the
// partial algorithm.
func (c *Cache) Fingerprint(ctx context.Context, path, algo string) (FP, error) {
	key, err := Key(path)
	if err != nil {
		return FP{}, err
	}
	id, regular, err := statIdentity(key)
	if err != nil {
		return FP{}, err
	}
	if !regular {
		return FP{}, errors.New("not a regular file")
	}
	fp := FP{Algorithm: algo}
	stored, serr := c.getFingerprint(ctx, key, algo, id)
	if serr != nil {
		fp.CacheErr = serr
	}
	if stored != "" {
		fp.Value, fp.FromCache, fp.Identity = stored, true, id
	} else {
		value, at, err := ComputeFingerprint(ctx, key, algo)
		if err != nil {
			return FP{}, err
		}
		fp.Value, fp.Identity = value, at
		if perr := c.putFingerprint(ctx, key, algo, value, at); perr != nil {
			fp.CacheErr = errors.Join(fp.CacheErr, perr)
		}
	}
	moved, err := c.movedFrom(ctx, key, algo, fp.Value)
	if err != nil {
		fp.CacheErr = errors.Join(fp.CacheErr, err)
	}
	fp.MovedFrom = moved
	return fp, nil
}

// getFingerprint returns the stored value for key if it was computed at
// exactly identity id, else "".
func (c *Cache) getFingerprint(ctx context.Context, key, algo string, id Identity) (string, error) {
	var value string
	var got Identity
	found := true
	err := c.read(ctx, func(q querier) error {
		found = true
		err := q.QueryRowContext(ctx,
			`SELECT value, size, mtime_sec, mtime_nsec FROM fingerprint WHERE path = ? AND algorithm = ?`, key, algo).
			Scan(&value, &got.Size, &got.MTimeSec, &got.MTimeNsec)
		if errors.Is(err, sql.ErrNoRows) {
			found = false
			return nil
		}
		return err
	})
	if err != nil {
		return "", err
	}
	if !found || got != id {
		return "", nil
	}
	return value, nil
}

func (c *Cache) putFingerprint(ctx context.Context, key, algo, value string, id Identity) error {
	now := time.Now().UnixNano()
	return c.write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx,
			`INSERT INTO fingerprint(path, algorithm, value, size, mtime_sec, mtime_nsec, computed_at)
			 VALUES(?, ?, ?, ?, ?, ?, ?)
			 ON CONFLICT(path, algorithm) DO UPDATE SET value = excluded.value, size = excluded.size,
			   mtime_sec = excluded.mtime_sec, mtime_nsec = excluded.mtime_nsec, computed_at = excluded.computed_at`,
			key, algo, value, id.Size, id.MTimeSec, id.MTimeNsec, now)
		return err
	})
}

// maxCandidates bounds how many other paths are checked for a move.
const maxCandidates = 8

// movedFrom lists other paths whose stored fingerprint equals (algo, value) and
// whose files are gone.
func (c *Cache) movedFrom(ctx context.Context, key, algo, value string) ([]string, error) {
	var others []string
	err := c.read(ctx, func(q querier) error {
		others = others[:0]
		rows, err := q.QueryContext(ctx,
			`SELECT path FROM fingerprint WHERE algorithm = ? AND value = ? AND path <> ? ORDER BY path LIMIT ?`,
			algo, value, key, 4*maxCandidates)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var p string
			if err := rows.Scan(&p); err != nil {
				return err
			}
			others = append(others, p)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	var gone []string
	for _, p := range others {
		if len(gone) == maxCandidates {
			break
		}
		if _, err := os.Stat(p); classify(p, err) == Gone {
			gone = append(gone, p)
		}
	}
	return gone, nil
}

// movedFromStored is movedFrom for the stored fingerprints of key at its
// current identity; it computes nothing.
func (c *Cache) movedFromStored(ctx context.Context, key string, id Identity) ([]string, error) {
	type fpRow struct{ algo, value string }
	var mine []fpRow
	err := c.read(ctx, func(q querier) error {
		mine = mine[:0]
		rows, err := q.QueryContext(ctx,
			`SELECT algorithm, value, size, mtime_sec, mtime_nsec FROM fingerprint WHERE path = ?`, key)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r fpRow
			var got Identity
			if err := rows.Scan(&r.algo, &r.value, &got.Size, &got.MTimeSec, &got.MTimeNsec); err != nil {
				return err
			}
			if got == id {
				mine = append(mine, r)
			}
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	var out []string
	for _, r := range mine {
		moved, err := c.movedFrom(ctx, key, r.algo, r.value)
		if err != nil {
			return nil, err
		}
		out = append(out, moved...)
	}
	return out, nil
}
