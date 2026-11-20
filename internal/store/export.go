// SPDX-License-Identifier: GPL-3.0-or-later

package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/buildinfo"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/sqlitex"
)

// ExportSchemaVersion is the version of the JSON document Export writes. It is
// separate from the database schema: bump it when the document's shape changes
// in a way a reader of the old shape would misread (a removed or renamed field).
// Adding a field or a top-level list does not need a bump.
const ExportSchemaVersion = 1

// Export is the document `frankenmux export` writes: everything in
// frankenmux.db. Lists are ordered by id, so the same database always gives the
// same bytes. There is deliberately no export time in it.
type Export struct {
	ExportSchemaVersion int            `json:"export_schema_version"`
	FrankenmuxVersion   string         `json:"frankenmux_version"`
	Database            ExportDatabase `json:"database"`
	Sources             []ExportSource `json:"sources"`
	Pairs               []ExportPair   `json:"pairs"`
	// Decisions lists every saved decision of every pair, ordered by id, with
	// its evidence (docs/schema.md, version 2). Absent from a document written
	// before decisions existed.
	Decisions []ExportDecision `json:"decisions"`
}

// ExportDatabase is the meta table: which schema the data came from.
type ExportDatabase struct {
	SchemaVersion int `json:"schema_version"`
	MinReader     int `json:"min_reader"`
	MinWriter     int `json:"min_writer"`
	WriteSeq      int `json:"write_seq"`
}

// ExportSource is one row of sources. Times are RFC 3339 UTC, except the file's
// mtime, which is kept as exact seconds and nanoseconds since the Unix epoch.
type ExportSource struct {
	ID                   int64  `json:"id"`
	Path                 string `json:"path"`
	Size                 int64  `json:"size"`
	MTimeSec             int64  `json:"mtime_sec"`
	MTimeNsec            int64  `json:"mtime_nsec"`
	FingerprintAlgorithm string `json:"fingerprint_algorithm,omitempty"`
	Fingerprint          string `json:"fingerprint,omitempty"`
	FirstSeen            string `json:"first_seen"`
	LastSeen             string `json:"last_seen"`
}

// ExportPair is one row of pairs. LastOpened is empty if never opened.
type ExportPair struct {
	ID         int64  `json:"id"`
	SourceA    int64  `json:"source_a"`
	SourceB    int64  `json:"source_b"`
	Title      string `json:"title"`
	Created    string `json:"created"`
	LastOpened string `json:"last_opened,omitempty"`
	Archived   bool   `json:"archived"`
}

func ts(sec int64) string { return time.Unix(sec, 0).UTC().Format(time.RFC3339) }

// Export reads everything in one read transaction, so the document is one
// consistent snapshot even while another instance writes.
func (s *Store) Export(ctx context.Context) (*Export, error) {
	ex := &Export{
		ExportSchemaVersion: ExportSchemaVersion,
		FrankenmuxVersion:   buildinfo.Version,
		Sources:             []ExportSource{},
		Pairs:               []ExportPair{},
		Decisions:           []ExportDecision{},
	}
	err := s.read(ctx, func(q sqlitex.Querier) error {
		var m ExportDatabase
		rows, err := q.QueryContext(ctx, `SELECT key, value FROM meta ORDER BY key`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var k string
			var v int
			if err := rows.Scan(&k, &v); err != nil {
				rows.Close()
				return err
			}
			switch k {
			case "schema_version":
				m.SchemaVersion = v
			case "min_reader":
				m.MinReader = v
			case "min_writer":
				m.MinWriter = v
			case "write_seq":
				m.WriteSeq = v
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		ex.Database = m

		rows, err = q.QueryContext(ctx, `SELECT id, path, size, mtime_sec, mtime_nsec,
			coalesce(fingerprint_algorithm, ''), coalesce(fingerprint, ''), first_seen, last_seen
			FROM sources ORDER BY id`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var e ExportSource
			var first, last int64
			if err := rows.Scan(&e.ID, &e.Path, &e.Size, &e.MTimeSec, &e.MTimeNsec,
				&e.FingerprintAlgorithm, &e.Fingerprint, &first, &last); err != nil {
				rows.Close()
				return err
			}
			e.FirstSeen, e.LastSeen = ts(first), ts(last)
			ex.Sources = append(ex.Sources, e)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}

		rows, err = q.QueryContext(ctx, `SELECT id, source_a, source_b, title, created, last_opened, archived
			FROM pairs ORDER BY id`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var e ExportPair
			var created, archived int64
			var opened sql.NullInt64
			if err := rows.Scan(&e.ID, &e.SourceA, &e.SourceB, &e.Title, &created, &opened, &archived); err != nil {
				rows.Close()
				return err
			}
			e.Created, e.Archived = ts(created), archived != 0
			if opened.Valid {
				e.LastOpened = ts(opened.Int64)
			}
			ex.Pairs = append(ex.Pairs, e)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}

		ex.Decisions = ex.Decisions[:0]
		all, err := allDecisions(ctx, q)
		if err != nil {
			return err
		}
		for _, d := range all {
			ex.Decisions = append(ex.Decisions, d.Export(true))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return ex, nil
}

// WriteJSON writes the document as indented JSON followed by a newline. Go's
// encoder emits struct fields in declaration order, so the layout is stable.
func (ex *Export) WriteJSON(w io.Writer) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(ex)
}
