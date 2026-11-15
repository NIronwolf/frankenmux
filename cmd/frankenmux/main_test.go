// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/buildinfo"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/testmedia"
)

func invoke(t *testing.T, ctx context.Context, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errb bytes.Buffer
	code = run(ctx, args, &out, &errb)
	return code, out.String(), errb.String()
}

func TestVersionStillWorks(t *testing.T) {
	for _, flag := range []string{"--version", "-version"} {
		code, out, _ := invoke(t, context.Background(), flag)
		if code != 0 || strings.TrimSpace(out) != buildinfo.Version {
			t.Errorf("%s: code %d, output %q", flag, code, out)
		}
	}
	if code, out, _ := invoke(t, context.Background()); code != 0 || out != "" {
		t.Errorf("no arguments: code %d, output %q", code, out)
	}
	if code, _, _ := invoke(t, context.Background(), "--nope"); code != 2 {
		t.Errorf("unknown flag: code %d", code)
	}
}

func TestProbeUsageErrors(t *testing.T) {
	for _, args := range [][]string{{"probe"}, {"probe", "--json"}, {"probe", "--nope", "x"}} {
		code, out, errb := invoke(t, context.Background(), args...)
		if code != 2 || out != "" || errb == "" {
			t.Errorf("%v: code %d, stdout %q, stderr %q", args, code, out, errb)
		}
	}
	if code, _, errb := invoke(t, context.Background(), "probe", "-h"); code != 0 || !strings.Contains(errb, "usage: frankenmux probe") {
		t.Errorf("-h: code %d, %q", code, errb)
	}
}

func fixtures(t *testing.T) (ctx context.Context, rich, bare string) {
	t.Helper()
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " unavailable")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	t.Cleanup(cancel)
	dir := t.TempDir()
	var err error
	if rich, err = testmedia.GenerateTracks(ctx, "-rich", testmedia.TracksVariants()["rich"], dir); err != nil {
		t.Fatal(err)
	}
	if bare, err = testmedia.GenerateTracks(ctx, "bare file", testmedia.TracksVariants()["bare"], dir); err != nil {
		t.Fatal(err)
	}
	return ctx, rich, bare
}

func TestProbeHuman(t *testing.T) {
	ctx, rich, bare := fixtures(t)
	code, out, errb := invoke(t, ctx, "probe", rich, bare)
	if code != 0 || errb != "" {
		t.Fatalf("code %d, stderr %q", code, errb)
	}
	for _, want := range []string{
		"audio #4", "commentary (heuristic: title-mentions-commentary)",
		"audio #6", "lang ?  title ?",
		"dvd_subtitle  bitmap (derived)",
		`"Middle – 映画"`, "chapters 3", "chapters 0",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestProbeJSONAndPartialFailure(t *testing.T) {
	ctx, rich, bare := fixtures(t)
	missing := filepath.Join(t.TempDir(), "missing.mkv")
	text := filepath.Join(t.TempDir(), "text.mkv")
	if err := os.WriteFile(text, []byte("plain text\n"), 0600); err != nil {
		t.Fatal(err)
	}
	code, out, errb := invoke(t, ctx, "probe", "--json", "--", rich, missing, bare, text)
	if code != 1 {
		t.Fatalf("code %d, want 1", code)
	}
	if strings.Count(errb, "frankenmux: probe") != 2 {
		t.Fatalf("each failure is reported on stderr:\n%s", errb)
	}
	var results []struct {
		Path   string          `json:"path"`
		Source *media.Source   `json:"source"`
		Error  string          `json:"error"`
		Raw    json.RawMessage `json:"-"`
	}
	if err := json.Unmarshal([]byte(out), &results); err != nil {
		t.Fatalf("stdout is not one JSON document: %v\n%s", err, out)
	}
	if len(results) != 4 {
		t.Fatalf("%d results", len(results))
	}
	for i, ok := range []bool{true, false, true, false} {
		r := results[i]
		if ok != (r.Source != nil) || ok != (r.Error == "") {
			t.Errorf("result %d: %+v", i, r)
		}
	}
	// The remaining files after the first failure were still probed, and the
	// model round-trips through JSON with its unknowns intact.
	if got := results[2].Source; got == nil || len(got.Audio) != 1 || got.Audio[0].Language.Known() {
		t.Errorf("bare file: %+v", got)
	}
	if got := results[0].Source; got == nil || got.SchemaVersion != media.ProbeSchemaVersion || got.Audio[3].Commentary.Rule != "title-mentions-commentary" {
		t.Errorf("rich file: %+v", got)
	}
	if !strings.Contains(out, `"language": null`) || !strings.Contains(out, `"basis": "heuristic"`) {
		t.Errorf("explicit unknowns and bases must appear in the JSON")
	}
}

func TestProbeLeadingDashFile(t *testing.T) {
	ctx, rich, _ := fixtures(t)
	t.Chdir(filepath.Dir(rich))
	name := filepath.Base(rich) // starts with "-"
	if !strings.HasPrefix(name, "-") {
		t.Fatal("fixture must start with a dash")
	}
	if code, _, errb := invoke(t, ctx, "probe", "--", name); code != 0 {
		t.Fatalf("code %d: %s", code, errb)
	}
	// Without --, the flag parser rejects it rather than guessing.
	if code, _, _ := invoke(t, ctx, "probe", name); code != 2 {
		t.Fatalf("code %d, want 2", code)
	}
}

func TestPrintSourceEscapesFileText(t *testing.T) {
	hostile := "evil\x1b]0;pwned\x07\x1b[31m\nsecond line"
	s := media.Source{
		Path:      "dir/" + hostile + ".mkv",
		Audio:     []media.AudioStream{{StreamBase: media.StreamBase{Index: 1, Title: media.Some(hostile), Language: media.Some(hostile)}}},
		Subtitles: []media.SubtitleStream{{StreamBase: media.StreamBase{Index: 2, Title: media.Some(hostile)}}},
		Chapters:  []media.Chapter{{Title: media.Some(hostile)}},
		Warnings:  []string{hostile},
	}
	var out bytes.Buffer
	printSource(&out, s)
	if strings.ContainsAny(out.String(), "\x1b\x07\r\x00") {
		t.Fatalf("control characters reached the output: %q", out.String())
	}
	if n := strings.Count(out.String(), "\n"); n != 7 {
		t.Fatalf("a newline in a tag split the output into %d lines:\n%s", n, out.String())
	}
}

func TestProbeFailureWithoutFFprobe(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	p := filepath.Join(t.TempDir(), "x.mkv")
	if err := os.WriteFile(p, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	code, _, errb := invoke(t, context.Background(), "probe", p)
	if code != 1 || !strings.Contains(errb, "ffprobe not found") {
		t.Fatalf("code %d, %q", code, errb)
	}
}
