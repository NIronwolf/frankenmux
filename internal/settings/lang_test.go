// SPDX-License-Identifier: GPL-3.0-or-later

package settings

import (
	"strings"
	"testing"
)

func TestNormalizeLanguage(t *testing.T) {
	for in, want := range map[string]string{
		"en": "eng", "eng": "eng", "English": "eng", " ENGLISH ": "eng",
		"fr": "fre", "fra": "fre", "fre": "fre", "French": "fre",
		"de": "ger", "deu": "ger", "German": "ger",
		"zh": "chi", "zho": "chi", "Chinese": "chi",
		"ja": "jpn", "jpn": "jpn", "Japanese": "jpn",
		"nl": "dut", "Flemish": "dut", "Farsi": "per", "Castilian": "spa",
		"nob": "nob", "nb": "nob", "no": "nor",
	} {
		got, err := NormalizeLanguage(in)
		if err != nil || got != want {
			t.Errorf("NormalizeLanguage(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}

func TestNormalizeLanguageRejects(t *testing.T) {
	for _, in := range []string{"", "  ", "klingon", "yue", "Cantonese", "mandarin", "en-US", "e", "englsh", "und", "UND", "mul", "mis", "zxx", "original", "any"} {
		got, err := NormalizeLanguage(in)
		if err == nil {
			t.Errorf("NormalizeLanguage(%q) = %q, want an error", in, got)
		}
	}
	_, err := NormalizeLanguage("und")
	if err == nil || !strings.Contains(err.Error(), "held for review") {
		t.Errorf("und error should explain review: %v", err)
	}
}

func TestLanguageTableIsConsistent(t *testing.T) {
	seenB := map[string]bool{}
	for _, l := range languages {
		if len(l.b) != 3 || strings.ToLower(l.b) != l.b {
			t.Errorf("%s: bad 639-2/B code %q", l.name, l.b)
		}
		if l.a2 != "" && len(l.a2) != 2 {
			t.Errorf("%s: bad 639-1 code %q", l.name, l.a2)
		}
		if l.t != "" && (len(l.t) != 3 || l.t == l.b) {
			t.Errorf("%s: bad 639-2/T code %q", l.name, l.t)
		}
		if seenB[l.b] {
			t.Errorf("duplicate code %s", l.b)
		}
		seenB[l.b] = true
		if _, bad := notRuleLanguages[l.b]; bad {
			t.Errorf("%s: %s is not a rule language", l.name, l.b)
		}
		// Everything the table lists must normalize to itself.
		for _, in := range []string{l.name, l.a2, l.b, l.t} {
			if in == "" {
				continue
			}
			if got, err := NormalizeLanguage(in); err != nil || got != l.b {
				t.Errorf("%q -> %q, %v; want %q", in, got, err, l.b)
			}
		}
	}
}

func TestNormalizeLanguageList(t *testing.T) {
	got, err := normalizeLanguageList([]string{"Original", "en", "English", "eng"}, 1)
	if err != nil || len(got) != 2 || got[0] != "eng" || got[1] != "original" {
		t.Errorf("got %v, %v", got, err)
	}
	if _, err := normalizeLanguageList(nil, 1); err == nil {
		t.Error("empty list accepted where one entry is required")
	}
	if got, err := normalizeLanguageList(nil, 0); err != nil || got == nil || len(got) != 0 {
		t.Errorf("empty list: %#v, %v", got, err)
	}
	if _, err := normalizeLanguageList([]string{"any", "eng"}, 0); err == nil {
		t.Error("any combined with a language was accepted")
	}
	if got, err := normalizeLanguageList([]string{"ANY", "any"}, 0); err != nil || len(got) != 1 || got[0] != "any" {
		t.Errorf("duplicate any: %v, %v", got, err)
	}
}

func TestLanguageCode(t *testing.T) {
	for tag, want := range map[string]string{"eng": "eng", "ENG": "eng", "fra": "fre", "ger": "ger", "en": "eng", "yue": "yue"} {
		if got, ok := LanguageCode(tag); !ok || got != want {
			t.Errorf("LanguageCode(%q) = %q, %v; want %q", tag, got, ok, want)
		}
	}
	for _, tag := range []string{"", " ", "und", "UND", "mul", "mis", "zxx", "e", "english-us", "e1g", "engl"} {
		if got, ok := LanguageCode(tag); ok {
			t.Errorf("LanguageCode(%q) = %q, want unusable", tag, got)
		}
	}
}

func TestMatchLanguage(t *testing.T) {
	rule := []string{"eng", TokenOriginal}
	tests := []struct {
		name            string
		rule            []string
		track, original string
		want            Verdict
	}{
		{"listed language", rule, "eng", "", Match},
		{"two-letter track tag", rule, "en", "", Match},
		{"T code on the track", []string{"fre"}, "fra", "", Match},
		{"original language matches", rule, "jpn", "jpn", Match},
		{"original given as another form", rule, "jpn", "ja", Match},
		{"other language, original known", rule, "fre", "jpn", NoMatch},
		{"other language, original unknown: held", rule, "fre", "", Hold},
		{"other language, original und: held", rule, "fre", "und", Hold},
		{"listed language still matches with original unknown", rule, "eng", "und", Match},
		{"und track never matches", rule, "und", "jpn", Hold},
		{"missing track language", rule, "", "jpn", Hold},
		{"und is not matched even by any", []string{TokenAny}, "und", "eng", Hold},
		{"missing is not matched even by any", []string{TokenAny}, "", "eng", Hold},
		{"any matches a stated language", []string{TokenAny}, "fre", "", Match},
		{"any matches a language outside the table", []string{TokenAny}, "yue", "", Match},
		{"empty rule, known language", nil, "eng", "eng", NoMatch},
		{"empty rule, und track still held", nil, "und", "eng", Hold},
		{"unlisted language outside the table", []string{"eng"}, "yue", "eng", NoMatch},
	}
	for _, tc := range tests {
		if got := MatchLanguage(tc.rule, tc.track, tc.original); got != tc.want {
			t.Errorf("%s: MatchLanguage(%v, %q, %q) = %v, want %v", tc.name, tc.rule, tc.track, tc.original, got, tc.want)
		}
	}
}

func TestLanguageName(t *testing.T) {
	for in, want := range map[string]string{"eng": "English", "en": "English", "fra": "French", "ger": "German"} {
		if got, ok := LanguageName(in); !ok || got != want {
			t.Errorf("LanguageName(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
	for _, in := range []string{"und", "mul", "xyz", ""} {
		if got, ok := LanguageName(in); ok {
			t.Errorf("LanguageName(%q) = %q, true; want not ok", in, got)
		}
	}
}

func TestLanguageShort(t *testing.T) {
	for tag, want := range map[string]string{"eng": "en", "ger": "de", "deu": "de", "hu": "hu", "yue": "yue", "und": "", "": ""} {
		if got, ok := LanguageShort(tag); got != want || ok != (want != "") {
			t.Errorf("%q: %q, %v", tag, got, ok)
		}
	}
}
