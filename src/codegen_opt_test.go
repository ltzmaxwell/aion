package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCodegenOptPreservesExactTrapLineAndStackGuard(t *testing.T) {
	dir := t.TempDir()

	// 1. Mix non-trapping elided arithmetic with a trapping division on line 14:
	//    stack trace MUST still report exact line 14!
	src := `package main

func trigger_trap(xs []u8, denom i64) i64
    requires len(xs) == 4
{
    var i i64 = 0
    var acc i64 = 0
    for i < 4
        invariant i >= 0 && i <= 4
        invariant acc >= 0 && acc <= i * 255
    {
        var b u8 = xs[i]
        acc = acc + i64(b)
        i = i + 1
    }
    return acc / denom
}

func main() i64 {
    var xs []u8 = make([]u8, 4)
    xs[0] = u8(10)
    return trigger_trap(xs, 0)
}
`
	aoPath := filepath.Join(dir, "trap_line.ao")
	if err := os.WriteFile(aoPath, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	u, diag, err := loadUnit(aoPath, nil)
	if err != nil || diag != nil {
		t.Fatalf("loadUnit: err=%v diag=%+v", err, diag)
	}
	if cd := checkAndLower(u.File); cd != nil {
		t.Fatalf("checkAndLower: %+v", cd)
	}
	if _, pdiag := proveFile(u.File); pdiag != nil {
		t.Fatalf("proveFile: %+v", pdiag)
	}
	csrc, err := genC(u.File)
	if err != nil {
		t.Fatalf("genC: %v", err)
	}
	// Verify lazy GPU/crypto exclusion on plain programs
	if strings.Contains(csrc, "aion_cap_gpu_") || strings.Contains(csrc, "aion_ed25519_") {
		t.Fatalf("expected unused GPU/crypto runtimes to be omitted from generated C")
	}
	// Verify loop body omitted aion_trace_set_line(12LL..14LL)
	if strings.Contains(csrc, "aion_trace_set_line(12LL)") || strings.Contains(csrc, "aion_trace_set_line(13LL)") || strings.Contains(csrc, "aion_trace_set_line(14LL)") {
		t.Fatalf("expected proven non-trapping loop body statements to omit aion_trace_set_line")
	}
	// Verify trapping return on line 16 kept aion_trace_set_line(16LL)
	if !strings.Contains(csrc, "aion_trace_set_line(16LL)") {
		t.Fatalf("expected trapping division on line 16 to keep aion_trace_set_line(16LL)")
	}
	binPath := filepath.Join(dir, "trap_line")
	if err := buildNative(u.File, binPath, nil); err != nil {
		t.Fatalf("buildNative: %v", err)
	}
	out, runErr := exec.Command(binPath).CombinedOutput()
	if runErr == nil {
		t.Fatalf("expected division by zero trap, got exit 0")
	}
	outStr := string(out)
	if !strings.Contains(outStr, "division by zero") || !strings.Contains(outStr, "trap_line.ao:16 (trigger_trap)") || !strings.Contains(outStr, "trap_line.ao:22 (main)") {
		t.Fatalf("exact trap line lost in stack trace:\n%s", outStr)
	}
}

func TestBitmaskRangeProofSoundnessAndElision(t *testing.T) {
	dir := t.TempDir()

	// Positive: `i64(z & u64(4095))` is provably in [0, 4095], so indexing a 4096-element slice elides bounds.
	good := `package main

func read_masked(xs []i64, z u64) i64
    requires len(xs) == 4096
    ensures result >= 0 || result < 0
{
    var idx i64 = i64(z & u64(4095))
    return xs[idx]
}

func main() i64 {
    var xs []i64 = make([]i64, 4096)
    xs[4095] = 42
    var v i64 = read_masked(xs, u64(0xffffffffffffffff))
    assert(v == 42, "masked read")
    return 0
}
`
	goodPath := filepath.Join(dir, "good_mask.ao")
	if err := os.WriteFile(goodPath, []byte(good), 0o644); err != nil {
		t.Fatal(err)
	}
	u, diag, err := loadUnit(goodPath, nil)
	if err != nil || diag != nil {
		t.Fatalf("loadUnit good: err=%v diag=%+v", err, diag)
	}
	if cd := checkAndLower(u.File); cd != nil {
		t.Fatalf("checkAndLower good: %+v", cd)
	}
	if _, pdiag := proveFile(u.File); pdiag != nil {
		t.Fatalf("proveFile good: %+v", pdiag)
	}
	csrc, err := genC(u.File)
	if err != nil {
		t.Fatalf("genC good: %v", err)
	}
	if !strings.Contains(csrc, "AionSliceI64_get_unchecked(v_xs, v_idx)") {
		t.Fatalf("expected masked index bounds check to be elided")
	}
	goodBin := filepath.Join(dir, "good_mask")
	if err := buildNative(u.File, goodBin, nil); err != nil {
		t.Fatalf("buildNative good: %v", err)
	}
	if out, err := exec.Command(goodBin).CombinedOutput(); err != nil {
		t.Fatalf("good_mask run failed: %v\n%s", err, out)
	}

	// Negative soundness: negative mask `x & -1` MUST NOT be treated as >= 0; OOB trap must remain!
	bad := `package main

func read_neg_mask(xs []i64, x i64) i64
    requires len(xs) == 4
{
    var idx i64 = x & -1
    return xs[idx]
}

func main() i64 {
    var xs []i64 = make([]i64, 4)
    return read_neg_mask(xs, -2)
}
`
	badPath := filepath.Join(dir, "bad_mask.ao")
	if err := os.WriteFile(badPath, []byte(bad), 0o644); err != nil {
		t.Fatal(err)
	}
	u2, diag2, err := loadUnit(badPath, nil)
	if err != nil || diag2 != nil {
		t.Fatalf("loadUnit bad: err=%v diag=%+v", err, diag2)
	}
	if cd := checkAndLower(u2.File); cd != nil {
		t.Fatalf("checkAndLower bad: %+v", cd)
	}
	if _, pdiag := proveFile(u2.File); pdiag != nil {
		t.Fatalf("proveFile bad: %+v", pdiag)
	}
	csrc2, err := genC(u2.File)
	if err != nil {
		t.Fatalf("genC bad: %v", err)
	}
	if strings.Contains(csrc2, "AionSliceI64_get_unchecked(v_xs, v_idx)") {
		t.Fatalf("UNSOUND: negative mask x & -1 must NOT elide bounds check!")
	}
	badBin := filepath.Join(dir, "bad_mask")
	if err := buildNative(u2.File, badBin, nil); err != nil {
		t.Fatalf("buildNative bad: %v", err)
	}
	if out, runErr := exec.Command(badBin).CombinedOutput(); runErr == nil {
		t.Fatalf("expected OOB trap on negative mask index, got exit 0:\n%s", out)
	}
}

func TestCodegenOptPreservesInfiniteLoopAndSandboxTracing(t *testing.T) {
	dir := t.TempDir()
	// 1. Pure `for true` must emit compiler barrier to prevent C11 infinite-loop deletion UB.
	infSrc := `package main
func spin() i64 {
    var x i64 = 0
    for true {
        x = wrap_add(x, 1)
    }
    return x
}
func main() i64 { return 0 }
`
	p1 := filepath.Join(dir, "inf.ao")
	if err := os.WriteFile(p1, []byte(infSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	u1, diag1, err := loadUnit(p1, nil)
	if err != nil || diag1 != nil {
		t.Fatalf("loadUnit inf: err=%v diag=%+v", err, diag1)
	}
	// Make spin reachable via a non-executed branch in main
	infSrc2 := `package main
func spin(go_spin i64) i64 {
    var x i64 = 0
    if go_spin != 0 {
        for true {
            x = wrap_add(x, 1)
        }
    }
    return x
}
func main() i64 { return spin(0) }
`
	_ = u1
	if err := os.WriteFile(p1, []byte(infSrc2), 0o644); err != nil {
		t.Fatal(err)
	}
	u1, diag1, err = loadUnit(p1, nil)
	if err != nil || diag1 != nil {
		t.Fatalf("loadUnit inf2: err=%v diag=%+v", err, diag1)
	}
	if cd := checkAndLower(u1.File); cd != nil {
		t.Fatalf("checkAndLower inf2: %+v", cd)
	}
	csrc1, err := genC(u1.File)
	if err != nil {
		t.Fatalf("genC inf2: %v", err)
	}
	if !strings.Contains(csrc1, `__asm__ volatile("")`) {
		t.Fatalf("expected __asm__ volatile barrier inside pure `for true` loop to prevent C11 UB deletion")
	}

	// 2. Under a sandbox policy, loops must retain aion_trace_set_line so busy loops cannot be DCE'd.

	busySrc := `package main
func main(o OS) i64 {
    var x i64 = 0
    for x >= 0 {
        x = wrap_add(x, 1)
    }
    return 0
}
`
	p2 := filepath.Join(dir, "busy.ao")
	if err := os.WriteFile(p2, []byte(busySrc), 0o644); err != nil {
		t.Fatal(err)
	}
	u2, diag2, err := loadUnitIn(p2, nil, defaultSandboxPolicy())
	if err != nil || diag2 != nil {
		t.Fatalf("loadUnit busy: err=%v diag=%+v", err, diag2)
	}
	if cd := checkAndLowerCaps(u2.File, false); cd != nil {
		t.Fatalf("checkAndLower busy: %+v", cd)
	}
	csrc2, err := genC(u2.File)
	if err != nil {
		t.Fatalf("genC busy: %v", err)
	}
	if !strings.Contains(csrc2, "aion_trace_set_line(5LL)") {
		t.Fatalf("expected sandbox mode to retain aion_trace_set_line inside loops")
	}
}
