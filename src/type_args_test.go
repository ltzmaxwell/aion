package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Every use of type arguments on a name that is not generic is reported, wherever it stands.
func TestTypeArgsOnNonGeneric(t *testing.T) {
	dir := t.TempDir()
	write := func(name, src string) {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("box/box.ao", `package box

type P struct { A i64 }
type G[T] struct { A T }
enum E { A, B(i64) }
func F(x i64) i64 { return x + 1 }
func Id[T](x T) T { return x }
`)
	const head = `package main

import "box"

func f(x i64) i64 { return x + 1 }
func two(x i64) (i64, i64) { return x, x }
func gen[T](x T) i64 { return f(1) }
`
	run := func(body string) (string, int) {
		write("p.ao", head+body)
		out, errOut, code := runAionc(t, dir, "run", "p.ao")
		return out + errOut, code
	}

	for _, c := range []struct{ body, want string }{
		{"print_i64(box.F[str](3))", `"box.F" is not generic; remove [str]`},
		{"print_i64(box.P[str]{A: 1}.A)", `"box.P" is not generic`},
		{"match box.E.A { box.E[str].A => {} B(n) => { print_i64(n) } }", `"box.E" is not generic`},
		{"e := box.E[str].A\n    match e { A => {} B(n) => { print_i64(n) } }", `"box.E" is not generic`},
		{"a, b := two[str](3)\n    print_i64(a + b)", `"two" is not generic`},
		{"defer print_i64[str](3)", `"print_i64" is not generic`},
		{"for f[4](1) > 5 {}", `"f" is not generic; remove [4]`},
		{"xs := make[str]([]i64, 3)\n    print_i64(len(xs))", `"make" is not generic`},
		{"g := func(x i64) i64 { return f[box.G[i64]](x) }\n    print_i64(g(1))", `"f" is not generic; remove [box.G[i64]]`},
		{"print_i64(nosuch[str](3))", `undefined function "nosuch"`},
	} {
		out, code := run("func main() i64 {\n    " + c.body + "\n    return 0\n}\n")
		if plain := strings.ReplaceAll(out, "`", ""); code == 0 || !strings.Contains(plain, c.want) {
			t.Errorf("%s: exit code %d, want %q, got:\n%s", c.body, code, c.want, out)
		}
	}

	out, code := run(`func main() i64 {
    fs := []box.P{box.P{A: 4}}
    i := 0
    match Option[i64].Some(box.Id[i64](fs[i].A)) {
        Option[i64].Some(n) => { print_i64(n + gen[str]("a") + box.G[i64]{A: 1}.A) }
        Option[i64].None => {}
    }
    return 0
}
`)
	if code != 0 || strings.TrimSpace(out) != "7" {
		t.Errorf("real generics: exit code %d, got:\n%s", code, out)
	}
}
