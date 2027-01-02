package checker

import (
	"aionc/internal/ir"
	"testing"
)

// TestBuiltinEffectClassification verifies that every builtin accepted by IsPureBuiltin
// has an explicit, intentional classification in ir.BuiltinEffect (either BuiltinPure,
// BuiltinMutates, or an explicitly justified entry in intentionalOpaquePure).
func TestBuiltinEffectClassification(t *testing.T) {
	// Pure builtins that are intentionally kept BuiltinOpaque in ir.BuiltinEffect:
	intentionalOpaquePure := map[string]string{
		weakNew:     "allocates/registers weak control-block state on Ref[T]; keep opaque for effect barriers",
		"slice_u8":  "legacy uncallable name (superseded by xs[lo:hi]); no codegen entry",
		"slice_i64": "legacy uncallable name (superseded by xs[lo:hi]); no codegen entry",
		"slice_f32": "legacy uncallable name (superseded by xs[lo:hi]); no codegen entry",
		"slice_str": "legacy uncallable name (superseded by xs[lo:hi]); no codegen entry",
		"ite":       "spec-only ternary predicate; never reaches runnable C code",
		"unchanged": "spec-only frame predicate; never reaches runnable C code",
		"has":       "spec-only Viper resource predicate; never reaches runnable C code",
		"owns":      "spec-only Viper ownership predicate; never reaches runnable C code",
		"reads":     "spec-only Viper read-permission predicate; never reaches runnable C code",
		"ownsAll":   "spec-only Viper quantified ownership predicate; never reaches runnable C code",
		"readsAll":  "spec-only Viper quantified read-permission predicate; never reaches runnable C code",
	}

	// Collect all known builtins from BuiltinSigs + cBuiltins + SIMD + special pure names.
	all := map[string]bool{
		"cap": true, weakNew: true, sliceLit: true, arrayLit: true, zeroBuiltin: true,
		"make_slice_u8": true, "make_slice_i64": true, "make_map:str:i64": true,
	}
	for name := range ir.BuiltinSigs {
		all[name] = true
	}
	for name := range ir.SimdBuiltinSigs() {
		all[name] = true
	}
	for _, extra := range []string{
		"slice_u8", "slice_i64", "slice_f32", "slice_str",
		"assert", "proof_assert", "ite", "unchanged", "has", "owns", "reads", "ownsAll", "readsAll", "unfold", "fold",
	} {
		all[extra] = true
	}

	seenIntentional := map[string]bool{}
	for name := range all {
		if !IsPureBuiltin(name) {
			continue
		}
		eff := ir.BuiltinEffect(name)
		if eff == ir.BuiltinPure || eff == ir.BuiltinMutates {
			if why, ok := intentionalOpaquePure[name]; ok {
				t.Errorf("builtin %q is now %v in ir.BuiltinEffect; remove stale entry from intentionalOpaquePure (%s)", name, eff, why)
			}
			continue
		}
		if intentionalOpaquePure[name] == "" {
			t.Errorf("IsPureBuiltin(%q) is true, but ir.BuiltinEffect(%q) is BuiltinOpaque without an entry in intentionalOpaquePure", name, name)
		} else {
			seenIntentional[name] = true
		}
	}

	for name, why := range intentionalOpaquePure {
		if !seenIntentional[name] {
			t.Errorf("intentionalOpaquePure[%q] (%s) is not a pure builtin in the test set; remove stale entry", name, why)
		}
	}

	// Spot-check the specific builtin fixed in S3.
	if got := ir.BuiltinEffect("cap"); got != ir.BuiltinPure {
		t.Errorf("ir.BuiltinEffect(%q) = %v, want BuiltinPure", "cap", got)
	}
}
