package main

import (
	"bytes"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func runProofOptTrapCheck(t *testing.T, name, src, wantStderr string) {
	t.Helper()
	f, diag := parseFile(name, src)
	if diag != nil {
		t.Fatalf("parseFile %s: %s", name, diag.Message)
	}
	if diag := checkFile(f); diag != nil {
		t.Fatalf("checkFile %s: %s", name, diag.Message)
	}
	if _, diag := proveFile(f); diag != nil {
		t.Fatalf("proveFile %s: %s", name, diag.Message)
	}
	if f.Elisions == nil {
		t.Fatalf("expected Elisions populated by proveFile")
	}
	bin := filepath.Join(t.TempDir(), "prog")
	if err := buildNative(f, bin, nil); err != nil {
		t.Fatalf("buildNative %s: %v", name, err)
	}
	cmd := exec.Command(bin)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	if err == nil {
		t.Fatalf("%s: expected runtime trap containing %q, but binary exited 0 (elided safety check!)\noutput: %s", name, wantStderr, out.String())
	}
	if !strings.Contains(out.String(), wantStderr) {
		t.Fatalf("%s: expected trap output containing %q, got:\n%s", name, wantStderr, out.String())
	}
}

func assertNotProvenFn(t *testing.T, name, src, fnName string) {
	t.Helper()
	f, diag := parseFile(name, src)
	if diag != nil {
		t.Fatalf("parseFile %s: %s", name, diag.Message)
	}
	if diag := checkFile(f); diag != nil {
		t.Fatalf("checkFile %s: %s", name, diag.Message)
	}
	obs, diag := proveFile(f)
	if diag != nil {
		// Statically refuted (e.g. E302_POSTCONDITION_UNPROVEN) is even stronger than unknown.
		return
	}
	for _, ob := range obs {
		if ob.Fn == fnName && ob.Kind == "ensures" && ob.Status == "proven" {
			t.Fatalf("%s: false ensures on %q was unsoundly marked proven: %+v", name, fnName, ob)
		}
	}
}

func TestBlindR2B1_C1_01_DivMinInt64OverflowElision(t *testing.T) {
	src := `package main

func boom_div_min(x i64, a i64) i64
	requires x >= 0
{
	var m i64 = -9223372036854775807 - 1
	b := x + m
	return a / b
}

func main() i64 {
	var m i64 = -9223372036854775807 - 1
	return boom_div_min(9223372036854775807, m)
}
`
	runProofOptTrapCheck(t, "c1_01.ao", src, "integer overflow")
}

func TestBlindR2B1_C1_02_AddFactEqMinInt64(t *testing.T) {
	srcFalse := `package main

func prove_false_eq(x i64, y i64) i64
	requires x + (-9223372036854775807 - 1) == y
	ensures 0 == 1
{
	return 0
}
`
	assertNotProvenFn(t, "c1_02_false.ao", srcFalse, "prove_false_eq")

	srcTrap := `package main

func ub_sub_min(x i64, y i64) i64 {
	var m i64 = -9223372036854775807 - 1
	if x == 0 && x + m == y {
		return y - 1
	}
	return 0
}

func main() i64 {
	var m i64 = -9223372036854775807 - 1
	return ub_sub_min(0, m)
}
`
	runProofOptTrapCheck(t, "c1_02_trap.ao", srcTrap, "integer overflow")
}

func TestBlindR2B1_C1_03_CountingLoopMinInt64(t *testing.T) {
	srcFalse := `package main

func prove_false_loop() i64
	ensures result >= 0
{
	var i i64 = -9223372036854775807 - 1
	for i < -9223372036854775807 {
		i = i + 1
		break
	}
	return i
}
`
	assertNotProvenFn(t, "c1_03_false.ao", srcFalse, "prove_false_loop")

	srcOOB := `package main

func oob_skipped_branch() i64 {
	var i i64 = -9223372036854775807 - 1
	for i < -9223372036854775807 - 1 {
		i = i + 1
	}
	var idx i64 = 0
	if i <= 0 {
		idx = 1000
	}
	xs := make([]i64, 1)
	return xs[idx]
}

func main() i64 {
	return oob_skipped_branch()
}
`
	runProofOptTrapCheck(t, "c1_03_oob.ao", srcOOB, "out of bounds")
}

func TestBlindR2B1_C1_04_NarrowIntStructLitAndReturn(t *testing.T) {
	srcRet := `package main

func narrow_ret(big i64) i8
	requires big == 255
	ensures result == 255
{
	return i8(big)
}
`
	assertNotProvenFn(t, "c1_04_ret.ao", srcRet, "narrow_ret")

	srcMultiRet := `package main

func narrow_multi(big i64) (i8, i64)
	requires big == 255
	ensures r0 == 255
{
	return i8(big), 0
}
`
	assertNotProvenFn(t, "c1_04_multi.ao", srcMultiRet, "narrow_multi")

	srcStruct := `package main

type Small struct {
	idx i8
}

func oob_struct_narrow(big i64) i64
	requires big == 255
{
	p := Small{idx: i8(big)}
	xs := make([]i64, 300)
	return xs[p.idx]
}

func main() i64 {
	return oob_struct_narrow(255)
}
`
	runProofOptTrapCheck(t, "c1_04_struct.ao", srcStruct, "out of bounds")
}

func TestBlindR2B1_C1_05_WithStmtShadowAndMutSummary(t *testing.T) {
	srcShadow := `package main

func oob_with_shadow() i64 {
	var v i64 = 0 _ = v
	var bad i64 = 1000
	xs := make([]i64, 1)
	with mut v := bad {
		return xs[v]
	}
	return 0
}

func main() i64 {
	return oob_with_shadow()
}
`
	runProofOptTrapCheck(t, "c1_05_shadow.ao", srcShadow, "out of bounds")

	srcFieldSum := `package main

type Box struct {
	idx i64
}

func tweak(mut s Box) i64 {
	s.idx = 0
	with mut v := s.idx {
		v = 1000
		return 0
	}
	return 0
}

func main() i64 {
	var s = Box{idx: 0}
	_ = tweak(mut s)
	xs := make([]i64, 1)
	return xs[s.idx]
}
`
	runProofOptTrapCheck(t, "c1_05_fieldsum.ao", srcFieldSum, "out of bounds")
}

func TestBlindR2B1_C1_06_MatchArmBindingShadow(t *testing.T) {
	src := `package main

type Opt enum {
	None
	Some(i64)
}

func oob_match_shadow(o Opt) i64 {
	var x i64 = 0 _ = x
	xs := make([]i64, 1)
	match o {
		Some(x) => {
			return xs[x]
		}
		None => {
			return 0
		}
	}
	return 0
}

func main() i64 {
	return oob_match_shadow(Opt.Some(1000))
}
`
	runProofOptTrapCheck(t, "c1_06_match.ao", src, "out of bounds")
}

func TestBlindR2B1_C1_07_U64MixedUnifyAndShr63(t *testing.T) {
	src := `package main

func oob_u64_shr63(a u64, b u8) i64 {
	idx := i64(((a + u64(b)) >> 63) * 1000)
	xs := make([]i64, 1)
	return xs[idx]
}

func main() i64 {
	var half u64 = 9223372036854775807
	var big u64 = half + half + 1
	var z u8 = 0
	return oob_u64_shr63(big, z)
}
`
	runProofOptTrapCheck(t, "c1_07_u64.ao", src, "out of bounds")
}

func TestBlindR2B1_C1_08_IndexAndUnaryNegMutEffects(t *testing.T) {
	srcIdx := `package main

func clear_x(mut x i64) i64
	ensures result == 0
{
	x = 0
	return 0
}

func oob_index_mut() i64 {
	xs := make([]i64, 1)
	var x i64 = 1000
	return xs[x - (clear_x(mut x) + x)]
}

func main() i64 {
	return oob_index_mut()
}
`
	runProofOptTrapCheck(t, "c1_08_idx.ao", srcIdx, "out of bounds")

	srcIdxAssign := `package main

func clear_x(mut x i64) i64
	ensures result == 0
{
	x = 0
	return 0
}

func oob_index_assign_mut() i64 {
	var xs []i64 = make([]i64, 1)
	var x i64 = 1000
	xs[x] = clear_x(mut x)
	return xs[0]
}

func main() i64 {
	return oob_index_assign_mut()
}
`
	runProofOptTrapCheck(t, "c1_08_idx_assign.ao", srcIdxAssign, "out of bounds")

	srcNeg := `package main

func clear_x(mut x i64) i64
	ensures result == 0
{
	x = 0
	return 0
}

func ub_unary_neg() i64 {
	var x i64 = -9223372036854775807 - 1
	return -(x - (clear_x(mut x) + x))
}

func main() i64 {
	return ub_unary_neg()
}
`
	runProofOptTrapCheck(t, "c1_08_neg.ao", srcNeg, "integer overflow")
}
