// SPDX-License-Identifier: GPL-3.0-or-later

package render

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/testmedia"
)

// countingServer serves one file over HTTP with range support, counts the bytes
// it sends, and optionally limits the rate, so ffprobe sees a slow link. It
// never writes to the file.
type countingServer struct {
	url   string
	bytes atomic.Int64
	srv   *http.Server
}

type throttledWriter struct {
	http.ResponseWriter
	s    *countingServer
	rate float64 // Bytes per second; zero is unlimited.
}

func (w *throttledWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	w.s.bytes.Add(int64(n))
	if w.rate > 0 {
		time.Sleep(time.Duration(float64(n) / w.rate * float64(time.Second)))
	}
	return n, err
}

func serveCounting(t *testing.T, path string, rate float64) *countingServer {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip("no loopback listener:", err)
	}
	cs := &countingServer{}
	cs.url = "http://" + l.Addr().String() + "/media.mkv"
	cs.srv = &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f, err := os.Open(path)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		defer f.Close()
		st, _ := f.Stat()
		http.ServeContent(&throttledWriter{w, cs, rate}, r, "media.mkv", st.ModTime(), f)
	})}
	go cs.srv.Serve(l)
	t.Cleanup(func() { cs.srv.Close() })
	return cs
}

// TestSampledAgainstFullScanEvidence prints the bytes read and the time taken by
// the sampled check against the full scan on a long synthetic file, on an
// unthrottled and a throttled link. It is evidence for the issue, not a
// regression test, so it runs only when asked:
//
//	FRANKENMUX_EVIDENCE_SAMPLED=1 go test ./internal/render -run SampledAgainstFullScanEvidence -v
//
// FRANKENMUX_EVIDENCE_FILE names an existing synthetic Matroska file (never
// real media); without it a 35-minute shot-list fixture is generated.
// FRANKENMUX_EVIDENCE_RATES lists link speeds in MB/s, 0 being unlimited
// (default "100,10").
func TestSampledAgainstFullScanEvidence(t *testing.T) {
	if os.Getenv("FRANKENMUX_EVIDENCE_SAMPLED") == "" {
		t.Skip("set FRANKENMUX_EVIDENCE_SAMPLED=1 to run")
	}
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, e := exec.LookPath(tool); e != nil {
			t.Skip(tool + " unavailable")
		}
	}
	path := os.Getenv("FRANKENMUX_EVIDENCE_FILE")
	if path == "" {
		l := testmedia.LongShotList(1920, 1080, 24, 1, 35*60, false)
		p, _, err := testmedia.GenerateShots(context.Background(), l, testmedia.VariantA, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		path = p
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	rates := []string{"100", "10"}
	if r := os.Getenv("FRANKENMUX_EVIDENCE_RATES"); r != "" {
		rates = nil
		for _, f := range splitComma(r) {
			rates = append(rates, f)
		}
	}
	fmt.Printf("evidence file_bytes=%d\n", st.Size())
	for _, r := range rates {
		mb, err := strconv.ParseFloat(r, 64)
		if err != nil {
			t.Fatal(err)
		}
		bps := mb * 1e6
		label := "unlimited"
		if mb > 0 {
			label = fmt.Sprintf("%.0f MB/s", mb)
		}

		srv := serveCounting(t, path, bps)
		t0 := time.Now()
		s, err := sampledProbe(context.Background(), srv.url, runFFprobe)
		if err != nil {
			t.Fatal(err)
		}
		sampledTime, sampledBytes := time.Since(t0), srv.bytes.Load()

		srv = serveCounting(t, path, bps)
		t0 = time.Now()
		out, err := exec.Command("ffprobe", fullScanArgs(srv.url)...).Output()
		if err != nil {
			t.Fatal(err)
		}
		src, err := packetSource(out)
		if err != nil {
			t.Fatal(err)
		}
		fullTime, fullBytes := time.Since(t0), srv.bytes.Load()
		g := timeline.Summarize(src.Timeline)
		fmt.Printf("evidence link=%q sampled_bytes=%d sampled_ms=%.0f full_bytes=%d full_ms=%.0f bytes_ratio=%.4f time_ratio=%.4f sampled_rate=%.7f full_rate=%.7f pictures=%d\n",
			label, sampledBytes, sampledTime.Seconds()*1000, fullBytes, fullTime.Seconds()*1000,
			float64(sampledBytes)/float64(fullBytes), sampledTime.Seconds()/fullTime.Seconds(), s.Grid.Rate, g.Rate, g.Pictures)
		if s.Grid.Rate <= 0 || !s.Grid.Constant {
			t.Errorf("sampled check failed on a regular file: %+v", s.Grid)
		}
	}
}

func splitComma(s string) []string {
	var out []string
	cur := ""
	for _, r := range s {
		if r == ',' {
			out = append(out, cur)
			cur = ""
			continue
		}
		cur += string(r)
	}
	return append(out, cur)
}
