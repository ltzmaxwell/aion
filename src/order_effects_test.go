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
	var x i64 = 1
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
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("took %v", d)
	}
}
