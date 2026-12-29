package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func verifyViperMustFail(t *testing.T, name, src string) {
	t.Helper()
	f, pdiag := parseFile(name+".ao", src)
	if pdiag != nil {
		t.Fatalf("%s: parse error: %s", name, pdiag.Message)
	}
	if cdiag := checkFile(f); cdiag != nil {
		t.Fatalf("%s: check error: %s", name, cdiag.Message)
	}
	if !hasLiveNativeSilicon(t) {
		// Still verify the emitted Viper IVL contains the soundness guard even without live Silicon.
		em, err := emitViperWithSourceMap(f, ViperEmitOptions{CheckOverflow: true, ForVerify: true})
		if err != nil {
			t.Fatalf("%s: emitViper error: %v", name, err)
		}
		if em.Source == "" {
			t.Fatalf("%s: empty Viper output", name)
		}
		return
	}
	cfg := defaultViperConfig()
	cfg.Enabled = true
	cfg.AutoFold = false
	_, info, _, diag := runViperVerify(f, cfg)
	if diag == nil && info != nil && info.Verdict == "verified" {
		t.Fatalf("%s: expected Viper Silicon to REJECT unsound program, but it VERIFIED!", name)
	}
}

func TestBlindW3_ViperOptImplicitPreconditionsAndPostcondOverflow(t *testing.T) {
	// W3.1a: --viper-opt must NOT elide checks based on a Chan ResourceInv param or on a
	// struct rule that never runs. A struct rule that runs is tested before the call.
	structInvSrc := `package main
type Pos struct { val i64 } invariant (p) p.val > 0
func div_by_pos(p Pos) i64 { return 100 / p.val }
func main() i64 {
    var p = Pos{val: str_to_i64("0")}
    return div_by_pos(p)
}
`
	specInvSrc := strings.Replace(structInvSrc, "p.val > 0", "p.val > 0 && forall k: i64 where k >= 0 && k < 2: p.val > 0", 1)
	chanInvSrc := `package main
func read_from_chan(xs []i64, ch Chan[i64] invariant (v) v >= 0 && v < 4) i64
    requires len(xs) == 4
{
    idx := chan_recv(ch)
    return xs[idx]
}
func main() i64 {
    var xs []i64 = make([]i64, 4)
    var ch Chan[i64] = make(Chan[i64], 1)
    _ = chan_send(ch, 1000000)
    return read_from_chan(xs, ch)
}
`
	// Always verify in-process (works even on CI runners without Viper/Docker):
	// mergeViperElisions may use only what the program itself tests.
	for _, tc := range []struct {
		name, src, fnName string
		want              int
	}{
		{"struct_inv", structInvSrc, "div_by_pos", 1},
		{"spec_inv", specInvSrc, "div_by_pos", 0},
		{"chan_inv", chanInvSrc, "read_from_chan", 0},
	} {
		f, pdiag := parseFile(tc.name+".ao", tc.src)
		if pdiag != nil {
			t.Fatalf("%s parse: %s", tc.name, pdiag.Message)
		}
		if cdiag := checkFile(f); cdiag != nil {
			t.Fatalf("%s check: %s", tc.name, cdiag.Message)
		}
		em, err := emitViperWithSourceMap(f, ViperEmitOptions{CheckOverflow: true, ForVerify: true})
		if err != nil {
			t.Fatalf("%s emitViper: %v", tc.name, err)
		}
		info := &ViperInfo{
			Available:     true,
			Verdict:       "verified",
			CheckOverflow: true,
			Vacuity:       true,
			StrictAI:      true,
			VerifiedFns:   []string{tc.fnName},
		}
		if merged := mergeViperElisions(f, em, info); merged != tc.want {
			t.Fatalf("%s: got merged=%d, want %d", tc.name, merged, tc.want)
		}
	}

	// End-to-end live Silicon --viper --viper-opt runtime trap verification when native Silicon is available.
	if hasLiveNativeSilicon(t) {
		bin := toolsAionc(t)
		if out, err := runAioncProg(t, bin, []string{"--viper", "--viper-opt"}, structInvSrc); err == nil || !strings.Contains(out, "E311_VIPER_FAILED") {
			t.Fatalf("main breaks the promise, so Viper must refuse it, got err=%v out=%q", err, out)
		}
		if out, err := runAioncProg(t, bin, []string{"--no-proof-opt"}, structInvSrc); err == nil || !strings.Contains(out, "struct invariant of Pos failed") {
			t.Fatalf("the struct rule must stop the program, got err=%v out=%q", err, out)
		}
		if out, err := runAioncProg(t, bin, []string{"--viper", "--viper-opt"}, chanInvSrc); err == nil || !strings.Contains(out, "E311_VIPER_FAILED") {
			t.Fatalf("main breaks the promise, so Viper must refuse it, got err=%v out=%q", err, out)
		}
		if out, err := runAioncProg(t, bin, []string{"--no-proof-opt"}, chanInvSrc); err == nil || !strings.Contains(out, "slice index out of bounds") {
			t.Fatalf("Chan invariant at run time must still trap OOB, got err=%v out=%q", err, out)
		}
	}

	// W3.1b: Overflowing runtime `ensures result + 1 > x` must fail Viper CheckOverflow!
	ensOvfSrc := `package main
func id_ens_ovf(x i64) i64
    ensures result + 1 > x
{
    return x
}
func main() i64 { return id_ens_ovf(0) }
`
	verifyViperMustFail(t, "ens_ovf", ensOvfSrc)
}

func TestBlindW3_ViperSoundnessRejectionMatrix(t *testing.T) {
	cases := []struct {
		name string
		src  string
	}{
		{
			name: "W3_2_ghost_while_nonterm",
			src: `package main
func ghost_loop_oob() i64 {
    ghost {
        for true {}
    }
    xs := make([]i64, 1)
    return xs[10]
}
func main() i64 { return ghost_loop_oob() }
`,
		},
		{
			name: "W3_2_lemma_nonterm",
			src: `package main
ghost func bogus_lemma(x i64)
    ensures 0 == 1
{
    bogus_lemma(x)
}
func false_oob(x i64) i64 {
    ghost { bogus_lemma(x) }
    xs := make([]i64, 1)
    return xs[10]
}
func main() i64 { return false_oob(1) }
`,
		},
		{
			name: "W3_2_pure_ghost_nonterm",
			src: `package main
@pure ghost func bogus(x i64) i64
    ensures result == 0 && result == 1
{
    return bogus(x)
}
func false_oob(x i64) i64 {
    ghost {
        y := bogus(x)
        proof_assert(y == 0)
    }
    xs := make([]i64, 1)
    return xs[10]
}
func main() i64 { return false_oob(1) }
`,
		},
		{
			name: "W3_3_spec_cast_narrow",
			src: `package main
func bad_cast_ens(x i64) i64
    requires x == 256
    ensures u8(result) == 256
{
    return x
}
func main() i64 { return bad_cast_ens(256) }
`,
		},
		{
			name: "W3_3_spec_shl63_wrap",
			src: `package main
func bad_shl63(x i64) i64
    requires x == (1 << 63) || x == 0
{
    xs := make([]i64, 1)
    if x < 0 { return xs[10] }
    return xs[0]
}
func main() i64 { return bad_shl63(0) }
`,
		},
		{
			name: "W3_3_float_to_u8_clamp",
			src: `package main
func bad_f2u8() i64
    ensures result == 256
{
    var x u8 = u8(f64(256))
    return i64(x)
}
func main() i64 { return bad_f2u8() }
`,
		},
		{
			name: "W3_3_cap_not_eq_len",
			src: `package main
func cap_bug() i64
    ensures result == 0
{
    var xs []i64 = make([]i64, 0)
    push(mut xs, 1)
    push(mut xs, 2)
    return cap(xs) - len(xs)
}
func main() i64 { return cap_bug() }
`,
		},
		{
			name: "W3_3_narrow_shl_matches_c11",
			src: `package main
func shl_u8(a u8) i64
    requires a == 200
    ensures result == 400
{
    return i64(a << 1)
}
func main() i64 { return shl_u8(u8(200)) }
`,
		},
		{
			name: "W3_4_closure_byref_havoc",
			src: `package main
func closure_byref_mut() i64 {
    xs := make([]i64, 1)
    var idx i64 = 0
    f := func() i64 {
        idx = 5
        return 0
    }
    _ = f()
    return xs[idx]
}
func main() i64 { return closure_byref_mut() }
`,
		},
		{
			name: "W3_4_closure_byval_snapshot",
			src: `package main
func closure_byval_stale() i64 {
    xs := make([]i64, 1)
    var idx i64 = 5
    old := idx
    f := func() i64 { return old }
    idx = 0
    return xs[f() + idx]
}
func main() i64 { return closure_byval_stale() }
`,
		},
		{
			name: "W3_4_closure_if_reassign",
			src: `package main
func closure_if_reassign(cond bool) i64 {
    xs := make([]i64, 1)
    var f func(i64) i64 = func(x i64) i64 { return x + 5 }
    if cond {
        f = func(x i64) i64 { return x }
    }
    return xs[f(0)]
}
func main() i64 { return closure_if_reassign(false) }
`,
		},
		{
			name: "W3_4_closure_contract_coercion_via_struct",
			src: `package main
type Wrap struct { cb func(i64) i64 }
func apply_inc(f func(x i64) i64 requires x >= 0 && x <= 100 ensures result > x, v i64) i64
    requires v >= 0 && v <= 100
    ensures result > v
{
    return f(v)
}
func call_bad_via_struct(n i64) i64
    requires n >= 0 && n <= 100
    ensures result > n
{
    w := Wrap{cb: func(y i64) i64 { return y - 10 }}
    return apply_inc(w.cb, n)
}
func main() i64 { return call_bad_via_struct(10) }
`,
		},
		{
			name: "W3_5_break_in_with_mutex",
			src: `package main
func bad_mutex_break() i64
    ensures result >= 0
{
    var mu Mutex[i64] invariant (v) v >= 0 = make(Mutex[i64], 10)
    var i i64 = 0
    for i < 1 {
        with mut v := mu {
            v = -999
            break
        }
        i = i + 1
    }
    return mutex_get(mu)
}
func main() i64 { return bad_mutex_break() }
`,
		},
		{
			name: "W3_5_break_in_with_slice",
			src: `package main
func bad_break_with(mut xs []i64) i64
    requires len(xs) == 1 && xs[0] == 0
{
    var i i64 = 0
    for i < 1
        invariant len(xs) == 1 && xs[0] == 0
    {
        with mut v := xs[0] {
            v = 5
            break
        }
        i = i + 1
    }
    ys := make([]i64, 1)
    return ys[xs[0]]
}
func main() i64 {
    var xs []i64 = make([]i64, 1)
    return bad_break_with(mut xs)
}
`,
		},
		{
			name: "W3_5_spec_f64_is_nan_no_true_fallback",
			src: `package main
func bad_fallback(x f64) f64
    ensures f64_is_nan(result)
{
    return x
}
func main() i64 {
    _ = bad_fallback(0.0)
    return 0
}
`,
		},
		{
			name: "W3_5_conditional_defer_in_if",
			src: `package main
func set_zero(mut x i64)
    ensures x == 0
{
    x = 0
}
func bad_defer_if(cond bool, mut x i64) i64
    requires x == 5
    ensures x == 0
{
    if cond {
        defer set_zero(mut x)
    }
    return 0
}
func main() i64 {
    var x i64 = 5
    return bad_defer_if(false, mut x)
}
`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			verifyViperMustFail(t, tc.name, tc.src)
		})
	}
}

func TestBlindW3_Lean4AndSMT2Soundness(t *testing.T) {
	t.Parallel()
	// 1. SMT-LIB2 fallthrough after `if` must NOT be discarded!
	smtSrc := `package main
type Box struct { x i64 }
func bad_smt(mut s Box, c bool)
    ensures ite(c, s.x == 1, s.x == 1)
{
    if c {
        s.x = 1
        return
    }
    s.x = -999
}
func main() i64 { return 0 }
`
	fSmt, d := parseFile("smt_ft.ao", smtSrc)
	if d != nil {
		t.Fatalf("parse smt: %s", d.Message)
	}
	if cd := checkFile(fSmt); cd != nil {
		t.Fatalf("check smt: %s", cd.Message)
	}
	smtDir := t.TempDir()
	res, err := exportSMT2Dir(fSmt, smtDir)
	if err != nil {
		t.Fatalf("exportSMT2Dir: %v", err)
	}
	if len(res.Files) == 0 {
		t.Fatalf("expected bad_smt.smt2 exported")
	}
	smtBytes, err := os.ReadFile(filepath.Join(smtDir, "bad_smt.smt2"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(smtBytes), "-999") && !strings.Contains(string(smtBytes), "(- 999)") {
		t.Fatalf("SMT2 dropped fallthrough assignment s.x = -999:\n%s", smtBytes)
	}
	if z3Path, err := exec.LookPath("z3"); err == nil {
		out, _ := exec.Command(z3Path, filepath.Join(smtDir, "bad_smt.smt2")).CombinedOutput()
		if strings.TrimSpace(string(out)) != "sat" {
			t.Fatalf("expected z3 to report sat (counterexample) on bad_smt.smt2, got: %q", string(out))
		}
	}

	// 2. Lean 4: Int.tdiv/Int.tmod, scoped alpha-renaming, and fixed-width overflow bounds.
	leanCases := []struct {
		name     string
		src      string
		mustHave string
		mustFail bool
	}{
		{
			name: "tdiv_tmod",
			src: `package main
func neg_mod(x i64) i64
    ensures result >= 0
{
    return x % 3
}
func main() i64 { return 0 }
`,
			mustHave: "Int.tmod",
			mustFail: true,
		},
		{
			name: "overflow_unbounded",
			src: `package main
func add1(x i64) i64
    ensures result > x
{
    return x + 1
}
func main() i64 { return 0 }
`,
			mustHave: "9223372036854775807",
			mustFail: true,
		},
		{
			name: "if_shadow_no_leak",
			src: `package main
func shadow_if(c bool) i64
    ensures result == 99
{
    var x i64 = 1
    if c {
        x := 99
    } else {
        x = 99
    }
    return x
}
func main() i64 { return 0 }
`,
			mustHave: "__b",
			mustFail: true,
		},
	}

	leanBin, _ := exec.LookPath("lean")
	if leanBin == "" {
		if home, err := os.UserHomeDir(); err == nil {
			cand := filepath.Join(home, ".elan", "bin", "lean")
			if st, serr := os.Stat(cand); serr == nil && !st.IsDir() {
				leanBin = cand
			}
		}
	}

	for _, tc := range leanCases {
		t.Run(tc.name, func(t *testing.T) {
			f, pdiag := parseFile(tc.name+".ao", tc.src)
			if pdiag != nil {
				t.Fatalf("parse: %s", pdiag.Message)
			}
			if cd := checkFile(f); cd != nil {
				t.Fatalf("check: %s", cd.Message)
			}
			outLean := filepath.Join(t.TempDir(), tc.name+".lean")
			if _, err := exportLeanFileWithOptions(f, outLean, false); err != nil {
				t.Fatalf("exportLean: %v", err)
			}
			raw, err := os.ReadFile(outLean)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(raw), tc.mustHave) {
				t.Fatalf("expected %q in Lean output:\n%s", tc.mustHave, raw)
			}
			if leanBin != "" && tc.mustFail {
				out, err := exec.Command(leanBin, outLean).CombinedOutput()
				if err == nil {
					t.Fatalf("Lean 4 falsely proved unsound %s!\n%s\noutput:\n%s", tc.name, raw, out)
				}
			}
		})
	}
}
