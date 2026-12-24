package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// checkText runs `aionc check` on src and returns what a person sees and the exit code.
func checkText(t *testing.T, src string, args ...string) (string, int) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "p.ao"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	out, errOut, code := runAionc(t, dir, append([]string{"check", "p.ao"}, args...)...)
	return out + errOut, code
}

const manyErrors = `package main

func one() i64 { return "a" }

func two() i64 {
    x := one(1)
    y := x + 1
    var z i64 = "b"
    if y > 0 {
        w := nosuch
    }
    print_i64(z)
    return "c"
}

func three() i64 { return 3 }

func main() i64 { return four() }
`

func TestCheckReportsEveryIndependentError(t *testing.T) {
	out, code := checkText(t, manyErrors)
	if code != 1 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	var lines []string
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		lines = append(lines, strings.SplitN(l, " ", 2)[0])
	}
	// y, z and the uses of them follow from x and z, so they are not reported.
	want := "p.ao:3:18: p.ao:6:10: p.ao:8:5: p.ao:13:5: p.ao:18:26:"
	if got := strings.Join(lines, " "); got != want {
		t.Fatalf("got  %s\nwant %s\n%s", got, want, out)
	}

	out, _ = checkText(t, manyErrors, "--json")
	n := 0
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		var d Diagnostic
		if err := json.Unmarshal([]byte(l), &d); err != nil || d.ErrorCode == "" {
			t.Fatalf("not one JSON object per line: %q %v", l, err)
		}
		n++
	}
	if n != 5 {
		t.Fatalf("%d JSON errors, want 5\n%s", n, out)
	}
	if more, _ := runMCPCheckProof(manyErrors, nil)["more"].([]Diagnostic); len(more) != 4 {
		t.Errorf("the MCP tool shows %d errors after the first, want 4", len(more))
	}
}

func TestCheckReportsEveryBrokenPromise(t *testing.T) {
	out, code := checkText(t, `package main

func add(a u8, b u8) i64
    ensures result < 510
{
    return i64(a) + i64(b)
}

func low(a u8) i64
    ensures result >= 1
{
    return i64(a)
}

func main() i64 { return add(1, 2) + low(3) }
`)
	if code != 1 || strings.Count(out, "[E302_POSTCONDITION_UNPROVEN]") != 2 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	for _, want := range []string{"for example a=255, b=255", "for example a=0"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
}

func TestErrorAfterAnErrorIsNotInvented(t *testing.T) {
	for name, src := range map[string]string{
		"a failed with block leaves no lock": `package main

type B struct { N i64 }

func main() i64 {
    var b B = B{N: 1}
    with mut c := b {
        c.N = "a"
    }
    b.N = 2
    return b.N
}
`,
		"a failed declaration": `package main

func main() i64 {
    x := nosuch(1)
    for x > 0 {
        x = x - 1
    }
    y := x
    return y
}
`,
		"a failed closure": `package main

func main() i64 {
    var n i64 = 0
    f := func(a i64) i64 { return "s" }
    n = f(2)
    return n
}
`,
		"what a failed function changes": `package main

type C struct { N i64 }

func (c mut C) Up() {
    c.N = 5
    need(0 - 1)
}

func need(k i64)
    requires k > 0
{
}

func main() i64 {
    var c C = C{N: 1}
    c.Up()
    var i i64 = 0
    for i < c.N
        invariant i <= 5
    {
        i = i + 1
    }
    return 0
}
`,
	} {
		t.Run(name, func(t *testing.T) {
			out, code := checkText(t, src)
			if code != 1 || strings.Count(strings.TrimSpace(out), "\n") != 0 {
				t.Fatalf("want one error, exit %d\n%s", code, out)
			}
		})
	}
}

func TestCheckStdImportWithoutModule(t *testing.T) {
	const src = "package main\n\nimport \"std/strings\"\n\nfunc main() i64 {\n    print_str(strings.ToUpper(\"a\"))\n    return 0\n}\n"
	if out, code := checkText(t, src); code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	// A package next to the program still needs its proof, or a module that keeps proofs.
	dir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(dir, "lib"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "lib", "lib.ao"), []byte("package lib\n\nfunc One() i64\n    ensures result == 1\n{\n    return 1\n}\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "p.ao"), []byte("package main\n\nimport \"./lib\"\n\nfunc main() i64 { return lib.One() }\n"), 0o644)
	if _, errOut, code := runAionc(t, dir, "check", "p.ao"); code != 1 || !strings.Contains(errOut, "E306_DEP_CERT_MISSING") {
		t.Fatalf("exit %d\n%s", code, errOut)
	}
}
