package main

import "testing"

// A number from a closure that is called at once holds nothing of the closure, so it may leave the block.
// A function from it may still use the block's variables.
func TestClosureResultLeavesBlock(t *testing.T) {
	const app = "func app(f scoped func(i64) i64, v i64) i64 { return f(v) }\n"
	for body, want := range map[string]string{
		"t = func() i64 { return t + 1 }()":                                                   "",
		"y := func() i64 { return t + 1 }()\n t = y":                                          "",
		"t = 1 + func() i64 { t = 5\n return t + 1 }()":                                       "",
		"t = app(func(x i64) i64 { return x + t }, 4)":                                        "",
		"xs = func() []i64 { return []i64{t} }()":                                             "",
		"var k i64 = 3\n f = func() i64 { k += 1\n return k }":                                "E105_SCOPED_ESCAPE",
		"var k i64 = 3\n f = func() func() i64 { return func() i64 { k += 1\n return k } }()": "E105_SCOPED_ESCAPE",
	} {
		src := app + "func main() {\n var t i64 = 1\n var xs []i64 = nil\n var f func() i64 = nil\n if t == 1 {\n" + body + "\n}\n _ = xs\n _ = f\n print_i64(t)\n}\n"
		f, d := parseFile("t.ao", src)
		if d == nil {
			d = monomorphizeFile(f)
		}
		if d == nil {
			d = checkFile(f)
		}
		got := ""
		if d != nil {
			got = d.ErrorCode
		}
		if got != want {
			t.Errorf("%s: got %q (%v), want %q", body, got, d, want)
		}
	}
}

// The body of a closure is no header, so a struct literal in it needs no parentheses.
func TestStructLiteralInClosureInHeader(t *testing.T) {
	runsWith(t, `type P struct { x i64 }
func main() i64 {
    if func(a i64) i64 {
        p := P{x: a}
        return p.x
    }(3) == 3 {
        print_i64(1)
    }
    for i := range func() []P { return []P{P{x: 1}, P{2}} }() { print_i64(i) }
    switch func() i64 { return P{x: 2}.x }() { case 2: print_i64(7) }
    return 0
}
`, "1017")
}
