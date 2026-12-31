package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// Each case plants a bug in the prover that makes it prove something false, and builds that compiler.
// The program must still stop where it should: the separate checker refuses the proof. With the
// checker's answer ignored the same bug does remove the check, so the case is a real one.
func TestCheckerCatchesALyingProver(t *testing.T) {
	refused := regexp.MustCompile(`separate checker\): [1-9]`)
	if testing.Short() {
		t.Skip("builds compilers")
	}
	const inside = "func at(xs []i64, i i64) i64 requires i >= 0 && i <= len(xs) { return xs[i] }\n" +
		"func main() { print_i64(at(make_slice_i64(1), 1)) }"
	for _, c := range []struct{ name, file, old, new, src, stop string }{
		{"one too many", "internal/prover/prover.go", "return !li && lo.Sign() >= 0", "return !li && lo.Cmp(big.NewInt(-1)) >= 0", inside, "out of bounds"},
		{"bound off by one", "internal/prover/prover.go", "bound, ok := safeMul64(hi, -a)", "bound, ok := safeMul64(hi-1, -a)",
			`func at(xs []i64, i i64, j i64) i64 requires i >= 0 && j >= 0 && j <= 3 && i <= j && len(xs) == 3 { return xs[i] }
func main() { print_i64(at(make_slice_i64(3), 3, 3)) }`, "out of bounds"},
		{"product of negative bounds", "internal/prover/prover_nia.go", "&& loA > 0 && loB > 0 {", "{",
			`func at(xs []i64, x i64, y i64, z i64, w i64) i64
  requires x >= 0 && x <= 10 && y >= 0 && y <= 10 && z >= 0 && z <= 10 && w >= 0 && w <= 10
  requires x >= y && z >= w && len(xs) == 1
{ p := (x - y) * (z - w) return xs[p - 100] }
func main() { print_i64(at(make_slice_i64(1), 1, 1, 1, 1)) }`, "out of bounds"},
		{"remainder up to the divisor", "internal/prover/prover_nia.go", "at.Right.safeAdd(linConst(-1)); ok1", "at.Right.safeAdd(linConst(-2)); ok1",
			`func at(xs []i64, i i64, n i64) i64 requires i >= 0 && n >= 2 && len(xs) + 1 == n { return xs[i % n] }
func main() { print_i64(at(make_slice_i64(1), 1, 2)) }`, "out of bounds"},
		{"largest sum too small", "internal/prover/proof_opt.go", "rlo, rhi, rloInf, rhiInf = r.lin(sum, 0)", "rlo, rhi, rloInf, rhiInf = r.lin(sum, 0)\n\t\t\trhi = bigZero",
			`func add(a i64, b i64) i64 requires a >= 1 && b >= 1 { return a + b }
func main() { print_i64(add(9223372036854775807, 1)) }`, "overflow"},
		{"zero is not zero", "internal/prover/prover.go", "lo.Sign() > 0) || (!hinf && hi.Sign() < 0)\n}", "lo.Sign() >= 0) || (!hinf && hi.Sign() < 0)\n}",
			`func div(a i64, b i64) i64 requires a >= 0 && b >= 0 { return a / b }
func main() { print_i64(div(1, 0)) }`, "division by zero"},
		{"one branch forgotten", "internal/prover/prover_walk.go", "iv.hi = hi2\n", "iv.hi = hi1\n",
			`func at(xs []i64, up bool) i64 requires len(xs) == 1 { var i i64 = 1 if up { i = 0 } return xs[i] }
func main() { print_i64(at(make_slice_i64(1), false)) }`, "out of bounds"},
		{"a claim nobody tests", "internal/prover/prover.go", "return !li && lo.Sign() >= 0", "return !li && lo.Cmp(big.NewInt(-1)) >= 0",
			`func at(xs []i64, i i64) i64 requires i >= 0 && i <= len(xs) { proof_assert(i < len(xs)) return xs[i] }
func main() { print_i64(at(make_slice_i64(1), 1)) }`, "out of bounds"},
		{"an invariant at a break", "internal/prover/prover.go", "return !li && lo.Sign() >= 0", "return !li && lo.Cmp(big.NewInt(-1)) >= 0",
			`func at(xs []i64, n i64) i64 requires n >= 0 && n <= len(xs) && len(xs) == 1 {
  var i i64 = 0
  while true invariant i >= 0 && i < len(xs) { i = n break }
  return xs[i]
}
func main() { print_i64(at(make_slice_i64(1), 1)) }`, "out of bounds"},
		{"the rule of a missing value", "internal/prover/prover.go", "return !li && lo.Sign() >= 0", "return !li && lo.Cmp(big.NewInt(-1)) >= 0",
			`type Pos struct { x i64 } invariant (p) p.x >= 1
func f(m Map[str, Pos], xs []i64) i64 { v := map_get(m, "a") if v.x < len(xs) { return xs[v.x - 1] } return 7 }
func main() {
  var m Map[str, Pos] = make(Map[str, Pos])
  print_i64(f(m, make_slice_i64(1)))
}`, "out of bounds"},
		{"a struct rule", "internal/prover/prover.go", "return !li && lo.Sign() >= 0", "return !li && lo.Cmp(big.NewInt(-1)) >= 0",
			`type Pos struct { x i64 } invariant (p) p.x >= 1
func f(n i64) Pos requires n >= 0 { return Pos{x: n} }
func main() { print_i64(f(0).x) }`, "struct invariant of Pos failed"},
		{"value: a sum that wraps", "internal/prover/prover.go", "return a.safeAdd(b)\n", "return a.add(b), true\n",
			`func f(x i64) i64 requires x >= -1 && x <= -1 { y := (x + 9223372036854775807) + 1 return y + 1 }
func main() { print_i64(f(-1)) }`, "integer overflow"},
		{"a wrong shift", "internal/prover/prover_eval.go", "return is(linConst(a.k >> uint(s)))", "return is(linConst(a.k >> uint(s+1)))",
			`func at(xs []i64) i64 requires len(xs) == 2 { var v i64 = 4 return xs[v >> 1] }
func main() { print_i64(at(make_slice_i64(2))) }`, "out of bounds"},
		{"value: different values taken for one", "internal/prover/prover.go", "return linEqual(a, b)", "return !linEqual(a, b)",
			`func at(xs []i64, up bool) i64 requires len(xs) == 1 { var i i64 = 1 if up { i = 0 } return xs[i] }
func main() { print_i64(at(make_slice_i64(1), false)) }`, "out of bounds"},
		{"value: a comparison read wrongly", "internal/prover/prover.go", "dn, ok := safeSubLin(c, a)", "dn, ok := safeSubLin(c.add(linConst(-1)), a)",
			`func at(xs []i64, i i64) i64 { if i >= 0 && i <= len(xs) { return xs[i] } return 7 }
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
			// A refused value is unknown, so there is no proof left to refuse.
			if out, _ := exec.Command(lie, "check", "--report", prog).CombinedOutput(); !strings.HasPrefix(c.name, "value: ") && !refused.Match(out) {
				t.Errorf("the report does not say that a proof was refused:\n%s", out)
			}
			trust := [2]string{"if proven && confirmed && !p.shaken {\x00!proofcheck.Result(x.Op, numOf(a), numOf(b), numOf(res))\x00 && proofcheck.Same(numOf(a), numOf(b))\x00!proofcheck.Compares(op, numOf(a), numOf(c), numOf(cs[0].L), cs[0].op)",
				"if proven {\x00false\x00\x00false"}
			both := map[string][2]string{c.file: {c.old, c.new}, "internal/prover/prover.go": trust}
			if c.file == "internal/prover/prover.go" {
				both = map[string][2]string{c.file: {c.old + "\x00" + trust[0], c.new + "\x00" + trust[1]}}
			}
			if out := run(planted(t, both)); strings.Contains(out, c.stop) {
				t.Errorf("this bug removes no check, so the case shows nothing: %s", out)
			}
		})
	}
}

// A proof too large for the checker leaves checks in the program; it never makes a program refused.
func TestUnconfirmedProofsRefuseNothing(t *testing.T) {
	for _, src := range []string{
		"func f(x u64) i64 { t := x >> 63 if t > 1 { return 10 / 0 } return 2 }\nfunc main() { print_i64(f(3)) }",
		`func f(a i64, b i64, c i64, d i64) i64
  requires a >= 0 && a <= 9 && b >= 0 && b <= 9 && c >= 0 && c <= 9 && d >= 0 && d <= 9
{ s := a + b + c + d p := s * s q := p * p t := q * q if t < 0 { return 10 / 0 } return 2 }
func main() { print_i64(f(1, 1, 1, 1)) }`,
	} {
		bin := planted(t, nil)
		prog := filepath.Join(t.TempDir(), "main.ao")
		if err := os.WriteFile(prog, []byte("package main\n"+src+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if out, _ := exec.Command(bin, "run", prog).CombinedOutput(); strings.TrimSpace(string(out)) != "2" {
			t.Errorf("got %s", out)
		}
	}
}

// The checks in nearmiss.ao that can really fail stay, and the others go.
func TestNearMissesStay(t *testing.T) {
	dir := filepath.Join("..", "eval", "mutation", "nearmiss")
	src, err := os.ReadFile(filepath.Join(dir, "nearmiss.ao"))
	if err != nil {
		t.Fatal(err)
	}
	sum := func(re, text string) (a, b int) {
		for _, m := range regexp.MustCompile(re).FindAllStringSubmatch(text, -1) {
			x, _ := strconv.Atoi(m[1])
			y, _ := strconv.Atoi(m[2])
			a, b = a+x, b+y
		}
		return a, b
	}
	may, all := sum(`// (\d+) of (\d+) may go`, string(src))
	out, _ := exec.Command(planted(t, nil), "check", "--report-elided", dir).CombinedOutput()
	gone, seen := sum(`=(\d+)/(\d+)`, string(out))
	if all-may < 100 || gone != may || seen != all {
		t.Errorf("%d of %d checks removed, want %d of %d:\n%s", gone, seen, may, all, out)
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
		if err := os.MkdirAll(filepath.Dir(replace[path]), 0o755); err != nil {
			t.Fatal(err)
		}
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
