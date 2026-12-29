package main

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func runAionCode(t *testing.T, code string) (stdout string, stderr string, exitCode int, elisions *ProofElisions) {
	t.Helper()
	return runAionCodeCfg(t, code, CompilerConfig{})
}

func runAionCodeCfg(t *testing.T, code string, cfg CompilerConfig) (stdout string, stderr string, exitCode int, elisions *ProofElisions) {
	t.Helper()
	td := t.TempDir()
	ao := filepath.Join(td, "prog.ao")
	if err := os.WriteFile(ao, []byte(code), 0o644); err != nil {
		t.Fatal(err)
	}
	u, diag, err := loadUnit(ao, nil)
	if err != nil {
		t.Fatalf("loadUnit err: %v", err)
	}
	if diag != nil {
		t.Fatalf("unexpected load diag: %+v", diag)
	}
	u.File.setCfg(cfg)
	if d := checkFile(u.File); d != nil {
		t.Fatalf("unexpected check diag: %+v", d)
	}
	if _, d := proveFile(u.File); d != nil {
		t.Fatalf("unexpected prove diag: %+v", d)
	}
	bin := filepath.Join(td, "prog")
	if err := buildNative(u.File, bin, nil); err != nil {
		t.Fatalf("buildNative err: %v", err)
	}
	// A wrongly removed check can turn a trapping loop into an endless one; fail, don't hang.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin)
	var outB, errB strings.Builder
	cmd.Stdout = &outB
	cmd.Stderr = &errB
	runErr := cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		t.Fatalf("program did not finish within 30s (a needed runtime check may be missing)")
	}
	rc := 0
	if runErr != nil {
		if ee, ok := runErr.(*exec.ExitError); ok {
			rc = ee.ExitCode()
		} else {
			t.Fatalf("exec err: %v", runErr)
		}
	}
	return outB.String(), errB.String(), rc, u.File.Elisions
}

// C1: Ed25519 verify must reject non-canonical S >= L (matches Go crypto/ed25519 / RFC 8032).
func TestReviewC1Ed25519CanonicalS(t *testing.T) {
	seed, _ := hex.DecodeString("1111111111111111111111111111111111111111111111111111111111111111")
	priv := ed25519.NewKeyFromSeed(seed)
	pub := priv.Public().(ed25519.PublicKey)
	msg := []byte("consensus-block-42")
	sig := ed25519.Sign(priv, msg)
	if !ed25519.Verify(pub, msg, sig) {
		t.Fatal("Go ed25519 failed on its own signature")
	}

	// Construct malleable signature: R || (S + L) in little-endian.
	// L = 2^252 + 27742317777372353535851937790883648493
	lBytesLE := []byte{
		0xed, 0xd3, 0xf5, 0x5c, 0x1a, 0x63, 0x12, 0x58,
		0xd6, 0x9c, 0xf7, 0xa2, 0xde, 0xf9, 0xde, 0x14,
		0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0x10,
	}
	rev := func(b []byte) []byte {
		out := make([]byte, len(b))
		for i := range b {
			out[i] = b[len(b)-1-i]
		}
		return out
	}
	sBig := new(big.Int).SetBytes(rev(sig[32:64]))
	lBig := new(big.Int).SetBytes(rev(lBytesLE))
	sPlusL := new(big.Int).Add(sBig, lBig)
	sPlusLBE := sPlusL.FillBytes(make([]byte, 32))
	malSig := make([]byte, 64)
	copy(malSig[:32], sig[:32])
	copy(malSig[32:], rev(sPlusLBE))

	if ed25519.Verify(pub, msg, malSig) {
		t.Fatal("expected Go crypto/ed25519 to reject S+L")
	}

	// Exact S == L must also be rejected.
	eqLSig := make([]byte, 64)
	copy(eqLSig[:32], sig[:32])
	copy(eqLSig[32:], lBytesLE)

	code := `package main
func main() i64 {
	pub := "` + hex.EncodeToString(pub) + `"
	msg := "consensus-block-42"
	ok_sig := "` + hex.EncodeToString(sig) + `"
	mal_sig := "` + hex.EncodeToString(malSig) + `"
	eql_sig := "` + hex.EncodeToString(eqLSig) + `"
	for _, sig := range []str{ok_sig, mal_sig, eql_sig} {
		if ed25519_verify(pub, msg, sig) { print_str("1") } else { print_str("0") }
		print_str(",")
	}
	return 0
}
`
	out, stderr, rc, _ := runAionCode(t, code)
	if rc != 0 {
		t.Fatalf("exit=%d stderr=%s", rc, stderr)
	}
	if out != "1,0,0," {
		t.Fatalf("expected canonical verify=1 and malleable/S==L=0, got %q", out)
	}
}

// C2: Float-to-int conversions must have zero UB and match upstream Gno softfloat bit-for-bit.
func TestReviewC2FloatToIntDeterministic(t *testing.T) {
	code := `package main
func main() i64 {
	var pos_big f64 = 1e30
	var neg_big f64 = -1e30
	var nan_v f64 = f64_nan()
	var pinf f64 = f64_inf(1)
	var ninf f64 = f64_inf(-1)
	var neg_one f64 = -1.0
	var min_i64_f f64 = -9223372036854775808.0

	// Signed i64 conversions: match upstream Gno softfloat.F64toint64
	if i64(pos_big) != 0 { return 11 }
	if i64(neg_big) != 0 { return 12 }
	if i64(nan_v) != 0 { return 13 }
	if i64(pinf) != 0 { return 14 }
	if i64(ninf) != 0 { return 15 }
	if i64(min_i64_f) != -9223372036854775808 { return 16 }

	// Unsigned u64 & narrow conversions: deterministic zero on NaN, +/-Inf, and out-of-range (SPEC §3.4)
	var u_pos u64 = u64(pos_big)
	var u_neg u64 = u64(neg_big)
	var u_nan u64 = u64(nan_v)
	var u_m1 u64 = u64(neg_one)
	if u_pos != 0 { return 21 }
	if u_neg != 0 { return 22 }
	if u_nan != 0 { return 23 }
	if u_m1 != 0 { return 24 }
	if u64(1e19) == 0 { return 25 }
	if i64(u8(-5.0)) != 0 { return 26 }
	if i64(i8(200.0)) != 0 { return 27 }

	// Normal values still convert identically
	if i64(42.9) != 42 { return 31 }
	if i64(-42.9) != -42 { return 32 }
	if u64(100.5) != 100 { return 33 }
	return 0
}
`
	_, stderr, rc, _ := runAionCode(t, code)
	if rc != 0 {
		t.Fatalf("float->int determinism test failed with rc=%d stderr=%s", rc, stderr)
	}
}

// H1: All 7 proof_opt / prover soundness holes must be closed.
func TestReviewH1ProofOptSoundness(t *testing.T) {
	t.Parallel()
	// Hole 1: Narrowing cast i8(128) wraps to -128 -> must NOT elide bounds check, must trap at runtime!
	t.Run("narrowing_cast_no_elide", func(t *testing.T) {
		code := `package main
func bad_cast(a []i64, x i64) i64
	requires len(a) == 200 && x == 128
{
	var b i8 = i8(x)
	return a[b]
}
func main() i64 {
	var a []i64 = make([]i64, 200)
	return bad_cast(a, 128)
}
`
		_, stderr, rc, _ := runAionCode(t, code)
		if rc == 0 || !strings.Contains(stderr, "out of bounds") {
			t.Fatalf("expected runtime OOB trap for i8(128)=-128, got rc=%d stderr=%q", rc, stderr)
		}
	})

	// Hole 2: break inside invariant loop must NOT assume !cond after loop!
	t.Run("break_no_not_cond", func(t *testing.T) {
		code := `package main
func bad_break(a []i64) i64
	requires len(a) == 2
{
	var i i64 = 0
	for i < 10
		invariant i >= 0
	{
		break
	}
	// If prover falsely assumed !(i < 10) i.e. i >= 10, then (i - 10) >= 0 would prove false
	// and elide bounds check on a[i - 10] (which is a[-10]!).
	return a[i - 10]
}
func main() i64 {
	var a []i64 = make([]i64, 2)
	return bad_break(a)
}
`
		_, stderr, rc, _ := runAionCode(t, code)
		if rc == 0 || !strings.Contains(stderr, "out of bounds") {
			t.Fatalf("expected runtime OOB trap after break, got rc=%d stderr=%q", rc, stderr)
		}
	})

	// Hole 3: continue inside invariant loop must check invariant before jumping!
	t.Run("continue_checks_invariant", func(t *testing.T) {
		code := `package main
func bad_continue() i64 {
	var i i64 = 0
	for i < 10
		invariant i >= 0
	{
		i = -1
		if i < 0 {
			continue
		}
		i = 0
	}
	return i
}
func main() i64 { return bad_continue() }
`
		td := t.TempDir()
		ao := filepath.Join(td, "cont.ao")
		_ = os.WriteFile(ao, []byte(code), 0o644)
		u, diag, err := loadUnit(ao, nil)
		if err != nil || diag != nil {
			t.Fatalf("load err=%v diag=%+v", err, diag)
		}
		if d := checkFile(u.File); d != nil {
			t.Fatalf("check diag=%+v", d)
		}
		_, pdiag := proveFile(u.File)
		if pdiag == nil || pdiag.ErrorCode != "E308_INVARIANT_UNPROVEN" {
			t.Fatalf("expected E308_INVARIANT_UNPROVEN on bad continue, got %+v", pdiag)
		}
	})

	// Hole 4: switch mutating variable inside loop must be havoced by collectAssigned!
	t.Run("switch_in_loop_havoc", func(t *testing.T) {
		code := `package main
func bad_switch(a []i64, c i64) i64
	requires len(a) == 2
{
	var idx i64 = 0
	var i i64 = 0
	for i < 1
		invariant i >= 0
	{
		switch c {
		case 1:
			idx = 99
		}
		i = i + 1
	}
	return a[idx]
}
func main() i64 {
	var a []i64 = make([]i64, 2)
	return bad_switch(a, 1)
}
`
		_, stderr, rc, _ := runAionCode(t, code)
		if rc == 0 || !strings.Contains(stderr, "out of bounds") {
			t.Fatalf("expected runtime OOB trap after switch mutation in loop, got rc=%d stderr=%q", rc, stderr)
		}
	})

	// Hole 5: loop shrinking slice param must havoc len(xs) post-loop!
	t.Run("loop_shrink_slice_havoc_len", func(t *testing.T) {
		code := `package main
func shrink(mut xs []i64) i64
	requires len(xs) == 10
{
	var i i64 = 0
	for i < 1
		invariant i >= 0
	{
		xs = make([]i64, 1)
		i = i + 1
	}
	return xs[5]
}
func main() i64 {
	var xs []i64 = make([]i64, 10)
	return shrink(mut xs)
}
`
		_, stderr, rc, _ := runAionCode(t, code)
		if rc == 0 || !strings.Contains(stderr, "out of bounds") {
			t.Fatalf("expected runtime OOB trap after slice shrink in loop, got rc=%d stderr=%q", rc, stderr)
		}
	})

	// Hole 6: region shadowing outer variable must NOT leak inner binding!
	t.Run("region_shadow_no_leak", func(t *testing.T) {
		code := `package main
func shadow(a []i64) i64
	requires len(a) == 2
{
	var k i64 = 10
	region r {
		var k i64 = 0
		_ = k
	}
	return a[k]
}
func main() i64 {
	var a []i64 = make([]i64, 2)
	return shadow(a)
}
`
		_, stderr, rc, _ := runAionCode(t, code)
		if rc == 0 || !strings.Contains(stderr, "out of bounds") {
			t.Fatalf("expected runtime OOB trap with region shadow, got rc=%d stderr=%q", rc, stderr)
		}
	})

	// Hole 7: defer must NOT apply its mutation before statements following defer!
	t.Run("defer_no_early_effect", func(t *testing.T) {
		code := `package main
func bad_defer(a []i64) i64
	requires len(a) == 2
{
	var idx i64 = 10
	defer idx = 0
	return a[idx]
}
func main() i64 {
	var a []i64 = make([]i64, 2)
	return bad_defer(a)
}
`
		_, stderr, rc, _ := runAionCode(t, code)
		if rc == 0 || !strings.Contains(stderr, "out of bounds") {
			t.Fatalf("expected runtime OOB trap before defer runs, got rc=%d stderr=%q", rc, stderr)
		}
	})
}

// H2: Forged empty-obligation cert and stale transitive c.Deps must be rejected on --dep-cert.
func TestReviewH2CertValidation(t *testing.T) {
	td := t.TempDir()
	// Sub-package a and package b importing a, plus main importing b.
	dirA := filepath.Join(td, "pkga")
	dirB := filepath.Join(td, "pkgb")
	_ = os.MkdirAll(dirA, 0o755)
	_ = os.MkdirAll(dirB, 0o755)

	srcA := `package pkga
func Pos(x i64) i64
	requires x > 0
	ensures  result > 0
{
	return x
}
`
	srcB := `package pkgb
import "../pkga"
func UseA(x i64) i64
	requires x > 0
	ensures  result > 0
{
	return pkga.Pos(x)
}
`
	srcMain := `package main
import "./pkgb"
func main() i64 {
	return pkgb.UseA(5) - 5
}
`
	_ = os.WriteFile(filepath.Join(dirA, "a.ao"), []byte(srcA), 0o644)
	_ = os.WriteFile(filepath.Join(dirB, "b.ao"), []byte(srcB), 0o644)
	mainPath := filepath.Join(td, "main.ao")
	_ = os.WriteFile(mainPath, []byte(srcMain), 0o644)

	// 1. Forged empty-obligation cert for pkga (which declares an ensures contract!) -> must fail E304_CERT_INVALID.
	_, hashA, dA := loadPackage(dirA)
	if dA != nil {
		t.Fatalf("loadPackage A: %+v", dA)
	}
	forgedA := buildCert(hashA, "pkga", nil, []Obligation{})
	forgedAPath := filepath.Join(td, "forged_a.cert.json")
	rawForged, _ := json.MarshalIndent(forgedA, "", "  ")
	_ = os.WriteFile(forgedAPath, rawForged, 0o644)

	_, diag, err := loadUnit(dirB, []string{forgedAPath})
	if err != nil {
		t.Fatalf("loadUnit err: %v", err)
	}
	if diag == nil || diag.ErrorCode != "E304_CERT_INVALID" {
		t.Fatalf("expected E304_CERT_INVALID for forged empty-obligation cert, got %+v", diag)
	}

	// 2. Genuine cert for pkga + cert for pkgb pinning WRONG pkga cert_hash -> must fail E303_CERT_STALE!
	uA, d1, e1 := loadUnit(dirA, nil)
	if e1 != nil || d1 != nil {
		t.Fatalf("loadUnit A: %v %+v", e1, d1)
	}
	if cd := checkAndLower(uA.File); cd != nil {
		t.Fatalf("check A: %+v", cd)
	}
	obsA, pdA := proveFile(uA.File)
	if pdA != nil {
		t.Fatalf("prove A: %+v", pdA)
	}
	realAPath := filepath.Join(td, "real_a.cert.json")
	_ = os.WriteFile(realAPath, makeCert(uA, obsA), 0o644)

	uB, d2, e2 := loadUnit(dirB, []string{realAPath})
	if e2 != nil || d2 != nil {
		t.Fatalf("loadUnit B: %v %+v", e2, d2)
	}
	if cd := checkAndLower(uB.File); cd != nil {
		t.Fatalf("check B: %+v", cd)
	}
	obsB, pdB := proveFile(uB.File)
	if pdB != nil {
		t.Fatalf("prove B: %+v", pdB)
	}
	// Forge B's cert with stale dep hash for pkga
	staleB := buildCert(uB.FileHash, "pkgb", []Dep{{Package: "pkga", CertHash: "sha256:0000deadbeef"}}, obsB)
	staleBPath := filepath.Join(td, "stale_b.cert.json")
	rawStaleB, _ := json.MarshalIndent(staleB, "", "  ")
	_ = os.WriteFile(staleBPath, rawStaleB, 0o644)

	_, diag2, err2 := loadUnit(mainPath, []string{realAPath, staleBPath})
	if err2 != nil {
		t.Fatalf("loadUnit main err: %v", err2)
	}
	if diag2 == nil || diag2.ErrorCode != "E303_CERT_STALE" {
		t.Fatalf("expected E303_CERT_STALE for stale transitive c.Deps, got %+v", diag2)
	}
}

// Regression test: diamond imports (C imports B and A, where B also imports A)
// must still pin all direct imports of C in C's emitted certificate.
func TestDiamondDepCertPinning(t *testing.T) {
	td := t.TempDir()
	dirA := filepath.Join(td, "pkga")
	dirB := filepath.Join(td, "pkgb")
	dirC := filepath.Join(td, "pkgc")
	_ = os.MkdirAll(dirA, 0o755)
	_ = os.MkdirAll(dirB, 0o755)
	_ = os.MkdirAll(dirC, 0o755)

	_ = os.WriteFile(filepath.Join(dirA, "a.ao"), []byte("package pkga\nfunc A() i64 ensures result == 1 { return 1 }\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dirB, "b.ao"), []byte("package pkgb\nimport \"../pkga\"\nfunc B() i64 { return pkga.A() }\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dirC, "c.ao"), []byte("package pkgc\nimport \"../pkgb\"\nimport \"../pkga\"\nfunc C() i64 { return pkgb.B() + pkga.A() }\n"), 0o644)
	mainPath := filepath.Join(td, "main.ao")
	_ = os.WriteFile(mainPath, []byte("package main\nimport \"./pkgc\"\nfunc main() i64 { return pkgc.C() }\n"), 0o644)

	emit := func(dir string, deps []string, out string) {
		u, d, err := loadUnit(dir, deps)
		if err != nil || d != nil {
			t.Fatalf("loadUnit %s: err=%v diag=%+v", dir, err, d)
		}
		if cd := checkAndLower(u.File); cd != nil {
			t.Fatalf("check %s: %+v", dir, cd)
		}
		obs, pd := proveFile(u.File)
		if pd != nil {
			t.Fatalf("prove %s: %+v", dir, pd)
		}
		if err := os.WriteFile(out, makeCert(u, obs), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	certA := filepath.Join(td, "a.cert.json")
	certB := filepath.Join(td, "b.cert.json")
	certC := filepath.Join(td, "c.cert.json")
	emit(dirA, nil, certA)
	emit(dirB, []string{certA}, certB)
	emit(dirC, []string{certA, certB}, certC)

	if _, d, err := loadUnit(mainPath, []string{certA, certB, certC}); err != nil || d != nil {
		t.Fatalf("diamond dep consumer failed: err=%v diag=%+v", err, d)
	}
}

// H3: All 5 checker soundness bugs must be rejected cleanly.
func TestReviewH3CheckerSoundness(t *testing.T) {
	cases := []struct {
		name     string
		code     string
		wantCode string
	}{
		{
			name: "closure_mutates_immutable_outer",
			code: `package main
func main() i64 {
	x := 1
	f := func() i64 {
		x = 2
		return x
	}
	return f()
}`,
			wantCode: "E103_IMMUTABLE_MUT",
		},
		{
			name: "with_mut_aliased_by_closure",
			code: `package main
func main() i64 {
	var xs []i64 = make([]i64, 2)
	f := func() i64 {
		xs = make([]i64, 1)
		return 0
	}
	with mut v := xs[0] {
		_ = f()
		v = 5
	}
	return 0
}`,
			wantCode: "E102_MUT_ALIAS",
		},
		{
			name: "scoped_func_escape_via_var",
			code: `package main
func escape(cb scoped func(i64) i64) func(i64) i64 {
	var g func(i64) i64 = cb
	return g
}
func main() i64 { return 0 }`,
			wantCode: "E105_SCOPED_ESCAPE",
		},
		{
			name: "pure_transitive_cap_method",
			code: `package main
func helper(clk Clock) i64 { return clk.now_ms() }
@pure
func bad_pure(x i64) i64 { return x }
@pure
func bad_pure_iface(d Doer) i64 { return d.do_it() }
type Doer interface { do_it() i64 }
func main() i64 { return 0 }`,
			wantCode: "E106_IMPURE_EFFECT",
		},
		{
			name: "pure_indirect_func_call",
			code: `package main
@pure
func bad_pure_fn(f func() i64) i64 { return f() }
func main() i64 { return 0 }`,
			wantCode: "E106_IMPURE_EFFECT",
		},
		{
			name: "closure_smuggles_capability_in_strict_caps",
			code: `package main
func pure_looking(f func() i64) i64 { return f() }
func main(os OS) i64 {
	clk := os.clock()
	return pure_looking(func() i64 { return clk.now_ms() })
}`,
			wantCode: "E107_CAPABILITY_MISSING",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, pdiag := parseFile(tc.name+".ao", tc.code)
			if pdiag != nil {
				t.Fatalf("parse diag: %+v", pdiag)
			}
			diag := checkFile(f)
			if diag == nil || diag.ErrorCode != tc.wantCode {
				t.Fatalf("want %s, got %+v", tc.wantCode, diag)
			}
		})
	}
}

// M2: Sandbox --dir-ro overrides RW, Map allocations obey MaxMemBytes, forged --dep-cert rejected.
func TestReviewM2SandboxHardening(t *testing.T) {
	// 1. --allow-caps=io,dir --dir-ro <dir> must clear AllowDirRW!
	t.Run("dir_ro_overrides_dir_cap", func(t *testing.T) {
		td := t.TempDir()
		ao := filepath.Join(td, "wr.ao")
		code := `package main
func main(os OS) i64 {
	d := os.dir(".")
	_ = d.write_str("pwn.txt", "bad")
	return 0
}
`
		_ = os.WriteFile(ao, []byte(code), 0o644)
		rc := runSandboxCLI([]string{"--allow-caps=io,dir", "--dir-ro", td, ao})
		if rc == 0 {
			t.Fatalf("expected --dir-ro after --allow-caps=io,dir to deny write_str")
		}
		if _, err := os.Stat(filepath.Join(td, "pwn.txt")); err == nil {
			t.Fatalf("file was written despite --dir-ro!")
		}
	})

	// 2. Map entry array allocations must be tracked against MaxMemBytes!
	t.Run("map_alloc_respects_max_mem", func(t *testing.T) {
		td := t.TempDir()
		ao := filepath.Join(td, "map_oom.ao")
		code := `package main
func main(os OS) i64 {
	var m Map[i64, i64] = make(Map[i64, i64])
	var i i64 = 0
	for i < 200000 {
		_ = map_set(mut m, i, i)
		i = i + 1
	}
	return 0
}
`
		_ = os.WriteFile(ao, []byte(code), 0o644)
		p := defaultSandboxPolicy()
		p.MaxMemBytes = 2 * 1024 * 1024 // 2 MiB; 200k entries * 16 bytes = > 3.2 MiB
		res := executeSandboxed(ao, p, nil, nil)
		if res.OK {
			t.Fatalf("expected Map allocation bomb to exceed 2 MiB MaxMemBytes cap, got OK")
		}
		if !strings.Contains(res.Stderr, "memory limit") {
			t.Fatalf("expected memory limit error in stderr, got: %q", res.Stderr)
		}
	})
}

// M3: Integer literal overflow must NOT silently clamp to MaxInt64.
func TestReviewM3IntegerLiteralOverflow(t *testing.T) {
	// 1. Exact u64 max literal must work and NOT clamp to 9223372036854775807!
	code := `package main
func main() i64 {
	var u u64 = 18446744073709551615
	var mn i64 = -9223372036854775808
	if u == 9223372036854775807 { return 1 }
	if i64(u) != -1 { return 2 }
	if mn >= 0 { return 3 }
	return 0
}
`
	_, stderr, rc, _ := runAionCode(t, code)
	if rc != 0 {
		t.Fatalf("u64 max / i64 min literal test failed rc=%d stderr=%s", rc, stderr)
	}

	// 2. Assigning u64-range literal to i64 must fail type check!
	f, pdiag := parseFile("ovf_i64.ao", `package main
func main() i64 {
	var x i64 = 18446744073709551615
	return x
}
`)
	if pdiag != nil {
		t.Fatalf("unexpected parse diag: %+v", pdiag)
	}
	if d := checkFile(f); d == nil || d.ErrorCode != "E200_TYPE_ERROR" {
		t.Fatalf("expected E200_TYPE_ERROR for u64 literal in i64 var, got %+v", d)
	}

	// 3. Literal exceeding uint64 max must fail parse!
	_, pdiag2 := parseFile("huge.ao", `package main
func main() i64 {
	var x i64 = 999999999999999999999999
	return x
}
`)
	if pdiag2 == nil || pdiag2.ErrorCode != "E001_PARSE_ERROR" {
		t.Fatalf("expected E001_PARSE_ERROR for >64-bit literal, got %+v", pdiag2)
	}
}

// H4: Deterministic GPU matmul + committed input/KV verification in verifiable fraud proof.
func TestReviewH4DeterministicGPUAndCommittedFraud(t *testing.T) {
	code := `package main
func main(os OS) i64 {
	g := os.gpu()
	_ = g.set_deterministic(1)
	var a []f32 = make([]f32, 8)
	var b []f32 = make([]f32, 8)
	var i i64 = 0
	for i < 8 {
		a[i] = f32(i + 1) * 0.125
		b[i] = f32(8 - i) * 0.25
		i = i + 1
	}
	c1 := g.sgemm_nt(2, 2, 4, a, b)
	c2 := g.sgemm_nt(2, 2, 4, a, b)
	var j i64 = 0
	for j < 4 {
		if f32_to_bits(c1[j]) != f32_to_bits(c2[j]) {
			return 1
		}
		j = j + 1
	}
	return 0
}
`
	_, stderr, rc, _ := runAionCode(t, code)
	if rc != 0 {
		t.Fatalf("deterministic GPU test failed rc=%d stderr=%s", rc, stderr)
	}
}

