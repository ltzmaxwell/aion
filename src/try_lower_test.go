package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func checkM83Source(t *testing.T, src string) (*File, *Diagnostic) {
	t.Helper()
	f, d := parseFile("m83_try_test.ao", src)
	if d != nil {
		return nil, d
	}
	lowerPackage(f)
	if d := lowerUnit(f); d != nil {
		return f, d
	}
	if d := checkAndLower(f); d != nil {
		return f, d
	}
	return f, nil
}

func runAionTestFile(t *testing.T, src string) string {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "m83_test.ao")
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatalf("write test file: %v", err)
	}
	aionc := filepath.Join("..", "bin", "aionc")
	if _, err := os.Stat(aionc); err != nil {
		build := exec.Command("/usr/local/go/bin/go", "build", "-o", aionc, ".")
		if out, berr := build.CombinedOutput(); berr != nil {
			t.Fatalf("build aionc: %v\n%s", berr, out)
		}
	}
	cmd := exec.Command(aionc, "test", p)
	cmd.Env = append(os.Environ(), "AION_CACHE_DIR="+filepath.Join(dir, ".aion-cache"))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("aionc test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "0 leaks") {
		t.Fatalf("expected 0 leaks in test output, got:\n%s", string(out))
	}
	return string(out)
}

func TestM83TryAndCoalesceRuntimeAndZeroLeaks(t *testing.T) {
	src := `package main

import "std/result"

type Pos struct {
    x i64
} invariant (p) p.x > 0

func make_pos(n i64) Result[Pos, str] {
    if n <= 0 {
        return Result[Pos, str].Err("non-positive")
    }
    return Result[Pos, str].Ok(Pos{x: n})
}

func ok_str(s str) Result[str, str] {
    return Result[str, str].Ok("[" + s + "]")
}

func err_str(e str) Result[str, str] {
    return Result[str, str].Err(e)
}

func fail_unit(bad bool) Result[Unit, str] {
    if bad {
        return Result[Unit, str].Err("unit-err")
    }
    return Result[Unit, str].Ok(Unit{})
}

func step_log(mut log []i64, id i64, fail bool) Result[str, str] {
    push(mut log, id)
    if fail {
        return Result[str, str].Err("fail-" + i64_to_str(id))
    }
    return Result[str, str].Ok("s" + i64_to_str(id))
}

func combine3(a str, b str, c str) str {
    return a + ":" + b + ":" + c
}

// Tests strict left-to-right argument hoisting + RC cleanup on early Err at every position.
func eval_order_case(mut log []i64, failAt i64) Result[str, str] {
    res := combine3(
        step_log(mut log, 1, failAt == 1)?,
        step_log(mut log, 2, failAt == 2)?,
        step_log(mut log, 3, failAt == 3)?,
    )
    return Result[str, str].Ok(res)
}

// Tests defer LIFO execution on early Err return, including referencing variables bound by ?.
func defer_lifo_case(mut log []i64, failSecond bool) Result[i64, str] {
    a := step_log(mut log, 10, false)?
    defer push(mut log, len(a) + 100)
    b := step_log(mut log, 20, failSecond)?
    defer push(mut log, len(b) + 200)
    fail_unit(false)?
    return Result[i64, str].Ok(len(a) + len(b))
}

// Tests ? inside with mut and region without deadlock or leak.
func with_and_region_case(mut xs []i64, fail bool) Result[i64, str] {
    with mut v := xs {
        push(mut v, 1)
        if fail {
            fail_unit(true)?
        }
        push(mut v, 2)
    }
    region scratch {
        s := ok_str("inside-region")?
        if len(s) == 0 {
            return Result[i64, str].Err("empty")
        }
    }
    return Result[i64, str].Ok(len(xs))
}

// Tests ? on invariant-bearing struct (cannot zero-init; uses continuation-nested match).
func invariant_struct_try(a i64, b i64) Result[i64, str] {
    p1 := make_pos(a)?
    p2 := make_pos(b)?
    return Result[i64, str].Ok(p1.x + p2.x)
}

// Tests Option ? and std/result interop.
func opt_chain(a Option[i64], b Option[i64]) Option[i64] {
    x := a?
    y := b?
    return Option[i64].Some(x + y)
}

func interop_std_result(n i64) Result[i64, str] {
    v := result.ok[i64, str](n)?
    return Result[i64, str].Ok(v * 2)
}

// Tests lazy RHS on ?? and right-associativity a ?? b ?? c.
func bump_and_return(mut count i64, v i64) i64 {
    count = count + 1
    return v
}

func opt_pos_coalesce(o Option[Pos], fallback i64) i64 {
    p := o ?? Pos{x: fallback}
    return p.x
}

func test_eval_order_and_rc_leaks() {
    var log1 []i64 = make([]i64, 0)
    r1 := eval_order_case(mut log1, 1)
    assert(len(log1) == 1 && log1[0] == 1, "fail at arg 1 stops immediately")
    match r1 {
        Ok(_) => { assert(false, "expected Err") }
        Err(e) => { assert(e == "fail-1", "err 1") }
    }

    var log2 []i64 = make([]i64, 0)
    r2 := eval_order_case(mut log2, 2)
    assert(len(log2) == 2 && log2[0] == 1 && log2[1] == 2, "fail at arg 2 stops after 1,2")
    match r2 {
        Ok(_) => { assert(false, "expected Err") }
        Err(e) => { assert(e == "fail-2", "err 2") }
    }

    var log3 []i64 = make([]i64, 0)
    r3 := eval_order_case(mut log3, 3)
    assert(len(log3) == 3 && log3[0] == 1 && log3[1] == 2 && log3[2] == 3, "fail at arg 3")
    match r3 {
        Ok(_) => { assert(false, "expected Err") }
        Err(e) => { assert(e == "fail-3", "err 3") }
    }

    var log0 []i64 = make([]i64, 0)
    r0 := eval_order_case(mut log0, 0)
    assert(len(log0) == 3, "all 3 args ran")
    match r0 {
        Ok(s) => { assert(s == "s1:s2:s3", "ok combined") }
        Err(_) => { assert(false, "expected Ok") }
    }
}

func test_defer_lifo_on_try() {
    var logFail []i64 = make([]i64, 0)
    rf := defer_lifo_case(mut logFail, true)
    match rf {
        Ok(_) => { assert(false, "expected Err") }
        Err(e) => { assert(e == "fail-20", "err 20") }
    }
    // step 10 ran, step 20 ran and failed, then ONLY first defer ran (len("s10")+100 = 103).
    assert(len(logFail) == 3 && logFail[0] == 10 && logFail[1] == 20 && logFail[2] == 103, "defer on err path")

    var logOk []i64 = make([]i64, 0)
    ro := defer_lifo_case(mut logOk, false)
    match ro {
        Ok(n) => { assert(n == 6, "ok sum") }
        Err(_) => { assert(false, "expected Ok") }
    }
    // LIFO: second defer (203) runs BEFORE first defer (103).
    assert(len(logOk) == 4 && logOk[2] == 203 && logOk[3] == 103, "defer LIFO on ok path")
}

func test_with_region_invariant_closure() {
    var xs []i64 = make([]i64, 0)
    rf := with_and_region_case(mut xs, true)
    match rf {
        Ok(_) => { assert(false, "expected Err") }
        Err(e) => { assert(e == "unit-err", "unit err") }
    }
    // xs borrow must be released cleanly so we can mutate/read it again!
    assert(len(xs) == 1 && xs[0] == 1, "with mut released cleanly on early ?")
    ro := with_and_region_case(mut xs, false)
    match ro {
        Ok(n) => { assert(n == 3, "xs grew to 3") }
        Err(_) => { assert(false, "expected Ok") }
    }

    match invariant_struct_try(5, 7) {
        Ok(v) => { assert(v == 12, "invariant struct ok") }
        Err(_) => { assert(false, "expected ok") }
    }
    match invariant_struct_try(5, 0) {
        Ok(_) => { assert(false, "expected err") }
        Err(e) => { assert(e == "non-positive", "invariant struct err") }
    }

    // ? inside a closure returning Result
    fn := func(n i64) Result[i64, str] {
        p := make_pos(n)?
        return Result[i64, str].Ok(p.x * 10)
    }
    match fn(4) {
        Ok(v) => { assert(v == 40, "closure ? ok") }
        Err(_) => { assert(false, "expected ok") }
    }
    match fn(-1) {
        Ok(_) => { assert(false, "expected err") }
        Err(e) => { assert(e == "non-positive", "closure ? err") }
    }

    // Option ? and std/result interop
    assert((opt_chain(Option[i64].Some(10), Option[i64].Some(20)) ?? 0) == 30, "opt_chain some")
    assert((opt_chain(Option[i64].Some(10), Option[i64].None) ?? 99) == 99, "opt_chain none")
    match interop_std_result(21) {
        Ok(v) => { assert(v == 42, "std/result interop") }
        Err(_) => { assert(false, "expected ok") }
    }
    // Explicit discard with _ = ...
    _ = err_str("ignored")
}

func test_coalesce_lazy_and_chained() {
    var calls i64 = 0
    s := Option[i64].Some(7)
    n := Option[i64].None
    v1 := s ?? bump_and_return(mut calls, 99)
    assert(v1 == 7 && calls == 0, "RHS must NOT run when Some")

    v2 := n ?? bump_and_return(mut calls, 99)
    assert(v2 == 99 && calls == 1, "RHS runs once when None")

    // Chained right-associative a ?? b ?? c
    var calls2 i64 = 0
    v3 := Option[Option[i64]].None ?? Option[i64].None
    assert((v3 ?? 55) == 55, "nested option coalesce")
    v4 := n ?? (s ?? bump_and_return(mut calls2, 123))
    assert(v4 == 7 && calls2 == 0, "chained lazy coalesce")

    // Non-zero-init invariant struct with ??
    assert(opt_pos_coalesce(Option[Pos].Some(Pos{x: 9}), 3) == 9, "pos some")
    assert(opt_pos_coalesce(Option[Pos].None, 3) == 3, "pos none")
}
`
	runAionTestFile(t, src)
}

func TestM83TryNegativeChecks(t *testing.T) {
	cases := []struct {
		name     string
		wantCode string
		wantMsg  string
		src      string
	}{
		{
			name:     "must_use_result_bare_call",
			wantCode: "E200_TYPE_ERROR",
			wantMsg:  "unused Result value",
			src: `package main
func f() Result[i64, str] { return Result[i64, str].Ok(1) }
func main() i64 {
    f()
    return 0
}
`,
		},
		{
			name:     "error_type_mismatch",
			wantCode: "E200_TYPE_ERROR",
			wantMsg:  "error type mismatch",
			src: `package main
func inner() Result[i64, i64] { return Result[i64, i64].Err(1) }
func outer() Result[i64, str] {
    x := inner()?
    return Result[i64, str].Ok(x)
}
func main() i64 {
    _ = outer()
    return 0
}
`,
		},
		{
			name:     "option_in_result_fn",
			wantCode: "E200_TYPE_ERROR",
			wantMsg:  "Option[T]` inside a function returning `Result",
			src: `package main
func outer(o Option[i64]) Result[i64, str] {
    x := o?
    return Result[i64, str].Ok(x)
}
func main() i64 {
    _ = outer(Option[i64].None)
    return 0
}
`,
		},
		{
			name:     "result_in_option_fn",
			wantCode: "E200_TYPE_ERROR",
			wantMsg:  "Result[T, E]` inside a function returning `Option",
			src: `package main
func outer(r Result[i64, str]) Option[i64] {
    x := r?
    return Option[i64].Some(x)
}
func main() i64 {
    _ = outer(Result[i64, str].Ok(1))
    return 0
}
`,
		},
		{
			name:     "coalesce_on_result_forbidden",
			wantCode: "E200_TYPE_ERROR",
			wantMsg:  "`??` only works on `Option[T]`",
			src: `package main
func f(r Result[i64, str]) i64 {
    return r ?? 0
}
func main() i64 { return f(Result[i64, str].Ok(1)) }
`,
		},
		{
			name:     "user_defined_fake_result_rejected",
			wantCode: "E200_TYPE_ERROR",
			wantMsg:  "built-in `Result[T, E]` or `Option[T]`",
			src: `package main
enum Result[T, E] { Ok(T), Err(E) }
func f(r Result[i64, str]) Result[i64, str] {
    x := r?
    return Result[i64, str].Ok(x)
}
func main() i64 {
    _ = f(Result[i64, str].Ok(1))
    return 0
}
`,
		},
		{
			name:     "try_in_defer_forbidden",
			wantCode: "E200_TYPE_ERROR",
			wantMsg:  "inside a defer statement",
			src: `package main
func unit_res() Result[Unit, str] { return Result[Unit, str].Ok(Unit{}) }
func f() Result[Unit, str] {
    defer unit_res()?
    return Result[Unit, str].Ok(Unit{})
}
func main() i64 {
    _ = f()
    return 0
}
`,
		},
		{
			name:     "try_in_while_cond_forbidden",
			wantCode: "E200_TYPE_ERROR",
			wantMsg:  "inside a loop condition",
			src: `package main
func cond() Result[bool, str] { return Result[bool, str].Ok(false) }
func f() Result[i64, str] {
    while cond()? {
        break
    }
    return Result[i64, str].Ok(0)
}
func main() i64 {
    _ = f()
    return 0
}
`,
		},
		{
			name:     "try_in_rhs_of_and_forbidden",
			wantCode: "E200_TYPE_ERROR",
			wantMsg:  "right-hand side of `&&`",
			src: `package main
func cond() Result[bool, str] { return Result[bool, str].Ok(true) }
func f(flag bool) Result[bool, str] {
    return Result[bool, str].Ok(flag && cond()?)
}
func main() i64 {
    _ = f(true)
    return 0
}
`,
		},
		{
			name:     "try_in_contract_forbidden",
			wantCode: "E200_TYPE_ERROR",
			wantMsg:  "inside a function contract",
			src: `package main
func f(r Result[i64, str]) Result[i64, str]
    requires r? > 0
{
    return r
}
func main() i64 {
    _ = f(Result[i64, str].Ok(1))
    return 0
}
`,
		},
		{
			name:     "secret_result_try_forbidden",
			wantCode: "E109_SECRET_FLOW_LEAK",
			wantMsg:  "`@secret` Result/Option with `?`",
			src: `package main
func f(@secret r Result[i64, str]) Result[i64, str] {
    x := r?
    return Result[i64, str].Ok(declassify(x))
}
func main() i64 {
    @secret r := Result[i64, str].Ok(1)
    _ = f(r)
    return 0
}
`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, d := checkM83Source(t, tc.src)
			if d == nil {
				t.Fatalf("expected error %s containing %q, got nil", tc.wantCode, tc.wantMsg)
			}
			if d.ErrorCode != tc.wantCode {
				t.Fatalf("got error code %s (%s), want %s", d.ErrorCode, d.Message, tc.wantCode)
			}
			if !strings.Contains(d.Message, tc.wantMsg) {
				t.Fatalf("got message %q, want substring %q", d.Message, tc.wantMsg)
			}
		})
	}
}

func TestM83BrokenEnsuresOnErrPathCaughtByProver(t *testing.T) {
	// Ensures promises acc == old(acc) + 1, which holds on Ok path but FAILS on Err path
	// when `?` returns early before mutating acc!
	src := `package main

func may_fail(x i64) Result[i64, i64] {
    if x < 0 {
        return Result[i64, i64].Err(-1)
    }
    return Result[i64, i64].Ok(x)
}

func bad_post(mut acc i64, x i64) Result[i64, i64]
    requires acc >= 0 && acc < 1000
    ensures acc == old(acc) + 1
{
    v := may_fail(x)?
    acc = acc + 1
    return Result[i64, i64].Ok(v)
}

func main() i64 {
    var a i64 = 0
    _ = bad_post(mut a, -5)
    return 0
}
`
	f, d := checkM83Source(t, src)
	if d != nil {
		t.Fatalf("expected valid typed program before proving, got: %s: %s", d.ErrorCode, d.Message)
	}
	res, pdiag := proveFile(f)
	if pdiag != nil {
		// Prover directly rejected the broken ensures.
		return
	}
	// If Tier-1 left it as runtime-checked (unproven), verify the ensures clause was NOT falsely proven!
	for _, fn := range f.Funcs {
		if fn.Name == "bad_post" {
			fm := f.Meaning.Fns[fn]
			if fm != nil {
				for _, cn := range fm.Ensures {
					if cn != nil && cn.State == elisionProven {
						t.Fatalf("Tier-1 prover falsely proved broken ensures on Err path! (%v)", res)
					}
				}
			}
		}
	}
	// Also verify Viper Silver emission succeeds cleanly on the lowered match+return AST.
	if _, verr := emitViper(f); verr != nil {
		t.Fatalf("emitViper failed on lowered `?` function: %v", verr)
	}
	// If live Viper Silicon is available, verify it REJECTS the broken ensures on the Err path!
	if noLiveSilicon() == "" {
		_, dockerRunning := viperDockerAvailable()
		localJar := findViperLocalJar("")
		if dockerRunning || (findExecOnCommonPath("java") != "" && localJar != "") {
			vcfg := defaultViperConfig()
			vcfg.Enabled = true
			if !dockerRunning {
				vcfg.Local = true
				vcfg.LocalJar = localJar
			}
			if _, _, _, vdiag := runViperVerify(f, vcfg); vdiag == nil {
				t.Fatalf("live Viper Silicon failed to reject broken ensures on Err path!")
			}
		}
	}
}

func TestM83ViperAndIncStoreWithTry(t *testing.T) {
	dir := t.TempDir()
	aionc := filepath.Join("..", "bin", "aionc")
	if _, err := os.Stat(aionc); err != nil {
		build := exec.Command("/usr/local/go/bin/go", "build", "-o", aionc, ".")
		if out, berr := build.CombinedOutput(); berr != nil {
			t.Fatalf("build aionc: %v\n%s", berr, out)
		}
	}
	cacheDir := filepath.Join(dir, ".aion-cache")

	// 1. Valid Viper-verified module using Result[i64, i64], Result[Unit, i64], and `?`.
	srcGood := `package main

func check_nonneg(x i64) Result[i64, i64] {
    if x < 0 {
        return Result[i64, i64].Err(1)
    }
    return Result[i64, i64].Ok(x)
}

func check_unit(x i64) Result[Unit, i64] {
    if x == 0 {
        return Result[Unit, i64].Err(2)
    }
    return Result[Unit, i64].Ok(Unit{})
}

func add_checked(a i64, b i64) Result[i64, i64]
    requires a >= -1000 && a <= 1000
    requires b >= -1000 && b <= 1000
{
    x := check_nonneg(a)?
    y := check_nonneg(b)?
    if x < 0 || x > 1000 || y < 0 || y > 1000 {
        return Result[i64, i64].Err(3)
    }
    check_unit(x + y + 1)?
    return Result[i64, i64].Ok(x + y)
}

func main() i64 {
    _ = add_checked(3, 4)
    return 0
}
`
	pGood := filepath.Join(dir, "good_viper.ao")
	if err := os.WriteFile(pGood, []byte(srcGood), 0o644); err != nil {
		t.Fatal(err)
	}
	// Run Tier-1 proof + IncStore check (also validates cache invalidation on callee error type change).
	cmd1 := exec.Command(aionc, "check", pGood)
	cmd1.Env = append(os.Environ(), "AION_CACHE_DIR="+cacheDir)
	if out, err := cmd1.CombinedOutput(); err != nil {
		t.Fatalf("check good_viper.ao failed: %v\n%s", err, string(out))
	}

	// Mutate callee error type from i64 to str — must invalidate cache and fail type check!
	srcChanged := strings.Replace(srcGood, "func check_nonneg(x i64) Result[i64, i64]", "func check_nonneg(x i64) Result[i64, str]", 1)
	srcChanged = strings.Replace(srcChanged, "Result[i64, i64].Err(1)", `Result[i64, str].Err("neg")`, 1)
	srcChanged = strings.Replace(srcChanged, "Result[i64, i64].Ok(x)", "Result[i64, str].Ok(x)", 1)
	if err := os.WriteFile(pGood, []byte(srcChanged), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd2 := exec.Command(aionc, "check", pGood)
	cmd2.Env = append(os.Environ(), "AION_CACHE_DIR="+cacheDir)
	out2, err2 := cmd2.CombinedOutput()
	if err2 == nil {
		t.Fatalf("expected error type mismatch after callee signature change, but verify succeeded:\n%s", string(out2))
	}
	if !strings.Contains(string(out2), "error type mismatch") {
		t.Fatalf("expected 'error type mismatch', got:\n%s", string(out2))
	}

	// Restore valid source, check Viper Silver emission, and run live Tier-2 Viper Silicon if installed.
	if err := os.WriteFile(pGood, []byte(srcGood), 0o644); err != nil {
		t.Fatal(err)
	}
	fGood, dGood := checkM83Source(t, srcGood)
	if dGood != nil {
		t.Fatalf("checkM83Source(srcGood) failed: %s: %s", dGood.ErrorCode, dGood.Message)
	}
	if _, verr := emitViper(fGood); verr != nil {
		t.Fatalf("emitViper(srcGood) failed: %v", verr)
	}
	if noLiveSilicon() == "" {
		_, dockerRunning := viperDockerAvailable()
		localJar := findViperLocalJar("")
		if dockerRunning || (findExecOnCommonPath("java") != "" && localJar != "") {
			vcfg := defaultViperConfig()
			vcfg.Enabled = true
			if !dockerRunning {
				vcfg.Local = true
				vcfg.LocalJar = localJar
			}
			if _, info, _, vdiag := runViperVerify(fGood, vcfg); vdiag != nil || info == nil || info.Verdict != "verified" {
				t.Fatalf("live Viper Silicon failed on good_viper.ao: diag=%+v info=%+v", vdiag, info)
			}
		}
	}
}
