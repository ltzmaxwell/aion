package main

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func countTemps(body []Stmt) int {
	n := 0
	for _, s := range body {
		switch x := s.(type) {
		case *VarDeclStmt:
			if strings.HasPrefix(x.Name, "tmp"+shadowMark) {
				n++
			}
		case *IfStmt:
			n += countTemps(x.Then) + countTemps(x.Else)
		case *WhileStmt:
			n += countTemps(x.Body)
		}
	}
	return n
}

func orderedMain(t *testing.T, body string) []Stmt {
	t.Helper()
	f := loadNamed(t, `package main

func inc(mut x i64) i64 {
	x = x + 1
	return x
}

func two(a i64, b i64) i64 {
	return a * 100 + b
}

func cut(mut xs []i64) i64 {
	xs = make([]i64, 0)
	return 7
}

func wr(mut p i64, v i64) i64 {
	p = v
	return v
}

func main() i64 {
	var x i64 = 1 _ = x
	var y i64 = 1
`+body+`
	return x + y
}
`)
	for _, fn := range f.Funcs {
		if fn.Name == "main" {
			return fn.Body
		}
	}
	t.Fatal("no main")
	return nil
}

func TestOrderEffectsOnlyOnConflict(t *testing.T) {
	cases := []struct {
		src  string
		want int
	}{
		{"print_i64(two(x, inc(mut x)))", 1},          // x is read, then changed
		{"print_i64(two(inc(mut x), x))", 1},          // changed, then read
		{"print_i64(two(y, inc(mut x)))", 0},          // unrelated
		{"print_i64(two(x, y) + two(y, x))", 0},       // nothing changes
		{"if x == 1 && inc(mut x) == 2 { y = 2 }", 0}, // && already orders its sides
		{"if y == 1 && two(x, inc(mut x)) == 102 { y = 2 }", 2},
		{"var xs []i64 = make([]i64, 3)\n\txs[2] = cut(mut xs)", 1},                   // the store comes last
		{"var xs []i64 = make([]i64, 3)\n\tprint_i64(wr(mut xs[1], cut(mut xs)))", 1}, // address taken last
		{"var xs []i64 = make([]i64, 9)\n\tprint_i64(xs[cut(mut xs)])", 1},            // index first, then the new xs
		{"while two(x, inc(mut x)) < 506 { y = y + 1 }", 1},
	}
	for _, c := range cases {
		if got := countTemps(orderedMain(t, c.src)); got != c.want {
			t.Errorf("%s: %d temporaries, want %d", c.src, got, c.want)
		}
	}
}

// Deep nesting must stay fast; asking twice per level would never finish.
func TestOrderEffectsDeepNesting(t *testing.T) {
	e := "x"
	for i := 0; i < 60; i++ {
		e = fmt.Sprintf("(%s + y)", e)
	}
	start := time.Now()
	orderedMain(t, "print_i64(two("+e+", inc(mut x)))")
	ix := "x"
	for i := 0; i < 40; i++ {
		ix = "xs[" + ix + "]"
	}
	orderedMain(t, "var xs []i64 = make([]i64, 3)\n\tprint_i64(two("+ix+", inc(mut x)))")
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("took %v", d)
	}
}

// Whole programs: each prints a value that depends on strict source order.
func TestOrderEffectsPrograms(t *testing.T) {
	t.Parallel()
	const lib = `package main

func inc(mut x i64) i64 {
	x = x + 1
	return x
}

func two(a i64, b i64) i64 {
	return a * 100 + b
}

func app(f func() i64, a i64) i64 {
	return f() * 100 + a
}

func gf(ghost g i64, a i64, b i64) i64
	requires g == 2
{
	return a * 100 + b
}

func show(n i64) i64 {
	print_str(i64_to_str(n) + ";")
	return n
}

func late() i64 {
	var x i64 = 1
	defer show(inc(mut x) + x)
	show(x)
	x = 10
	return x
}

func lateBlock(n i64) i64 {
	var x i64 = 0
	if n > 5 {
		defer show(two(x, inc(mut x)))
		x = 7
	}
	return x
}

func pick(mut x i64) i64 {
	switch 102 {
	case two(x, inc(mut x)):
		return 1
	case two(x, inc(mut x)):
		return 2
	default:
		return 3
	}
	return 4
}

func main() i64 {
	var x i64 = 1 _ = x
`
	cases := []struct{ name, body, want string }{
		{"defer", "show(late())", "1;22;10;"},
		{"defer_block", "show(lateBlock(6))", "708;7;"},
		{"closure_copy", "old := x\n\tshow(app(func() i64 { return old }, inc(mut x)))", "102;"},
		{"closure_variable", "old := x\n\tf := func() i64 { return old }\n\tshow(two(x, inc(mut x)) + f())", "103;"},
		{"ghost_arg", "ghost g := 1\n\tshow(gf(g + 1, x, inc(mut x)))", "102;"},
		{"switch_value", "show(pick(mut x))\n\tshow(x)", "1;2;"},
		{"user_tmp", "tmp__s1001 := 5\n\tshow(two(x, inc(mut x)) + tmp__s1001)", "107;"},
	}
	for _, c := range cases {
		out, rc := buildAndRunA2(t, "order_"+c.name, lib+"\t"+c.body+"\n\treturn 0\n}\n")
		if rc != 0 || out != c.want {
			t.Errorf("%s: rc=%d got %q, want %q", c.name, rc, out, c.want)
		}
	}
}

func TestSourceNamesKeepsUserNames(t *testing.T) {
	if got := sourceNames("mismatch in argument 1 of user__s3"); got != "mismatch in argument 1 of user__s3" {
		t.Fatalf("user name was shortened: %q", got)
	}
}
