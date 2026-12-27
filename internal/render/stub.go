// SPDX-License-Identifier: GPL-3.0-or-later

//go:build !cgo || !mpvgl

package render

import "fmt"

func Run(Options) error {
	return fmt.Errorf("native renderer unavailable: build with CGO_ENABLED=1 and -tags mpvgl (see docs/build.md)")
}

func Main(f func() error) error { return f() }

// rememberLight has nothing to keep it with.
func rememberLight(int) {}
