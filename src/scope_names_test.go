package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func loadNamed(t *testing.T, src string) *File {
	t.Helper()
	p := filepath.Join(t.TempDir(), "a.ao")
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	u, d, err := loadUnit(p, nil)
	if err != nil {
		t.Fatal(err)
	}
	if d != nil {
		t.Fatal(d.Error())
	}
	return u.File
}

// The inner `x` gets its own name, and its initialiser still reads the outer one.
func TestUniqueLocalNamesShadow(t *testing.T) {
	f := loadNamed(t, `package main

func main() i64 {
	x := 1
	if x == 1 {
		x := x + 10
		print_i64(x)
	}
	return x
}
`)
	body := f.Funcs[0].Body
	in := body[1].(*IfStmt).Then[0].(*VarDeclStmt)
	if in.Name != "x__s2" {
		t.Fatalf("inner name = %q", in.Name)
	}
	if got := in.Init.(*BinaryExpr).Left.(*IdentExpr).Name; got != "x" {
		t.Fatalf("initialiser reads %q, want the outer x", got)
	}
	if got := body[2].(*ReturnStmt).Value.(*IdentExpr).Name; got != "x" {
		t.Fatalf("return reads %q, want x", got)
	}
}

// A called local wins over a package function with the same name.
func TestUniqueLocalNamesCall(t *testing.T) {
	f := loadNamed(t, `package main

func add(a i64, b i64) i64 {
	return a + b
}

func main() i64 {
	add := func(a i64, b i64) i64 { return a * b }
	return add(3, 4)
}
`)
	for _, fn := range f.Funcs {
		if fn.Name != "main" {
			continue
		}
		if got := fn.Body[1].(*ReturnStmt).Value.(*CallExpr).Callee; got != "add__s2" {
			t.Fatalf("callee = %q, want the local", got)
		}
	}
}

// A name the user already took is not reused, and messages show source names.
func TestUniqueLocalNamesFreshAndMessages(t *testing.T) {
	f := loadNamed(t, `package main

func main() i64 {
	x__s2 := 7
	x := 1
	if x == 1 {
		x := 2
		print_i64(x)
	}
	return x__s2
}
`)
	if got := f.Funcs[0].Body[2].(*IfStmt).Then[0].(*VarDeclStmt).Name; got != "x__s3" {
		t.Fatalf("inner name = %q", got)
	}
	if got := sourceNames(`cannot assign to "x__s3"`); strings.Contains(got, "__s") {
		t.Fatalf("message still shows the internal name: %q", got)
	}
}
