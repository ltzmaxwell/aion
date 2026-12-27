package go2ao

import "testing"

func TestMistakes(t *testing.T) {
	src := `package main

type num int

type box struct{ width, height int }

func other() string { return "x" }

func f(k int) int {
	n := k
	for i := 0; i < 3; i++ {
		s := other()
		if n > 1 {
			n = s // ERROR "cannot use"
		}
	}
	return n
}

func g() int {
	return missing // ERROR "undefined"
}

func h(b box) {
	switch b.width {
	case 1, 1: // ERROR "duplicate"
	}
	var c chan int = 1 // ERROR "cannot use"
	var n num = "a" // ERROR "cannot use"
	_ = make(map[int]int, -1) // ERROR "negative"
	x := 1
	_ = x // ERROR "nothing wrong here"
}
`
	want := []Mistake{
		{Line: 14, Go: "cannot use s (variable of type string) as int value in assignment",
			Aion:  "func other() str {\n    return \"x\"\n}\nfunc f(k i64) i64 {\n    var n = k\n    s := other()\n    n = s\n    return n\n}\nfunc main() {\n}\n",
			Right: "func other() str {\n    return \"x\"\n}\nfunc f(k i64) i64 {\n    n := k\n    s := other()\n    _ = s\n    return n\n}\nfunc main() {\n}\n"},
		{Line: 21, Go: "undefined: missing",
			Aion:  "func g() i64 {\n    return missing\n}\nfunc main() {\n}\n",
			Right: "func main() {\n}\n"},
		{Line: 26, Go: "duplicate case 1 (constant of type int) in expression switch",
			Aion:  "type box struct {\n    width i64\n    height i64\n}\nfunc h(b box) {\n    switch b.width {\n    case 1, 1:\n    }\n}\nfunc main() {\n}\n",
			Right: "type box struct {\n    width i64\n    height i64\n}\nfunc h(b box) {\n    switch b.width {\n    case 1:\n    }\n}\nfunc main() {\n}\n"},
		{Line: 28, Go: "cannot use 1 (untyped int constant) as chan int value in variable declaration", No: "channel"},
		{Line: 29, Go: `cannot use "a" (untyped string constant) as num value in variable declaration`,
			Aion: "func h() {\n    var n i64 = \"a\"\n    _ = n\n}\nfunc main() {\n}\n", Right: "func h() {\n}\nfunc main() {\n}\n"},
		{Line: 30, Go: "invalid argument: index -1 (constant of type int) must not be negative", No: "size for a map"},
		{Line: 32, No: "found by another part of the Go compiler"},
	}
	got := Mistakes("a.go", []byte(src))
	if len(got) != len(want) {
		t.Fatalf("%d mistakes, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("got  %+q\nwant %+q", got[i], want[i])
		}
	}
	if m := Mistakes("a.go", []byte("package main\n\nvar = 1 // ERROR \"syntax\"\n")); len(m) != 1 || m[0].No != "syntax error" {
		t.Errorf("syntax error: %+v", m)
	}
}
