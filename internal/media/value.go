// SPDX-License-Identifier: GPL-3.0-or-later

package media

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// Opt is a value that may be unknown. The zero Opt is unknown, so a field that
// was never filled in cannot be mistaken for a real 0 or "". JSON encodes an
// unknown Opt as null.
type Opt[T any] struct {
	v  T
	ok bool
}

// Some returns a known Opt.
func Some[T any](v T) Opt[T] { return Opt[T]{v: v, ok: true} }

// Get returns the value and whether it is known.
func (o Opt[T]) Get() (T, bool) { return o.v, o.ok }

// Known reports whether the value is known.
func (o Opt[T]) Known() bool { return o.ok }

// Or returns the value, or def when it is unknown.
func (o Opt[T]) Or(def T) T {
	if o.ok {
		return o.v
	}
	return def
}

func (o Opt[T]) MarshalJSON() ([]byte, error) {
	if !o.ok {
		return []byte("null"), nil
	}
	return json.Marshal(o.v)
}

func (o *Opt[T]) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		*o = Opt[T]{}
		return nil
	}
	var v T
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	*o = Some(v)
	return nil
}

// Basis says how a fact was obtained.
type Basis string

const (
	// BasisUnknown means no usable evidence was found.
	BasisUnknown Basis = "unknown"
	// BasisDeclared means the file or container states the value (a stream
	// field, a tag, or a disposition flag).
	BasisDeclared Basis = "declared"
	// BasisDerived means the value follows deterministically from declared
	// values by a stated rule, such as a codec table or a pixel-format name.
	BasisDerived Basis = "derived"
	// BasisHeuristic means a guess from free text such as a track title. It
	// can be wrong; Rule names the pattern that matched.
	BasisHeuristic Basis = "heuristic"
	// BasisAssumed means the file does not say and the value is what the
	// player would assume, by the rule named in Rule (color metadata only; see
	// color.go). It may be wrong for the file's real mastering intent.
	BasisAssumed Basis = "assumed"
	// BasisOverride means the user set the value; Rule is "user".
	BasisOverride Basis = "override"
)

// Fact is a value together with how it was learned. The zero Fact is unknown.
// Rule names the rule behind a derived or heuristic value. For a declared
// value it may name the field when that is not the obvious one (for example
// "tag:BPS" for a stream bit rate read from a muxer statistics tag).
// Nothing is ever inferred from file names.
type Fact[T any] struct {
	Value T
	Basis Basis
	Rule  string
}

// Known reports whether the fact has a value.
func (f Fact[T]) Known() bool { return f.Basis != "" && f.Basis != BasisUnknown }

// Get returns the value and whether it is known.
func (f Fact[T]) Get() (T, bool) { return f.Value, f.Known() }

func declared[T any](v T) Fact[T] { return Fact[T]{Value: v, Basis: BasisDeclared} }

func (f Fact[T]) MarshalJSON() ([]byte, error) {
	type out struct {
		Value *T     `json:"value,omitempty"`
		Basis Basis  `json:"basis"`
		Rule  string `json:"rule,omitempty"`
	}
	if !f.Known() {
		return json.Marshal(out{Basis: BasisUnknown})
	}
	return json.Marshal(out{Value: &f.Value, Basis: f.Basis, Rule: f.Rule})
}

func (f *Fact[T]) UnmarshalJSON(b []byte) error {
	var in struct {
		Value *T     `json:"value"`
		Basis Basis  `json:"basis"`
		Rule  string `json:"rule"`
	}
	if err := json.Unmarshal(b, &in); err != nil {
		return err
	}
	if in.Basis == "" || in.Basis == BasisUnknown || in.Value == nil {
		*f = Fact[T]{}
		return nil
	}
	*f = Fact[T]{Value: *in.Value, Basis: in.Basis, Rule: in.Rule}
	return nil
}

// Rational is an exact ratio such as a frame rate (24000/1001) or an aspect
// ratio (16/9). Den is never 0 in a known Rational.
type Rational struct {
	Num, Den int64
}

func (r Rational) String() string { return fmt.Sprintf("%d/%d", r.Num, r.Den) }

// Float returns the ratio as a float64.
func (r Rational) Float() float64 { return float64(r.Num) / float64(r.Den) }

func (r Rational) MarshalText() ([]byte, error) { return []byte(r.String()), nil }

func (r *Rational) UnmarshalText(b []byte) error {
	v, ok := parseRational(string(b), "/")
	if !ok {
		return fmt.Errorf("invalid rational %q", b)
	}
	*r = v
	return nil
}

// parseRational reads "a<sep>b". It rejects a zero denominator and a non-positive
// numerator, which ffprobe uses ("0/0", "0:1") for "not set".
func parseRational(s, sep string) (Rational, bool) {
	a, b, ok := strings.Cut(strings.TrimSpace(s), sep)
	if !ok {
		return Rational{}, false
	}
	n, e1 := strconv.ParseInt(a, 10, 64)
	d, e2 := strconv.ParseInt(b, 10, 64)
	if e1 != nil || e2 != nil || n <= 0 || d <= 0 {
		return Rational{}, false
	}
	return Rational{n, d}, true
}
