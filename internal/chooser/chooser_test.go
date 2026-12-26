// SPDX-License-Identifier: GPL-3.0-or-later
package chooser

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"testing"

	"github.com/ncruces/zenity"
)

func TestReason(t *testing.T) {
	other := errors.New("other")
	for _, c := range []struct{ err, want error }{
		{nil, nil}, {zenity.ErrCanceled, nil}, {other, other},
		{fmt.Errorf("start: %w", &exec.Error{Name: "zenity", Err: exec.ErrNotFound}), ErrMissing},
	} {
		if got := reason(c.err); got != c.want {
			t.Errorf("%v: %v, want %v", c.err, got, c.want)
		}
	}
}

func TestFilters(t *testing.T) {
	f := filters()
	if len(f) != 2 || !slices.Contains(f[0].Patterns, "*.mkv") || f[1].Name != "All files" {
		t.Errorf("%+v", f)
	}
}

// Nothing is opened once the program is on its way out.
func TestEnded(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if path, err := Folder(ctx, 0, ""); path != "" || err == nil {
		t.Errorf("%q, %v", path, err)
	}
}
