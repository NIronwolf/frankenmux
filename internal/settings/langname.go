// SPDX-License-Identifier: GPL-3.0-or-later

package settings

// LanguageName returns the English name of a language code from the built-in
// table ("eng" is "English"). code may be any form NormalizeLanguage reads. ok
// is false for a code the table does not list, and for und, mul, mis and zxx.
func LanguageName(code string) (name string, ok bool) {
	c, err := NormalizeLanguage(code)
	if err != nil {
		return "", false
	}
	for _, l := range languages {
		if l.b == c {
			return l.name, true
		}
	}
	return "", false
}
