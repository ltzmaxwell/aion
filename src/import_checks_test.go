package main

import (
	"os"
	"path/filepath"
	"testing"
)

// Functions of an imported package need the same planned checks as the program's own.
func TestImportedPackageHasItsChecks(t *testing.T) {
	dir := t.TempDir()
	write := func(name, src string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("box/box.ao", `package box

type Box struct {
    N i64
} invariant (b) b.N >= 0

func (b mut Box) Add(n i64)
    requires n >= 0 && n < 1000 && b.N < 1000000
{
    b.N = b.N + n
}

func (b Box) Get() i64 { return b.N }

func Three(k i64) i64
    requires k >= 0 && k < 1000
{
    var b Box = Box{N: 0}
    b.N = k
    b.Add(2)
    return b.Get()
}

func Nil(k i64) i64 {
    var r Ref[Box] = nil
    if k > 0 { r = new(Box{N: k}) }
    return r.Get()
}

func First(@secret key []i64) i64 {
    raw := declassify(key)
    return raw[0]
}
`)
	run := func(call string) (string, int) {
		t.Helper()
		write("main.ao", "package main\n\nimport \"./box\"\n\nfunc main() i64 {\n    print_i64("+call+")\n    return 0\n}\n")
		out, _, code := runAionc(t, dir, "run", "main.ao")
		return out, code
	}
	for call, want := range map[string]string{
		"box.Three(3)":              "5",
		"box.Nil(4)":                "4",
		"box.First(make([]i64, 1))": "0",
	} {
		if out, code := run(call); code != 0 || out != want {
			t.Errorf("%s: want %q, got %q (exit %d)", call, want, out, code)
		}
	}
	for _, call := range []string{"box.Nil(0)", "box.First(make([]i64, 0))"} {
		if out, code := run(call); code == 0 {
			t.Errorf("%s must stop, got %q", call, out)
		}
	}
}
