package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func compileAndRunAion(t *testing.T, src string, disableProofOpt bool) (string, string, int, ProofElisionStats) {
	t.Helper()
	prev := noProofOptFlag
	noProofOptFlag = disableProofOpt
	defer func() { noProofOptFlag = prev }()

	tmp := t.TempDir()
	aoPath := filepath.Join(tmp, "prog.ao")
	binPath := filepath.Join(tmp, "prog")
	if err := os.WriteFile(aoPath, []byte(src), 0o644); err != nil {
		t.Fatalf("write ao: %v", err)
	}
	u, diag, err := loadUnit(aoPath, nil)
	if err != nil {
		t.Fatalf("loadUnit: %v", err)
	}
	if diag != nil {
		t.Fatalf("loadUnit diag: %+v", diag)
	}
	if d := checkFile(u.File); d != nil {
		t.Fatalf("checkFile diag: %+v", d)
	}
	_, d := proveFile(u.File)
	if d != nil {
		t.Fatalf("proveFile diag: %+v", d)
	}
	if err := buildNative(u.File, binPath, nil); err != nil {
		t.Fatalf("buildNative: %v", err)
	}
	var stats ProofElisionStats
	if u.File.Elisions != nil {
		stats = u.File.Elisions.Stats
	}
	cmd := exec.Command(binPath)
	var outBuf, errBuf strings.Builder
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err = cmd.Run()
	code := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else {
			t.Fatalf("exec failed: %v", err)
		}
	}
	return outBuf.String(), errBuf.String(), code, stats
}

func TestProofOptPositiveElisions(t *testing.T) {
	src := `package main

func dot_sum(xs []i64, ys []i64) i64
    requires len(xs) == len(ys)
{
    var acc i64 = 0
    var i i64 = 0
    for i < len(xs) {
        a := xs[i]
        b := ys[i]
        if a >= 0 && a <= 1000 && b >= 0 && b <= 1000 {
            prod := a * b
            if acc >= 0 && acc <= 1000000000 {
                acc = acc + prod
            }
        }
        i = i + 1
    }
    return acc
}

func safe_div_neg(x i64, d i64) i64
    requires x >= 0 && x <= 100000 && d >= 1 && d <= 100
{
    q := x / d
    r := x % d
    neg := -q
    return r - neg
}

func fill_and_sum(n i64) i64
    requires n >= 0 && n <= 1000
{
    var out []i64 = make([]i64, n)
    var i i64 = 0
    for i < n
        invariant i >= 0 && i <= n
    {
        out[i] = i * 2
        i = i + 1
    }
    var s i64 = 0
    var j i64 = 0
    for j < len(out) {
        if s >= 0 && s <= 1000000000 && out[j] >= 0 && out[j] <= 2000 {
            s = s + out[j]
        }
        j = j + 1
    }
    return s
}

func main() i64 {
    var a []i64 = make([]i64, 4)
    a[0] = 2
    a[1] = 3
    a[2] = 4
    a[3] = 5
    r1 := dot_sum(a, a)
    r2 := safe_div_neg(100, 7)
    r3 := fill_and_sum(10)
    print_i64(r1)
    print_i64(r2)
    print_i64(r3)
    return 0
}
`
	outOpt, errOpt, codeOpt, statsOpt := compileAndRunAion(t, src, false)
	if codeOpt != 0 {
		t.Fatalf("opt run failed (code=%d): stderr=%s", codeOpt, errOpt)
	}
	outBase, errBase, codeBase, statsBase := compileAndRunAion(t, src, true)
	if codeBase != 0 {
		t.Fatalf("base run failed (code=%d): stderr=%s", codeBase, errBase)
	}
	if outOpt != outBase {
		t.Fatalf("A/B output mismatch:\nopt:\n%s\nbase:\n%s", outOpt, outBase)
	}
	if statsBase.TotalElided() != 0 {
		t.Fatalf("expected 0 elisions with --no-proof-opt, got %+v", statsBase)
	}
	if statsOpt.BoundsElided < 4 {
		t.Fatalf("expected >=4 bounds elisions, got %+v", statsOpt)
	}
	if statsOpt.OverflowElided < 6 {
		t.Fatalf("expected >=6 overflow elisions, got %+v", statsOpt)
	}
	if statsOpt.DivModElided < 2 {
		t.Fatalf("expected >=2 divmod elisions, got %+v", statsOpt)
	}
	if statsOpt.InvariantsElided < 2 {
		t.Fatalf("expected >=2 invariant elisions, got %+v", statsOpt)
	}
	t.Logf("Phase 1 elision stats: %s", formatElisionReport(statsOpt, false))
}

func TestProofOptSoundnessTrapsPreserved(t *testing.T) {
	cases := []struct {
		name     string
		src      string
		wantTrap string
	}{
		{
			name: "oob_read",
			src: `package main
func main() i64 {
    xs := make([]i64, 3)
    var i i64 = 3
    return xs[i]
}`,
			wantTrap: "index out of bounds",
		},
		{
			name: "oob_write",
			src: `package main
func main() i64 {
    var xs []i64 = make([]i64, 3)
    var i i64 = 3
    xs[i] = 42
    return 0
}`,
			wantTrap: "index out of bounds",
		},
		{
			name: "i64_add_overflow",
			src: `package main
func add(a i64, b i64) i64 { return a + b }
func main() i64 {
    return add(9223372036854775807, 1)
}`,
			wantTrap: "integer overflow",
		},
		{
			name: "u8_add_overflow",
			src: `package main
func add8(a u8, b u8) u8 { return a + b }
func main() i64 {
    x := add8(u8(200), u8(100))
    return i64(x)
}`,
			wantTrap: "integer overflow",
		},
		{
			name: "i64_mul_overflow",
			src: `package main
func mul(a i64, b i64) i64 { return a * b }
func main() i64 {
    return mul(10000000000, 10000000000)
}`,
			wantTrap: "integer overflow",
		},
		{
			name: "div_by_zero",
			src: `package main
func div(a i64, b i64) i64 { return a / b }
func main() i64 {
    return div(10, 0)
}`,
			wantTrap: "division by zero",
		},
		{
			name: "int_min_div_neg1",
			src: `package main
func div(a i64, b i64) i64 { return a / b }
func main() i64 {
    minv := -9223372036854775807 - 1
    return div(minv, -1)
}`,
			wantTrap: "integer overflow",
		},
		{
			name: "int_min_neg",
			src: `package main
func neg(a i64) i64 { return -a }
func main() i64 {
    minv := -9223372036854775807 - 1
    return neg(minv)
}`,
			wantTrap: "integer overflow",
		},
		{
			name: "slice_shrunk_in_loop_not_elided",
			src: `package main
func main() i64 {
    var xs []i64 = make([]i64, 3)
    var i i64 = 0
    for i < len(xs) {
        xs = xs[1:len(xs)]
        v := xs[i]
        i = i + 1
        if v == 999 { return 1 }
    }
    return 0
}`,
			wantTrap: "index out of bounds",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, stderr, code, _ := compileAndRunAion(t, tc.src, false)
			if code == 0 {
				t.Fatalf("SOUNDNESS BUG: %s exited 0 instead of trapping with %q", tc.name, tc.wantTrap)
			}
			if !strings.Contains(stderr, tc.wantTrap) {
				t.Fatalf("%s trapped with unexpected stderr: %q (want %q)", tc.name, stderr, tc.wantTrap)
			}
		})
	}
}
