// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"flag"
	"fmt"

	"example.com/frankenmux/internal/buildinfo"
)

func main() {
	version := flag.Bool("version", false, "print version")
	flag.Parse()
	if *version {
		fmt.Println(buildinfo.Version)
	}
}
