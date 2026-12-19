package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func compileAndElideSimd(t *testing.T, src string) (*File, string, ProofElisionStats) {
	t.Helper()
	f, err := parseFile("simd_unit.ao", src)
	if err != nil {
		t.Fatalf("parse failed: %s: %s", err.ErrorCode, err.Message)
	}
	if diag := checkFile(f); diag != nil {
		t.Fatalf("check failed: %s: %s", diag.ErrorCode, diag.Message)
	}
	if _, diag := proveFile(f); diag != nil {
		t.Fatalf("proveFile failed: %s: %s", diag.ErrorCode, diag.Message)
	}
	csrc, err2 := genC(f)
	if err2 != nil {
		t.Fatalf("genC failed: %v", err2)
	}
	return f, csrc, f.Elisions.Stats
}

func TestSimdPositiveElisionAndRestrict(t *testing.T) {
	src := `package main

func kernel_all(mut dst []u8, a []u8, fa []f32, ia []i32) i64
    requires len(dst) == len(a)
{
    n := len(dst)
    var i i64 = 0
    while i + 32 <= n
        invariant i >= 0
        invariant i <= n
        invariant len(dst) == n
    {
        v := simd_load_u8x32(a, i)
        simd_store_u8x32(mut dst, i, v)
        i = i + 32
    }
    var acc i64 = 0
    var j i64 = 0
    while j + 16 <= len(a)
        invariant j >= 0
        invariant j <= len(a)
    {
        v16 := simd_load_u8x16(a, j)
        acc = acc + simd_sum_u8x16(v16)
        j = j + 16
    }
    var k i64 = 0
    var fsum f32 = f32(0.0)
    while k + 4 <= len(fa)
        invariant k >= 0
        invariant k <= len(fa)
    {
        vf := simd_load_f32x4(fa, k)
        fsum = fsum + simd_hsum_f32x4(vf)
        k = k + 4
    }
    var m i64 = 0
    while m + 4 <= len(ia)
        invariant m >= 0
        invariant m <= len(ia)
    {
        vi := simd_load_i32x4(ia, m)
        acc = acc + simd_hsum_i32x4(vi)
        m = m + 4
    }
    if fsum > f32(0.0) {
        acc = acc + 1
    }
    return acc
}

func main() i64 {
    var d []u8 = make([]u8, 64)
    a := make([]u8, 64)
    fa := make([]f32, 8)
    ia := make([]i32, 8)
    return kernel_all(mut d, a, fa, ia)
}
`
	_, csrc, stats := compileAndElideSimd(t, src)
	if stats.SimdElided != 5 || stats.SimdKept != 0 {
		t.Fatalf("expected 5/5 SIMD elisions, got elided=%d kept=%d", stats.SimdElided, stats.SimdKept)
	}
	for _, want := range []string{
		"aion_simd_load_u8x32_unchecked(",
		"aion_simd_store_u8x32_unchecked(",
		"aion_simd_load_u8x16_unchecked(",
		"aion_simd_load_f32x4_unchecked(",
		"aion_simd_load_i32x4_unchecked(",
		"AionSliceU8* restrict v_dst",
	} {
		if !strings.Contains(csrc, want) {
			t.Fatalf("expected generated C to contain %q", want)
		}
	}
	// Read-only borrowed slice params must NOT have restrict (they may alias each other).
	if strings.Contains(csrc, "AionSliceU8 restrict v_a") {
		t.Fatalf("read-only slice parameter must not carry C11 restrict")
	}
}

func TestSimdNegativeOOBSoundnessTraps(t *testing.T) {
	cases := []struct {
		name string
		src  string
	}{
		{
			name: "load_u8x32_len31_oob",
			src: `package main
func main() i64 {
    b := make([]u8, 31)
    v := simd_load_u8x32(b, 0)
    return simd_sum_u8x32(v)
}
`,
		},
		{
			name: "load_u8x32_neg_pos",
			src: `package main
func main() i64 {
    b := make([]u8, 64)
    v := simd_load_u8x32(b, -1)
    return simd_sum_u8x32(v)
}
`,
		},
		{
			name: "load_f32x4_tail_oob",
			src: `package main
func main() i64 {
    b := make([]f32, 8)
    v := simd_load_f32x4(b, 5)
    if simd_hsum_f32x4(v) > f32(0.0) { return 1 }
    return 0
}
`,
		},
		{
			name: "load_str_u8x16_len15_oob",
			src: `package main
func main() i64 {
    s := "0123456789abcde"
    v := simd_load_str_u8x16(s, 0)
    return simd_sum_u8x16(v)
}
`,
		},
		{
			name: "store_u8x16_tail_oob",
			src: `package main
func main() i64 {
    var b []u8 = make([]u8, 32)
    z := simd_splat_u8x16(u8(7))
    return simd_store_u8x16(mut b, 17, z)
}
`,
		},
	}

	tmp := t.TempDir()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, csrc, stats := compileAndElideSimd(t, tc.src)
			if stats.SimdElided != 0 || stats.SimdKept != 1 {
				t.Fatalf("SOUNDNESS VIOLATION: %s expected SimdElided=0 SimdKept=1, got %d/%d",
					tc.name, stats.SimdElided, stats.SimdKept)
			}
			if strings.Contains(csrc, "_unchecked(") && strings.Contains(csrc, "aion_simd_") {
				// Ignore the helper definitions inside aionCSimdRuntime; check only aion_main.
				mainIdx := strings.Index(csrc, "static int64_t aion_main(")
				if mainIdx >= 0 && strings.Contains(csrc[mainIdx:], "_unchecked(") {
					t.Fatalf("SOUNDNESS VIOLATION: %s emitted _unchecked SIMD call in main", tc.name)
				}
			}
			bin := filepath.Join(tmp, tc.name+".bin")
			if err := buildNative(f, bin, nil); err != nil {
				t.Fatalf("buildNative(%s) failed: %v", tc.name, err)
			}
			out, err := exec.Command(bin).CombinedOutput()
			if err == nil {
				t.Fatalf("SOUNDNESS VIOLATION: %s OOB SIMD binary exited 0 instead of trapping! output=%q", tc.name, string(out))
			}
			if !strings.Contains(string(out), "bounds check failed") {
				t.Fatalf("expected bounds check failure message for %s, got: %q (err=%v)", tc.name, string(out), err)
			}
		})
	}
}

func TestSimdStoreRequiresMut(t *testing.T) {
	srcNoMut := `package main
func bad(b []u8) i64 {
    z := simd_splat_u8x16(u8(1))
    return simd_store_u8x16(b, 0, z)
}
func main() i64 { return 0 }
`
	f, err := parseFile("nomut.ao", srcNoMut)
	if err != nil {
		t.Fatalf("parse failed: %s: %s", err.ErrorCode, err.Message)
	}
	diag := checkFile(f)
	if diag == nil || diag.ErrorCode != "E103_IMMUTABLE_MUT" {
		t.Fatalf("expected E103_IMMUTABLE_MUT when omitting mut on simd_store, got %v", diag)
	}

	srcImmut := `package main
func bad(b []u8) i64 {
    z := simd_splat_u8x16(u8(1))
    return simd_store_u8x16(mut b, 0, z)
}
func main() i64 { return 0 }
`
	f2, err := parseFile("immut.ao", srcImmut)
	if err != nil {
		t.Fatalf("parse failed: %s: %s", err.ErrorCode, err.Message)
	}
	diag2 := checkFile(f2)
	if diag2 == nil || diag2.ErrorCode != "E103_IMMUTABLE_MUT" {
		t.Fatalf("expected E103_IMMUTABLE_MUT on immutable param in simd_store, got %v", diag2)
	}
}

func TestSimdNopanicSoundness(t *testing.T) {
	good := `package main
func ok_sum(b []u8) i64
    nopanic
{
    n := len(b)
    if n < 16 { return 0 }
    return simd_sum_u8x16(simd_load_u8x16(b, 0))
}
func main() i64 { return ok_sum(make([]u8, 16)) }
`
	f, err := parseFile("np_ok.ao", good)
	if err != nil {
		t.Fatalf("parse failed: %s: %s", err.ErrorCode, err.Message)
	}
	if diag := checkFile(f); diag != nil {
		t.Fatalf("check failed: %s: %s", diag.ErrorCode, diag.Message)
	}
	if _, diag := proveFile(f); diag != nil {
		t.Fatalf("expected proven nopanic SIMD function to pass proveFile, got: %s: %s", diag.ErrorCode, diag.Message)
	}
	if diag := refuseNopanic(f); diag != nil {
		t.Fatalf("expected proven nopanic SIMD function to pass refuseNopanic, got: %s: %s", diag.ErrorCode, diag.Message)
	}

	bad := `package main
func bad_sum(b []u8) i64
    nopanic
{
    return simd_sum_u8x16(simd_load_u8x16(b, 0))
}
func main() i64 { return bad_sum(make([]u8, 16)) }
`
	f2, err := parseFile("np_bad.ao", bad)
	if err != nil {
		t.Fatalf("parse failed: %s: %s", err.ErrorCode, err.Message)
	}
	if diag := checkFile(f2); diag != nil {
		t.Fatalf("check failed: %s: %s", diag.ErrorCode, diag.Message)
	}
	if _, diag := proveFile(f2); diag != nil {
		t.Fatalf("unexpected proveFile error: %s: %s", diag.ErrorCode, diag.Message)
	}
	diag := refuseNopanic(f2)
	if diag == nil || diag.ErrorCode != "E314_NOPANIC_UNPROVEN" {
		t.Fatalf("SOUNDNESS VIOLATION: unproven SIMD load inside nopanic function must be rejected with E314_NOPANIC_UNPROVEN, got: %v", diag)
	}
	_ = os.DevNull
}
