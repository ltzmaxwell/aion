package main

import "testing"

// cap needs no ticket, is allowed in @pure code, and is never negative.
func TestCapIsPureAndNeverNegative(t *testing.T) {
	t.Parallel()
	src := `package main
@pure func room(xs []i64) i64 { return cap(xs) - len(xs) }
func main(os OS) i64 {
    d := os.dir(".")
    b := d.mmap_bytes("a.ao")
    assert(len(b) > 0)
    assert(cap(b) == len(b))
    var f f64 = 0.5 + f64(cap(b)) _ = f
    u := u64(cap(b))
    assert(u > 0)
    assert(room(make([]i64, 2)) >= 0)
    return 0
}
`
	for _, args := range [][]string{{"run", "a.ao"}, {"run", "--strict-caps", "a.ao"}} {
		if out, errOut, code := runAionc(t, writeTree(t, map[string]string{"a.ao": src}), args...); code != 0 {
			t.Errorf("%v: rc=%d %s%s", args, code, out, errOut)
		}
	}
	kernel := "package main\n@kernel\nfunc k(mut out []i64, n i64)\n    requires n >= 0 && len(out) >= n\n{\n    var i = 0\n    for i < n {\n        out[i] = cap(out)\n        i = i + 1\n    }\n}\nfunc main() i64 { return 0 }\n"
	if _, _, code := runAionc(t, writeTree(t, map[string]string{"a.ao": kernel}), "check", "a.ao"); code == 0 {
		t.Error("a kernel has no capacity to ask for")
	}
}
