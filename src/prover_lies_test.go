package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Each case plants a bug in the prover that makes it prove something false, and builds that compiler.
// The program must still stop where it should: the separate checker refuses the proof. With the
// checker's answer ignored the same bug does remove the check, so the case is a real one.
func TestCheckerCatchesALyingProver(t *testing.T) {
	if testing.Short() {
		t.Skip("builds compilers")
	}
	const inside = "func at(xs []i64, i i64) i64 requires i >= 0 && i <= len(xs) { return xs[i] }\n" +
		"func main() { print_i64(at(make_slice_i64(1), 1)) }"
	for _, c := range []struct{ name, file, old, new, src, stop string }{
		{"one too many", "prover.go", "return !li && lo.Sign() >= 0", "return !li && lo.Cmp(big.NewInt(-1)) >= 0", inside, "out of bounds"},
		{"bound off by one", "prover.go", "bound, ok := safeMul64(hi, -a)", "bound, ok := safeMul64(hi-1, -a)",
			`func at(xs []i64, i i64, j i64) i64 requires i >= 0 && j >= 0 && j <= 3 && i <= j && len(xs) == 3 { return xs[i] }
func main() { print_i64(at(make_slice_i64(3), 3, 3)) }`, "out of bounds"},
		{"product of negative bounds", "prover_nia.go", "&& loA > 0 && loB > 0 {", "{",
			`func at(xs []i64, x i64, y i64, z i64, w i64) i64
  requires x >= 0 && x <= 10 && y >= 0 && y <= 10 && z >= 0 && z <= 10 && w >= 0 && w <= 10
  requires x >= y && z >= w && len(xs) == 1
{ p := (x - y) * (z - w) return xs[p - 100] }
func main() { print_i64(at(make_slice_i64(1), 1, 1, 1, 1)) }`, "out of bounds"},
		{"remainder up to the divisor", "prover_nia.go", "at.Right.safeAdd(linConst(-1)); ok1", "at.Right.safeAdd(linConst(-2)); ok1",
			`func at(xs []i64, i i64, n i64) i64 requires i >= 0 && n >= 2 && len(xs) + 1 == n { return xs[i % n] }
func main() { print_i64(at(make_slice_i64(1), 1, 2)) }`, "out of bounds"},
		{"largest sum too small", "proof_opt.go", "rlo, rhi, rloInf, rhiInf = r.lin(sum, 0)", "rlo, rhi, rloInf, rhiInf = r.lin(sum, 0)\n\t\t\trhi = bigZero",
			`func add(a i64, b i64) i64 requires a >= 1 && b >= 1 { return a + b }
func main() { print_i64(add(9223372036854775807, 1)) }`, "overflow"},
		{"zero is not zero", "prover.go", "lo.Sign() > 0) || (!hinf && hi.Sign() < 0)\n}", "lo.Sign() >= 0) || (!hinf && hi.Sign() < 0)\n}",
			`func div(a i64, b i64) i64 requires a >= 0 && b >= 0 { return a / b }
func main() { print_i64(div(1, 0)) }`, "division by zero"},
		{"one branch forgotten", "prover_walk.go", "iv.hi = hi2\n", "iv.hi = hi1\n",
			`func at(xs []i64, up bool) i64 requires len(xs) == 1 { var i i64 = 1 if up { i = 0 } return xs[i] }
func main() { print_i64(at(make_slice_i64(1), false)) }`, "out of bounds"},
		{"a claim nobody tests", "prover.go", "return !li && lo.Sign() >= 0", "return !li && lo.Cmp(big.NewInt(-1)) >= 0",
			`func at(xs []i64, i i64) i64 requires i >= 0 && i <= len(xs) { proof_assert(i < len(xs)) return xs[i] }
func main() { print_i64(at(make_slice_i64(1), 1)) }`, "out of bounds"},
	} {
		c := c
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			prog := filepath.Join(t.TempDir(), "main.ao")
			if err := os.WriteFile(prog, []byte("package main\n"+c.src+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			run := func(bin string) string { out, _ := exec.Command(bin, "run", prog).CombinedOutput(); return string(out) }
			lie := planted(t, map[string][2]string{c.file: {c.old, c.new}})
			if out := run(lie); !strings.Contains(out, c.stop) {
				t.Errorf("the check is gone: %s", out)
			}
			if out, _ := exec.Command(lie, "check", "--report", prog).CombinedOutput(); strings.Contains(string(out), "separate checker): 0") {
				t.Errorf("the report does not say that a proof was refused:\n%s", out)
			}
			trust := [2]string{"if proven && confirmed {", "if proven {"}
			both := map[string][2]string{c.file: {c.old, c.new}, "prover.go": trust}
			if c.file == "prover.go" {
				both = map[string][2]string{c.file: {c.old + "\x00" + trust[0], c.new + "\x00" + trust[1]}}
			}
			if out := run(planted(t, both)); strings.Contains(out, c.stop) {
				t.Errorf("this bug removes no check, so the case shows nothing: %s", out)
			}
		})
	}
}

// planted builds the compiler with some text of its source replaced; \x00 parts several places.
func planted(t *testing.T, edits map[string][2]string) string {
	t.Helper()
	dir, replace := t.TempDir(), map[string]string{}
	for file, e := range edits {
		path, err := filepath.Abs(file)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		src, to := string(raw), strings.Split(e[1], "\x00")
		for i, from := range strings.Split(e[0], "\x00") {
			if strings.Count(src, from) != 1 {
				t.Fatalf("%s has %q %d times", file, from, strings.Count(src, from))
			}
			src = strings.Replace(src, from, to[i], 1)
		}
		replace[path] = filepath.Join(dir, file)
		if err := os.WriteFile(replace[path], []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	overlay, bin := filepath.Join(dir, "overlay.json"), filepath.Join(dir, "aionc")
	list, _ := json.Marshal(map[string]any{"Replace": replace})
	if err := os.WriteFile(overlay, list, 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("go", "build", "-overlay", overlay, "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return bin
}
