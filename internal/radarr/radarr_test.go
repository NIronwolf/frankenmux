// SPDX-License-Identifier: GPL-3.0-or-later

package radarr

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/radarr/radarrtest"
)

const key = "0123456789abcdef-made-up"

const (
	web    = "/films/Amber Road (1999)/Amber Road (1999) [WEBDL-1080p][x264]-ONE.mkv"
	bluray = "/new/Amber.Road.1999.1080p.BluRay.x264-TWO.mkv"
	merged = "/films/Amber Road (1999)/Amber Road (1999) [WEBDL-1080p][x264]-MERGED.mkv"
)

func start(t *testing.T) (*radarrtest.Fake, *Radarr) {
	t.Helper()
	f := radarrtest.NewFake(key)
	f.Reads = map[string]radarrtest.FakeRead{
		"-ONE":    {ID: 3, Quality: "WEBDL-1080p", Group: "ONE", Score: 50},
		"-TWO":    {ID: 7, Quality: "Bluray-1080p", Group: "TWO", Score: 10},
		"-THREE":  {ID: 3, Quality: "WEBDL-1080p", Group: "THREE", Score: 50},
		"-MERGED": {ID: 3, Quality: "WEBDL-1080p", Group: "MERGED", Score: 1050},
	}
	t.Cleanup(f.Close)
	r, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	if err := r.Save(Config{On: true, Address: f.URL, Key: key}); err != nil {
		t.Fatal(err)
	}
	return f, r
}

// wait asks until there is an answer.
func wait(t *testing.T, r *Radarr, file string, others ...string) Answer {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
		if a := r.Ask(file, others); a.State != Asking && !a.Stopping {
			return a
		}
	}
	t.Fatal("no answer")
	return Answer{}
}

func puts(f *radarrtest.Fake) (out []string) {
	for _, r := range f.Requests() {
		if !strings.HasPrefix(r, "GET ") {
			out = append(out, r)
		}
	}
	return
}

func TestAskAndStop(t *testing.T) {
	f, r := start(t)
	if a := wait(t, r, web, "/x/Amber Road (1999) [WEBDL-1080p]-THREE.mkv"); a.State != Keeps || !strings.Contains(a.Details[0], "WEBDL-1080p, score 50") {
		t.Errorf("an equal one: %+v", a)
	}
	a := wait(t, r, web, bluray, web+".deleteme")
	if a.State != Replaces || !strings.Contains(a.Text, "Bluray-1080p ranks above WEBDL-1080p") || len(a.Details) != 2 || !strings.Contains(a.Details[1], "score 10") {
		t.Errorf("a better one: %+v", a)
	}
	if got := puts(f); got != nil {
		t.Fatalf("changed by itself: %q", got)
	}
	r.Stop(Answer{State: Keeps, film: 7})
	r.Stop(a)
	r.Stop(a)
	if a := wait(t, r, web, bluray); a.State != Unmonitored || a.Failed != "" || len(a.Details) != 1 {
		t.Errorf("after the click: %+v", a)
	}
	if got, want := puts(f), []string{`PUT /api/v3/movie/editor {"movieIds":[7],"monitored":false}`}; !slices.Equal(got, want) {
		t.Errorf("sent %q, want %q", got, want)
	}
	n := len(f.Requests())
	wait(t, r, web, bluray)
	if len(f.Requests()) != n {
		t.Error("asked again for what is known")
	}
	if a := wait(t, r, merged, bluray); a.State != Unmonitored {
		t.Errorf("unmonitored already: %+v", a)
	}
	for _, q := range f.Requests() {
		if strings.Contains(q, key) {
			t.Errorf("the key is in %q", q)
		}
	}
	if a := r.Ask(web, []string{web}); a.State != Off {
		t.Errorf("nothing to compare with: %+v", a)
	}
}

func TestOneThatCannotBeRead(t *testing.T) {
	_, r := start(t)
	const what = "/x/Amber Road (1999) something.mkv"
	if a := wait(t, r, merged, web, what); a.State != Unknown || len(a.Details) != 3 {
		t.Errorf("the others would not: %+v", a)
	}
	if a := wait(t, r, web, bluray, what); a.State != Replaces {
		t.Errorf("another would: %+v", a)
	}
}

func TestMergedKeepsWithinAGroup(t *testing.T) {
	f, r := start(t)
	f.Do(func() { f.Reads["-ONE"] = radarrtest.FakeRead{ID: 9, Quality: "HDTV-1080p", Group: "ONE", Score: 50} })
	f.Do(func() {
		f.Reads["-MERGED"] = radarrtest.FakeRead{ID: 15, Quality: "WEBRip-1080p", Group: "MERGED", Score: 1050}
	})
	if a := wait(t, r, merged, web); a.State != Keeps || !strings.Contains(a.Details[0], "score 1050 (MERGED +1000)") {
		t.Errorf("%+v", a)
	}
	if a := wait(t, r, web, merged); a.State != Replaces || !strings.Contains(a.Text, "score of 1050 is above 50") {
		t.Errorf("%+v", a)
	}
}

func TestFind(t *testing.T) {
	f, r := start(t)
	// Under another title, which Radarr does not find by itself.
	for _, id := range []string{"{imdb-tt9900001}", "{tmdb-990001}"} {
		if a := wait(t, r, "/films/Weg "+id+"/Der Weg (1999) [WEBDL-1080p]-ONE.mkv", bluray); a.State != Replaces {
			t.Errorf("by %s: %+v", id, a)
		}
	}
	for _, name := range []string{"/x/Cold River (2001) [WEBDL-1080p]-ONE.mkv", "/x/Amber Road (1999) {imdb-tt9900002} [WEBDL-1080p]-ONE.mkv", "/x/Amber Road (1999) {tmdb-5} [WEBDL-1080p]-ONE.mkv"} {
		if a := wait(t, r, name, strings.Replace(name, "-ONE", "-TWO", 1)); a.State != Unknown || !strings.HasPrefix(a.Text, "Radarr does not know this film") {
			t.Errorf("%s: %+v", name, a)
		}
	}
	if a := wait(t, r, web, "/x/Amber Road (1999) something.mkv"); a.State != Unknown {
		t.Errorf("a name that says nothing: %+v", a)
	}
	_ = f
}

func TestTrouble(t *testing.T) {
	f, r := start(t)
	for _, c := range []struct {
		Config
		want string
	}{
		{Config{Address: f.URL, Key: key}, "It works: this is Radarr 6"},
		{Config{Address: strings.TrimPrefix(f.URL, "http://") + "/", Key: " " + key + "\n"}, "It works"},
		{Config{Address: f.URL, Key: "wrong"}, "does not accept this API key"},
		{Config{Address: f.URL + "/other", Key: key}, "not as Radarr does"},
		{Config{Address: "http://127.0.0.1:1", Key: key}, "cannot be reached"},
		{Config{Address: "ftp://x", Key: key}, "not an address"},
		{Config{Address: "http://me:pw@x", Key: key}, "Leave the name"},
		{Config{Key: key}, "address first"},
		{Config{Address: f.URL}, "API key first"},
		{Config{Address: f.URL, Key: "a b"}, "not an API key"},
	} {
		s, err := Test(context.Background(), c.Config)
		if err != nil {
			s = err.Error()
		}
		if !strings.Contains(s, c.want) || strings.Contains(s, key) {
			t.Errorf("%s: %q, want %q", c.Address, s, c.want)
		}
	}

	f.Close()
	start := time.Now()
	if a := r.Ask(web, []string{bluray}); a.State != Asking || time.Since(start) > time.Second {
		t.Errorf("it waits: %+v", a)
	}
	if a := wait(t, r, web, bluray); a.State != Unknown || !strings.Contains(a.Text, "cannot be reached") {
		t.Errorf("%+v", a)
	}
}

// A click that was meant for another Radarr changes nothing in this one.
func TestStopAfterSave(t *testing.T) {
	f, r := start(t)
	a := wait(t, r, web, bluray)
	if err := r.Save(r.Config()); err != nil {
		t.Fatal(err)
	}
	r.Stop(a)
	wait(t, r, web, bluray)
	if got := puts(f); got != nil {
		t.Errorf("sent %q", got)
	}
}

func TestStopFails(t *testing.T) {
	f, r := start(t)
	a := wait(t, r, web, bluray)
	f.Close()
	r.Stop(a)
	if a = wait(t, r, web, bluray); a.State != Replaces || a.Failed == "" {
		t.Errorf("%+v", a)
	}
}

// The key goes nowhere but to the address that was entered.
func TestNoRedirect(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { t.Errorf("sent on: %v", r.Header) }))
	defer other.Close()
	from := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/base"+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer from.Close()
	if _, err := Test(context.Background(), Config{Address: from.URL, Key: key}); err == nil || !strings.Contains(err.Error(), other.URL+"/base.") {
		t.Errorf("%v", err)
	}
}

func TestConfig(t *testing.T) {
	f, r := start(t)
	path := filepath.Join(r.dir, FileName)
	os.Chmod(path, 0o644) // As someone may have copied it.
	if err := r.Save(Config{On: true, Address: f.URL + "/", Key: key}); err != nil {
		t.Fatal(err)
	}
	if s, err := os.Stat(path); err != nil || runtime.GOOS != "windows" && s.Mode().Perm() != 0o600 {
		t.Errorf("%v, %v", s, err)
	}
	if files, _ := os.ReadDir(r.dir); len(files) != 1 {
		t.Errorf("left there: %v", files)
	}
	if err := r.Save(Config{On: true, Address: f.URL}); err == nil {
		t.Error("on without a key")
	}
	again, err := Open(r.dir)
	if c := again.Config(); err != nil || c != (Config{true, f.URL, key}) {
		t.Errorf("%v, %v", c, err)
	}
	if s := fmt.Sprintf("%v %+v %#v", r.Config(), r.Config(), r.Config()); strings.Contains(s, key) {
		t.Errorf("printed: %s", s)
	}
	n := len(f.Requests())
	if err := r.Save(Config{Address: f.URL, Key: key}); err != nil {
		t.Fatal(err)
	}
	if a := r.Ask(web, []string{bluray}); a.State != Off || len(f.Requests()) != n {
		t.Errorf("off: %+v", a)
	}
	os.WriteFile(path, []byte("{"), 0o600)
	if r, err := Open(r.dir); err == nil || r.Config().On {
		t.Error("a broken file")
	}
}

func TestReplaces(t *testing.T) {
	const items = `"items":[{"quality":{"id":1,"name":"SD"},"allowed":false},{"quality":{"id":2,"name":"HDTV"},"allowed":true},
		{"id":1000,"allowed":true,"items":[{"quality":{"id":3,"name":"WEB"}},{"quality":{"id":4,"name":"RIP"}}]},{"quality":{"id":5,"name":"BD"},"allowed":true}]`
	rel := func(id, score int) release {
		return release{quality: quality{id, fmt.Sprint("q", id)}, revision: revision{Version: 1}, group: "A", score: score}
	}
	second := func(r release, repack bool, group string) release {
		r.revision, r.group = revision{Version: 2, IsRepack: repack}, group
		return r
	}
	const usual = `"upgradeAllowed":true,"cutoff":5,"cutoffFormatScore":1000,"minUpgradeFormatScore":10,"minFormatScore":0`
	for _, c := range []struct {
		name, profile string
		have, offer   release
		propers       string
		want          bool
	}{
		{"better quality", usual, rel(3, 500), rel(5, 0), "", true},
		{"worse quality", usual, rel(5, 0), rel(3, 500), "", false},
		{"one group, higher score", usual, rel(3, 0), rel(4, 10), "", true},
		{"one group, same score", usual, rel(3, 10), rel(4, 10), "", false},
		{"too small a step", usual, rel(3, 0), rel(4, 9), "", false},
		{"not wanted", usual, rel(2, 0), rel(1, 500), "", false},
		{"banned", usual, rel(3, 0), rel(5, -8999), "", false},
		{"for a banned one", usual, rel(3, -8999), rel(3, 0), "", true},
		{"both cutoffs reached", usual, rel(5, 1000), rel(5, 2000), "", false},
		{"score cutoff reached, quality not", usual, rel(3, 1000), rel(3, 2000), "", false},
		{"quality cutoff reached, better quality", `"upgradeAllowed":true,"cutoff":1000,"cutoffFormatScore":1000`, rel(3, 0), rel(5, 0), "", false},
		{"proper", usual, rel(3, 0), second(rel(3, 0), false, "B"), propersPrefer, true},
		{"proper instead of a higher score", usual, second(rel(3, 0), false, "B"), rel(3, 500), propersPrefer, false},
		{"propers not preferred", usual, second(rel(3, 0), false, "B"), rel(3, 500), propersDoNotPrefer, true},
		{"proper, not fetched", usual, rel(3, 0), second(rel(3, 0), false, "B"), propersDoNot, false},
		{"repack of another group", usual, rel(3, 0), second(rel(3, 0), true, "B"), propersPrefer, false},
		{"repack of the same group", usual, rel(3, 0), second(rel(3, 0), true, "a"), propersPrefer, true},
		{"no upgrades, better quality", `"upgradeAllowed":false,"cutoff":5`, rel(3, 0), rel(5, 0), "", false},
		{"no upgrades, higher score", `"upgradeAllowed":false,"cutoff":5`, rel(3, 0), rel(3, 50), "", false},
		{"no upgrades, proper", `"upgradeAllowed":false,"cutoff":5`, rel(3, 0), second(rel(3, 0), false, "B"), propersPrefer, true},
	} {
		var p profile
		if err := json.Unmarshal([]byte("{"+c.profile+","+items+"}"), &p); err != nil {
			t.Fatal(err)
		}
		if c.propers == "" {
			c.propers = propersPrefer
		}
		if got, why := p.replaces(c.have, c.offer, c.propers); got != c.want || why == "" {
			t.Errorf("%s: %v, %s", c.name, got, why)
		}
	}
}

const rescanOne = `POST /api/v3/command {"name":"RescanMovie","movieId":7}`

func soon(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); !cond(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal(what)
		}
	}
}

func TestRescan(t *testing.T) {
	f, r := start(t)
	r.quiet = 100 * time.Millisecond
	// Several changes of one film, and one of a film that Radarr does not have.
	r.Changed("/films/Cold River (2001)/Cold River (2001).mkv", nil)
	r.Changed(web+".deleteme", []string{bluray, merged})
	r.Changed("/films/Weg/Der Weg (1999).mkv", []string{"/new/Der Weg (1999) {tmdb-990001}.mkv"})
	r.Changed(merged, []string{web + ".deleteme"})
	if got := f.Requests(); len(got) != 0 {
		t.Errorf("at once: %q", got)
	}
	soon(t, "no rescan", func() bool { return puts(f) != nil })
	time.Sleep(3 * r.quiet)
	if got := puts(f); !slices.Equal(got, []string{rescanOne}) || r.Failure() != "" {
		t.Errorf("sent %q", got)
	}
	// A later change is another request. A failure is said once.
	f.Do(func() { f.Refuse = true })
	r.Changed(merged, nil)
	said := ""
	soon(t, "no failure", func() bool { said = r.Failure(); return said != "" })
	if !strings.HasPrefix(said, "Radarr has a problem of its own") || !strings.HasSuffix(said, "daily rescan.") || r.Failure() != "" {
		t.Error(said)
	}
	if got := puts(f); len(got) != 2 {
		t.Errorf("sent %q", got)
	}
}

func TestRescanAtTheEnd(t *testing.T) {
	f, r := start(t)
	r.Changed(merged, nil)
	r.Close()
	if got := puts(f); !slices.Equal(got, []string{rescanOne}) {
		t.Errorf("sent %q", got)
	}
	r.Changed(web, nil)
	if r.waiting != nil {
		t.Error("taken after the end")
	}

	// One that does not answer does not hold the program up.
	hang := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-hang }))
	defer slow.Close()
	defer close(hang)
	_, r = start(t)
	if err := r.Save(Config{On: true, Address: slow.URL, Key: key}); err != nil {
		t.Fatal(err)
	}
	r.Changed(web, nil)
	began := time.Now()
	r.Close()
	if d := time.Since(began); d > quitWait+time.Second {
		t.Errorf("closing took %v", d)
	}
}

func TestNoRescanWhileOff(t *testing.T) {
	f, r := start(t)
	c := r.Config()
	c.On = false
	if err := r.Save(c); err != nil {
		t.Fatal(err)
	}
	r.Changed(web, nil)
	r.Close()
	if got := f.Requests(); len(got) != 0 {
		t.Errorf("asked: %q", got)
	}
}
