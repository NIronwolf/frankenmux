// SPDX-License-Identifier: GPL-3.0-or-later

package media

import (
	"encoding/json"
	"testing"
)

func TestZeroValuesAreUnknown(t *testing.T) {
	var o Opt[int]
	var f Fact[bool]
	if o.Known() || f.Known() {
		t.Fatal("zero Opt and Fact must be unknown")
	}
	if got := o.Or(7); got != 7 {
		t.Fatalf("Or = %d", got)
	}
	// A known zero is not unknown.
	if z := Some(0); !z.Known() {
		t.Fatal("Some(0) must be known")
	}
}

func TestJSONRoundTrip(t *testing.T) {
	type rec struct {
		A Opt[int]       `json:"a"`
		B Opt[string]    `json:"b"`
		C Fact[bool]     `json:"c"`
		D Fact[bool]     `json:"d"`
		E Fact[bool]     `json:"e"`
		R Opt[Rational]  `json:"r"`
		F Fact[Rational] `json:"f"`
	}
	in := rec{
		A: Some(0), // a known zero survives
		C: Fact[bool]{Value: false, Basis: BasisDeclared},
		D: Fact[bool]{Value: true, Basis: BasisHeuristic, Rule: "title-mentions-commentary"},
		R: Some(Rational{24000, 1001}),
		F: Fact[Rational]{Value: Rational{16, 9}, Basis: BasisDerived, Rule: "width*sar/height"},
	}
	b, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"a":0,"b":null,"c":{"value":false,"basis":"declared"},` +
		`"d":{"value":true,"basis":"heuristic","rule":"title-mentions-commentary"},` +
		`"e":{"basis":"unknown"},"r":"24000/1001",` +
		`"f":{"value":"16/9","basis":"derived","rule":"width*sar/height"}}`
	if string(b) != want {
		t.Fatalf("got  %s\nwant %s", b, want)
	}
	var out rec
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	if out != in {
		t.Fatalf("round trip: got %+v want %+v", out, in)
	}
}

func TestParseRational(t *testing.T) {
	for _, c := range []struct {
		in, sep string
		want    Rational
		ok      bool
	}{
		{"24000/1001", "/", Rational{24000, 1001}, true},
		{"16:9", ":", Rational{16, 9}, true},
		{"0/0", "/", Rational{}, false}, // ffprobe's "not set"
		{"0:1", ":", Rational{}, false},
		{"1/0", "/", Rational{}, false},
		{"-1/2", "/", Rational{}, false},
		{"abc", "/", Rational{}, false},
		{"", "/", Rational{}, false},
		{"16/9", ":", Rational{}, false},
	} {
		got, ok := parseRational(c.in, c.sep)
		if ok != c.ok || got != c.want {
			t.Errorf("parseRational(%q, %q) = %v, %v", c.in, c.sep, got, ok)
		}
	}
}
