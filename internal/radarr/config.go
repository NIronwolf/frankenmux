// SPDX-License-Identifier: GPL-3.0-or-later

package radarr

import (
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// Secret is a text that is not to be printed by accident.
type Secret string

func (Secret) String() string   { return "(hidden)" }
func (Secret) GoString() string { return "(hidden)" }

// Config is what the person puts into the settings form.
type Config struct {
	On      bool   `json:"on"`
	Address string `json:"address"` // Such as http://localhost:7878, with the URL base if there is one.
	Key     Secret `json:"api_key"`
}

// FileName is where it is kept, in the directory of the settings. It is a file of its own, as
// the settings are kept in copies too, and can be printed.
const FileName = "radarr.json"

// clean checks an address and key as they were typed. Its errors are sentences for the person.
func (c Config) clean() (Config, error) {
	c.Address, c.Key = strings.TrimSpace(c.Address), Secret(strings.TrimSpace(string(c.Key)))
	if c.Address != "" {
		if !strings.Contains(c.Address, "://") {
			c.Address = "http://" + c.Address
		}
		u, err := url.Parse(c.Address)
		switch {
		case err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https":
			return c, errors.New("This is not an address. It looks like http://localhost:7878.")
		case u.User != nil:
			return c, errors.New("Leave the name and password out of the address.")
		}
		c.Address = u.Scheme + "://" + u.Host + strings.TrimRight(u.EscapedPath(), "/")
	}
	if strings.ContainsFunc(string(c.Key), func(r rune) bool { return r <= ' ' || r > '~' }) {
		return c, errors.New("This is not an API key. Copy it from Radarr: Settings, General, Security.")
	}
	return c, nil
}

func (c Config) complete() error {
	switch {
	case c.Address == "":
		return errors.New("Enter Radarr's address first.")
	case c.Key == "":
		return errors.New("Enter the API key first. It is in Radarr: Settings, General, Security.")
	}
	return nil
}

func readConfig(dir string) (c Config, err error) {
	b, err := os.ReadFile(filepath.Join(dir, FileName))
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	}
	if err == nil {
		err = json.Unmarshal(b, &c)
	}
	if err != nil {
		return Config{}, err
	}
	return c, nil
}

// writeConfig replaces the file in one step. A new file of os.CreateTemp is for this user only.
func writeConfig(dir string, c Config) error {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, FileName+".*.part")
	if err != nil {
		return err
	}
	_, err = f.Write(append(b, '\n'))
	if err = errors.Join(err, f.Close()); err == nil {
		err = os.Rename(f.Name(), filepath.Join(dir, FileName))
	}
	if err != nil {
		os.Remove(f.Name())
	}
	return err
}
