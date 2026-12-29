package main

import (
	"fmt"
	"strings"
)

// M82: Proof-Verified Safe SIMD Runtime & Builtin Metadata.
// Exposes zero-RC value types (u8x16, u8x32, f32x4, i32x4) lowered to ARM64 NEON,
// x86_64 SSE2, or portable C11 fallback. Every load/store has both an overflow-safe
// bounds-checked entry point (default) and an `_unchecked` entry point emitted ONLY
// when Aion's prover (`proof_opt` / `--viper-opt`) proves `0 <= pos && pos + W <= len(buf)`.

func isSimdType(name string) bool {
	switch name {
	case "u8x16", "u8x32", "f32x4", "i32x4":
		return true
	}
	return false
}

// simdLoadStoreWidth returns the element width W accessed at [pos .. pos+W-1]
// for any SIMD memory load/store builtin.
func simdLoadStoreWidth(callee string) (int64, bool) {
	switch callee {
	case "simd_load_u8x16", "simd_load_str_u8x16", "simd_store_u8x16":
		return 16, true
	case "simd_load_u8x32", "simd_load_str_u8x32", "simd_store_u8x32":
		return 32, true
	case "simd_load_f32x4", "simd_store_f32x4", "simd_load_i32x4", "simd_store_i32x4":
		return 4, true
	}
	return 0, false
}

func isSimdStoreBuiltin(callee string) bool {
	switch callee {
	case "simd_store_u8x16", "simd_store_u8x32", "simd_store_f32x4", "simd_store_i32x4":
		return true
	}
	return false
}

// simdBuiltinSigs is the single authoritative signature table for all M82 SIMD builtins.
var simdBuiltinSigs = map[string]builtinSig{
	// Bounds-checked (and proof-elidable) slice/string loads & stores
	"simd_load_u8x16":     {"bytes i64", "u8x16"},
	"simd_load_str_u8x16": {"str i64", "u8x16"},
	"simd_store_u8x16":    {"bytes i64 u8x16", "i64"},
	"simd_load_u8x32":     {"bytes i64", "u8x32"},
	"simd_load_str_u8x32": {"str i64", "u8x32"},
	"simd_store_u8x32":    {"bytes i64 u8x32", "i64"},
	"simd_load_f32x4":     {"Slice:f32 i64", "f32x4"},
	"simd_store_f32x4":    {"Slice:f32 i64 f32x4", "i64"},
	"simd_load_i32x4":     {"Slice:i32 i64", "i32x4"},
	"simd_store_i32x4":    {"Slice:i32 i64 i32x4", "i64"},

	// Pure register ops: u8x16
	"simd_splat_u8x16":    {"u8", "u8x16"},
	"simd_eq_u8x16":       {"u8x16 u8x16", "u8x16"},
	"simd_lt_u8x16":       {"u8x16 u8x16", "u8x16"},
	"simd_gt_u8x16":       {"u8x16 u8x16", "u8x16"},
	"simd_and_u8x16":      {"u8x16 u8x16", "u8x16"},
	"simd_or_u8x16":       {"u8x16 u8x16", "u8x16"},
	"simd_xor_u8x16":      {"u8x16 u8x16", "u8x16"},
	"simd_add_u8x16":      {"u8x16 u8x16", "u8x16"},
	"simd_sub_u8x16":      {"u8x16 u8x16", "u8x16"},
	"simd_movemask_u8x16": {"u8x16", "u32"},
	"simd_any_u8x16":      {"u8x16", "bool"},
	"simd_sum_u8x16":      {"u8x16", "i64"},
	"simd_dot_i8x16":      {"u8x16 u8x16", "i32"},

	// Pure register ops: u8x32
	"simd_splat_u8x32":    {"u8", "u8x32"},
	"simd_eq_u8x32":       {"u8x32 u8x32", "u8x32"},
	"simd_lt_u8x32":       {"u8x32 u8x32", "u8x32"},
	"simd_gt_u8x32":       {"u8x32 u8x32", "u8x32"},
	"simd_and_u8x32":      {"u8x32 u8x32", "u8x32"},
	"simd_or_u8x32":       {"u8x32 u8x32", "u8x32"},
	"simd_xor_u8x32":      {"u8x32 u8x32", "u8x32"},
	"simd_movemask_u8x32": {"u8x32", "u32"},
	"simd_any_u8x32":      {"u8x32", "bool"},
	"simd_sum_u8x32":      {"u8x32", "i64"},

	// Pure register ops: f32x4
	"simd_splat_f32x4": {"f32", "f32x4"},
	"simd_add_f32x4":   {"f32x4 f32x4", "f32x4"},
	"simd_sub_f32x4":   {"f32x4 f32x4", "f32x4"},
	"simd_mul_f32x4":   {"f32x4 f32x4", "f32x4"},
	"simd_fma_f32x4":   {"f32x4 f32x4 f32x4", "f32x4"},
	"simd_min_f32x4":   {"f32x4 f32x4", "f32x4"},
	"simd_max_f32x4":   {"f32x4 f32x4", "f32x4"},
	"simd_hsum_f32x4":  {"f32x4", "f32"},

	// Pure register ops: i32x4
	"simd_splat_i32x4": {"i32", "i32x4"},
	"simd_add_i32x4":   {"i32x4 i32x4", "i32x4"},
	"simd_sub_i32x4":   {"i32x4 i32x4", "i32x4"},
	"simd_mul_i32x4":   {"i32x4 i32x4", "i32x4"},
	"simd_hsum_i32x4":  {"i32x4", "i64"},

	// Bitmask helpers
	"simd_ctz_u32":      {"u32", "i64"},
	"simd_popcount_u32": {"u32", "i64"},
}

func isSimdBuiltin(name string) bool {
	_, ok := simdBuiltinSigs[name]
	return ok
}

func init() {
	for k, v := range simdBuiltinSigs {
		builtinSigs[k] = v
	}
}

func (g *cgen) emitSimdCall(ex *CallExpr, argv func(int) (string, string)) (string, string) {
	sig := simdBuiltinSigs[ex.Callee]
	wantArgs := strings.Fields(sig.args)
	if len(ex.Args) != len(wantArgs) {
		g.fail(ex.Span, "%s expects %d arguments, got %d", ex.Callee, len(wantArgs), len(ex.Args))
		return "0LL", "i64"
	}
	if _, isMem := simdLoadStoreWidth(ex.Callee); isMem {
		im := g.meaning.Indexes[ex]
		if im == nil || im.Check == nil {
			g.fail(ex.Span, "internal: missing lowered SIMD check for %s", ex.Callee)
			return "0LL", "i64"
		}
		proven := im.Check.IsProven()
		if g.elisions != nil {
			if proven {
				g.elisions.Stats.SimdElided++
			} else {
				g.elisions.Stats.SimdKept++
			}
		}
		sfx := ""
		if proven {
			sfx = "_unchecked"
		}
		if isSimdStoreBuiltin(ex.Callee) {
			pc, pt := argv(1)
			vc, _ := argv(2)
			if !g.cfg.NoProofOpt {
				if id, isID := ex.Args[0].Expr.(*IdentExpr); isID && g.cowKnownUnique[id.Name] {
					if sv := g.find(id.Name); sv != nil {
						if g.elisions != nil {
							g.elisions.Stats.CowElided++
						}
						return g.afterBuiltin(ex, fmt.Sprintf("aion_%s_nocow%s(%s, %s, %s)", ex.Callee, sfx, sv.ref(), g.val(pc, pt, "i64"), vc), nil), "i64"
					}
				}
			}
			if g.elisions != nil {
				g.elisions.Stats.CowKept++
			}
			var addr string
			var ok bool
			near := g.collectAround(func() { addr, _, ok = g.lvalueAddr(ex.Args[0].Expr) })
			if !ok {
				g.fail(ex.Span, "%s requires an addressable destination slice", ex.Callee)
				return "0LL", "i64"
			}
			return g.afterBuiltin(ex, fmt.Sprintf("aion_%s%s(%s, %s, %s)", ex.Callee, sfx, addr, g.val(pc, pt, "i64"), vc), near), "i64"
		}
		bc, _ := argv(0)
		pc, pt := argv(1)
		return fmt.Sprintf("aion_%s%s(%s, %s)", ex.Callee, sfx, bc, g.val(pc, pt, "i64")), sig.ret
	}
	cargs := make([]string, len(wantArgs))
	for i, w := range wantArgs {
		ac, at := argv(i)
		switch w {
		case "u8", "u32", "i32", "i64", "f32":
			cargs[i] = g.val(ac, at, w)
		default:
			cargs[i] = ac
		}
	}
	return fmt.Sprintf("aion_%s(%s)", ex.Callee, strings.Join(cargs, ", ")), sig.ret
}
