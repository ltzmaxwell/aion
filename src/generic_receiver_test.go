package main

import (
	"strings"
	"testing"
)

// A receiver that does not name the type's parameters gets a message about itself, not about its uses.
func TestGenericReceiverMessages(t *testing.T) {
	const pair = "type Pair[A any, B any] struct {\n    x A\n    y B\n}\n"
	for method, want := range map[string]string{
		"func (p Pair[i64, B]) F() i64 { return 1 }":        "must name the type parameters of Pair, and i64 is not a new name",
		"func (p Pair[[]A, B]) F() i64 { return 1 }":        "[]A is not a new name",
		"func (p Pair[A, Pair[A, B]]) F() i64 { return 1 }": "is not a new name",
		"func (p Pair) F() i64 { return 1 }":                "names 0 type parameter(s), but Pair has 2",
		"func (p Ref[Pair[A]]) F() i64 { return 1 }":        "names 1 type parameter(s), but Pair has 2",
		"func (p Pair[A, B]) F[C any](c C) C { return c }":  `cannot have type parameters of its own, and method "Pair.F" has "C"`,
	} {
		f, d := parseFile("t.ao", pair+method+"\nfunc main() i64 { return 0 }\n")
		if d == nil {
			d = monomorphizeFile(f)
		}
		if d == nil || d.ErrorCode != "E200_TYPE_ERROR" || d.Span.Line != 5 || !strings.Contains(d.Message, want) {
			t.Errorf("%s: got %v, want %q", method, d, want)
		}
	}
}
