// SPDX-License-Identifier: GPL-3.0-or-later

package settings

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
)

// Allowed values of the enum keys of Preservation.
const (
	// AlternateCutsKeepSeparate keeps an alternate cut as its own item.
	AlternateCutsKeepSeparate = "keep-separate"
	// AlternateCutsHold holds every alternate cut for review.
	AlternateCutsHold = "hold-for-review"

	// UnknownTracksHold holds a track whose language cannot be decided for
	// review.
	UnknownTracksHold = "hold-for-review"
	// UnknownTracksKeep keeps such a track in the combined file.
	UnknownTracksKeep = "keep"
)

// Preservation is the canonical preservation group: what to keep when
// alternate releases of a film are combined (brief 04). M4 recommendations and
// decisions consume this struct directly.
//
// The language lists hold normalized ISO 639-2/B codes (see lang.go) and the
// tokens "original" and "any", sorted and without duplicates, and are never
// nil. Use MatchLanguage to apply one to a track; it never matches a track
// whose language is missing or "und", and returns Hold for it. No value here
// discards a track by inference: a track the rules do not decide is held for
// review.
//
// Field order is part of the canonical form (see Canonical). Adding a field
// changes the hash of every user's preferences, which is intended: the
// preferences did change.
type Preservation struct {
	// MainAudioLanguages are the languages of the main audio to keep.
	MainAudioLanguages []string `json:"main_audio_languages"`
	// LosslessAudioLanguages are the languages in which a lossless audio
	// track is kept when a source has one.
	LosslessAudioLanguages []string `json:"lossless_audio_languages"`
	// ProposeLosslessMerge proposes adding a better lossless track from one
	// source to another source's video where that is practical.
	ProposeLosslessMerge bool `json:"propose_lossless_merge"`
	// CommentaryLanguages are the languages of commentary tracks to keep; an
	// empty list keeps none.
	CommentaryLanguages []string `json:"commentary_languages"`
	// SubtitleLanguages are the languages of subtitles to keep; an empty
	// list keeps none.
	SubtitleLanguages []string `json:"subtitle_languages"`
	// SubtitleForced also keeps forced subtitles in those languages.
	SubtitleForced bool `json:"subtitle_forced"`
	// SubtitleSDH also keeps SDH (deaf and hard-of-hearing) subtitles in
	// those languages.
	SubtitleSDH bool `json:"subtitle_sdh"`
	// PreserveChapters keeps chapters from a source that has them. False
	// means chapters are not a reason to keep or prefer anything.
	PreserveChapters bool `json:"preserve_chapters"`
	// AlternateCuts is AlternateCutsKeepSeparate or AlternateCutsHold. Both
	// keep a different cut apart; none collapses it silently.
	AlternateCuts string `json:"alternate_cuts"`
	// UnknownLanguageTracks is UnknownTracksHold or UnknownTracksKeep: what
	// happens to audio or subtitle tracks whose language is missing or und,
	// or that only the "original" token could match while the film's original
	// language is unknown. Neither value discards them.
	UnknownLanguageTracks string `json:"unknown_language_tracks"`
}

// DefaultPreservation returns the initial defaults of the brief 04 table.
func DefaultPreservation() Preservation {
	return Preservation{
		MainAudioLanguages:     []string{"eng", TokenOriginal},
		LosslessAudioLanguages: []string{"eng"},
		ProposeLosslessMerge:   true,
		CommentaryLanguages:    []string{TokenAny},
		SubtitleLanguages:      []string{"eng"},
		SubtitleForced:         true,
		SubtitleSDH:            true,
		PreserveChapters:       false,
		AlternateCuts:          AlternateCutsKeepSeparate,
		UnknownLanguageTracks:  UnknownTracksHold,
	}
}

func (p Preservation) clone() Preservation {
	p.MainAudioLanguages = nonNil(p.MainAudioLanguages)
	p.LosslessAudioLanguages = nonNil(p.LosslessAudioLanguages)
	p.CommentaryLanguages = nonNil(p.CommentaryLanguages)
	p.SubtitleLanguages = nonNil(p.SubtitleLanguages)
	return p
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return slices.Clone(s)
}

// Canonical is the canonical JSON of the group, the input of Hash: the
// struct marshaled with encoding/json, compact, fields in declaration order,
// no HTML escaping, an empty list as [] and never null. Lists are normalized
// and sorted by the validators, so equal preferences give equal bytes.
func (p Preservation) Canonical() []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(p.clone()); err != nil {
		panic("settings: canonical preservation JSON: " + err.Error()) // strings and bools cannot fail
	}
	return bytes.TrimRight(buf.Bytes(), "\n")
}

// Hash is the lower-case hex SHA-256 of Canonical.
func (p Preservation) Hash() string {
	sum := sha256.Sum256(p.Canonical())
	return hex.EncodeToString(sum[:])
}
