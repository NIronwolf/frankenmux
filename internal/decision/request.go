// SPDX-License-Identifier: GPL-3.0-or-later

package decision

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/recommend"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/settings"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/store"
)

// Outcome is what the user decided about a pair.
type Outcome string

const (
	// Merge: make one combined file from the selected components.
	Merge Outcome = store.OutcomeMerge
	// KeepBoth: both releases stay.
	KeepBoth Outcome = store.OutcomeKeepBoth
	// RestoreCandidate: the Target release is a candidate to be restored. A label.
	RestoreCandidate Outcome = store.OutcomeRestoreCandidate
	// RemovalCandidate: the Target release is a candidate for removal. A label.
	RemovalCandidate Outcome = store.OutcomeRemovalCandidate
	// Unresolved: the user cannot decide yet. The pair stays in the queue.
	Unresolved Outcome = store.OutcomeUnresolved
	// Skip: leave the pair alone.
	Skip Outcome = store.OutcomeSkip
)

// Outcomes lists every outcome, in the order the usage text names them.
var Outcomes = []Outcome{Merge, KeepBoth, RestoreCandidate, RemovalCandidate, Unresolved, Skip}

// ParseOutcome reads an outcome name, ignoring case and surrounding space.
func ParseOutcome(s string) (Outcome, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	for _, o := range Outcomes {
		if string(o) == s {
			return o, true
		}
	}
	return "", false
}

// NeedsTarget reports whether the outcome is a label about one release.
func (o Outcome) NeedsTarget() bool { return o == RestoreCandidate || o == RemovalCandidate }

// Concluded reports whether the outcome settles the pair. Unresolved does not:
// the pair stays actionable in the queue.
func (o Outcome) Concluded() bool { return o != Unresolved }

// Ref names one component of one source. Index is ffprobe's stream index, or -1
// for chapters.
type Ref struct {
	Side  recommend.Side
	Kind  recommend.Kind
	Index int
}

func (r Ref) String() string {
	if r.Index < 0 {
		return fmt.Sprintf("%s %s", r.Side, r.Kind)
	}
	return fmt.Sprintf("%s %s #%d", r.Side, r.Kind, r.Index)
}

// Override field names.
const (
	FieldLanguage = "language"
	FieldRole     = "role"
)

// Override is a user judgment about one stream: its language or its role. It is
// recorded with the decision and shown as a judgment. It does not change the
// probe facts the decision keeps, and does not change the proposal.
type Override struct {
	Ref
	Field string
	Value string // a normalized language code, or a recommend.Role name
}

// Request is a decision to record.
type Request struct {
	PairID  int64
	Outcome Outcome
	// Target is the release a restore-candidate or removal-candidate label is
	// about; empty for the other outcomes.
	Target recommend.Side
	Note   string
	// Selections are the components chosen for the merged file, in the order
	// given. Only a merge has them.
	Selections []Ref
	Overrides  []Override
	// OriginalLanguage is the film's original language as the user gave it,
	// empty when not known. It is part of the evidence: the proposal depends on it.
	OriginalLanguage string
}

// Flags are the user's inputs, as text, before they are checked against the
// probed components.
type Flags struct {
	Outcome   string // "" means merge when selections are given
	Target    string
	Video     string // "A", "B", "A:0": one video
	Audio     string // "A:1,B:2"
	Subs      string
	Chapters  string // "A" or "B"
	Note      string
	Overrides []string // "A:audio:1:language=eng"
	// OriginalLanguage is passed through to the request unchanged.
	OriginalLanguage string
}

// MaxNote is the longest note a decision keeps, in bytes.
const MaxNote = 8 << 10

// NewRequest checks the flags against the probed components of the two sources
// and returns the request. It returns a plain, user-facing error for the first
// thing wrong; nothing is written or read from disk.
func NewRequest(pairID int64, f Flags, a, b media.Source) (Request, error) {
	srcs := [2]media.Source{a, b}
	hasSel := f.Video != "" || f.Audio != "" || f.Subs != "" || f.Chapters != ""
	var out Outcome
	switch {
	case strings.TrimSpace(f.Outcome) == "" && hasSel:
		out = Merge
	case strings.TrimSpace(f.Outcome) == "":
		return Request{}, fmt.Errorf("say what you decided: one of %s", outcomeNames())
	default:
		o, ok := ParseOutcome(f.Outcome)
		if !ok {
			return Request{}, fmt.Errorf("%q is not an outcome; use one of %s", f.Outcome, outcomeNames())
		}
		out = o
	}
	req := Request{PairID: pairID, Outcome: out, OriginalLanguage: strings.TrimSpace(f.OriginalLanguage)}

	if out != Merge && hasSel {
		return Request{}, fmt.Errorf("--video, --audio, --subs and --chapters select components for a merge; the outcome is %s", out)
	}
	switch {
	case out.NeedsTarget():
		t, ok := parseSide(f.Target)
		if !ok {
			return Request{}, fmt.Errorf("%s is a label about one release: say which with --target A or --target B", out)
		}
		req.Target = t
	case strings.TrimSpace(f.Target) != "":
		return Request{}, fmt.Errorf("--target only goes with restore-candidate and removal-candidate; the outcome is %s", out)
	}

	if out == Merge {
		video, err := resolveList(recommend.KindVideo, f.Video, srcs)
		if err != nil {
			return Request{}, fmt.Errorf("--video: %w", err)
		}
		if len(video) != 1 {
			return Request{}, errors.New("a merge needs exactly one video: --video A or --video B (or A:N for a file with several video streams). Frankenmux does not pick a video for you")
		}
		audio, err := resolveList(recommend.KindAudio, f.Audio, srcs)
		if err != nil {
			return Request{}, fmt.Errorf("--audio: %w", err)
		}
		subs, err := resolveList(recommend.KindSubtitle, f.Subs, srcs)
		if err != nil {
			return Request{}, fmt.Errorf("--subs: %w", err)
		}
		chapters, err := resolveList(recommend.KindChapters, f.Chapters, srcs)
		if err != nil {
			return Request{}, fmt.Errorf("--chapters: %w", err)
		}
		if len(chapters) > 1 {
			return Request{}, errors.New("--chapters takes one side: chapters come from A or from B, not both")
		}
		req.Selections = append(req.Selections, video...)
		req.Selections = append(req.Selections, audio...)
		req.Selections = append(req.Selections, subs...)
		req.Selections = append(req.Selections, chapters...)
	}

	seen := map[string]bool{}
	for _, text := range f.Overrides {
		o, err := parseOverride(text, srcs)
		if err != nil {
			return Request{}, fmt.Errorf("--override %s: %w", quoteForError(text), err)
		}
		key := fmt.Sprintf("%s|%s", o.Ref, o.Field)
		if seen[key] {
			return Request{}, fmt.Errorf("--override %s: %s of %s is overridden twice", quoteForError(text), o.Field, o.Ref)
		}
		seen[key] = true
		req.Overrides = append(req.Overrides, o)
	}

	note := strings.TrimSpace(f.Note)
	switch {
	case !utf8.ValidString(note):
		return Request{}, errors.New("--note is not valid UTF-8")
	case len(note) > MaxNote:
		return Request{}, fmt.Errorf("--note is %d bytes; the limit is %d", len(note), MaxNote)
	}
	req.Note = note
	return req, nil
}

func outcomeNames() string {
	names := make([]string, len(Outcomes))
	for i, o := range Outcomes {
		names[i] = string(o)
	}
	return strings.Join(names, ", ")
}

// quoteForError shows user input in an error without letting control characters
// through.
func quoteForError(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			fmt.Fprintf(&b, `\x%02x`, r)
			continue
		}
		b.WriteRune(r)
	}
	b.WriteByte('"')
	return b.String()
}

func parseSide(s string) (recommend.Side, bool) {
	switch strings.ToUpper(strings.TrimSpace(s)) {
	case "A":
		return recommend.SideA, true
	case "B":
		return recommend.SideB, true
	}
	return "", false
}

func sideIndex(s recommend.Side) int {
	if s == recommend.SideB {
		return 1
	}
	return 0
}

// streamIndexes lists the ffprobe stream indexes of one kind in one source.
func streamIndexes(kind recommend.Kind, s media.Source) []int {
	var out []int
	switch kind {
	case recommend.KindVideo:
		for _, v := range s.Video {
			out = append(out, v.Index)
		}
	case recommend.KindAudio:
		for _, v := range s.Audio {
			out = append(out, v.Index)
		}
	case recommend.KindSubtitle:
		for _, v := range s.Subtitles {
			out = append(out, v.Index)
		}
	case recommend.KindChapters:
		if len(s.Chapters) > 0 {
			out = []int{-1}
		}
	}
	return out
}

func has(list []int, n int) bool {
	for _, x := range list {
		if x == n {
			return true
		}
	}
	return false
}

func listText(list []int) string {
	parts := make([]string, len(list))
	for i, n := range list {
		parts[i] = strconv.Itoa(n)
	}
	return strings.Join(parts, ", ")
}

// resolveRef turns "A", "B" or "A:3" into a component of kind. A bare side is
// allowed when that source has exactly one stream of the kind. The component
// must exist in the probe.
func resolveRef(kind recommend.Kind, text string, srcs [2]media.Source) (Ref, error) {
	text = strings.TrimSpace(text)
	sideText, idxText, hasIdx := strings.Cut(text, ":")
	side, ok := parseSide(sideText)
	if !ok {
		return Ref{}, fmt.Errorf("%s is not a side and stream: use A or B, as in A:1", quoteForError(text))
	}
	have := streamIndexes(kind, srcs[sideIndex(side)])
	if kind == recommend.KindChapters {
		if hasIdx {
			return Ref{}, fmt.Errorf("chapters are chosen by side only (%s), not by number", side)
		}
		if len(have) == 0 {
			return Ref{}, fmt.Errorf("%s has no chapters", side)
		}
		return Ref{side, kind, -1}, nil
	}
	if !hasIdx {
		switch len(have) {
		case 0:
			return Ref{}, fmt.Errorf("%s has no %s stream", side, kind)
		case 1:
			return Ref{side, kind, have[0]}, nil
		}
		return Ref{}, fmt.Errorf("%s has %d %s streams (%s): say which, as %s:%d", side, len(have), kind, listText(have), side, have[0])
	}
	n, err := strconv.Atoi(strings.TrimSpace(idxText))
	if err != nil || n < 0 {
		return Ref{}, fmt.Errorf("%s is not a stream number", quoteForError(idxText))
	}
	if !has(have, n) {
		if len(have) == 0 {
			return Ref{}, fmt.Errorf("%s has no %s stream", side, kind)
		}
		return Ref{}, fmt.Errorf("%s has no %s stream #%d (it has %s)", side, kind, n, listText(have))
	}
	return Ref{side, kind, n}, nil
}

// resolveList reads a comma-separated list of components. Empty text is an
// empty list. The same component twice is an error.
func resolveList(kind recommend.Kind, text string, srcs [2]media.Source) ([]Ref, error) {
	if strings.TrimSpace(text) == "" {
		return nil, nil
	}
	var out []Ref
	seen := map[Ref]bool{}
	for _, part := range strings.Split(text, ",") {
		r, err := resolveRef(kind, part, srcs)
		if err != nil {
			return nil, err
		}
		if seen[r] {
			return nil, fmt.Errorf("%s is listed twice", r)
		}
		seen[r] = true
		out = append(out, r)
	}
	return out, nil
}

var audioRoles = []recommend.Role{recommend.RoleMainAudio, recommend.RoleCommentary, recommend.RoleDub, recommend.RoleAudioDescription}
var subtitleRoles = []recommend.Role{recommend.RoleForcedSubs, recommend.RoleSDH, recommend.RoleFullSubs}

func roleKey(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(strings.NewReplacer("-", " ", "_", " ").Replace(s))), " ")
}

func parseRole(kind recommend.Kind, s string) (recommend.Role, error) {
	roles := audioRoles
	if kind == recommend.KindSubtitle {
		roles = subtitleRoles
	}
	key := roleKey(s)
	for _, r := range roles {
		if roleKey(string(r)) == key {
			return r, nil
		}
	}
	names := make([]string, len(roles))
	for i, r := range roles {
		names[i] = strings.ReplaceAll(strings.ToLower(string(r)), " ", "-")
	}
	return "", fmt.Errorf("%s is not a role for a %s stream; use one of %s", quoteForError(s), kind, strings.Join(names, ", "))
}

// parseOverride reads SIDE:KIND:INDEX:FIELD=VALUE, for example
// A:audio:1:language=eng or B:subtitle:3:role=sdh.
func parseOverride(text string, srcs [2]media.Source) (Override, error) {
	lhs, value, ok := strings.Cut(text, "=")
	parts := strings.Split(lhs, ":")
	if !ok || len(parts) != 4 {
		return Override{}, errors.New("use SIDE:KIND:INDEX:FIELD=VALUE, as in A:audio:1:language=eng or B:subtitle:3:role=sdh")
	}
	var kind recommend.Kind
	switch strings.ToLower(strings.TrimSpace(parts[1])) {
	case "audio":
		kind = recommend.KindAudio
	case "subtitle", "subtitles", "subs", "sub":
		kind = recommend.KindSubtitle
	default:
		return Override{}, fmt.Errorf("%s is not a kind that has a language or role: use audio or subtitle", quoteForError(parts[1]))
	}
	ref, err := resolveRef(kind, parts[0]+":"+parts[2], srcs)
	if err != nil {
		return Override{}, err
	}
	o := Override{Ref: ref}
	switch field := strings.ToLower(strings.TrimSpace(parts[3])); field {
	case FieldLanguage:
		code, err := settings.NormalizeLanguage(value)
		if err != nil {
			return Override{}, err
		}
		o.Field, o.Value = FieldLanguage, code
	case FieldRole:
		role, err := parseRole(kind, value)
		if err != nil {
			return Override{}, err
		}
		o.Field, o.Value = FieldRole, string(role)
	default:
		return Override{}, fmt.Errorf("%s is not a field: use language or role", quoteForError(parts[3]))
	}
	return o, nil
}
