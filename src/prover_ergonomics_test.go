package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func checkMustProveAll(t *testing.T, name, src string, minProven int) []Obligation {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, name+".ao")
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	u, diag, err := loadUnit(p, nil)
	if err != nil || diag != nil {
		t.Fatalf("%s loadUnit: err=%v diag=%+v", name, err, diag)
	}
	if cd := checkAndLower(u.File); cd != nil {
		t.Fatalf("%s checkAndLower: %+v", name, cd)
	}
	obs, pdiag := proveFile(u.File)
	if pdiag != nil {
		t.Fatalf("%s proveFile failed: %+v", name, pdiag)
	}
	proven := 0
	for _, ob := range obs {
		if ob.Status != "proven" {
			t.Fatalf("%s: expected all obligations proven, got %+v", name, ob)
		}
		proven++
	}
	if proven < minProven {
		t.Fatalf("%s: expected >= %d proven obligations, got %d", name, minProven, proven)
	}
	return obs
}

func TestProver71RelationalAndDeltaIfJoin(t *testing.T) {
	// 1. Direct if/else clamping and tiered fee logic without splitting out helper fns.
	checkMustProveAll(t, "if_clamp_fee", `package main

func compute_fee_direct(amount i64, tier i64) i64
    requires amount >= 0 && amount <= 1000000000
    requires tier >= 0 && tier <= 2
    ensures result >= 0 && result <= amount
{
    var fee i64 = 0
    var min_fee i64 = 1
    if tier == 0 {
        fee = amount / 400
        min_fee = 5
    } else if tier == 1 {
        fee = amount / 1000
        min_fee = 2
    } else {
        fee = amount / 2500
        min_fee = 1
    }
    if fee < min_fee {
        if amount < min_fee {
            fee = amount
        } else {
            fee = min_fee
        }
    }
    return fee
}

func main() i64 { return compute_fee_direct(1000, 0) }
`, 1)

	// 2. Conditional counter increment inside loop preserves `0 <= accepted <= t` directly (no d_acc workaround).
	checkMustProveAll(t, "if_loop_counter", `package main

func count_evens(xs []i64) i64
    requires len(xs) <= 1000
    ensures result >= 0 && result <= len(xs)
{
    var accepted i64 = 0
    var rejected i64 = 0
    var i i64 = 0
    for i < len(xs)
        invariant i >= 0 && i <= len(xs)
        invariant accepted >= 0 && accepted <= i
        invariant rejected >= 0 && rejected <= i
    {
        if xs[i] >= 0 {
            accepted = accepted + 1
        } else {
            rejected = rejected + 1
        }
        i = i + 1
    }
    return accepted
}

func main() i64 { return 0 }
`, 4)

	// 3. Conditional colon tracking inside byte scan loop proves `colon < i` directly.
	checkMustProveAll(t, "if_colon_scan", `package main

func find_colon(buf []u8) i64
    requires len(buf) <= 4096
    ensures result >= -1 && result < len(buf)
{
    var n i64 = len(buf)
    var i i64 = 0
    var colon i64 = -1
    for i < n
        invariant i >= 0 && i <= n
        invariant colon >= -1 && colon < i
    {
        var b u8 = buf[i]
        if i64(b) == 58 {
            if colon < 0 {
                colon = i
            }
        }
        i = i + 1
    }
    return colon
}

func main() i64 { return 0 }
`, 3)

	// 4. Conditional slice push joins `len(xs)` cleanly: old_len <= len(xs) <= old_len + 1.
	checkMustProveAll(t, "if_push_len_join", `package main

func maybe_push(mut xs []i64, flag i64) i64
    requires len(xs) <= 100
    ensures result >= old(len(xs)) && result <= old(len(xs)) + 1
{
    if flag != 0 {
        push(mut xs, 42)
    }
    return len(xs)
}

func main() i64 { return 0 }
`, 1)
}

func TestProver72StructSliceVoidEnsuresAndCleanCex(t *testing.T) {
	// 1. Struct-returning function with ensures on result.<field> and mut params,
	//    plus caller composing those ensures on both var decl and reassignment,
	//    plus returning a local struct variable.
	checkMustProveAll(t, "struct_return_compose", `package main

type Wallet struct {
    balance i64
}

type Receipt struct {
    accepted i64
    fee_paid i64
    settled  i64
}

func settle_pair(mut src Wallet, mut dst Wallet, mut treasury Wallet, amount i64) Receipt
    requires src.balance >= 0 && src.balance <= 1000000000
    requires dst.balance >= 0 && dst.balance <= 1000000000
    requires treasury.balance >= 0 && treasury.balance <= 1000000000
    requires amount >= 1 && amount <= 1000000
    ensures result.accepted == 0 || result.accepted == 1
    ensures result.fee_paid >= 0 && result.settled >= 0
    ensures src.balance >= 0 && dst.balance >= 0 && treasury.balance >= 0
    ensures src.balance + dst.balance + treasury.balance == old(src.balance) + old(dst.balance) + old(treasury.balance)
{
    var fee i64 = amount / 100
    if src.balance < amount {
        var rej Receipt = Receipt{accepted: 0, fee_paid: 0, settled: 0}
        return rej
    }
    var net i64 = amount - fee
    src.balance = src.balance - amount
    dst.balance = dst.balance + net
    treasury.balance = treasury.balance + fee
    return Receipt{accepted: 1, fee_paid: fee, settled: net}
}

func run_two(mut a Wallet, mut b Wallet, mut tr Wallet, amt i64) i64
    requires a.balance >= 0 && a.balance <= 100000000
    requires b.balance >= 0 && b.balance <= 100000000
    requires tr.balance >= 0 && tr.balance <= 100000000
    requires amt >= 1 && amt <= 100000
    ensures result >= 0
    ensures a.balance + b.balance + tr.balance == old(a.balance) + old(b.balance) + old(tr.balance)
{
    var r Receipt = settle_pair(mut a, mut b, mut tr, amt)
    var f1 i64 = r.fee_paid
    r = settle_pair(mut b, mut a, mut tr, amt)
    return f1 + r.fee_paid
}

func main() i64 { return 0 }
`, 10)

	// 2. Slice-returning function with `ensures len(result) == 64`, caller propagation,
	//    bounds elision on `accts[k]`, and opaque struct var seeding on `var ak Wallet = accts[k]`.
	dir := t.TempDir()
	sliceSrc := `package main

type Wallet struct {
    balance i64
}

func init_wallets() []Wallet
    ensures len(result) == 64
{
    var ws []Wallet = make([]Wallet, 64)
    return ws
}

func require_nonneg(x i64) i64
    requires x >= 0
    ensures result == x
{
    return x
}

func inspect_wallet(k i64) i64
    requires k >= 0 && k < 64
    ensures result >= 0
{
    var ws []Wallet = init_wallets()
    var w Wallet = ws[k]
    if w.balance >= 0 {
        return require_nonneg(w.balance)
    }
    return 0
}

func main() i64 { return inspect_wallet(0) }
`
	slicePath := filepath.Join(dir, "slice_return_compose.ao")
	if err := os.WriteFile(slicePath, []byte(sliceSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	u, diag, err := loadUnit(slicePath, nil)
	if err != nil || diag != nil {
		t.Fatalf("slice_return_compose loadUnit: err=%v diag=%+v", err, diag)
	}
	if cd := checkAndLower(u.File); cd != nil {
		t.Fatalf("slice_return_compose checkAndLower: %+v", cd)
	}
	obs, pdiag := proveFile(u.File)
	if pdiag != nil {
		t.Fatalf("slice_return_compose proveFile failed: %+v", pdiag)
	}
	for _, ob := range obs {
		if ob.Status != "proven" {
			t.Fatalf("slice_return_compose: expected proven, got %+v", ob)
		}
	}
	boundsElided := 0
	if u.File.Elisions != nil {
		boundsElided = u.File.Elisions.SummaryStats().BoundsElided
	}
	if boundsElided < 1 {
		t.Fatalf("slice_return_compose: expected ws[k] bounds check to be elided via callee len(result) == 64, got boundsElided=%d", boundsElided)
	}

	// 3. Void function ensures (both early bare return and implicit fallthrough) + caller compose.
	checkMustProveAll(t, "void_ensures_compose", `package main

type Wallet struct {
    balance i64
}

func credit(mut w Wallet, amt i64)
    requires w.balance >= 0 && w.balance <= 1000000000
    requires amt >= 0 && amt <= 1000000
    ensures w.balance == old(w.balance) + amt
{
    if amt > 0 {
        w.balance = w.balance + amt
    }
}

func credit_twice(mut w Wallet, amt i64) i64
    requires w.balance >= 0 && w.balance <= 100000000
    requires amt >= 0 && amt <= 100000
    ensures result == old(w.balance) + amt + amt
{
    credit(mut w, amt)
    credit(mut w, amt)
    return w.balance
}

func main() i64 { return 0 }
`, 4)

	// 4. Negative soundness: buggy struct-returning ensures MUST be refuted, and Z3 counterexample
	//    must NOT expose internal `$N` SSA atoms.
	bugSrc := `package main

type Receipt struct {
    fee_paid i64
}

func buggy_fee(amount i64) Receipt
    requires amount >= 0 && amount <= 1000000
    ensures result.fee_paid <= amount
{
    return Receipt{fee_paid: amount + 5}
}

func main() i64 { return 0 }
`
	bugPath := filepath.Join(dir, "buggy_struct_ret.ao")
	if err := os.WriteFile(bugPath, []byte(bugSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	bu, bdiag, berr := loadUnit(bugPath, nil)
	if berr != nil || bdiag != nil {
		t.Fatalf("buggy_struct_ret loadUnit: err=%v diag=%+v", berr, bdiag)
	}
	if cd := checkAndLower(bu.File); cd != nil {
		t.Fatalf("buggy_struct_ret checkAndLower: %+v", cd)
	}
	_, pdiagBug := proveFile(bu.File)
	if pdiagBug == nil || pdiagBug.ErrorCode != "E302_POSTCONDITION_UNPROVEN" {
		t.Fatalf("expected E302_POSTCONDITION_UNPROVEN for buggy struct return, got %+v", pdiagBug)
	}
	for k := range pdiagBug.Counterexample {
		if strings.HasPrefix(k, "$") {
			t.Fatalf("counterexample leaked internal SSA atom %q: %+v", k, pdiagBug.Counterexample)
		}
	}

	// 5. Real case-study counterexample cleanliness: v1_bug1_missing_balance_guard.ao
	bug1Path := filepath.Join("..", "case-studies", "clearing-engine", "v1_bug1_missing_balance_guard.ao")
	if _, statErr := os.Stat(bug1Path); statErr == nil {
		u1, d1, e1 := loadUnit(bug1Path, nil)
		if e1 != nil || d1 != nil {
			t.Fatalf("v1_bug1 loadUnit: err=%v diag=%+v", e1, d1)
		}
		if cd := checkAndLower(u1.File); cd != nil {
			t.Fatalf("v1_bug1 checkAndLower: %+v", cd)
		}
		_, pd1 := proveFile(u1.File)
		if pd1 == nil || pd1.ErrorCode != "E302_POSTCONDITION_UNPROVEN" {
			t.Fatalf("expected E302_POSTCONDITION_UNPROVEN for v1_bug1, got %+v", pd1)
		}
		if len(pd1.Counterexample) == 0 {
			t.Fatalf("expected non-empty counterexample for v1_bug1")
		}
		for k := range pd1.Counterexample {
			if strings.HasPrefix(k, "$") {
				t.Fatalf("v1_bug1 counterexample leaked internal SSA atom %q: %+v", k, pd1.Counterexample)
			}
		}
	}
}

func TestProver73ScaledDivAndNonNegShift(t *testing.T) {
	// 1. Natural basis-point fee formulas & scaled division proven purely by built-in solver (0 Z3).
	obs := checkMustProveAll(t, "scaled_div_bps", `package main

func fee_bps(amount i64, tier i64) i64
    requires amount >= 0 && amount <= 1000000000
    requires tier >= 0 && tier <= 2
    ensures result >= 0 && result <= amount
{
    var fee i64 = 0
    if tier == 0 {
        fee = (amount * 25) / 10000
    } else if tier == 1 {
        fee = (amount * 10) / 10000
    } else {
        fee = (amount * 3) / 10000
    }
    return fee
}

func ceil_bps(amount i64) i64
    requires amount >= 0 && amount <= 1000000000
    ensures result >= 0 && result <= amount
{
    return (amount * 25 + 9999) / 10000
}

func scale_floor_lower(amount i64) i64
    requires amount >= 0 && amount <= 1000000000
    ensures result >= amount * 2
{
    return (amount * 250) / 100
}

func var_bps_fee(amt i64, bps i64) i64
    requires amt >= 0 && amt <= 100000000
    requires bps >= 0 && bps <= 1000
    ensures result >= 0 && result <= amt
{
    return (amt * bps) / 10000
}

func main() i64 { return fee_bps(10000, 0) }
`, 4)
	for _, ob := range obs {
		if ob.Solver != "builtin" {
			t.Fatalf("scaled_div_bps: expected built-in solver, got %+v", ob)
		}
	}

	// 2. Non-negative right-shift bounds: exact `div(a, 2^s)` for s <= 30, safe opaque bounds for s > 30,
	//    plus full bounds-check elision for LCG `(rng >> 16) % 63` on a 64-element ledger slice.
	dir := t.TempDir()
	shiftSrc := `package main

func lcg_next(state i64) i64
    ensures result >= 0
{
    return wrap_add(wrap_mul(state, 6364136223846793005), 1442695040888963407) & 9223372036854775807
}

func quarter_exact(x i64) i64
    requires x >= 0 && x <= 1000000
    ensures result >= 0 && result * 4 <= x && result <= 250000
{
    return x >> 2
}

func high_half(x i64) i64
    requires x >= 0
    ensures result >= 0 && result <= 2147483647
{
    return x >> 32
}

func pick_ledger_pair(balances []i64, seed i64) i64
    requires len(balances) == 64
{
    var rng i64 = lcg_next(seed)
    var si i64 = (rng >> 16) % 63
    rng = lcg_next(rng)
    var di i64 = (rng >> 16) % 63
    if di == si {
        di = (di + 1) % 63
    }
    return wrap_add(balances[si], balances[di])
}

func main() i64 { return 0 }
`
	shiftPath := filepath.Join(dir, "nonneg_shift.ao")
	if err := os.WriteFile(shiftPath, []byte(shiftSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	u, diag, err := loadUnit(shiftPath, nil)
	if err != nil || diag != nil {
		t.Fatalf("nonneg_shift loadUnit: err=%v diag=%+v", err, diag)
	}
	if cd := checkAndLower(u.File); cd != nil {
		t.Fatalf("nonneg_shift checkAndLower: %+v", cd)
	}
	sobs, pdiag := proveFile(u.File)
	if pdiag != nil {
		t.Fatalf("nonneg_shift proveFile failed: %+v", pdiag)
	}
	for _, ob := range sobs {
		if ob.Status != "proven" {
			t.Fatalf("nonneg_shift: expected proven, got %+v", ob)
		}
	}
	boundsElided := 0
	if u.File.Elisions != nil {
		boundsElided = u.File.Elisions.SummaryStats().BoundsElided
	}
	if boundsElided < 2 {
		t.Fatalf("nonneg_shift: expected both balances[si] and balances[di] bounds checks elided, got %d", boundsElided)
	}

	// 3. Negative soundness: (amount * 10001) / 10000 <= amount and (amount * 25 + 10000) / 10000 <= amount
	//    MUST NOT be proven (must be refuted with E302).
	for name, expr := range map[string]string{
		"over_100pct": "(amount * 10001) / 10000",
		"ceil_plus_1": "(amount * 25 + 10000) / 10000",
	} {
		badSrc := "package main\nfunc f(amount i64) i64\n  requires amount >= 0 && amount <= 1000000\n  ensures result <= amount\n{\n  return " + expr + "\n}\nfunc main() i64 { return 0 }\n"
		bp := filepath.Join(dir, name+".ao")
		if err := os.WriteFile(bp, []byte(badSrc), 0o644); err != nil {
			t.Fatal(err)
		}
		bu, bd, be := loadUnit(bp, nil)
		if be != nil || bd != nil {
			t.Fatalf("%s loadUnit: err=%v diag=%+v", name, be, bd)
		}
		if cd := checkAndLower(bu.File); cd != nil {
			t.Fatalf("%s checkAndLower: %+v", name, cd)
		}
		_, pd := proveFile(bu.File)
		if pd == nil || pd.ErrorCode != "E302_POSTCONDITION_UNPROVEN" {
			t.Fatalf("%s: expected E302_POSTCONDITION_UNPROVEN, got %+v", name, pd)
		}
	}

	// 4. Negative soundness (runtime trap check): signed negative right-shift `(-2 >> 1) % 63 == -1`
	//    MUST NOT elide bounds check and MUST trap OOB at runtime under proof-opt!
	negShiftSrc := `package main

func read_shifted(buf []i64, raw i64) i64
    requires len(buf) == 64
{
    var idx i64 = (raw >> 1) % 63
    return buf[idx]
}

func main() i64 {
    var xs []i64 = make([]i64, 64)
    return read_shifted(xs, -2)
}
`
	nsPath := filepath.Join(dir, "neg_shift_trap.ao")
	if err := os.WriteFile(nsPath, []byte(negShiftSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	nu, nd, ne := loadUnit(nsPath, nil)
	if ne != nil || nd != nil {
		t.Fatalf("neg_shift_trap loadUnit: err=%v diag=%+v", ne, nd)
	}
	if cd := checkAndLower(nu.File); cd != nil {
		t.Fatalf("neg_shift_trap checkAndLower: %+v", cd)
	}
	if _, pd := proveFile(nu.File); pd != nil {
		t.Fatalf("neg_shift_trap proveFile: %+v", pd)
	}
	if nu.File.Elisions != nil && nu.File.Elisions.SummaryStats().BoundsElided > 0 {
		t.Fatalf("SOUNDNESS BUG: buf[(raw >> 1) %% 63] with unconstrained signed raw was falsely elided!")
	}
	stdout, stderr, exitCode, stats := compileAndRunAion(t, negShiftSrc, false)
	if stats.BoundsElided != 0 {
		t.Fatalf("SOUNDNESS BUG: expected 0 bounds elided on unconstrained signed shift, got %+v", stats)
	}
	if exitCode == 0 {
		t.Fatalf("SOUNDNESS BUG: expected OOB trap on buf[(-2 >> 1) %% 63], but exited 0 (stdout=%q stderr=%q)", stdout, stderr)
	}

	// 5. Dead NIA branch must NOT trigger spurious E301 "divisor (4) is provably 0".
	checkMustProveAll(t, "dead_nia_branch_no_spurious_divzero", `package main

func dead_branch_mod(y i64) i64
    ensures result >= 0 && result <= 3
{
    var m i64 = y & 4095
    var s i64 = (m >> 16) % 4
    if s == 5 {
        s = (s + 1) % 4
    }
    return s
}

func main() i64 { return dead_branch_mod(123) }
`, 1)
}

func TestProver74ImportedElisionsAndVoidRuntimeEnsures(t *testing.T) {
	// 1. str_to_bytes / bytes_to_str preserve exact length in prover.
	checkMustProveAll(t, "str_bytes_len_preserve", `package main

func accept_small(buf []u8) i64
    requires len(buf) <= 64
    ensures result == len(buf)
{
    return len(buf)
}

func main() i64 {
    b := str_to_bytes("hello world")
    s := bytes_to_str(b)
    b2 := str_to_bytes(s)
    return accept_small(b2)
}
`, 2)

	// 2. Imported package functions receive proof-opt elisions without polluting importer's certificate.
	dir := t.TempDir()
	depDir := filepath.Join(dir, "mathdep")
	if err := os.MkdirAll(depDir, 0o755); err != nil {
		t.Fatal(err)
	}
	depSrc := `package mathdep

func sum_fixed(xs []i64) i64
    requires len(xs) == 8
    ensures result >= 0
{
    var s i64 = 0
    var i i64 = 0
    for i < 8
        invariant i >= 0 && i <= 8 && s >= 0
    {
        var v i64 = xs[i]
        if v >= 0 && v <= 1000 {
            s = s + v
        }
        i = i + 1
    }
    return s
}
`
	if err := os.WriteFile(filepath.Join(depDir, "mathdep.ao"), []byte(depSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	uDep, dDep, errDep := loadUnit(depDir, nil)
	if errDep != nil || dDep != nil {
		t.Fatalf("mathdep loadUnit: err=%v diag=%+v", errDep, dDep)
	}
	if cd := checkAndLower(uDep.File); cd != nil {
		t.Fatalf("mathdep checkAndLower: %+v", cd)
	}
	obsDep, pdDep := proveFile(uDep.File)
	if pdDep != nil {
		t.Fatalf("mathdep proveFile: %+v", pdDep)
	}
	depCertPath := filepath.Join(dir, "mathdep.cert.json")
	if err := os.WriteFile(depCertPath, makeCert(uDep, obsDep), 0o644); err != nil {
		t.Fatal(err)
	}
	mainSrc := `package main

import "./mathdep"

func main() i64 {
    var xs []i64 = make([]i64, 8)
    return mathdep.sum_fixed(xs)
}
`
	mainPath := filepath.Join(dir, "main.ao")
	if err := os.WriteFile(mainPath, []byte(mainSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	u, diag, err := loadUnit(mainPath, []string{depCertPath})
	if err != nil || diag != nil {
		t.Fatalf("imported_elisions loadUnit: err=%v diag=%+v", err, diag)
	}
	if cd := checkAndLower(u.File); cd != nil {
		t.Fatalf("imported_elisions checkAndLower: %+v", cd)
	}
	obs, pdiag := proveFile(u.File)
	if pdiag != nil {
		t.Fatalf("imported_elisions proveFile: %+v", pdiag)
	}
	for _, ob := range obs {
		if ob.Fn != "main" {
			t.Fatalf("imported function obligation leaked into main's certificate: %+v", ob)
		}
	}
	if u.File.Elisions == nil {
		t.Fatalf("expected Elisions to be populated")
	}
	boundsElided := u.File.Elisions.SummaryStats().BoundsElided
	if boundsElided < 1 {
		t.Fatalf("expected imported mathdep.sum_fixed xs[i] bounds check to be elided, got %d", boundsElided)
	}

	// 3. Void function implicit fallthrough MUST enforce runtime ensures check when violated.
	voidTrapSrc := `package main

type Counter struct {
    v i64
}

func opaque_zero(x i64) i64 {
    return x & 0
}

func bad_void(mut c Counter, x i64)
    ensures c.v == old(c.v) + 1
{
    c.v = c.v + opaque_zero(x)
}

func main() i64 {
    var c Counter = Counter{v: 10}
    bad_void(mut c, 5)
    return c.v
}
`
	stdout, stderr, exitCode, _ := compileAndRunAion(t, voidTrapSrc, false)
	if exitCode == 0 {
		t.Fatalf("expected runtime postcondition trap on void fallthrough ensures, exited 0 (stdout=%q stderr=%q)", stdout, stderr)
	}
	if !strings.Contains(stderr, "postcondition failed") {
		t.Fatalf("expected 'postcondition failed' on stderr, got stdout=%q stderr=%q", stdout, stderr)
	}
}
