// SPDX-License-Identifier: GPL-3.0-or-later

package testmedia

import "runtime"

// HostileNames returns file names that break naive code: a leading dash,
// shell and URL metacharacters, protocol and concat lookalikes, Unicode,
// control characters. Every one is a valid name on the OS the tests run on:
// names that Windows cannot hold (" * ? | < > : \ and control characters) are
// included only elsewhere.
func HostileNames() []string {
	names := []string{
		"-leading-dash.mkv",
		"--version.mkv",
		"-i.mkv",
		"spaces  and   more.mkv",
		"Ünïcödé 映画 ✓ – 🎬.mkv",
		"quote'single`tick.mkv",
		"$(touch pwned).mkv",
		"semi;colon&and.mkv",
		"[bracket].mkv",
		"100%.mkv",
		"%d.mkv",
		"..mkv",
		".hidden.mkv",
		"trailing space .mkv",
		"noextension",
	}
	if runtime.GOOS != "windows" {
		names = append(names, "quote\"double.mkv", "*.mkv", "[bracket]?.mkv", "pipe|redir>in<.mkv", "concat-lookalike-a|b.mkv",
			"http:colon.mkv", "pipe:0", "file:odd.mkv", "subfile,,start,0,end,0,,:x.mkv",
			"line\nbreak.mkv", "tab\there.mkv", "esc\x1b[31m.mkv", "back\\slash.mkv", "-")
	}
	return names
}
