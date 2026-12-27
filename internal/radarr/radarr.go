// SPDX-License-Identifier: GPL-3.0-or-later

// Package radarr asks Radarr whether it would replace a file with one like the other versions
// of its film, and sets a film to unmonitored when the person asks for that (issue 154). It has
// Radarr rescan a film whose files this program changed (issue 182). It is
// off until its address and API key are entered. Everything is asked in the background.
package radarr

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cleanup"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/titles"
)

// State is what is known about a file.
type State int

const (
	Off State = iota // Not set up, or nothing to compare the file with.
	Asking
	Keeps
	Replaces
	Unmonitored
	Unknown // Text says why.
)

// Answer is what there is to show about a file.
type Answer struct {
	State   State
	Text    string   // One sentence.
	Details []string // Quality and score, of the file first and then of each other version.
	// Stopping is that the film is being set to unmonitored, and Failed why that did not work.
	Stopping bool
	Failed   string

	film int
}

const again = 30 * time.Second // After this Radarr is tried again if it could not be reached.

type entry struct {
	Answer
	at      time.Time
	passing bool // It may be another one later.
	running bool
}

// Radarr has the settings and the answers of this session.
type Radarr struct {
	dir string

	mu      sync.Mutex
	config  Config
	answers map[string]*entry
	*connection
	waiting []change // For the rescan, until timer.
	timer   *time.Timer
	failure string
	closed  bool

	quiet   time.Duration
	sending sync.Mutex // Held during a rescan.
}

// connection is what goes with one address and key.
type connection struct {
	client *client
	ctx    context.Context
	cancel context.CancelFunc

	stopped map[int]bool // The films that were set to unmonitored here. Radarr.mu guards it.

	one      sync.Mutex // Held while asking: one file at a time. It guards what follows.
	profiles []profile
	propers  string
	films    []film
	down     error // It could not be reached,
	downAt   time.Time
}

// Open reads the settings in a directory. An error is only for the person to know.
func Open(dir string) (*Radarr, error) {
	c, err := readConfig(dir)
	r := &Radarr{dir: dir, quiet: usualQuiet}
	r.use(c)
	if err != nil {
		err = fmt.Errorf("%s cannot be read, so Radarr is off", filepath.Join(dir, FileName))
	}
	return r, err
}

// use begins anew with other settings.
func (r *Radarr) use(c Config) {
	if r.connection != nil {
		r.cancel()
	}
	r.config, r.answers = c, map[string]*entry{}
	r.connection = &connection{client: newClient(c), stopped: map[int]bool{}}
	r.ctx, r.cancel = context.WithCancel(context.Background())
}

func (r *Radarr) Config() Config {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.config
}

// Save keeps the settings and goes on with them. What Radarr said before is forgotten.
func (r *Radarr) Save(c Config) error {
	c, err := c.clean()
	if err == nil && c.On {
		err = c.complete()
	}
	if err != nil {
		return err
	}
	if err := writeConfig(r.dir, c); err != nil {
		return fmt.Errorf("This cannot be saved: %w.", err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.use(c)
	return nil
}

// Test tries settings that are not saved yet. It waits for the answer.
func Test(ctx context.Context, c Config) (string, error) {
	c, err := c.clean()
	if err == nil {
		err = c.complete()
	}
	if err != nil {
		return "", err
	}
	return newClient(c).status(ctx)
}

// Ask returns at once with what is known about a file, and has Radarr asked if that is
// nothing yet. others are the files of the other versions, there or gone; only their names count.
func (r *Radarr) Ask(file string, others []string) Answer {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.config.On {
		return Answer{}
	}
	names := otherNames(file, others)
	if len(names) == 0 {
		return Answer{}
	}
	slices.Sort(names)
	key := file + "\x00" + strings.Join(names, "\x00")
	e := r.answers[key]
	if e == nil {
		e = &entry{Answer: Answer{State: Asking, Text: "Asking Radarr..."}, passing: true}
		r.answers[key] = e
	}
	if e.passing && !e.running && time.Since(e.at) > again {
		e.running = true
		k := r.connection
		go func() {
			a, err := k.ask(file, names)
			r.mu.Lock()
			defer r.mu.Unlock()
			if err != nil {
				a = Answer{State: Unknown, Text: err.Error()}
			}
			if a.State == Replaces && k.stopped[a.film] { // It was asked before that.
				a = a.unmonitored()
			}
			_, passing := errors.AsType[unreachable](err)
			*e = entry{Answer: a, at: time.Now(), passing: passing}
		}()
	}
	return e.Answer
}

// Stop sets the film of an answer to unmonitored, in the background. Ask says how it went.
func (r *Radarr) Stop(a Answer) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if a.State != Replaces || a.film == 0 || !r.config.On {
		return
	}
	answers, k := r.answers, r.connection
	each := func(do func(e *entry)) {
		for _, e := range answers {
			if e.film == a.film {
				do(e)
			}
		}
	}
	// An answer from before other settings were saved is about another Radarr's film.
	known, busy := false, false
	each(func(e *entry) { known, busy = known || e.State == Replaces, busy || e.Stopping })
	if !known || busy {
		return
	}
	each(func(e *entry) { e.Stopping, e.Failed = true, "" })
	go func() {
		err := k.client.unmonitor(k.ctx, a.film)
		r.mu.Lock()
		defer r.mu.Unlock()
		if err == nil {
			k.stopped[a.film] = true
		}
		each(func(e *entry) {
			if e.Stopping = false; err != nil {
				e.Failed = err.Error()
			} else {
				e.Answer = e.unmonitored()
			}
		})
	}()
}

// unmonitored is the answer after the film was set to that.
func (a Answer) unmonitored() Answer {
	a.State, a.Text = Unmonitored, "The film is unmonitored in Radarr now, so Radarr leaves this file alone."
	a.Details = a.Details[:min(1, len(a.Details))] // What the others would do no longer counts.
	return a
}

// nameOf is the name of a file as a release has it.
func nameOf(path string) string {
	head, rest := titles.SplitName(path)
	return head + rest
}

// otherNames is the names of the others that are not that of the file, each once.
func otherNames(file string, others []string) (names []string) {
	for _, p := range others {
		if n := nameOf(p); n != nameOf(file) && !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	return names
}

func (k *connection) ask(file string, others []string) (Answer, error) {
	k.one.Lock()
	defer k.one.Unlock()
	if k.down != nil && time.Since(k.downAt) < again {
		return Answer{}, k.down // So that each title does not wait for it anew.
	}
	a, err := k.compare(file, others)
	k.down = nil
	if _, ok := errors.AsType[unreachable](err); ok {
		k.down, k.downAt = err, time.Now()
	}
	return a, err
}

func (k *connection) compare(file string, others []string) (Answer, error) {
	f, err := k.find(file, others)
	if err != nil {
		return Answer{}, err
	}
	if !f.Monitored {
		return Answer{State: Unmonitored, Text: "The film is unmonitored in Radarr, so Radarr leaves this file alone.", film: f.ID}, nil
	}
	p, err := k.profile(f.Profile)
	if err != nil {
		return Answer{}, err
	}
	have, say, err := k.read(f, p, nameOf(file))
	if err != nil {
		return Answer{}, err
	}
	if say == "" {
		return Answer{}, errors.New("Radarr cannot read the name of this file.")
	}
	a := Answer{State: Keeps, film: f.ID, Details: []string{"This file: " + say}}
	read, wins, first := 0, 0, ""
	for _, name := range others {
		offer, say, err := k.read(f, p, name)
		if err != nil {
			return Answer{}, err
		}
		if say == "" {
			a.Details = append(a.Details, "Radarr cannot read this name: "+name)
			continue
		}
		read++
		replaces, why := p.replaces(have, offer, k.propers)
		word := "would not replace it"
		if replaces {
			word = "would replace it"
			if wins++; first == "" {
				first = why
			}
		}
		a.Details = append(a.Details, fmt.Sprintf("%s: %s, as %s\n%s", say, word, why, name))
	}
	switch {
	case read == 0:
		return Answer{}, errors.New("Radarr cannot read the names of the other versions.")
	case wins == 0 && read < len(others):
		a.State, a.Text = Unknown, "Radarr cannot read the name of another version, so whether it would replace this file is not known."
	case wins == 0:
		a.Text = "Radarr would keep this file."
	default:
		a.State, a.Text = Replaces, "Radarr would replace this file with another version: "+first+"."
	}
	return a, nil
}

var (
	imdbID = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(tt[0-9]{7,9})(?:[^0-9]|$)`)
	tmdbID = regexp.MustCompile(`(?i)\btmdb(?:id)?[-=]([0-9]+)`)
)

// unknownFilm is that Radarr does not have the film.
type unknownFilm struct{ error }

// find finds the film: by an ID in the name of the file or its folder or those of the others,
// else by title and year.
func (k *connection) find(file string, others []string) (film, error) {
	imdb, tmdb := "", 0
	for _, s := range append([]string{filepath.Base(cleanup.Original(file)), filepath.Base(filepath.Dir(file))}, others...) {
		if m := imdbID.FindStringSubmatch(s); m != nil && imdb == "" {
			imdb = strings.ToLower(m[1])
		}
		if m := tmdbID.FindStringSubmatch(s); m != nil && tmdb == 0 {
			tmdb, _ = strconv.Atoi(m[1])
		}
	}
	title, year, _ := titles.NameOf(file)
	if year > 0 {
		title += fmt.Sprintf(" (%d)", year)
	}
	unknown := unknownFilm{fmt.Errorf("Radarr does not know this film: %s.", cmp.Or(title, nameOf(file)))}
	switch {
	case tmdb > 0:
		var found []film
		if err := k.client.get(k.ctx, "movie", url.Values{"tmdbId": {strconv.Itoa(tmdb)}}, &found); err != nil {
			return film{}, err
		}
		if len(found) == 0 {
			return film{}, unknown
		}
		return found[0], nil
	case imdb != "":
		if k.films == nil { // Radarr cannot be asked for one by this.
			var all []film
			if err := k.client.do(k.ctx, listWait, "GET", "movie", url.Values{"excludeLocalCovers": {"true"}}, nil, &all); err != nil {
				return film{}, err
			}
			k.films = all
		}
		i := slices.IndexFunc(k.films, func(f film) bool { return strings.EqualFold(f.IMDb, imdb) })
		if i < 0 {
			return film{}, unknown
		}
		f := k.films[i]
		return f, k.client.get(k.ctx, fmt.Sprint("movie/", f.ID), nil, &f) // As it is now.
	}
	for _, name := range append([]string{nameOf(file)}, others...) {
		p, err := k.client.parse(k.ctx, name)
		if err != nil {
			return film{}, err
		}
		if p.Film != nil && p.Film.ID > 0 {
			return *p.Film, nil
		}
	}
	return film{}, unknown
}

func (k *connection) profile(id int) (*profile, error) {
	if k.profiles == nil {
		var config struct {
			Propers string `json:"downloadPropersAndRepacks"`
		}
		if err := k.client.get(k.ctx, "config/mediamanagement", nil, &config); err != nil {
			return nil, err
		}
		var all []profile
		if err := k.client.get(k.ctx, "qualityprofile", nil, &all); err != nil {
			return nil, err
		}
		k.propers, k.profiles = cmp.Or(config.Propers, propersPrefer), all
	}
	i := slices.IndexFunc(k.profiles, func(p profile) bool { return p.ID == id })
	if i < 0 {
		return nil, errors.New("Radarr does not say which quality profile this film has.")
	}
	return &k.profiles[i], nil
}

// read has Radarr read a name. say is quality and score in words, "" if it cannot.
func (k *connection) read(f film, prof *profile, name string) (r release, say string, err error) {
	p, err := k.client.parse(k.ctx, name)
	if err == nil && p.Info != nil && p.Film == nil {
		// Another spelling of the title. The score needs the film, so it gets Radarr's own.
		_, rest := titles.SplitName(name + ".mkv")
		p, err = k.client.parse(k.ctx, fmt.Sprintf("%s (%d)%s", f.Title, f.Year, rest))
	}
	if err != nil || p.Info == nil || p.Film == nil || p.Film.ID != f.ID {
		return r, "", err
	}
	r = release{p.Info.Quality.Quality, p.Info.Quality.Revision, p.Info.Group, p.Score}
	var formats []string
	for _, c := range p.Formats {
		for _, s := range prof.Formats {
			if s.Format == c.ID && s.Score != 0 {
				formats = append(formats, fmt.Sprintf("%s %+d", c.Name, s.Score))
			}
		}
	}
	say = fmt.Sprintf("%s, score %d", r.quality.Name, r.score)
	if len(formats) > 0 {
		say += " (" + strings.Join(formats, ", ") + ")"
	}
	return r, say, nil
}
