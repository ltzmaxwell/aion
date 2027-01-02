package ir

import (
	"aionc/internal/ast"
	"aionc/internal/cert"
	"testing"
)

func TestFileMarkProvedIsolation(t *testing.T) {
	f := NewFile("test.ao", "main")
	obs := []cert.Obligation{{Fn: "f", Status: "proven"}}
	f.MarkProved(obs)
	obs[0].Status = "mutated"

	got := f.ProvedObligations()
	if len(got) != 1 || got[0].Status != "proven" {
		t.Fatalf("expected defensive clone on MarkProved, got %+v", got)
	}
	got[0].Status = "tampered"
	if again := f.ProvedObligations(); again[0].Status != "proven" {
		t.Fatalf("expected defensive clone on ProvedObligations, got %+v", again)
	}
}

func TestEvalConstAndCapLookup(t *testing.T) {
	cv, ok, errMsg := EvalConstExpr(&ast.BinaryExpr{
		Op:    "+",
		Left:  &ast.IntLitExpr{Val: 20},
		Right: &ast.IntLitExpr{Val: 22},
	}, map[string]ConstVal{}, 0, true)
	if !ok || errMsg != "" || cv.Kind != CKInt || cv.IVal != 42 {
		t.Fatalf("EvalConstExpr(20+22) = (%+v, %v, %q)", cv, ok, errMsg)
	}
	spec, found := CapMethodLookup("OS", "io", Span{})
	if !found || spec.Ret.Name != "IO" {
		t.Fatalf("CapMethodLookup(OS, io) = (%+v, %v)", spec, found)
	}
	if BuiltinEffect("push") != BuiltinMutates || BuiltinEffect("len") != BuiltinPure {
		t.Fatalf("unexpected BuiltinEffect classifications")
	}
	// Pin exact BuiltinEffect boundaries (CP29 regression guard; cap moved to BuiltinPure in S3):
	for _, pure := range []string{"args_len", "args_get", "len", "cap", "append", "assert", "old", "declassify", "simd_load_u8x16", "make_slice_i64"} {
		if got := BuiltinEffect(pure); got != BuiltinPure {
			t.Fatalf("BuiltinEffect(%q) = %v, want BuiltinPure", pure, got)
		}
	}
	for _, mut := range []string{"push", "map_set", "map_del", "idmap_put", "simd_store_u8x16"} {
		if got := BuiltinEffect(mut); got != BuiltinMutates {
			t.Fatalf("BuiltinEffect(%q) = %v, want BuiltinMutates", mut, got)
		}
	}
	for _, opaque := range []string{WeakGet, WeakNew, "view", "ite", "unchanged", "has", "owns", "reads", "ownsAll", "readsAll", "time_ms", "print_str"} {
		if got := BuiltinEffect(opaque); got != BuiltinOpaque {
			t.Fatalf("BuiltinEffect(%q) = %v, want BuiltinOpaque", opaque, got)
		}
	}
	// Pin IsFloatTy / IsNumTy on untyped float literals ("flit"):
	if !IsFloatTy("flit") || !IsNumTy("flit") || !IsFloatTy("f32") || !IsFloatTy("f64") || IsFloatTy("i64") {
		t.Fatalf("IsFloatTy/IsNumTy mismatch on flit/f32/f64/i64")
	}
	if !IsSimdBuiltin("simd_load_u8x16") || !IsSimdStoreBuiltin("simd_store_u8x16") {
		t.Fatalf("expected SIMD builtins registered")
	}
	if _, ok := BuiltinSigs["simd_load_u8x16"]; !ok {
		t.Fatalf("expected SIMD builtins merged into BuiltinSigs by init()")
	}
}

func TestTypeEnvAndEnumHasZero(t *testing.T) {
	zeroEnum := &ast.EnumDecl{Name: "Color", Variants: []ast.EnumVariant{{Name: "Red", HasType: false}}}
	nonZeroEnum := &ast.EnumDecl{Name: "Res", Variants: []ast.EnumVariant{{Name: "Ok", HasType: true}}}
	if !EnumHasZero(zeroEnum) || EnumHasZero(nonZeroEnum) {
		t.Fatalf("EnumHasZero mismatch")
	}
	env := &TypeEnv{
		Enums: map[string]*ast.EnumDecl{"Color": zeroEnum, "Res": nonZeroEnum},
	}
	if !env.ValTyHasZero("enum:Color") || env.ValTyHasZero("enum:Res") {
		t.Fatalf("TypeEnv.ValTyHasZero mismatch")
	}
	if got := env.ValTy(ast.TypeRef{Name: "Color"}); got != "enum:Color" {
		t.Fatalf("TypeEnv.ValTy(Color) = %q, want enum:Color", got)
	}
}
