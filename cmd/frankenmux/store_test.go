// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/store"
)

// isolatedData gives the test its own data directory through the environment.
func isolatedData(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "data")
	t.Setenv(store.EnvDir, dir)
	return dir
}

func seed(t *testing.T, dir string) {
	t.Helper()
	ctx := context.Background()
	s, err := store.Open(ctx, dir, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	a, _ := s.UpsertSource(ctx, store.SourceInput{Path: "/m/a.mkv", Size: 1, MTimeSec: 2})
	b, _ := s.UpsertSource(ctx, store.SourceInput{Path: "/m/b.mkv", Size: 3, MTimeSec: 4})
	if _, err := s.CreatePair(ctx, store.PairInput{SourceA: a, SourceB: b, Title: "t"}); err != nil {
		t.Fatal(err)
	}
}

func TestDBPathUsesFlagThenEnvAndCreatesNothing(t *testing.T) {
	env := isolatedData(t)
	ctx := context.Background()
	code, out, errb := invoke(t, ctx, "db", "path")
	if code != 0 || errb != "" || strings.TrimSpace(out) != filepath.Join(env, store.DBName) {
		t.Fatalf("env: %d %q %q", code, out, errb)
	}
	flagDir := filepath.Join(t.TempDir(), "flag")
	code, out, _ = invoke(t, ctx, "db", "path", "--data-dir", flagDir)
	if code != 0 || strings.TrimSpace(out) != filepath.Join(flagDir, store.DBName) {
		t.Fatalf("flag: %d %q", code, out)
	}
	for _, d := range []string{env, flagDir} {
		if _, err := os.Stat(d); !os.IsNotExist(err) {
			t.Fatalf("db path must not create %s", d)
		}
	}
}

func TestDBCheckCreatesAndReports(t *testing.T) {
	dir := isolatedData(t)
	code, out, errb := invoke(t, context.Background(), "db", "check")
	if code != 0 || errb != "" {
		t.Fatalf("%d %q", code, errb)
	}
	for _, want := range []string{"schema          2 (this frankenmux writes 2)", "decisions       0", "journal_mode    wal", "synchronous     FULL", "integrity_check ok", "result          ok", filepath.Join(dir, store.DBName)} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
}

func TestExportStdoutAndFile(t *testing.T) {
	dir := isolatedData(t)
	seed(t, dir)
	ctx := context.Background()
	code, out, errb := invoke(t, ctx, "export")
	if code != 0 || errb != "" {
		t.Fatalf("%d %q", code, errb)
	}
	var ex store.Export
	if err := json.Unmarshal([]byte(out), &ex); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if ex.ExportSchemaVersion != store.ExportSchemaVersion || len(ex.Sources) != 2 || len(ex.Pairs) != 1 || ex.Pairs[0].Title != "t" {
		t.Fatalf("%+v", ex)
	}

	file := filepath.Join(t.TempDir(), "out.json")
	os.WriteFile(file, []byte("old"), 0o600)
	code, out2, errb := invoke(t, ctx, "export", "--out", file)
	if code != 0 || out2 != "" || !strings.Contains(errb, "exported 2 sources, 1 pairs and 0 decisions") {
		t.Fatalf("%d %q %q", code, out2, errb)
	}
	got, _ := os.ReadFile(file)
	if string(got) != out {
		t.Fatalf("file and stdout exports differ:\n%s\n%s", got, out)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(file), ".frankenmux-export-*")); len(left) != 0 {
		t.Fatalf("temporary file left behind: %v", left)
	}
}

func TestExportRefusesToOverwriteTheDatabase(t *testing.T) {
	dir := isolatedData(t)
	seed(t, dir)
	db := filepath.Join(dir, store.DBName)
	before, _ := os.ReadFile(db)
	for _, target := range []string{db, db + "-wal", db + ".lock", filepath.Join(dir, ".", store.DBName), dir} {
		code, _, errb := invoke(t, context.Background(), "export", "--out", target)
		if code != 1 || errb == "" {
			t.Errorf("%s: code %d %q", target, code, errb)
		}
	}
	// A symlink to the database is the same file.
	if link := filepath.Join(t.TempDir(), "link.json"); os.Symlink(db, link) == nil {
		if code, _, _ := invoke(t, context.Background(), "export", "--out", link); code != 1 {
			t.Errorf("symlink to the database: code %d", code)
		}
	}
	after, _ := os.ReadFile(db)
	if !bytes.Equal(before, after) {
		t.Fatal("the database changed")
	}
	s, err := store.Open(context.Background(), dir, store.Options{})
	if err != nil {
		t.Fatalf("the database is still usable: %v", err)
	}
	s.Close()
}

func TestDBCommandsRefuseForeignAndTooNewFiles(t *testing.T) {
	ctx := context.Background()
	dir := isolatedData(t)
	os.MkdirAll(dir, 0o700)
	path := filepath.Join(dir, store.DBName)
	raw, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`CREATE TABLE somebody_elses(x)`); err != nil {
		t.Fatal(err)
	}
	raw.Close()
	before, _ := os.ReadFile(path)
	for _, args := range [][]string{{"db", "check"}, {"export"}} {
		code, out, errb := invoke(t, ctx, args...)
		if code != 1 || out != "" || !strings.Contains(errb, path) || !strings.Contains(errb, "left exactly as it is") {
			t.Errorf("%v: code %d out %q err %q", args, code, out, errb)
		}
	}
	if after, _ := os.ReadFile(path); !bytes.Equal(before, after) {
		t.Fatal("a refused command changed the foreign file")
	}

	// A frankenmux.db that needs a newer reader: min_reader raised behind the store's back.
	dir2 := filepath.Join(t.TempDir(), "d2")
	seed(t, dir2)
	raw, _ = sql.Open("sqlite", "file:"+filepath.ToSlash(filepath.Join(dir2, store.DBName)))
	if _, err := raw.Exec(`UPDATE meta SET value = 99 WHERE key = 'min_reader'`); err != nil {
		t.Fatal(err)
	}
	raw.Close()
	code, _, errb := invoke(t, ctx, "db", "check", "--data-dir", dir2)
	if code != 1 || !strings.Contains(errb, "newer frankenmux") || !strings.Contains(errb, "schema 99") {
		t.Fatalf("too new: code %d %q", code, errb)
	}
}

func TestStoreCommandUsage(t *testing.T) {
	isolatedData(t)
	ctx := context.Background()
	for _, args := range [][]string{{"db"}, {"db", "bogus"}, {"db", "check", "extra"}, {"export", "extra"}, {"export", "--nope"}} {
		if code, _, _ := invoke(t, ctx, args...); code != 2 {
			t.Errorf("%v: code %d, want 2", args, code)
		}
	}
	if code, _, _ := invoke(t, ctx, "export", "-h"); code != 0 {
		t.Errorf("-h: code %d", code)
	}
}
