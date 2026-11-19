// SPDX-License-Identifier: GPL-3.0-or-later

package sqlitex

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// backupInfo is a verified backup taken before a migration.
type backupInfo struct {
	path     string
	schema   int
	writeSeq int
}

// backupBase is the file name without its extension: "frankenmux.db" gives
// "frankenmux".
func backupBase(fileName string) string {
	return strings.TrimSuffix(fileName, filepath.Ext(fileName))
}

// backup is steps 1 and 2 of the migration: VACUUM INTO a new file in the
// backup directory, named with the schema version it holds and the UTC time,
// then open that file and check it. A backup that fails its check is removed
// (it is a file this call just made) and the migration does not start.
func (d *DB) backup(ctx context.Context, m Meta) (backupInfo, error) {
	if err := mkdirAllDurable(d.cfg.BackupDir); err != nil {
		return backupInfo{}, err
	}
	stamp := time.Now().UTC().Format("20060102T150405Z")
	name := fmt.Sprintf("%s-v%d-%s", backupBase(d.cfg.FileName), m.Schema, stamp)
	// Reserve a name no other instance can pick: create the file exclusively
	// (VACUUM INTO accepts a new or an empty file). Checking first and creating
	// later would let two instances migrating at once write into one file.
	path := filepath.Join(d.cfg.BackupDir, name+".db")
	for i := 1; ; i++ {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			f.Close()
			break
		}
		if !os.IsExist(err) {
			return backupInfo{}, err
		}
		path = filepath.Join(d.cfg.BackupDir, fmt.Sprintf("%s-%d.db", name, i))
	}
	if _, err := d.db.ExecContext(ctx, `VACUUM INTO ?`, path); err != nil {
		os.Remove(path) // the empty or partial file this call just reserved
		return backupInfo{}, fmt.Errorf("write backup \"%s\": %w", path, err)
	}
	bk, err := checkBackup(ctx, path)
	if err != nil {
		os.Remove(path)
		return backupInfo{}, fmt.Errorf("backup \"%s\" failed its check and was removed: %w", path, err)
	}
	// The file is synced; now its name. The migration may commit as soon as this
	// returns, and a crash after that must not lose the recovery copy.
	if err := syncDirFn(d.cfg.BackupDir); err != nil {
		return backupInfo{}, fmt.Errorf("backup \"%s\" was written but its directory could not be flushed: %w", path, err)
	}
	return bk, nil
}

// syncDirFn is syncDir; tests replace it to see what is flushed, and when.
var syncDirFn = syncDir

// mkdirAllDurable creates dir and any missing parents like os.MkdirAll, then
// flushes the parent of every directory it created, so the new directory entries
// survive a crash (the entries of dir itself are flushed after the backup file is
// written).
func mkdirAllDurable(dir string) error {
	var created []string // deepest first
	for p := dir; ; p = filepath.Dir(p) {
		if _, err := os.Stat(p); err == nil {
			break
		}
		created = append(created, p)
		if filepath.Dir(p) == p {
			break
		}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	for _, p := range created {
		if err := syncDirFn(filepath.Dir(p)); err != nil {
			return err
		}
	}
	return nil
}

// checkBackup opens a backup read-only and runs integrity_check on it, reads
// its meta, and flushes the file to disk.
func checkBackup(ctx context.Context, path string) (backupInfo, error) {
	bk := backupInfo{path: path}
	if err := os.Chmod(path, 0o600); err != nil {
		return bk, err
	}
	db, err := sql.Open("sqlite", "file:"+fileURIPath(path)+"?mode=ro")
	if err != nil {
		return bk, err
	}
	defer db.Close()
	var res string
	if err := db.QueryRowContext(ctx, `PRAGMA integrity_check`).Scan(&res); err != nil {
		return bk, err
	}
	if res != "ok" {
		return bk, fmt.Errorf("integrity_check: %s", res)
	}
	m, err := readMetaValues(ctx, db)
	if err != nil {
		return bk, err
	}
	bk.schema, bk.writeSeq = m.Schema, m.WriteSeq
	if err := db.Close(); err != nil {
		return bk, err
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return bk, err
	}
	defer f.Close()
	if err := f.Sync(); err != nil {
		return bk, err
	}
	return bk, nil
}

// fileURIPath turns a file path into the path part of a file: URI.
func fileURIPath(path string) string {
	p := filepath.ToSlash(path)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p // Windows drive path
	}
	r := strings.NewReplacer("%", "%25", "?", "%3F", "#", "%23")
	return r.Replace(p)
}

var backupName = regexp.MustCompile(`^(.+)-v(\d+)-(\d{8}T\d{6}Z)(?:-(\d+))?\.db$`)

// Backup describes a backup file in a backup directory.
type Backup struct {
	Path    string
	Schema  int
	Time    time.Time
	counter int
}

// Backups lists the backups of the database called fileName in dir, oldest
// first. A missing directory is an empty list.
func Backups(dir, fileName string) ([]Backup, error) {
	ents, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Backup
	for _, e := range ents {
		m := backupName.FindStringSubmatch(e.Name())
		if m == nil || m[1] != backupBase(fileName) || e.IsDir() {
			continue
		}
		schema, _ := strconv.Atoi(m[2])
		t, err := time.Parse("20060102T150405Z", m[3])
		if err != nil {
			continue
		}
		n, _ := strconv.Atoi(m[4])
		out = append(out, Backup{Path: filepath.Join(dir, e.Name()), Schema: schema, Time: t, counter: n})
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Time.Equal(out[j].Time) {
			return out[i].Time.Before(out[j].Time)
		}
		return out[i].counter < out[j].counter
	})
	return out, nil
}

// LatestBackup returns the newest backup of fileName in dir, or ok == false.
func LatestBackup(dir, fileName string) (b Backup, ok bool) {
	all, err := Backups(dir, fileName)
	if err != nil || len(all) == 0 {
		return Backup{}, false
	}
	return all[len(all)-1], true
}
