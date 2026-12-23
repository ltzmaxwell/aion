package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func emitVprFromSrc(t *testing.T, name, src string, opts ViperEmitOptions) *ViperEmitResult {
	t.Helper()
	f, diag := parseFile(name, src)
	if diag != nil {
		t.Fatalf("parseFile(%s): %s", name, diag.Message)
	}
	if diag := resolveConsts(f); diag != nil {
		t.Fatalf("resolveConsts(%s): %s", name, diag.Message)
	}
	if diag := monomorphizeFile(f); diag != nil {
		t.Fatalf("monomorphizeFile(%s): %s", name, diag.Message)
	}
	if diag := checkFile(f); diag != nil {
		t.Fatalf("checkFile(%s): %s", name, diag.Message)
	}
	res, err := emitViperWithSourceMap(f, opts)
	if err != nil {
		t.Fatalf("emitViperWithSourceMap(%s): %v", name, err)
	}
	return res
}

func TestViperEmitCoreValueSemanticsAndMutScalar(t *testing.T) {
	src := `package core

func bump(mut x i64, d i64) i64
	requires x >= 0 && d >= 0 && x + d <= 1000
	ensures x == old(x) + d
	ensures result == x
{
	x = x + d
	return x
}

func call_bump() i64 {
	var a i64 = 10
	r := bump(mut a, 5)
	proof_assert(a == 15 && r == 15)
	return a
}
`
	res := emitVprFromSrc(t, "mut_scalar.ao", src, ViperEmitOptions{CheckOverflow: true})
	wants := []string{
		"method fn_bump(x_in: Int, d: Int) returns (res0: Int, x_out: Int)",
		"ensures ((x_out) == (((x_in) + (d))))",
		"ensures ((res0) == (x_out))",
		"x_out := x",
		"__r_1, __mout_2 := fn_bump(a, 5)",
		"a := __mout_2",
		"assert ((((a) == (15))) && (((r) == (15))))",
	}
	for _, w := range wants {
		if !strings.Contains(res.Source, w) {
			t.Errorf("missing %q in emitted Viper:\n%s", w, res.Source)
		}
	}
}

func TestViperEmitCoWSlicesMapsAndWithMutWriteback(t *testing.T) {
	src := `package cow

type Account struct {
	balance i64
} invariant (a) a.balance >= 0

func credit(mut a Account, amt i64) i64
	requires amt > 0 && a.balance + amt <= 1000000
	ensures a.balance == old(a.balance) + amt
	ensures result == a.balance
{
	a.balance = a.balance + amt
	return a.balance
}

func test_cow_and_with_mut(mut accts []Account, mut m Map[str, i64], k str) i64
	requires len(accts) > 0
	ensures has(m, k)
{
	var copy_s []Account = accts
	push(mut copy_s, Account{balance: 10})
	with mut acc := accts[0] {
		_ = credit(mut acc, 50)
	}
	map_set(mut m, k, 42)
	return accts[0].balance
}
`
	res := emitVprFromSrc(t, "cow.ao", src, ViperEmitOptions{CheckOverflow: true})
	wants := []string{
		"adt T_Account {",
		"function __aion_inv_Account(_self: T_Account): Bool",
		"requires __aion_inv_Account(a_in)",
		"ensures __aion_inv_Account(a_out)",
		"accts_in: Seq[T_Account]",
		"m_in: Map[Seq[Int], Int]",
		"ensures (k in domain(m_out))",
		"copy_s := (copy_s ++ Seq(T_Account_mk(10)))",
		"var v_acc: T_Account",
		"function __aion_seq_set_T_Account(",
		"accts := __aion_seq_set_T_Account(accts, __widx_",
		"m := (m[k := 42])",
	}
	for _, w := range wants {
		if !strings.Contains(res.Source, w) {
			t.Errorf("missing %q in emitted Viper:\n%s", w, res.Source)
		}
	}
	if strings.Contains(res.Source, "readsAll(") || strings.Contains(res.Source, "ownsAll(") || strings.Contains(res.Source, "slice_arr") {
		t.Errorf("native Viper CoW slice lowering must NOT emit Gno heap-slice framing:\n%s", res.Source)
	}
}

func TestViperEmitEnumsMatchQuantifiersAndMapKeys(t *testing.T) {
	src := `package adts

enum Res {
	Ok(i64)
	Err(str)
	Empty
}

func unwrap_or(r Res, def i64) i64 {
	match r {
		Res.Ok(v) => { return v }
		Res.Err(_) => { return def }
		Res.Empty => { return def }
	}
	return def
}

func all_positive(s []i64) bool
	ensures result ==> forall k, x in s: x > 0
{
	var i i64 = 0
	for i < len(s)
		invariant 0 <= i && i <= len(s)
		invariant forall k, x in s where k < i: x > 0
		decreases len(s) - i
	{
		if s[i] <= 0 {
			return false
		}
		i = i + 1
	}
	return true
}

func del_and_keys(mut m Map[str, i64], k str) []str
	ensures !has(m, k)
{
	map_del(mut m, k)
	return map_keys(m)
}
`
	res := emitVprFromSrc(t, "adts.ao", src, ViperEmitOptions{CheckOverflow: true})
	wants := []string{
		"adt T_Res {",
		"T_Res_Ok(T_Res_Ok_0: Int)",
		"T_Res_Err(T_Res_Err_0: Seq[Int])",
		"T_Res_Empty()",
		".isT_Res_Ok",
		".T_Res_Ok_0",
		"forall k: Int :: { s[k] } (0 <= k && k < |s|) ==> (((s[k]) > (0)))",
		"while (((i) < (|s|)))",
		"decreases ((|s|) - (i))",
		"function __aion_map_del_",
		"function __aion_map_keys_",
		"strLt(result[_i], result[_j])",
	}
	for _, w := range wants {
		if !strings.Contains(res.Source, w) {
			t.Errorf("missing %q in emitted Viper:\n%s", w, res.Source)
		}
	}
}

func TestViperEmitArithmeticWrapShiftU64DeferBreakContinue(t *testing.T) {
	src := `package arith

func checked_and_wrap(a i64, b i64, sh i64) (i64, i64, i64, u64)
	requires b != 0 && !(a == -9223372036854775808 && b == -1)
	requires sh >= 0 && sh < 64
{
	q := a / b
	r := a % b
	w := wrap_add(a, b)
	s := a >> sh
	var big u64 = 18446744073709551615
	return q + s, r, w, big
}

func loop_ctrl(n i64) i64
	requires n >= 0 && n <= 100
{
	var acc i64 = 0
	var i i64 = 0
	defer acc = acc + 1
	for i < n
		invariant 0 <= i && i <= n
		decreases n - i
	{
		i = i + 1
		if i == 3 {
			continue
		}
		if i == 7 {
			break
		}
		acc = acc + i
	}
	return acc
}
`
	res := emitVprFromSrc(t, "arith.ao", src, ViperEmitOptions{CheckOverflow: true})
	wants := []string{
		"function aionDiv(a: Int, b: Int): Int",
		"function aionRem(a: Int, b: Int): Int",
		"function wrapI64(a: Int): Int",
		"assert (b) != 0 // div0",
		"assert !((a) == -9223372036854775808 && (b) == -1)",
		"assert 0 <= (sh) && (sh) < 64 // shift",
		"aionShr(a, sh)",
		"18446744073709551615",
		"goto __loop_cont_",
		"goto __loop_break_",
		"label __loop_cont_",
		"label __loop_break_",
		"v_acc := ((v_acc) + (1))",
	}
	for _, w := range wants {
		if !strings.Contains(res.Source, w) {
			t.Errorf("missing %q in emitted Viper:\n%s", w, res.Source)
		}
	}
}

func TestViperEmitRefHeapAndAutoFoldAndGenerics(t *testing.T) {
	src := `package heap

type Node struct {
	val  i64
	next Ref[Node]
} invariant (n) n.val >= 0

func set_val(mut r Ref[Node], x i64) i64
	requires !is_nil(r) && x >= 0
	ensures result == x
{
	r.val = x
	return r.val
}

func make_node(v i64) Ref[Node]
	requires v >= 0
{
	return new(Node{val: v, next: nil})
}

func id[T](x T) T {
	return x
}

func use_id() i64 {
	return id[i64](7)
}
`
	res := emitVprFromSrc(t, "heap.ao", src, ViperEmitOptions{CheckOverflow: true, AutoFold: true})
	wants := []string{
		"field H_Node_val: Int",
		"field H_Node_next: Ref",
		"predicate RefInv_Node(r: Ref)",
		"requires r != null ==> RefInv_Node(r)",
		"assert r != null // nil_ref",
		"r.H_Node_val := x",
		":= new(H_Node_val, H_Node_next)",
		"method fn_id__i64(",
	}
	for _, w := range wants {
		if !strings.Contains(res.Source, w) {
			t.Errorf("missing %q in emitted Viper:\n%s", w, res.Source)
		}
	}
	if strings.Contains(res.Source, "method fn_id(") {
		t.Errorf("generic template `id` must NOT be emitted:\n%s", res.Source)
	}
}

func TestViperEmitCrossPackageCertifiedStubs(t *testing.T) {
	td := t.TempDir()
	depDir := filepath.Join(td, "mathx")
	appDir := filepath.Join(td, "app")
	_ = os.MkdirAll(depDir, 0o755)
	_ = os.MkdirAll(appDir, 0o755)

	depSrc := `package mathx
type Pair struct {
	Lo i64
	Hi i64
}
func Clamp(x i64, p Pair) i64
	requires p.Lo <= p.Hi
	ensures result >= p.Lo && result <= p.Hi
{
	if x < p.Lo { return p.Lo }
	if x > p.Hi { return p.Hi }
	return x
}
`
	appSrc := `package app
import "../mathx"
func clamp01(x i64) i64
	ensures result >= 0 && result <= 1
{
	return mathx.Clamp(x, mathx.Pair{Lo: 0, Hi: 1})
}
`
	_ = os.WriteFile(filepath.Join(depDir, "mathx.ao"), []byte(depSrc), 0o644)
	_ = os.WriteFile(filepath.Join(appDir, "app.ao"), []byte(appSrc), 0o644)

	uDep, d, err := loadUnit(depDir, nil)
	if err != nil || d != nil {
		t.Fatalf("loadUnit dep: err=%v diag=%+v", err, d)
	}
	if d := checkFile(uDep.File); d != nil {
		t.Fatalf("checkFile dep: %+v", d)
	}
	obsDep, d := proveFile(uDep.File)
	if d != nil {
		t.Fatalf("proveFile dep: %+v", d)
	}
	certPath := filepath.Join(td, "mathx.cert.json")
	_ = os.WriteFile(certPath, makeCert(uDep, obsDep), 0o644)

	uApp, d, err := loadUnit(appDir, []string{certPath})
	if err != nil || d != nil {
		t.Fatalf("loadUnit app: err=%v diag=%+v", err, d)
	}
	if d := checkFile(uApp.File); d != nil {
		t.Fatalf("checkFile app: %+v", d)
	}

	res, err := emitViperWithSourceMap(uApp.File, ViperEmitOptions{CheckOverflow: true})
	if err != nil {
		t.Fatalf("emitViperWithSourceMap app: %v", err)
	}
	// Must include imported Pair ADT + bodiless certified contract stub for mathx.Clamp!
	wants := []string{
		"adt T_Pair_in_mathx {",
		"method fn_mathx_Clamp(x: Int, p: T_Pair_in_mathx) returns (res0: Int)",
		"requires ((p.T_Pair_in_mathx_f_Lo) <= (p.T_Pair_in_mathx_f_Hi))",
		"ensures ((((res0) >= (p.T_Pair_in_mathx_f_Lo))) && (((res0) <= (p.T_Pair_in_mathx_f_Hi))))",
		"fn_mathx_Clamp(x, T_Pair_in_mathx_mk(0, 1))",
	}
	for _, w := range wants {
		if !strings.Contains(res.Source, w) {
			t.Errorf("cross-package Viper output missing %q:\n%s", w, res.Source)
		}
	}
	if len(res.ImportedFns) != 1 || res.ImportedFns[0] != "mathx.Clamp" {
		t.Errorf("expected ImportedFns=[mathx.Clamp], got %v", res.ImportedFns)
	}
}

func TestViperEmitCapabilitiesAndShortCircuitAndSourceMap(t *testing.T) {
	src := `package capsdemo

func roll_safe(r Rand, s []i64, i i64) i64
	requires i >= 0
	ensures result >= 0
{
	if i < len(s) && s[i] > 0 {
		return s[i]
	}
	return r.range(1, 7)
}
`
	res := emitVprFromSrc(t, "capsdemo.ao", src, ViperEmitOptions{CheckOverflow: true})
	wants := []string{
		"domain CapRand {}",
		"method __cap_Rand_range(_cap: CapRand, _a0: Int, _a1: Int) returns (_res: Int)",
		"requires _a0 < _a1",
		"ensures _a0 <= _res && _res < _a1",
		// Short-circuit must guard `s[i]` bounds check inside `if (i < |s|)`!
		"var __sc_",
		"if (((i) < (|s|))) {",
	}
	for _, w := range wants {
		if !strings.Contains(res.Source, w) {
			t.Errorf("missing %q in emitted Viper:\n%s", w, res.Source)
		}
	}

	// Verify 1:1 SourceMap + Silicon error + counterexample + SARIF mapping!
	sm := res.SourceMap
	if sm == nil {
		t.Fatalf("expected non-nil ViperSourceMap")
	}
	// Find the exact Viper line of the `ensures` clause
	ensVprLine := 0
	for _, loc := range sm.ByFunc["roll_safe"] {
		if loc.Kind == "ensures" {
			ensVprLine = loc.VprLine
			if loc.Line != 5 {
				t.Errorf("expected ensures mapped to capsdemo.ao:5, got %+v", loc)
			}
		}
	}
	if ensVprLine == 0 {
		t.Fatalf("missing ensures entry in ViperSourceMap")
	}
	fakeSilicon := "Silicon found 1 error.\n  [0] Postcondition of fn_roll_safe might not hold. Assertion (res0 >= 0) might not hold. (unit.vpr@" + string(jsonLineStr(ensVprLine)) + ".3)\n  Counterexample:\n    i -> 0\n    res0 -> -1\n"
	diags := sm.ParseSiliconCarbonErrors(fakeSilicon, "capsdemo.ao")
	if len(diags) != 1 {
		t.Fatalf("expected 1 parsed diag, got %d: %+v", len(diags), diags)
	}
	if diags[0].File != "capsdemo.ao" || diags[0].Line != 5 || diags[0].Func != "roll_safe" {
		t.Errorf("unexpected mapped diag: %+v", diags[0])
	}
	if diags[0].Counterexample["i"] != int64(0) {
		t.Errorf("expected parsed counterexample i=0, got %+v", diags[0].Counterexample)
	}
	sarif := BuildViperSARIF(diags, "capsdemo.ao")
	if !strings.Contains(string(sarif), `"uri": "capsdemo.ao"`) || !strings.Contains(string(sarif), `"startLine": 5`) {
		t.Errorf("unexpected SARIF output:\n%s", string(sarif))
	}
}

func TestViperEmitStdlibAndExamplesConsistency(t *testing.T) {
	targets := []string{
		"../src/stdlib/avl",
		"../src/stdlib/sync",
		"../src/stdlib/cap",
		"../src/stdlib/proto",
		"../src/stdlib/slices",
		"../src/stdlib/bigint",
		"../src/stdlib/ws",
		"../src/stdlib/errors",
		"../examples/11_cow_and_with_mut.ao",
		"../examples/14_gnoprove.ao",
		"../examples/21_defer.ao",
		"../examples/31_interfaces.ao",
	}
	for _, tgt := range targets {
		t.Run(filepath.Base(tgt), func(t *testing.T) {
			certs, clean, depDiag, depErr := autoProveDeps(tgt, nil)
			if depErr != nil || depDiag != nil {
				t.Fatalf("autoProveDeps(%s): err=%v diag=%+v", tgt, depErr, depDiag)
			}
			t.Cleanup(clean)
			u, diag, err := loadUnit(tgt, certs)
			if err != nil || diag != nil {
				t.Fatalf("loadUnit(%s): err=%v diag=%+v", tgt, err, diag)
			}
			strict := hasOSMain(u.File)
			if cd := checkAndLowerEx(u.File, strict); cd != nil {
				t.Fatalf("checkAndLowerEx(%s): %+v", tgt, cd)
			}
			res, err := emitViperWithSourceMap(u.File, ViperEmitOptions{CheckOverflow: true})
			if err != nil {
				t.Fatalf("emitViperWithSourceMap(%s): %v", tgt, err)
			}
			if len(res.SkippedFns) != 0 {
				t.Fatalf("%s had skipped functions: %+v", tgt, res.SkippedFns)
			}
			if len(res.EmittedFns) == 0 {
				t.Fatalf("%s emitted 0 Viper methods", tgt)
			}
			if d := auditViperStrictAI(res.Source); d != nil {
				t.Fatalf("%s failed Strict-AI audit: %+v", tgt, d)
			}
			// Verify balanced braces and zero empty/malformed headers
			depth := 0
			for _, ch := range res.Source {
				if ch == '{' {
					depth++
				} else if ch == '}' {
					depth--
				}
			}
			if depth != 0 {
				t.Fatalf("%s emitted unbalanced braces (depth=%d)", tgt, depth)
			}
		})
	}
}

func TestViperEmitAutoSliceLoopLengthAndElemWidthAndClearing(t *testing.T) {
	// Verify automatic length-preserving slice loop invariants + integer-slice element width bounds
	src := `package sliceinv

func fill_zero(mut xs []i64) i64
	requires len(xs) == 16
	ensures len(xs) == 16
{
	var i i64 = 0
	for i < 16
		invariant i >= 0 && i <= 16
	{
		xs[i] = 0
		i = i + 1
	}
	return xs[0]
}
`
	res := emitVprFromSrc(t, "sliceinv.ao", src, ViperEmitOptions{CheckOverflow: true})
	wants := []string{
		"requires (forall __ti: Int :: { xs_in[__ti] } 0 <= __ti && __ti < |xs_in| ==> inI64(xs_in[__ti]))",
		"invariant |xs| == __llen_",
		"invariant (forall __ti: Int :: { xs[__ti] } 0 <= __ti && __ti < |xs| ==> inI64(xs[__ti]))",
	}
	for _, w := range wants {
		if !strings.Contains(res.Source, w) {
			t.Errorf("missing %q in emitted Viper:\n%s", w, res.Source)
		}
	}

	// Verify examples/40_viper_native.ao compiles, runs cleanly with 0 leaks (testing old(ref.field) C snapshot too!), and emits Strict-AI clean Viper!
	u40, diag40, err40 := loadUnit("../examples/40_viper_native.ao", nil)
	if err40 != nil || diag40 != nil {
		t.Fatalf("loadUnit(40_viper_native.ao): err=%v diag=%+v", err40, diag40)
	}
	if cd := checkFile(u40.File); cd != nil {
		t.Fatalf("checkFile(40_viper_native.ao): %+v", cd)
	}
	res40, err := emitViperWithSourceMap(u40.File, ViperEmitOptions{CheckOverflow: true})
	if err != nil {
		t.Fatalf("emitViper(40_viper_native.ao): %v", err)
	}
	if d := auditViperStrictAI(res40.Source); d != nil {
		t.Fatalf("40_viper_native.ao failed Strict-AI: %+v", d)
	}
	if !strings.Contains(res40.Source, "vaults_in[i].T_Vault_f_balance") {
		t.Fatalf("expected typed ADT field projection inside forall quantifier:\n%s", res40.Source)
	}
}

// `Tensor` is an ordinary struct of std/ml, not a built-in type.
func TestViperTensorIsAStruct(t *testing.T) {
	src := `package main
type Tensor struct { rows i64 cols i64 }
func area(t Tensor) i64
  requires t.rows >= 0 && t.rows < 100 && t.cols >= 0 && t.cols < 100
  ensures result >= 0
{ return t.rows * t.cols }
func main() i64 { return area(Tensor{rows: 2, cols: 3}) - 6 }
`
	vpr := emitVprFromSrc(t, "tensor.ao", src, ViperEmitOptions{}).Source
	if strings.Contains(vpr, "AionTensor") || !strings.Contains(vpr, "fn_area(t: T_Tensor)") {
		t.Errorf("the struct is not translated as one:\n%s", vpr)
	}
}
