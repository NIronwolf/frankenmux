// SPDX-License-Identifier: GPL-3.0-or-later

package humantext

import "testing"

func TestQuote(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{`C:\Users\me\a.mkv`, `"C:\Users\me\a.mkv"`},
		{"/media/a one 二.mkv", `"/media/a one 二.mkv"`},
		{`say "hi"`, `"say "hi""`},
		{"esc\x1b[31m red\n", `"esc\x1b[31m red\n"`},
		{"bad\xffbyte", `"bad\xffbyte"`},
	} {
		if got := Quote(c.in); got != c.want {
			t.Errorf("Quote(%q) = %s, want %s", c.in, got, c.want)
		}
	}
}
