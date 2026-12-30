package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// nextDiags returns the next published diagnostics for path.
func nextDiags(h *lspTestHarness, path string) []LSPDiagnostic {
	h.t.Helper()
	uri := pathToURI(path)
	for m := range h.msgs {
		if m.Method != "textDocument/publishDiagnostics" {
			continue
		}
		var p LSPPublishDiagnosticsParams
		if err := json.Unmarshal(m.Params, &p); err != nil {
			h.t.Fatal(err)
		}
		if p.URI == uri {
			return p.Diagnostics
		}
	}
	h.t.Fatalf("server closed before sending diagnostics for %s", path)
	return nil
}

func openDoc(h *lspTestHarness, path, text string) {
	h.notify("textDocument/didOpen", map[string]any{
		"textDocument": map[string]any{"uri": pathToURI(path), "languageId": "aion", "version": 1, "text": text},
	})
}

func changeDoc(h *lspTestHarness, path, text string) {
	h.notify("textDocument/didChange", map[string]any{
		"textDocument":   map[string]any{"uri": pathToURI(path), "version": 2},
		"contentChanges": []map[string]any{{"text": text}},
	})
}

// The editor must report what `aionc check` reports: nothing on a program that
// check accepts, and the user's own names in what it does report.
func TestLSPDiagnosticsAgreeWithCheck(t *testing.T) {
	cases := []struct{ name, src, code, has string }{
		{"shadowed secret", `package main
func p(n i64) i64 { return n }
func main() i64 {
  @secret var k i64 = 5 _ = k
  var t i64 = 1
  if t == 1 {
    k := 7
    p(k)
  }
  return 0
}
`, "", ""},
		{"local closure hides a function", `package main
func add(a i64, b i64) i64 { return a + b }
func main() i64 {
  add := func(a str) i64 { return len(a) }
  print_i64(add("xyz"))
  return 0
}
`, "", ""},
		{"shadow with another type in a loop", `package main
func main() i64 {
  x := 1
  var i i64 = 0
  for i < 2 {
    x := "s"
    print_i64(len(x))
    i = i + 1
  }
  return x
}
`, "", ""},
		{"generic struct", `package main
type Pair[A, B] struct {
    first A
    second B
}
func main() i64 {
    p := Pair[str, i64]{first: "k", second: 21}
    print_i64(p.second)
    return 0
}
`, "", ""},
		{"generic function", `package main
func pick[T](a T, b T, first bool) T {
    if first { return a }
    return b
}
func main() i64 {
    print_str(pick[str]("a", "b", true))
    return pick[i64](0, 1, true)
}
`, "", ""},
		{"error on a shadowing name", `package main
func main() i64 {
  x := 1
  if x == 1 {
    x := "s"
    var n i64 = x
    print_i64(n)
  }
  return 0
}
`, "E", "x"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "a.ao")
			if err := os.WriteFile(path, []byte(tc.src), 0o644); err != nil {
				t.Fatal(err)
			}
			u, d, err := loadUnit(path, nil)
			if err != nil {
				t.Fatal(err)
			}
			if d == nil {
				d = checkFileEx(u.File, hasOSMain(u.File))
			}
			h := startTestLSP(t, dir)
			openDoc(h, path, tc.src)
			got := nextDiags(h, path)
			if tc.code == "" {
				if d != nil || len(got) != 0 {
					t.Fatalf("want no error; check: %v, editor: %+v", d, got)
				}
				return
			}
			if d == nil || len(got) != 1 || got[0].Code != d.ErrorCode {
				t.Fatalf("check: %v, editor: %+v", d, got)
			}
			if want := d.WithSourceNames().Message; !strings.HasPrefix(got[0].Message, want) || strings.Contains(got[0].Message, shadowMark) {
				t.Fatalf("editor says %q, check says %q", got[0].Message, want)
			}
		})
	}
}

// A dependency is lowered the same way as the open package.
func TestLSPDiagnosticsLowerImports(t *testing.T) {
	dir := writeTree(t, map[string]string{
		"box/box.ao": `package box
type Box[T] struct { V T }
func Get[T](b Box[T]) T { return b.V }
func Twice(n i64) i64 {
  m := n
  if n > 0 {
    m := "s"
    return len(m) + n
  }
  return m
}
`,
		"app/main.ao": `package main
import "../box"
func main() i64 {
  b := box.Box[i64]{V: box.Twice(1)}
  return box.Get[i64](b)
}
`,
	})
	path := filepath.Join(dir, "app", "main.ao")
	raw, _ := os.ReadFile(path)
	h := startTestLSP(t, dir)
	openDoc(h, path, string(raw))
	if got := nextDiags(h, path); len(got) != 0 {
		t.Fatalf("want no errors, got %+v", got)
	}
	_, se, code := runAionc(t, filepath.Join(dir, "app"), "run", "main.ao")
	if code != 2 {
		t.Fatalf("the program should run and return 2: rc=%d %s", code, se)
	}
}

// What the editor says must not depend on which files were opened before: a
// test file of a dependency once took the place of the dependency itself.
func TestLSPOpeningDependencyTestKeepsImports(t *testing.T) {
	dir := writeTree(t, map[string]string{
		"errs/errs.ao":      "package errs\ntype Fault struct { Code i64 }\nfunc None() Fault { return Fault{Code: 0} }\n",
		"errs/errs_test.ao": "package errs\nfunc test_none() { assert(None().Code == 0) }\n",
		"app/main.ao":       "package main\nimport \"../errs\"\nfunc main() i64 {\n  e := errs.None()\n  return e.Code\n}\n",
		"bad/bad.ao":        "package bad\nfunc F() i64 { return }}\n",
		"app/two.ao":        "package main\nimport \"../bad\"\nfunc main() i64 { return bad.F() }\n",
		"app/three.ao":      "package main\nimport \"../gone\"\nfunc main() i64 { return gone.F() }\n",
	})
	h := startTestLSP(t, dir)
	open := func(rel string) []LSPDiagnostic {
		path := filepath.Join(dir, rel)
		raw, _ := os.ReadFile(path)
		openDoc(h, path, string(raw))
		return nextDiags(h, path)
	}
	for _, rel := range []string{"errs/errs_test.ao", "app/main.ao", "errs/errs.ao", "app/main.ao"} {
		if got := open(rel); len(got) != 0 {
			t.Fatalf("%s: want no errors, got %+v", rel, got)
		}
	}
	if got := open("app/two.ao"); len(got) != 1 || got[0].Range.Start.Line != 1 || !strings.Contains(got[0].Message, "bad.ao:2:") {
		t.Fatalf("a broken import belongs on its import line, got %+v", got)
	}
	if got := open("app/three.ao"); len(got) != 1 || got[0].Code != "E307_PKG_INVALID" {
		t.Fatalf("a missing import must be reported, got %+v", got)
	}
}
