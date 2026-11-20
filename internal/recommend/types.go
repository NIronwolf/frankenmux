// SPDX-License-Identifier: GPL-3.0-or-later

// Package recommend turns two probed sources and the preservation preferences
// into a component inventory and a proposal: every video, audio, subtitle and
// chapter component of both sources, what the preferences say to do with each,
// and what keeping only one source would lose.
//
// It is pure. It takes media.Source values that are already probed (usually
// from the cache), never runs ffprobe, never opens a file or a database, and
// has no UI. Changing the preferences means calling Propose again with the same
// sources.
//
// Four rules shape the output:
//
//   - Every reason says how it is known. A fact is read from the file (a codec,
//     a channel count, a language tag, a container flag). A heuristic is a guess
//     (a title that says "commentary", a codec table that says lossless). A
//     judgment comes only from the user (here: the original-language override).
//   - Nothing is dropped by inference. A track whose language is missing or
//     und, a role that is ambiguous, an original language that is needed and not
//     known, or a "not needed" result that rests on a guessed role: all are held
//     for review.
//   - No video is ever proposed. Bitrate, codec, file size, release group and
//     file-name labels are context. They are listed, never used to prefer.
//   - Nothing is inferred from a file name except the advisory labels, which are
//     marked as guesses and never feed a decision.
package recommend

import (
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/settings"
)

// Input is everything a proposal depends on.
type Input struct {
	A, B media.Source
	// Prefs are the preservation preferences (settings.Preservation).
	Prefs settings.Preservation
	// OriginalLanguage is the film's original language as the user gave it
	// (any form settings.NormalizeLanguage reads). Empty means not known.
	OriginalLanguage string
}

// Side names one of the two sources.
type Side string

const (
	SideA Side = "A"
	SideB Side = "B"
)

// Other returns the other side.
func (s Side) Other() Side {
	if s == SideA {
		return SideB
	}
	return SideA
}

// Kind is the kind of a component.
type Kind string

const (
	KindVideo    Kind = "video"
	KindAudio    Kind = "audio"
	KindSubtitle Kind = "subtitle"
	KindChapters Kind = "chapters"
)

func (k Kind) String() string { return string(k) }

// Role is what a component is for. It is empty for video and chapters.
type Role string

const (
	RoleMainAudio        Role = "main audio"
	RoleCommentary       Role = "commentary"
	RoleDub              Role = "dub"
	RoleAudioDescription Role = "audio description"
	RoleForcedSubs       Role = "forced subs"
	RoleSDH              Role = "SDH"
	RoleFullSubs         Role = "full subs"
	RoleUnknown          Role = "unknown"
)

// Tag says how a reason is known.
type Tag string

const (
	// TagFact is read from the file.
	TagFact Tag = "fact"
	// TagHeuristic is a guess from a title, a codec table or a name.
	TagHeuristic Tag = "heuristic"
	// TagJudgment comes from the user.
	TagJudgment Tag = "judgment"
)

// Reason is one short statement about a component and how it is known.
type Reason struct {
	Tag  Tag    `json:"tag"`
	Text string `json:"text"`
}

// Disposition is what the preferences say to do with a component.
type Disposition string

const (
	// Keep: the preferences want it kept.
	Keep Disposition = "keep"
	// NotNeeded: the preferences do not ask for it. Nothing is deleted; this is
	// a proposal.
	NotNeeded Disposition = "not-needed"
	// Held: the preferences cannot decide it. It waits for the user.
	Held Disposition = "held"
	// Choose: video only. The preferences do not rank videos.
	Choose Disposition = "choose"
)

// Component is one stream (or the chapter list) of one source.
type Component struct {
	Side Side `json:"side"`
	Kind Kind `json:"kind"`
	// Index is ffprobe's stream index, or -1 for chapters.
	Index int  `json:"index"`
	Role  Role `json:"role,omitempty"`
	// RoleBasis says how the role was found: fact (a container flag),
	// heuristic (a title, or the language against the original language), or
	// empty when the role is unknown or does not apply.
	RoleBasis Tag `json:"role_basis,omitempty"`
	// Language is the normalized ISO 639-2/B code, empty when the file's tag
	// is missing, und or otherwise not a language.
	Language string `json:"language,omitempty"`
	// Lossless is true for an audio stream whose codec is on the lossless
	// list. It is read from the codec, never from a title.
	Lossless bool `json:"lossless,omitempty"`
	// Summary is a short plain label, such as "English commentary (AC-3 2.0)".
	Summary     string      `json:"summary"`
	Disposition Disposition `json:"disposition"`
	// Decision says why the component has its disposition, in one sentence.
	Decision string   `json:"decision"`
	Reasons  []Reason `json:"reasons"`

	channels  int
	chKnown   bool
	roleGuess bool // the role came from a title heuristic
}

// Ref names a component.
type Ref struct {
	Side  Side `json:"side"`
	Kind  Kind `json:"kind"`
	Index int  `json:"index"`
}

// Loss is a component of one source that is not in the other.
type Loss struct {
	Component Ref `json:"component"`
	// Held is true when the component is held for review rather than wanted:
	// it may be lost.
	Held bool   `json:"held,omitempty"`
	Text string `json:"text"`
}

// Losses lists what keeping only one source would lose.
type Losses struct {
	// KeepAOnly lists what is lost by keeping only A: B's wanted components
	// that A has no equivalent of.
	KeepAOnly []Loss `json:"keep_a_only"`
	// KeepBOnly lists what is lost by keeping only B.
	KeepBOnly []Loss `json:"keep_b_only"`
}

// AdvisoryRow is one line of context that says nothing about which video is
// better.
type AdvisoryRow struct {
	Topic string `json:"topic"`
	A     string `json:"a"`
	B     string `json:"b"`
	Same  bool   `json:"same"`
	// Tag is fact for values read from the file and heuristic for labels read
	// from a file name.
	Tag  Tag    `json:"tag"`
	Note string `json:"note,omitempty"`
}

// Advisory is the context block.
type Advisory struct {
	Note string        `json:"note"`
	Rows []AdvisoryRow `json:"rows"`
}

// OriginalLanguage records the original language used, if any.
type OriginalLanguage struct {
	Known bool `json:"known"`
	// Code is the normalized code when Known. It comes from the user.
	Code string `json:"code,omitempty"`
}

// Result is a proposal.
type Result struct {
	// PreferencesHash is settings.Preservation.Hash of the preferences used,
	// so a stored proposal can be told stale when the preferences change.
	PreferencesHash  string           `json:"preferences_hash"`
	OriginalLanguage OriginalLanguage `json:"original_language"`
	// Components lists every component of A, then of B: video, audio,
	// subtitles, chapters.
	Components []Component `json:"components"`
	Losses     Losses      `json:"losses"`
	// Notes are suggestions that follow from the preferences, such as adding a
	// lossless track from one source to the other's video. They plan nothing.
	Notes    []string `json:"notes"`
	Advisory Advisory `json:"advisory"`
	// VideoNote states that no video is proposed.
	VideoNote string `json:"video_note"`
}

// Counts returns how many components of each disposition the result has.
func (r Result) Counts() map[Disposition]int {
	m := map[Disposition]int{}
	for _, c := range r.Components {
		m[c.Disposition]++
	}
	return m
}
