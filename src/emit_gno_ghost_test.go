package main

import (
	"os/exec"
	"strings"
	"testing"
)

const ghostGnoSrc = `package main
type S struct {
    a i64
    b i64
} invariant (s) pos(s.a)
type E enum { A, B(i64) }
lemma zl(v i64) ensures v == v { }
pure ghost func pos(x i64) bool { return x >= 0 }
pure ghost func zp(v i64) i64 { return v }
ghost func zs(s S, v i64) { proof_assert(s.a == s.a) }
func two(v i64) (i64, i64) { return v, v + 1 }
func mid(v i64, ghost zn i64, w i64) i64 requires v < 1000 && w < 1000 { return v * 10 + w }
func alias(ghost zn i64, mut a Ref[S], ghost zm i64, mut b Ref[S]) i64 {
    a.a = 1
    b.a = 2
    return a.a
}
func (s S) get(ghost zn i64, k i64) i64 requires s.a < 1000 && k < 1000 { return s.a + k }
func loop(xs []i64, ghost zn i64) i64 ensures zp(result) == result {
    var sum = 0
    ghost var zi i64 = 0
    for _, x := range xs invariant zi == zi {
        ghost { zi = zi + 1 }
        zi = zi + 1
        sum = wrap_add(sum, x)
        proof_assert(zp(zi) == zi)
    }
    return sum
}
func body(v i64) i64 requires v > 0 && v < 100 {
    unread := v
    ghost var zg i64 = unread / 0
    zg = zp(zg)
    ghost var zv S = S{a: v, b: 2}
    zv.a = 3
    ghost var zx []i64 = []i64{1, 2}
    zx[0] = zg
    zs(zv, v)
    zl(v)
    defer zl(v)
    ghost { zq := zp(v) proof_assert(zq == v) }
    var n = 0
    zg, n = two(v)
    match E.B(n) {
        A => { zl(1) }
        B(zy) => { zl(zy) }
    }
    if n > 0 {
        ghost var n i64 = 7
        n = 8
        zl(n)
    }
    return mid(n, zg, S{a: 4, b: 5}.get(1, 2)) + loop([]i64{1, 2, 3}, zg)
}
func shared() i64 {
    var x = new(S{a: 1, b: 1})
    var y = new(S{a: 1, b: 1})
    return alias(1, mut x, 2, mut y)
}
func same(mut x Ref[S]) i64 requires !is_nil(x) {
    var y = x
    return alias(1, mut x, 2, mut y)
}
func again() i64 {
    var x = new(S{a: 1, b: 1})
    return same(mut x)
}
`

// Ghost code is left out of the Go text, as it is out of the native program.
func TestEmitGnoLeavesGhostOut(t *testing.T) {
	t.Parallel()
	gno, err := emitGnoWithOptions(compileAndParseForGnoTest(t, "m.ao", ghostGnoSrc), GnoEmitOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(gno, "\n") {
		for _, w := range []string{"zg", "zv", "zx", "zi", "zn", "zm", "zq", "zl(", "zp(", "zs("} {
			if strings.Contains(line, w) {
				t.Errorf("ghost code %q is in the output: %s", w, line)
			}
		}
	}
	for _, want := range []string{
		"// left out, it uses ghost code: invariant, line 5",
		"// left out, it uses ghost code: ensures, line 19",
		"// left out, it uses ghost code: invariant, line 22",
	} {
		if !strings.Contains(gno, want) {
			t.Errorf("the output does not say %q", want)
		}
	}
	const h = `package main

func main() {
	print(body(3), " ", shared(), " ")
	defer func() { print(recover().(string)) }()
	again()
}
`
	cmd := exec.Command("go", "run", "u.go", "h.go")
	cmd.Dir = writeTree(t, map[string]string{"u.go": gno, "h.go": h})
	const want = "52 1 exclusivity violation: aliased Ref[T] in call to alias"
	if out, err := cmd.CombinedOutput(); err != nil || string(out) != want {
		t.Fatalf("go run: %v, printed %q, want %q\n%s", err, out, want, gno)
	}
}

func TestGhostRunsNative(t *testing.T) {
	runsWith(t, ghostGnoSrc+"func main() { print_i64(body(3) * 10 + shared()) }\n", "521")
}

// The text for the prover keeps every ghost part.
func TestEmitGnoForProverKeepsGhost(t *testing.T) {
	t.Parallel()
	src := "package main\nlemma l(v i64) ensures v == v { }\nfunc f(v i64, ghost n i64) i64 requires n > 0 ensures result == v {\n u := v\n ghost var g i64 = n\n l(g)\n ghost { l(u) }\n return v }\n"
	gno, err := emitGnoWithOptions(compileAndParseForGnoTest(t, "m.ao", src), GnoEmitOptions{ForVerify: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"n > 0", "l(g)", "func l(", "g int64 = n"} {
		if !strings.Contains(gno, want) {
			t.Errorf("%q is missing:\n%s", want, gno)
		}
	}
	if strings.Contains(gno, "_ = u") {
		t.Errorf("a name that a ghost block reads counts as unread:\n%s", gno)
	}
}
