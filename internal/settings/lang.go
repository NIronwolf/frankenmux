// SPDX-License-Identifier: GPL-3.0-or-later

package settings

import (
	"fmt"
	"slices"
	"strings"
)

// Language rules store ISO 639-2/B codes ("eng", "fre", "ger"), the codes that
// ffprobe and Matroska use for stream tags, plus two tokens:
//
//	original  the film's original language (known per film, not per setting)
//	any       every language that is actually stated
//
// Limits of the embedded table, on purpose:
//
//   - It lists about ninety common languages, not all of ISO 639-2 (about 480
//     codes) and none of ISO 639-3. Cantonese ("yue"), for example, is 639-3 only
//     and is rejected as input. A language that is missing is a validation
//     error, never a guess; the table can be extended in a later release.
//   - Norwegian "nor" and its two written forms Bokmål "nob" and Nynorsk "nno"
//     are separate codes and are not treated as equal.
//   - Input is one of: a 2-letter 639-1 code, a 3-letter 639-2/B or 639-2/T
//     code, or the English name (a few common alternate names are listed). It is
//     compared case-insensitively after trimming spaces. Region subtags such as
//     "en-US" are not accepted.
//   - "und" (undetermined), "mul" (multiple), "mis" (uncoded) and "zxx" (no
//     linguistic content) are real tags but are rejected as rule input, because
//     a language rule must never match them (see MatchLanguage).

// Rule tokens that are not language codes.
const (
	TokenOriginal = "original"
	TokenAny      = "any"
)

type language struct {
	name string // English name
	a2   string // ISO 639-1, "" if none
	b    string // ISO 639-2/B, the canonical stored form
	t    string // ISO 639-2/T, "" if equal to b
}

// languages is sorted by name only for readability; lookups use the indexes.
var languages = []language{
	{"Afrikaans", "af", "afr", ""},
	{"Albanian", "sq", "alb", "sqi"},
	{"Amharic", "am", "amh", ""},
	{"Arabic", "ar", "ara", ""},
	{"Armenian", "hy", "arm", "hye"},
	{"Azerbaijani", "az", "aze", ""},
	{"Basque", "eu", "baq", "eus"},
	{"Belarusian", "be", "bel", ""},
	{"Bengali", "bn", "ben", ""},
	{"Bosnian", "bs", "bos", ""},
	{"Bulgarian", "bg", "bul", ""},
	{"Burmese", "my", "bur", "mya"},
	{"Catalan", "ca", "cat", ""},
	{"Chinese", "zh", "chi", "zho"},
	{"Croatian", "hr", "hrv", ""},
	{"Czech", "cs", "cze", "ces"},
	{"Danish", "da", "dan", ""},
	{"Dutch", "nl", "dut", "nld"},
	{"English", "en", "eng", ""},
	{"Esperanto", "eo", "epo", ""},
	{"Estonian", "et", "est", ""},
	{"Faroese", "fo", "fao", ""},
	{"Filipino", "", "fil", ""},
	{"Finnish", "fi", "fin", ""},
	{"French", "fr", "fre", "fra"},
	{"Galician", "gl", "glg", ""},
	{"Georgian", "ka", "geo", "kat"},
	{"German", "de", "ger", "deu"},
	{"Greek", "el", "gre", "ell"},
	{"Gujarati", "gu", "guj", ""},
	{"Hawaiian", "", "haw", ""},
	{"Hebrew", "he", "heb", ""},
	{"Hindi", "hi", "hin", ""},
	{"Hungarian", "hu", "hun", ""},
	{"Icelandic", "is", "ice", "isl"},
	{"Indonesian", "id", "ind", ""},
	{"Irish", "ga", "gle", ""},
	{"Italian", "it", "ita", ""},
	{"Japanese", "ja", "jpn", ""},
	{"Kannada", "kn", "kan", ""},
	{"Kazakh", "kk", "kaz", ""},
	{"Khmer", "km", "khm", ""},
	{"Korean", "ko", "kor", ""},
	{"Lao", "lo", "lao", ""},
	{"Latin", "la", "lat", ""},
	{"Latvian", "lv", "lav", ""},
	{"Lithuanian", "lt", "lit", ""},
	{"Macedonian", "mk", "mac", "mkd"},
	{"Malay", "ms", "may", "msa"},
	{"Malayalam", "ml", "mal", ""},
	{"Maltese", "mt", "mlt", ""},
	{"Maori", "mi", "mao", "mri"},
	{"Marathi", "mr", "mar", ""},
	{"Mongolian", "mn", "mon", ""},
	{"Nepali", "ne", "nep", ""},
	{"Norwegian", "no", "nor", ""},
	{"Norwegian Bokmål", "nb", "nob", ""},
	{"Norwegian Nynorsk", "nn", "nno", ""},
	{"Persian", "fa", "per", "fas"},
	{"Polish", "pl", "pol", ""},
	{"Portuguese", "pt", "por", ""},
	{"Punjabi", "pa", "pan", ""},
	{"Romanian", "ro", "rum", "ron"},
	{"Russian", "ru", "rus", ""},
	{"Sanskrit", "sa", "san", ""},
	{"Serbian", "sr", "srp", ""},
	{"Sinhala", "si", "sin", ""},
	{"Slovak", "sk", "slo", "slk"},
	{"Slovenian", "sl", "slv", ""},
	{"Spanish", "es", "spa", ""},
	{"Swahili", "sw", "swa", ""},
	{"Swedish", "sv", "swe", ""},
	{"Tagalog", "tl", "tgl", ""},
	{"Tamil", "ta", "tam", ""},
	{"Telugu", "te", "tel", ""},
	{"Thai", "th", "tha", ""},
	{"Tibetan", "bo", "tib", "bod"},
	{"Turkish", "tr", "tur", ""},
	{"Ukrainian", "uk", "ukr", ""},
	{"Urdu", "ur", "urd", ""},
	{"Uzbek", "uz", "uzb", ""},
	{"Vietnamese", "vi", "vie", ""},
	{"Welsh", "cy", "wel", "cym"},
	{"Yiddish", "yi", "yid", ""},
	{"Zulu", "zu", "zul", ""},
}

// languageAliases are extra English names for a code in the table.
var languageAliases = map[string]string{
	"castilian": "spa",
	"farsi":     "per",
	"flemish":   "dut",
}

// notRuleLanguages are valid 639-2 tags that no language rule may name.
var notRuleLanguages = map[string]string{
	"und": "undetermined",
	"mul": "multiple languages",
	"mis": "uncoded",
	"zxx": "no linguistic content",
}

var languageIndex = func() map[string]string {
	m := make(map[string]string, len(languages)*5)
	add := func(k, code string) {
		if k == "" {
			return
		}
		if prev, dup := m[k]; dup && prev != code {
			panic("settings: language table key " + k + " maps to both " + prev + " and " + code)
		}
		m[k] = code
	}
	for _, l := range languages {
		add(strings.ToLower(l.name), l.b)
		add(l.a2, l.b)
		add(l.b, l.b)
		add(l.t, l.b)
	}
	for k, v := range languageAliases {
		add(k, v)
	}
	return m
}()

// NormalizeLanguage turns a 2-letter code, a 3-letter 639-2/B or /T code or an
// English name ("en", "eng", "English", "fra", "French") into the 639-2/B code.
// An unknown language, and each of und/mul/mis/zxx, is an error: nothing is
// guessed.
func NormalizeLanguage(in string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(in))
	if s == "" {
		return "", fmt.Errorf("empty language")
	}
	if what, ok := notRuleLanguages[s]; ok {
		return "", fmt.Errorf("%q (%s) cannot be used in a language rule: tracks with an unknown language are never matched by a rule and are held for review", in, what)
	}
	if code, ok := languageIndex[s]; ok {
		return code, nil
	}
	return "", fmt.Errorf("unknown language %q: use a 2-letter code, a 3-letter ISO 639-2 code or an English name from the built-in table of common languages (or one of the tokens %s, %s)", in, TokenOriginal, TokenAny)
}

// normalizeRuleItem is NormalizeLanguage plus the two tokens.
func normalizeRuleItem(in string) (string, error) {
	switch s := strings.ToLower(strings.TrimSpace(in)); s {
	case TokenOriginal, TokenAny:
		return s, nil
	}
	return NormalizeLanguage(in)
}

// normalizeLanguageList normalizes, de-duplicates and sorts a language rule.
// min is the fewest entries allowed. The token "any" must stand alone, because
// next to other entries it would silently make them meaningless.
func normalizeLanguageList(items []string, min int) ([]string, error) {
	out := make([]string, 0, len(items))
	for _, it := range items {
		c, err := normalizeRuleItem(it)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	slices.Sort(out)
	if len(out) < min {
		return nil, fmt.Errorf("needs at least one language (a code such as eng, or the token %s)", TokenOriginal)
	}
	if len(out) > 1 && slices.Contains(out, TokenAny) {
		return nil, fmt.Errorf("the token %q means every language and cannot be combined with other entries", TokenAny)
	}
	return out, nil
}

// LanguageCode reads a language tag from a stream (not from user input) as an
// ISO 639-2/B code. ok is false when the tag says nothing usable: empty, und,
// mul, mis, zxx, or not a 2 or 3 letter code. A well-formed 3-letter tag that
// is not in the table is returned as it is, lowercased: it is a real language
// that no rule can name, not an unknown one.
func LanguageCode(tag string) (code string, ok bool) {
	s := strings.ToLower(strings.TrimSpace(tag))
	if _, bad := notRuleLanguages[s]; bad || s == "" {
		return "", false
	}
	if c, found := languageIndex[s]; found {
		return c, true
	}
	if len(s) == 3 && isLetters(s) {
		return s, true
	}
	return "", false
}

// LanguageShort is the two letters of a stream's language tag, or three for a language that has
// no two. ok is as with LanguageCode.
func LanguageShort(tag string) (code string, ok bool) {
	c, ok := LanguageCode(tag)
	if i := slices.IndexFunc(languages, func(l language) bool { return l.b == c }); i >= 0 && languages[i].a2 != "" {
		return languages[i].a2, ok
	}
	return c, ok
}

func isLetters(s string) bool {
	for _, r := range s {
		if r < 'a' || r > 'z' {
			return false
		}
	}
	return true
}

// Verdict is the result of matching a track's language against a rule.
type Verdict int

const (
	// NoMatch: the track's language is known and the rule does not name it.
	NoMatch Verdict = iota
	// Match: the rule names the track's language.
	Match
	// Hold: the language cannot be decided and the track must be held for
	// review, never discarded or kept by inference: the track has no usable
	// language tag (missing, und, mul, ...), or the rule says "original" and
	// the film's original language is not known.
	Hold
)

func (v Verdict) String() string {
	switch v {
	case Match:
		return "match"
	case Hold:
		return "hold"
	}
	return "no-match"
}

// MatchLanguage applies a language rule (a normalized list from Preservation)
// to a track. trackLang is the stream's language tag as stored; originalLang is
// the film's original language as a tag, "" when not known. A track whose
// language is missing or und is never matched, by any rule including "any":
// it is Hold. A track is Hold, too, when only "original" could have matched it
// and the original language is unknown.
func MatchLanguage(rule []string, trackLang, originalLang string) Verdict {
	track, ok := LanguageCode(trackLang)
	if !ok {
		return Hold
	}
	orig, origKnown := LanguageCode(originalLang)
	wantsOriginal := false
	for _, r := range rule {
		switch r {
		case TokenAny:
			return Match
		case TokenOriginal:
			wantsOriginal = true
			if origKnown && orig == track {
				return Match
			}
		default:
			if r == track {
				return Match
			}
		}
	}
	if wantsOriginal && !origKnown {
		return Hold
	}
	return NoMatch
}
