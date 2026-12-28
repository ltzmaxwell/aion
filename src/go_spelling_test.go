package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Imports may stand in a group, and the formatter writes it as gofmt does.
func TestImportGroup(t *testing.T) {
	const rest = "import \"std/hex\"\n\nfunc main() i64 {\n    print_str(strings.ToUpper(\"a\") + strconv.Itoa(3) + hex.Encode([]u8{10}))\n    return 0\n}\n"
	const want = "package main\n\nimport (\n    \"std/strings\"\n\n    \"std/strconv\" // numbers\n)\n" + rest
	runsWith(t, want, "A30a")
	got, diag := formatAionSource("p.ao", "package main\n\nimport(\n\"std/strings\"\n\n\"std/strconv\"    // numbers\n  )\n"+rest)
	if diag != nil || got != want {
		t.Errorf("%v\n%s", diag, got)
	}
}

func TestImportTwice(t *testing.T) {
	const rest = "func main() i64 {\n    print_str(strconv.Itoa(3))\n    return 0\n}\n"
	refusals(t, "package main\n\n", rest, [][2]string{
		{"import \"std/strconv\"\nimport \"std/strconv\"\n", "package \"strconv\" is already imported on line 3"},
		{"import (\n    \"std/strconv\"\n    \"std/hex\"\n    \"std/strconv\"\n)\n", "package \"strconv\" is already imported on line 4"},
		{"import \"std/strconv\"\nimport \"./strconv\"\n", "package \"strconv\" is already imported on line 3"},
	})
}

// Strings are written as in Go: its escapes, and text in back quotes (SPEC §1.2).
func TestStringSpelling(t *testing.T) {
	src := "package main\n\nconst HELP = `usage: \"x\"\n  \\n is two characters // no comment\n\n\tend`\n\n" + `func size(s str) i64 { return len(s) }

func main() i64 {
    print_str(HELP + "|")
    print_i64(size(` + "`a\nb`" + `))
    print_str(` + "`{\"k\": [1, 2]}`" + `[1:4])
    print_i64(len("\x00\xff\u00e9\U0001F600\101\a\b\f\v"))
    print_str("\x41\u00e9\101" + ` + "``" + `)
    if "a" < "b" && "a\x00" > "a" && !("b" <= "a") { print_str("!") }
    return 0
}
`
	const want = `usage: "x" \n is two characters // no comment end|3"k"13AéA!` // runsWith joins the lines
	runsWith(t, src, want)
	runsWith(t, strings.ReplaceAll(src, "\n", "\r\n"), want)

	path := filepath.Join(t.TempDir(), "p.ao")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, errOut, code := runAionc(t, filepath.Dir(path), "fmt", "p.ao"); code != 0 || out != src {
		t.Errorf("fmt changes the text: exit %d %s\n%s", code, errOut, out)
	}
}

// Structs are compared field by field, and `a, b := x, y` declares one name for each value.
func TestStructEqualAndSeveralValues(t *testing.T) {
	runsWith(t, `package main

type In struct { s str  f f64 }
type S struct { a i64  in In }
type R struct { v i64 }
type Holds struct { r Ref[R] }

func kind(s S) str {
    switch s {
    case S{a: 1, in: In{s: "x", f: 0.5}}: return "one"
    case S{a: 2, in: In{s: "", f: 0.0}}: return "two"
    default: return "none"
    }
}

func main() i64 {
    a, b := S{a: 1, in: In{s: "x", f: 0.5}}, S{a: 1, in: In{s: "x", f: 0.5}}
    if a == b { print_str("same ") }
    c := S{a: 1, in: In{s: "y", f: 0.5}}
    if a != c { print_str("differ ") }
    print_str(kind(b))
    print_str(kind(c))
    r := new(R{v: 1})
    h, k := Holds{r: r}, Holds{r: new(R{v: 1})}
    if h == (Holds{r: r}) && h != k { print_str(" refs") }
    x, y := 1, 2
    if true {
        x, z := y, x
        print_i64(x * 10 + z)
    }
    print_i64(x)
    return 0
}
`, "same differ onenone refs211")
	for body, want := range map[string]string{
		"a, b := 1, 2, 3": "2 names but 3 values",
		"p := P{v: []i64{1}}\n if p == p { return 1 }": "field P.v is []i64, which has no `==`",
	} {
		if d := r3Diag("package main\ntype P struct { v []i64 }\nfunc main() i64 {\n" + body + "\n return 0\n}\n"); d == nil || !strings.Contains(d.Message, want) {
			t.Errorf("%s: %v, want %s", body, d, want)
		}
	}
}
