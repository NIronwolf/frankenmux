// SPDX-License-Identifier: GPL-3.0-or-later

// Package radarrtest is a Radarr for tests. It is in no program.
package radarrtest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
)

// Fake is a Radarr for tests, with one film. It answers as the real one's source says, and
// reads the names in Reads only.
type Fake struct {
	*httptest.Server
	Key string

	mu        sync.Mutex
	requests  []string
	Monitored bool
	Reads     map[string]FakeRead // By a part of the name.
	Upgrades  bool
	Propers   string
	Refuse    bool // Commands, with an error of its own.
}

// FakeRead is what it reads in a name.
type FakeRead struct {
	ID, Score, Version int
	Quality, Group     string
}

// NewFake starts one with the film Amber Road (1999), whose profile has WEBDL-1080p below
// Bluray-1080p, and HDTV-1080p and WEBRip-1080p in one group below these.
func NewFake(key string) *Fake {
	f := &Fake{Key: key, Monitored: true, Upgrades: true, Propers: "preferAndUpgrade", Reads: map[string]FakeRead{}}
	f.Server = httptest.NewServer(http.HandlerFunc(f.serve))
	return f
}

// Do changes something while it runs.
func (f *Fake) Do(change func()) { f.mu.Lock(); defer f.mu.Unlock(); change() }

// Requests is what it was asked, with the body of a PUT or POST.
func (f *Fake) Requests() []string { f.mu.Lock(); defer f.mu.Unlock(); return slices.Clone(f.requests) }

func (f *Fake) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	line := r.Method + " " + r.URL.String()
	if r.Header.Get("X-Api-Key") != f.Key {
		f.requests = append(f.requests, line)
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	type m = map[string]any
	movie := func() m {
		return m{"id": 7, "title": "Amber Road", "year": 1999, "imdbId": "tt9900001", "tmdbId": 990001, "monitored": f.Monitored, "qualityProfileId": 4}
	}
	var out any
	status := http.StatusOK
	switch path := strings.TrimPrefix(r.URL.Path, "/api/v3/"); {
	case r.Method == http.MethodPut && path == "movie/editor":
		var body json.RawMessage
		_ = json.NewDecoder(r.Body).Decode(&body)
		line += " " + string(body)
		f.Monitored = false
		out = []m{movie()}
	case r.Method == http.MethodPost && path == "command":
		var body json.RawMessage
		_ = json.NewDecoder(r.Body).Decode(&body)
		line += " " + string(body)
		if f.Refuse {
			w.WriteHeader(http.StatusInternalServerError)
			break
		}
		status = http.StatusCreated
		out = m{"id": 31, "name": "RescanMovie", "status": "queued"}
	case r.Method != http.MethodGet:
		w.WriteHeader(http.StatusMethodNotAllowed)
	case path == "system/status":
		out = m{"appName": "Radarr", "instanceName": "Radarr", "version": "6.0.4.10291"}
	case path == "config/mediamanagement":
		out = m{"downloadPropersAndRepacks": f.Propers}
	case path == "qualityprofile":
		q := func(id int, name string) m {
			return m{"quality": m{"id": id, "name": name}, "items": []m{}, "allowed": true}
		}
		out = []m{{"id": 4, "name": "HD", "upgradeAllowed": f.Upgrades, "cutoff": 7, "cutoffFormatScore": 10000, "minUpgradeFormatScore": 1, "minFormatScore": 0,
			"items": []m{{"quality": m{"id": 0, "name": "Unknown"}, "items": []m{}, "allowed": false},
				{"id": 1001, "name": "Group", "allowed": true, "items": []m{q(9, "HDTV-1080p"), q(15, "WEBRip-1080p")}},
				q(3, "WEBDL-1080p"), q(7, "Bluray-1080p")},
			"formatItems": []m{{"format": 1, "name": "MERGED", "score": 1000}}}}
	case path == "movie" && (r.URL.Query().Get("tmdbId") == "990001" || !r.URL.Query().Has("tmdbId")):
		out = []m{movie()}
	case path == "movie":
		out = []m{}
	case path == "movie/7":
		out = movie()
	case path == "parse":
		title := r.URL.Query().Get("title")
		got := m{"title": title}
		for part, read := range f.Reads {
			if !strings.Contains(title, part) {
				continue
			}
			got["parsedMovieInfo"] = m{"releaseGroup": read.Group, "quality": m{"quality": m{"id": read.ID, "name": read.Quality}, "revision": m{"version": max(1, read.Version), "real": 0, "isRepack": false}}}
			if strings.HasPrefix(strings.ReplaceAll(title, ".", " "), "Amber Road") { // By the title only.
				got["movie"], got["customFormatScore"], got["customFormats"] = movie(), read.Score, []m{}
				if read.Group == "MERGED" {
					got["customFormats"] = []m{{"id": 1, "name": "MERGED"}}
				}
			}
		}
		out = got
	default:
		w.WriteHeader(http.StatusNotFound)
	}
	f.requests = append(f.requests, line)
	if out != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if err := json.NewEncoder(w).Encode(out); err != nil {
			fmt.Println("fake Radarr:", err)
		}
	}
}
