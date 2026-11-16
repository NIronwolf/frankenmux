// SPDX-License-Identifier: GPL-3.0-or-later

package cache

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
)

// ProbeFunc probes one file. VersionFunc returns the current ffprobe version.
type (
	ProbeFunc   func(ctx context.Context, path string) (media.Source, error)
	VersionFunc func(ctx context.Context) (string, error)
)

func defaultProbe(ctx context.Context, path string) (media.Source, error) {
	return media.Probe(ctx, path)
}

func defaultVersion(ctx context.Context) (string, error) { return media.FFprobeVersion(ctx) }

// Entry is one cached probe: the identity of the file when it was probed, the
// versions that produced the result, and the media model.
type Entry struct {
	Path           string
	Identity       Identity
	FFprobeVersion string
	ProbeSchema    int
	CacheSchema    int
	ProbedAt       time.Time
	Source         media.Source
}

// State is the outcome of a Lookup.
type State string

const (
	// Fresh: an entry exists and nothing it depends on changed.
	Fresh State = "fresh"
	// Stale: an entry exists but the file or the tools changed (see Reasons).
	Stale State = "stale"
	// Absent: the file exists and has never been probed.
	Absent State = "absent"
	// Missing: the file is gone. Entry, if any, is the last known probe.
	Missing State = "missing"
	// Unavailable: the file could not be checked (volume or share unreachable,
	// permission error). It may well still exist.
	Unavailable State = "unavailable"
	// CandidateMove: never probed at this path, but its stored fingerprint
	// equals that of an entry at another path that is now gone. Reported only;
	// the old entry is never relinked.
	CandidateMove State = "candidate-move"
)

// Stale reasons.
const (
	ReasonSize           = "size"
	ReasonMTime          = "mtime"
	ReasonFFprobeVersion = "ffprobe-version"
	ReasonProbeSchema    = "probe-schema"
	ReasonCacheSchema    = "cache-schema"
	ReasonToolUnknown    = "ffprobe-version-unknown"
	ReasonUndecodable    = "undecodable-model"
)

// Lookup is the answer to "what does the cache know about this file now?".
type Lookup struct {
	State State
	// Entry is the cached probe: for Fresh and Stale, and the last known one
	// for Missing and Unavailable. Its Source.Path is the cache key.
	Entry *Entry
	// Reasons lists what changed, for Stale.
	Reasons []string
	// MovedFrom lists the old paths of a CandidateMove.
	MovedFrom []string
	// Err is the stat error for Missing and Unavailable.
	Err error
}

// toolVersion returns the current ffprobe version, run at most once per Cache
// while it succeeds.
func (c *Cache) toolVersion(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.version != "" {
		return c.version, nil
	}
	v, err := c.Version(ctx)
	if err != nil {
		return "", err
	}
	c.version = v
	return v, nil
}

// Lookup reports what the cache knows about path. It reads the file's metadata
// but never its contents, never probes, and never writes.
func (c *Cache) Lookup(ctx context.Context, path string) (Lookup, error) {
	key, err := Key(path)
	if err != nil {
		return Lookup{}, err
	}
	id, regular, serr := statIdentity(key)
	if serr != nil {
		entry, err := c.getEntry(ctx, key)
		if err != nil {
			return Lookup{}, err
		}
		state := Unavailable
		if classify(key, serr) == Gone {
			state = Missing
		}
		return Lookup{State: state, Entry: entry, Err: serr}, nil
	}
	if !regular {
		return Lookup{State: Absent}, nil
	}
	entry, err := c.getEntry(ctx, key)
	if err != nil {
		return Lookup{}, err
	}
	if entry == nil {
		moved, err := c.movedFromStored(ctx, key, id)
		if err != nil {
			return Lookup{}, err
		}
		if len(moved) > 0 {
			return Lookup{State: CandidateMove, MovedFrom: moved}, nil
		}
		return Lookup{State: Absent}, nil
	}
	var reasons []string
	if entry.Identity.Size != id.Size {
		reasons = append(reasons, ReasonSize)
	}
	if entry.Identity.MTimeSec != id.MTimeSec || entry.Identity.MTimeNsec != id.MTimeNsec {
		reasons = append(reasons, ReasonMTime)
	}
	if v, verr := c.toolVersion(ctx); verr != nil {
		reasons = append(reasons, ReasonToolUnknown)
	} else if entry.FFprobeVersion != v {
		reasons = append(reasons, ReasonFFprobeVersion)
	}
	if entry.ProbeSchema != media.ProbeSchemaVersion {
		reasons = append(reasons, ReasonProbeSchema)
	}
	if entry.CacheSchema != c.target() {
		reasons = append(reasons, ReasonCacheSchema)
	}
	if entry.Source.SchemaVersion == -1 { // decode failure marker, see getEntry
		reasons = append(reasons, ReasonUndecodable)
	}
	if len(reasons) > 0 {
		return Lookup{State: Stale, Entry: entry, Reasons: reasons}, nil
	}
	return Lookup{State: Fresh, Entry: entry}, nil
}

// getEntry returns the entry for key, or nil if there is none. A model that no
// longer decodes yields an entry marked undecodable, so it reads as stale.
func (c *Cache) getEntry(ctx context.Context, key string) (*Entry, error) {
	var (
		e        Entry
		probedNs int64
		model    string
	)
	found := true
	err := c.read(ctx, func(q querier) error {
		found = true
		err := q.QueryRowContext(ctx,
			`SELECT size, mtime_sec, mtime_nsec, ffprobe_version, probe_schema, cache_schema, probed_at, model
			 FROM probe WHERE path = ?`, key).
			Scan(&e.Identity.Size, &e.Identity.MTimeSec, &e.Identity.MTimeNsec,
				&e.FFprobeVersion, &e.ProbeSchema, &e.CacheSchema, &probedNs, &model)
		if errors.Is(err, sql.ErrNoRows) {
			found = false
			return nil
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, nil
	}
	e.Path = key
	e.ProbedAt = time.Unix(0, probedNs).UTC()
	if err := json.Unmarshal([]byte(model), &e.Source); err != nil {
		e.Source = media.Source{SchemaVersion: -1}
	}
	return &e, nil
}

// putEntry stores (or replaces) the probe of key taken at identity id.
func (c *Cache) putEntry(ctx context.Context, key string, id Identity, src media.Source) error {
	src.Path = key
	model, err := json.Marshal(src)
	if err != nil {
		return err
	}
	version, _ := src.FFprobeVersion.Get()
	now := time.Now().UnixNano()
	return c.write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx,
			`INSERT INTO probe(path, size, mtime_sec, mtime_nsec, ffprobe_version, probe_schema, cache_schema, probed_at, model)
			 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)
			 ON CONFLICT(path) DO UPDATE SET size = excluded.size, mtime_sec = excluded.mtime_sec,
			   mtime_nsec = excluded.mtime_nsec, ffprobe_version = excluded.ffprobe_version,
			   probe_schema = excluded.probe_schema, cache_schema = excluded.cache_schema,
			   probed_at = excluded.probed_at, model = excluded.model`,
			key, id.Size, id.MTimeSec, id.MTimeNsec, version, src.SchemaVersion, c.target(), now, string(model))
		return err
	})
}
