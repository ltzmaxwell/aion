package main

import (
	"testing"

	"aionc/internal/syntax"
)

// TestSyntaxMutatingBuiltinSync guards against drift between syntax.IsMutatingBuiltin
// (used by range loop alias analysis in internal/syntax) and builtinEffect in main.
func TestSyntaxMutatingBuiltinSync(t *testing.T) {
	// Check every builtin registered in knownBuiltinNames plus all SIMD builtins.
	checked := map[string]bool{}
	check := func(name string) {
		if checked[name] {
			return
		}
		checked[name] = true
		want := builtinEffect(name) == builtinMutates
		got := syntax.IsMutatingBuiltin(name)
		if got != want {
			t.Errorf("syntax.IsMutatingBuiltin(%q) = %v, want %v (builtinEffect == builtinMutates)", name, got, want)
		}
	}
	for name := range builtinSigs {
		check(name)
	}
	for name := range simdBuiltinSigs {
		check(name)
	}
	for _, extra := range []string{"push", "map_set", "map_del", "idmap_put", "len", "append", "new"} {
		check(extra)
	}
	if len(checked) < 20 {
		t.Fatalf("expected >= 20 builtins checked, got %d", len(checked))
	}
}
