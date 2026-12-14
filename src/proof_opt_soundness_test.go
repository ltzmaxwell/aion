package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// assertTrapsBothModes compiles and runs `code` BOTH with proof-opt enabled (default)
// and with `--no-proof-opt`, requiring both runs to trap with `wantSubstr` in stderr.
// This kills any mutant in src/proof_opt.go that spuriously elides a needed runtime check.
func assertTrapsBothModes(t *testing.T, code string, wantSubstr string) {
	t.Helper()
	prev := noProofOptFlag
	defer func() { noProofOptFlag = prev }()

	for _, noOpt := range []bool{false, true} {
		noProofOptFlag = noOpt
		_, stderr, rc, _ := runAionCode(t, code)
		if rc == 0 {
			t.Fatalf("noProofOpt=%v: expected runtime trap (%q), but exited 0! stderr=%q", noOpt, wantSubstr, stderr)
		}
		if !strings.Contains(stderr, wantSubstr) {
			t.Fatalf("noProofOpt=%v: expected stderr containing %q, got rc=%d stderr=%q", noOpt, wantSubstr, rc, stderr)
		}
	}
}

// R2: Boundary-input trap tests covering every elision guard in src/proof_opt.go.
func TestProofOptBoundaryTraps(t *testing.T) {
	// --- 1. checkDivModSafe guards ---
	t.Run("div_by_zero_b_ge_0", func(t *testing.T) {
		assertTrapsBothModes(t, `package main
func f(b i64) i64
	requires b >= 0
{
	return 100 / b
}
func main() i64 {
	print_i64(f(0))
	return 0
}
`, "division by zero")
	})

	t.Run("mod_by_zero_b_ge_0", func(t *testing.T) {
		assertTrapsBothModes(t, `package main
func f(b i64) i64
	requires b >= 0
{
	return 100 % b
}
func main() i64 {
	print_i64(f(0))
	return 0
}
`, "division by zero")
	})

	t.Run("div_by_zero_b_le_0", func(t *testing.T) {
		assertTrapsBothModes(t, `package main
func f(b i64) i64
	requires b <= 0
{
	return 100 / b
}
func main() i64 {
	print_i64(f(0))
	return 0
}
`, "division by zero")
	})

	t.Run("u64_div_by_zero", func(t *testing.T) {
		assertTrapsBothModes(t, `package main
func f(b u64) u64 {
	var a u64 = 100
	return a / b
}
func main() i64 {
	var z u64 = 0
	_ = f(z)
	return 0
}
`, "division by zero")
	})

	t.Run("signed_div_min_by_neg1_i64", func(t *testing.T) {
		assertTrapsBothModes(t, `package main
func f(a i64, b i64) i64
	requires b <= -1
{
	return a / b
}
func main() i64 {
	var mn i64 = -9223372036854775808
	print_i64(f(mn, -1))
	return 0
}
`, "integer overflow")
	})

	t.Run("signed_div_min_by_neg1_i8", func(t *testing.T) {
		assertTrapsBothModes(t, `package main
func f(a i8, b i8) i8
	requires b == -1
{
	return a / b
}
func main() i64 {
	_ = f(i8(-128), i8(-1))
	return 0
}
`, "integer overflow")
	})

	// --- 2. checkArithNoOverflow guards ---
	t.Run("add_i8_upper_overflow", func(t *testing.T) {
		assertTrapsBothModes(t, `package main
func f(a i8, b i8) i8
	requires a >= 0 && a <= 127 && b == 1
{
	return a + b
}
func main() i64 {
	_ = f(i8(127), i8(1))
	return 0
}
`, "integer overflow")
	})

	t.Run("add_i8_lower_overflow", func(t *testing.T) {
		assertTrapsBothModes(t, `package main
func f(a i8, b i8) i8
	requires a >= -128 && a <= 0 && b == -1
{
	return a + b
}
func main() i64 {
	_ = f(i8(-128), i8(-1))
	return 0
}
`, "integer overflow")
	})

	t.Run("sub_i8_lower_overflow", func(t *testing.T) {
		assertTrapsBothModes(t, `package main
func f(a i8, b i8) i8
	requires a >= -128 && a <= 0 && b == 1
{
	return a - b
}
func main() i64 {
	_ = f(i8(-128), i8(1))
	return 0
}
`, "integer overflow")
	})

	t.Run("sub_u8_underflow", func(t *testing.T) {
		assertTrapsBothModes(t, `package main
func f(a u8, b u8) u8
	requires b == 1
{
	return a - b
}
func main() i64 {
	_ = f(u8(0), u8(1))
	return 0
}
`, "integer overflow")
	})

	t.Run("mul_i8_upper_overflow", func(t *testing.T) {
		assertTrapsBothModes(t, `package main
func f(a i8, b i8) i8
	requires a >= 0 && a <= 16 && b == 8
{
	return a * b
}
func main() i64 {
	_ = f(i8(16), i8(8))
	return 0
}
`, "integer overflow")
	})

	t.Run("mul_i8_lower_overflow", func(t *testing.T) {
		assertTrapsBothModes(t, `package main
func f(a i8, b i8) i8
	requires a >= -16 && a <= 0 && b == 9
{
	return a * b
}
func main() i64 {
	_ = f(i8(-16), i8(9))
	return 0
}
`, "integer overflow")
	})

	t.Run("add_i64_max_overflow", func(t *testing.T) {
		assertTrapsBothModes(t, `package main
func f(a i64) i64
	requires a >= 0
{
	return a + 1
}
func main() i64 {
	print_i64(f(9223372036854775807))
	return 0
}
`, "integer overflow")
	})

	// --- 3. checkUnaryNegSafe guards ---
	t.Run("unary_neg_i8_min_overflow", func(t *testing.T) {
		assertTrapsBothModes(t, `package main
func f(a i8) i8
	requires a >= -128 && a <= 0
{
	return -a
}
func main() i64 {
	_ = f(i8(-128))
	return 0
}
`, "integer overflow")
	})

	t.Run("unary_neg_i64_min_overflow", func(t *testing.T) {
		assertTrapsBothModes(t, `package main
func f(a i64) i64
	requires a <= 0
{
	return -a
}
func main() i64 {
	var mn i64 = -9223372036854775808
	print_i64(f(mn))
	return 0
}
`, "integer overflow")
	})

	// --- 4. checkBoundsElision guards (lower, off-by-one upper, IndexAssign) ---
	t.Run("bounds_neg_idx_upper_only", func(t *testing.T) {
		assertTrapsBothModes(t, `package main
func f(a []i64, i i64) i64
	requires len(a) == 4 && i < len(a)
{
	return a[i]
}
func main() i64 {
	var a []i64 = make([]i64, 4)
	return f(a, -1)
}
`, "out of bounds")
	})

	t.Run("bounds_off_by_one_upper", func(t *testing.T) {
		assertTrapsBothModes(t, `package main
func f(a []i64, i i64) i64
	requires len(a) == 4 && i >= 0 && i <= len(a)
{
	return a[i]
}
func main() i64 {
	var a []i64 = make([]i64, 4)
	return f(a, 4)
}
`, "out of bounds")
	})

	t.Run("bounds_index_assign_off_by_one", func(t *testing.T) {
		assertTrapsBothModes(t, `package main
func f(mut a []i64, i i64) i64
	requires len(a) == 4 && i >= 0 && i <= len(a)
{
	a[i] = 7
	return 0
}
func main() i64 {
	var a []i64 = make([]i64, 4)
	return f(mut a, 4)
}
`, "out of bounds")
	})

	// --- 5. inferCountingLoopFacts / onlyMonotonicInc / collectUnsafeMutVars guards ---
	t.Run("counting_loop_decrement_traps", func(t *testing.T) {
		assertTrapsBothModes(t, `package main
func f(a []i64) i64
	requires len(a) == 4
{
	var i i64 = 1
	var s i64 = 0
	for i < len(a) {
		i = i - 2
		s = s + a[i]
	}
	return s
}
func main() i64 {
	var a []i64 = make([]i64, 4)
	return f(a)
}
`, "out of bounds")
	})

	t.Run("counting_loop_byref_closure_mut_traps", func(t *testing.T) {
		assertTrapsBothModes(t, `package main
func f(a []i64) i64
	requires len(a) == 4
{
	var i i64 = 0
	dec := func() i64 {
		i = i - 5
		return 0
	}
	var s i64 = 0
	for i < len(a) {
		_ = dec()
		s = s + a[i]
		i = i + 1
	}
	return s
}
func main() i64 {
	var a []i64 = make([]i64, 4)
	return f(a)
}
`, "out of bounds")
	})

	// A negative step, written as a literal or as a constant, is not "counting up".
	for name, step := range map[string]string{"literal": "-5", "const": "STEP"} {
		t.Run("counting_loop_negative_step_"+name+"_traps", func(t *testing.T) {
			assertTrapsBothModes(t, `package main
const STEP i64 = -5
func f(a []i64) i64
	requires len(a) == 4
{
	var i i64 = 0
	var s i64 = 0
	var k i64 = 0
	while i < len(a) && k < 3 {
		s = s + a[i]
		i = i + `+step+`
		k = k + 1
	}
	return s
}
func main() i64 {
	var a []i64 = make([]i64, 4)
	return f(a)
}
`, "out of bounds")
		})
	}

	// x / y with x < 0 can be as low as x itself, not x / max(y).
	t.Run("div_negative_numerator_overflow_traps", func(t *testing.T) {
		assertTrapsBothModes(t, `package main
func f(x i64, y i64) i64
	requires x >= -9223372036854775807 && x <= 0 && y >= 1 && y <= 2
{
	return x / y - 4000000000000000000
}
func main() i64 {
	print_i64(f(-9223372036854775807, 1))
	return 0
}
`, "integer overflow")
	})

	// --- 6. Positive elision controls: genuinely safe ops MUST still be elided ---
	// x % 4 is at most 3, so adding y <= MAX-3 cannot overflow.
	t.Run("mod_range_elides_overflow", func(t *testing.T) {
		prev := noProofOptFlag
		noProofOptFlag = false
		defer func() { noProofOptFlag = prev }()
		out, stderr, rc, el := runAionCode(t, `package main
func f(x i64, y i64) i64
	requires x >= 0 && y <= 9223372036854775804
{
	return x % 4 + y
}
func main() i64 {
	print_i64(f(7, 10))
	return 0
}
`)
		if rc != 0 || out != "13" {
			t.Fatalf("rc=%d out=%q stderr=%s", rc, out, stderr)
		}
		if el == nil || el.Stats.OverflowElided != 1 {
			t.Fatalf("expected the overflow check on x %% 4 + y to be removed, got %+v", el.Stats)
		}
	})

	t.Run("safe_ops_still_elided", func(t *testing.T) {
		prev := noProofOptFlag
		noProofOptFlag = false
		defer func() { noProofOptFlag = prev }()

		code := `package main
func safe_ops(a []i64, x i8, b i64) i64
	requires len(a) == 4 && x >= -100 && x <= 100 && b >= 1
{
	var neg i8 = -x
	var q i64 = 100 / b
	var i i64 = 0
	var s i64 = 0
	for i < len(a)
		invariant i >= 0 && i <= len(a)
	{
		s = s + a[i]
		i = i + 1
	}
	return i64(neg) + q + s
}
func main() i64 {
	var a []i64 = make([]i64, 4)
	print_i64(safe_ops(a, i8(10), 2))
	return 0
}
`
		out, stderr, rc, el := runAionCode(t, code)
		if rc != 0 {
			t.Fatalf("safe_ops failed rc=%d stderr=%s", rc, stderr)
		}
		if out != "40" {
			t.Fatalf("expected 40, got %q", out)
		}
		if el == nil || el.Stats.BoundsElided < 1 || el.Stats.DivModElided < 1 || el.Stats.OverflowElided < 1 || el.Stats.InvariantsElided < 1 {
			t.Fatalf("expected all 4 elision categories active on proven safe ops, got %+v", el.Stats)
		}
	})
}

// R1: Sound widening casts (e.g. u8/i8/u16/i16/u32/i32 -> i64) must remain provable,
// while narrowing / sign-changing casts without proven bounds stay opaque.
func TestReviewR1WideningCastsProvable(t *testing.T) {
	code := `package main
func safe_byte_sum(a u8, b u8) i64
	ensures result >= 0 && result <= 510
{
	return i64(a) + i64(b)
}
func signed_byte_delta(a i8, b i8) i64
	ensures result >= -255 && result <= 255
{
	return i64(a) - i64(b)
}
func u16_headroom(x u16) i64
	ensures result >= 0 && result <= 65535
{
	return 65535 - i64(x)
}
func to_lower_byte(b u8) u8
	ensures result >= 0 && result <= 255
{
	if b >= 65 && b <= 90 {
		return u8(i64(b) + 32)
	}
	return b
}
func main() i64 {
	if safe_byte_sum(u8(200), u8(55)) != 255 { return 1 }
	if signed_byte_delta(i8(127), i8(-128)) != 255 { return 2 }
	if u16_headroom(u16(535)) != 65000 { return 3 }
	if i64(to_lower_byte(u8(65))) != 97 { return 4 }
	return 0
}
`
	td := t.TempDir()
	ao := filepath.Join(td, "widen.ao")
	_ = os.WriteFile(ao, []byte(code), 0o644)
	u, diag, err := loadUnit(ao, nil)
	if err != nil || diag != nil {
		t.Fatalf("load err=%v diag=%+v", err, diag)
	}
	if d := checkFile(u.File); d != nil {
		t.Fatalf("check diag=%+v", d)
	}
	obs, pdiag := proveFile(u.File)
	if pdiag != nil {
		t.Fatalf("prove diag=%+v", pdiag)
	}
	c := certFor(u, obs)
	if c.Status != "proven" {
		t.Fatalf("expected cert status=proven for widening casts, got %q; obs=%+v", c.Status, obs)
	}
	_, stderr, rc, _ := runAionCode(t, code)
	if rc != 0 {
		t.Fatalf("run failed rc=%d stderr=%s", rc, stderr)
	}

	// Sign-changing cast u64 -> i64 must NOT be treated as identity when u64 may exceed MaxInt64!
	assertTrapsBothModes(t, `package main
func bad_u64_cast(a []i64, u u64) i64
	requires len(a) == 200
{
	var x i64 = i64(u)
	return a[x]
}
func main() i64 {
	var a []i64 = make([]i64, 200)
	var u u64 = 18446744073709551615
	return bad_u64_cast(a, u)
}
`, "out of bounds")
}

// R3: Bare `mut` parameter in `ensures` must denote EXIT state in both prover and runtime,
// matching `old(acc)` for ENTRY state.
func TestReviewR3MutParamPostStateInEnsures(t *testing.T) {
	// 1. Bare `acc` after `acc = acc + by`: `result >= acc + 1` is FALSE at exit -> prover MUST reject!
	badCode := `package main
fn bump(mut acc: i64, by: i64) -> i64
	requires by >= 1
	ensures  result >= acc + 1
{
	acc = acc + by
	return acc
}
fn main() -> i64 { return 0 }
`
	f, pdiag := parseFile("bad_mut_ensures.ao", badCode)
	if pdiag != nil {
		t.Fatalf("parse diag: %+v", pdiag)
	}
	if d := checkFile(f); d != nil {
		t.Fatalf("check diag: %+v", d)
	}
	_, prDiag := proveFile(f)
	if prDiag == nil || prDiag.ErrorCode != "E302_POSTCONDITION_UNPROVEN" {
		t.Fatalf("expected E302_POSTCONDITION_UNPROVEN for bare mut param in ensures, got %+v", prDiag)
	}

	// 2. Explicit `old(acc)` for entry value AND bare `acc` for exit value: both MUST prove & pass runtime!
	goodCode := `package main
fn bump(mut acc: i64, by: i64) -> i64
	requires by >= 1
	ensures  result >= old(acc) + 1 && result == acc
{
	acc = acc + by
	return acc
}
fn main() -> i64 {
	var total: i64 = 10
	total = bump(mut total, 5)
	if total == 15 { return 0 }
	return 1
}
`
	td := t.TempDir()
	ao := filepath.Join(td, "good_mut_ensures.ao")
	_ = os.WriteFile(ao, []byte(goodCode), 0o644)
	u, diag, err := loadUnit(ao, nil)
	if err != nil || diag != nil {
		t.Fatalf("load err=%v diag=%+v", err, diag)
	}
	if d := checkFile(u.File); d != nil {
		t.Fatalf("check diag=%+v", d)
	}
	obs, pd := proveFile(u.File)
	if pd != nil {
		t.Fatalf("prove diag=%+v", pd)
	}
	if certFor(u, obs).Status != "proven" {
		t.Fatalf("expected proven cert for old(acc) + bare exit acc, got %+v", obs)
	}
	_, stderr, rc, _ := runAionCode(t, goodCode)
	if rc != 0 {
		t.Fatalf("runtime failed rc=%d stderr=%s", rc, stderr)
	}
}

// M2 leftover: `--dir-ro <dir> --allow-caps=io,dir` (reverse flag order) must STILL deny writes!
func TestReviewM2DirROReverseFlagOrder(t *testing.T) {
	td := t.TempDir()
	ao := filepath.Join(td, "wr_rev.ao")
	code := `package main
func main(os OS) i64 {
	d := os.dir(".")
	_ = d.write_str("pwn_rev.txt", "bad")
	return 0
}
`
	_ = os.WriteFile(ao, []byte(code), 0o644)
	rc := runSandboxCLI([]string{"--dir-ro", td, "--allow-caps=io,dir", ao})
	if rc == 0 {
		t.Fatalf("expected --dir-ro before --allow-caps=io,dir to deny write_str")
	}
	if _, err := os.Stat(filepath.Join(td, "pwn_rev.txt")); err == nil {
		t.Fatalf("file was written despite --dir-ro before --allow-caps=io,dir!")
	}
}

// assertEvalProverFail verifies a regression test under eval/tests/:
// - if wantReject is true, checking/proving must reject with a diagnostic (not "proven");
// - otherwise, running BOTH with proof-opt enabled and --no-proof-opt must trap with wantTrap.
func assertEvalProverFail(t *testing.T, relPath string, wantReject bool, wantTrap string) {
	t.Helper()
	full := filepath.Join("..", relPath)
	raw, err := os.ReadFile(full)
	if err != nil {
		t.Fatalf("read %s: %v", full, err)
	}
	if wantReject {
		u, diag, err := loadUnit(full, nil)
		if err != nil {
			t.Fatalf("load %s: %v", full, err)
		}
		if diag != nil {
			return
		}
		if d := checkFile(u.File); d != nil {
			return
		}
		obs, pd := proveFile(u.File)
		if pd != nil {
			return
		}
		if certFor(u, obs).Status == "proven" {
			t.Fatalf("%s: expected compile/prove rejection (not proven), got proven with %d obligations", relPath, len(obs))
		}
		return
	}
	assertTrapsBothModes(t, string(raw), wantTrap)
}

// Phase 1 prover soundness regressions under eval/tests/.
func TestEvalProverRegressions(t *testing.T) {
	cases := []struct {
		file       string
		wantReject bool
		wantTrap   string
	}{
		// Task 1.1: stale len(x) and len(s.items)
		{"eval/tests/fail_prover_1_1_call_slice.ao", false, "out of bounds"},
		{"eval/tests/fail_prover_1_1_field_slice.ao", false, "out of bounds"},
		// Task 1.2: caller trusting callee ensures with pre-call mut arg values
		{"eval/tests/fail_prover_1_2_mut_slice_len.ao", true, ""},
		{"eval/tests/fail_prover_1_2_mut_field_stale.ao", true, ""},
		// Task 1.3: block-shadowed struct fields, append arity, narrow int + literal overflow
		{"eval/tests/fail_prover_1_3_region_shadow.ao", true, ""},
		{"eval/tests/fail_prover_1_3_append_arity.ao", true, ""},
		{"eval/tests/fail_prover_1_3_u8_lit.ao", false, "integer overflow"},
		{"eval/tests/fail_prover_1_3_u8_ret.ao", false, "integer overflow"},
		{"eval/tests/fail_prover_1_3_u8_overflow_oob.ao", false, "integer overflow"},
		// Task 1.4: general havoc on mut field arg, with mut, if join, loop mut, struct reassign
		{"eval/tests/fail_prover_1_4_mut_field_arg.ao", false, "out of bounds"},
		{"eval/tests/fail_prover_1_4_with_mut.ao", true, ""},
		{"eval/tests/fail_prover_1_4_if_join.ao", true, ""},
		{"eval/tests/fail_prover_1_4_loop_mut_field.ao", true, ""},
		{"eval/tests/fail_prover_1_4_loop_mut_oob.ao", true, ""},
		{"eval/tests/fail_prover_1_4_struct_reassign.ao", true, ""},
		// R2.2: mut number write-back & post-call ensures semantics
		{"eval/tests/fail_prover_r2_2_mut_number_ensures.ao", false, "out of bounds"},
		{"eval/tests/fail_prover_r2_2_mut_field_ensures.ao", true, ""},
	}
	for _, tc := range cases {
		t.Run(filepath.Base(tc.file), func(t *testing.T) {
			assertEvalProverFail(t, tc.file, tc.wantReject, tc.wantTrap)
		})
	}
}

// R2.2: `mut` on scalars must write back to local, struct field, and slice element,
// and `packages/llm` det_rng_next must advance state across consecutive calls.
func TestR22MutNumberWritebackAndDetRng(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "eval", "tests", "pass_r2_2_mut_number_writeback.ao"))
	if err != nil {
		t.Fatalf("read pass_r2_2_mut_number_writeback.ao: %v", err)
	}
	prev := noProofOptFlag
	defer func() { noProofOptFlag = prev }()
	for _, noOpt := range []bool{false, true} {
		noProofOptFlag = noOpt
		stdout, stderr, rc, _ := runAionCode(t, string(raw))
		if rc != 0 {
			t.Fatalf("noProofOpt=%v: expected exit 0, got rc=%d stderr=%q", noOpt, rc, stderr)
		}
		if stdout != "1000000 3 1\n" {
			t.Fatalf("noProofOpt=%v: expected stdout %q, got %q", noOpt, "1000000 3 1\n", stdout)
		}
	}
	noProofOptFlag = prev
	if rc := runTests([]string{"../packages/llm"}, nil, nil, false, false); rc != 0 {
		t.Fatalf("packages/llm tests (including test_det_rng_next_advances_state) failed with rc=%d", rc)
	}
}

// R2.4: `push` and `x = make([]T, k)` / `s.items = make([]T, k)` must update known
// slice lengths so x2/x4 postconditions are proven (not rejected as false), while
// caller soundness still traps OOB identically in both modes, and opaque unproven
// postconditions remain "unknown" (runtime-checked) rather than falsely rejected.
func TestR24ProverPushMakeAndUnproven(t *testing.T) {
	for _, rel := range []string{
		"eval/tests/fail_prover_r2_4_make_field_len_oob.ao",
		"eval/tests/fail_prover_r2_4_push_len_oob.ao",
	} {
		t.Run(filepath.Base(rel), func(t *testing.T) {
			full := filepath.Join("..", rel)
			u, d, err := loadUnit(full, nil)
			if err != nil || d != nil {
				t.Fatalf("loadUnit(%s): err=%v diag=%+v", rel, err, d)
			}
			if cd := checkFile(u.File); cd != nil {
				t.Fatalf("checkFile(%s): %+v", rel, cd)
			}
			obs, pd := proveFile(u.File)
			if pd != nil {
				t.Fatalf("proveFile(%s) unexpectedly rejected true contract: %+v", rel, pd)
			}
			if st := certFor(u, obs).Status; st != "proven" {
				t.Fatalf("proveFile(%s): expected status=proven, got %q (obs=%+v)", rel, st, obs)
			}
			raw, err := os.ReadFile(full)
			if err != nil {
				t.Fatal(err)
			}
			assertTrapsBothModes(t, string(raw), "out of bounds")
		})
	}

	t.Run("pass_prover_r2_4_true_push_make_unproven", func(t *testing.T) {
		full := filepath.Join("..", "eval", "tests", "pass_prover_r2_4_true_push_make_unproven.ao")
		u, d, err := loadUnit(full, nil)
		if err != nil || d != nil {
			t.Fatalf("loadUnit: err=%v diag=%+v", err, d)
		}
		if cd := checkFile(u.File); cd != nil {
			t.Fatalf("checkFile: %+v", cd)
		}
		obs, pd := proveFile(u.File)
		if pd != nil {
			t.Fatalf("proveFile falsely rejected true-but-unproven contract: %+v", pd)
		}
		provenMake, provenPush, unknownOpaque := false, false, false
		for _, ob := range obs {
			if ob.Fn == "proven_make" && ob.Kind == "ensures" && ob.Status == "proven" {
				provenMake = true
			}
			if ob.Fn == "proven_push_field" && ob.Kind == "ensures" && ob.Status == "proven" {
				provenPush = true
			}
			if ob.Fn == "true_but_unproven" && ob.Kind == "ensures" && ob.Status == "unknown" {
				unknownOpaque = true
			}
		}
		if !provenMake || !provenPush || !unknownOpaque {
			t.Fatalf("unexpected obligation statuses: provenMake=%v provenPush=%v unknownOpaque=%v obs=%+v",
				provenMake, provenPush, unknownOpaque, obs)
		}
		raw, err := os.ReadFile(full)
		if err != nil {
			t.Fatal(err)
		}
		prev := noProofOptFlag
		defer func() { noProofOptFlag = prev }()
		for _, noOpt := range []bool{false, true} {
			noProofOptFlag = noOpt
			_, stderr, rc, _ := runAionCode(t, string(raw))
			if rc != 0 {
				t.Fatalf("noProofOpt=%v: expected exit 0, got rc=%d stderr=%q", noOpt, rc, stderr)
			}
		}
	})
}
