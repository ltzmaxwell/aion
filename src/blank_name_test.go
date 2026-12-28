package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const blankNames = `type E enum { A, B(i64) }
type S struct { x i64 }
type I interface { get(_ i64, _ str) i64 }
func (_ S) get(_ i64, _ str) i64 { return 7 }
func pick(_ i64, b i64, _ i64) i64 {
    f := func(_ i64, _ i64, c i64) i64 {
        _ = "s"
        return b + c
    }
    return f(1, 2, 3)
}
func arm(e E) i64 {
    match e {
        A => { return 0 }
        B(_) => {
            f := func(x i64) i64 {
                _ = x
                return x | 1
            }
            return f(4)
        }
    }
}
func f(a i64) i64 {
    var i I = S{x: a}
    return pick(9, a % 100, 9) * 100 + arm(E.B(a)) * 10 + i.get(1, "s")
}
`

// `_` is no variable: it may stand for many parameters, and a closure may assign to it.
func TestBlankName(t *testing.T) {
	runsWith(t, blankNames+"func main() { print_i64(f(1)) }\n", "457")

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "p.ao"), []byte(blankNames+"func main() { print_i64(f(1)) }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, errOut, code := runAionc(t, dir, "check", "p.ao"); code != 0 {
		t.Errorf("check: %s%s", out, errOut)
	}

	for _, src := range []string{
		"func f(_ i64) i64 { return _ }",
		"func f(_ i64) i64 requires _ > 0 { return 1 }",
		"func f() i64 { g := func(_ i64) i64 { return _ }\n return g(1) }",
		"type S struct { x i64 }\nfunc (_ S) f() i64 { return _.x }",
		"type E enum { A, B(i64) }\nfunc f(e E) i64 { match e { A => { return 0 } B(_) => { return _ } } }",
	} {
		d := r3Diag(src)
		if d == nil || d.ErrorCode != "E100_UNBOUND_VAR" || strings.Contains(messageText(d.Message), "__s") {
			t.Errorf("%s\nwant E100_UNBOUND_VAR, got %v", src, d)
		}
	}
}
