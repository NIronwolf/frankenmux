// SPDX-License-Identifier: GPL-3.0-or-later

//go:build !windows

package reveal

import (
	"context"
	"errors"
	"slices"
	"testing"
)

func TestFile(t *testing.T) {
	const path = "/films/new/Road, Amber (1999)/a b 100%.mkv"
	for _, c := range []struct {
		fails []string
		want  error
		last  []string
	}{
		{nil, nil, []string{"dbus-send", "--session", "--print-reply", "--dest=org.freedesktop.FileManager1", "/org/freedesktop/FileManager1",
			"org.freedesktop.FileManager1.ShowItems", "array:string:file:///films/new/Road%2C%20Amber%20%281999%29/a%20b%20100%25.mkv", "string:"}},
		{[]string{"dbus-send"}, nil, []string{"xdg-open", "/films/new/Road, Amber (1999)"}},
		{[]string{"dbus-send", "xdg-open"}, ErrMissing, []string{"xdg-open", "/films/new/Road, Amber (1999)"}},
	} {
		var last []string
		err := file(context.Background(), path, func(_ context.Context, name string, args ...string) error {
			last = append([]string{name}, args...)
			if slices.Contains(c.fails, name) {
				return errors.New("no")
			}
			return nil
		})
		if !errors.Is(err, c.want) || !slices.Equal(last, c.last) {
			t.Errorf("%v: %v, %q", c.fails, err, last)
		}
	}
}
