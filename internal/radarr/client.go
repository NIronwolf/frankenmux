// SPDX-License-Identifier: GPL-3.0-or-later

package radarr

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	usualWait = 8 * time.Second
	listWait  = 30 * time.Second // For the list of all films.
	mostBytes = 256 << 20
)

// client talks to one Radarr. Its errors are sentences for the person and never have the key.
type client struct {
	Config
	http *http.Client
}

func newClient(c Config) *client {
	return &client{c, &http.Client{
		// No proxy and no other address: the key is for this one only.
		Transport: &http.Transport{
			DialContext:         (&net.Dialer{Timeout: 4 * time.Second}).DialContext,
			TLSHandshakeTimeout: 4 * time.Second,
			ForceAttemptHTTP2:   true,
			IdleConnTimeout:     30 * time.Second,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// unreachable is that nothing came of the request, which can be different a little later.
type unreachable struct{ error }

var errNotRadarr = errors.New("Something answers at this address, but not as Radarr does. Check the address.")

func (c *client) do(ctx context.Context, wait time.Duration, method, path string, query url.Values, body, to any) error {
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	var in io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		in = bytes.NewReader(b)
	}
	at := c.Address + "/api/v3/" + path
	if len(query) > 0 {
		at += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, at, in)
	if err != nil {
		return errors.New("This address cannot be used.")
	}
	req.Header.Set("X-Api-Key", string(c.Key))
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.http.Do(req)
	if err != nil {
		return unreachable{errors.New(c.whyNot(err))}
	}
	defer res.Body.Close()
	switch s := res.StatusCode; {
	case s >= 300 && s < 400:
		if to, err := res.Location(); err == nil {
			base, _, _ := strings.Cut(to.Path, "/api/v3")
			return fmt.Errorf("This address sends on to %s://%s%s. Enter that one if it is your Radarr.", to.Scheme, to.Host, strings.TrimRight(base, "/"))
		}
		return errNotRadarr
	case s == http.StatusUnauthorized || s == http.StatusForbidden:
		return errors.New("Radarr does not accept this API key.")
	case s == http.StatusNotFound:
		return errNotRadarr
	case s >= 500:
		return unreachable{fmt.Errorf("Radarr has a problem of its own (error %d). Its log says more.", s)}
	case s >= 300:
		return fmt.Errorf("Radarr did not accept this (error %d).", s)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, mostBytes))
	if err != nil {
		return unreachable{errors.New(c.whyNot(err))}
	}
	if json.Unmarshal(b, to) != nil {
		return errNotRadarr
	}
	return nil
}

// whyNot says why there was no answer, without what the system has to say about the request.
func (c *client) whyNot(err error) string {
	var name *net.DNSError
	var timeout net.Error
	switch {
	case errors.As(err, &name):
		return "Radarr cannot be reached: there is no such computer (" + name.Name + ")."
	case errors.Is(err, context.DeadlineExceeded) || errors.As(err, &timeout) && timeout.Timeout():
		return "Radarr cannot be reached: no answer from " + c.Address + "."
	}
	for deeper := errors.Unwrap(err); deeper != nil; deeper = errors.Unwrap(err) {
		err = deeper
	}
	return fmt.Sprintf("Radarr cannot be reached at %s: %v.", c.Address, err)
}

func (c *client) get(ctx context.Context, path string, query url.Values, to any) error {
	return c.do(ctx, usualWait, http.MethodGet, path, query, nil, to)
}

// film is a film as Radarr has it.
type film struct {
	ID        int    `json:"id"`
	Title     string `json:"title"`
	Year      int    `json:"year"`
	IMDb      string `json:"imdbId"`
	TMDb      int    `json:"tmdbId"`
	Monitored bool   `json:"monitored"`
	Profile   int    `json:"qualityProfileId"`
}

// parsed is what Radarr reads in the name of a release. It looks for the film by title and year
// only, and knows no formats and score without it.
type parsed struct {
	Info *struct {
		Quality struct {
			Quality  quality  `json:"quality"`
			Revision revision `json:"revision"`
		} `json:"quality"`
		Group string `json:"releaseGroup"`
	} `json:"parsedMovieInfo"`
	Film    *film `json:"movie"`
	Formats []struct {
		ID   int    `json:"id"`
		Name string `json:"name"`
	} `json:"customFormats"`
	Score int `json:"customFormatScore"`
}

func (c *client) parse(ctx context.Context, name string) (p parsed, err error) {
	return p, c.get(ctx, "parse", url.Values{"title": {name}}, &p)
}

// status says in words what is at the address.
func (c *client) status(ctx context.Context) (string, error) {
	var s struct {
		App     string `json:"appName"`
		Name    string `json:"instanceName"`
		Version string `json:"version"`
	}
	if err := c.get(ctx, "system/status", nil, &s); err != nil {
		return "", err
	}
	switch {
	case s.App == "":
		return "", errNotRadarr
	case s.App != "Radarr":
		return "", fmt.Errorf("This is %s, not Radarr.", s.App)
	}
	out := "It works: this is Radarr " + s.Version
	if s.Name != "" && s.Name != s.App {
		out += " (" + s.Name + ")"
	}
	return out + ".", nil
}

// unmonitor and rescan are the only calls that are more than a question.

// unmonitor has this one film no longer monitored. Nothing else about it is sent, so nothing else can change.
func (c *client) unmonitor(ctx context.Context, id int) error {
	var now []film
	body := struct {
		IDs       []int `json:"movieIds"`
		Monitored bool  `json:"monitored"`
	}{[]int{id}, false}
	if err := c.do(ctx, usualWait, http.MethodPut, "movie/editor", nil, body, &now); err != nil {
		return err
	}
	if len(now) != 1 || now[0].ID != id || now[0].Monitored {
		return errors.New("Radarr does not say that the film is unmonitored now. Look there.")
	}
	return nil
}

// rescan has Radarr look at the files of this one film again. It answers once that is in its
// queue. Without the film's number it would rescan all of them.
func (c *client) rescan(ctx context.Context, id int) error {
	var queued struct {
		ID int `json:"id"`
	}
	body := struct {
		Name string `json:"name"`
		Film int    `json:"movieId"`
	}{"RescanMovie", id}
	if err := c.do(ctx, usualWait, http.MethodPost, "command", nil, body, &queued); err != nil {
		return err
	}
	if queued.ID == 0 {
		return errNotRadarr
	}
	return nil
}
