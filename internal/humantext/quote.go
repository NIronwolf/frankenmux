// SPDX-License-Identifier: GPL-3.0-or-later

// Package humantext formats text that came from a file or a user for human
// output (terminals, logs). JSON output does its own escaping and must not use it.
package humantext

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Quote wraps s in plain double quotes for human output. Unlike strconv.Quote
// it leaves backslashes and quotes alone, so a Windows path reads as the path
// (C:\media\a.mkv, not C:\\media\\a.mkv). Control characters and invalid UTF-8
// are still escaped, so a hostile file name cannot move the cursor or recolor
// the terminal.
func Quote(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for i, r := range s {
		if r == utf8.RuneError || unicode.IsControl(r) {
			if r == utf8.RuneError {
				if _, n := utf8.DecodeRuneInString(s[i:]); n == 1 {
					fmt.Fprintf(&b, `\x%02x`, s[i])
					continue
				}
			}
			q := strconv.QuoteRune(r) // 'x' with Go escapes
			b.WriteString(q[1 : len(q)-1])
			continue
		}
		b.WriteRune(r)
	}
	b.WriteByte('"')
	return b.String()
}
