package main

import (
	"os/exec"
	"strings"
	"testing"
)

// Tests in `package main` see the program next to them, and its main is not the runner's.
func TestRunnerCallsTheMainOfAProgram(t *testing.T) {
	t.Parallel()
	const prog = "package main\n\ntype T struct { main i64 }\n\nfunc twice(n i64) i64 { return n * 2 }\n\nfunc main() i64 {\n    t := T{main: 2}\n    return twice(t.main)\n}\n"
	const noMain = "package main\n\nfunc twice(n i64) i64 { return n * 2 }\n"
	script := "package main\n\nfunc helper() i64 { return 1 }\n\nfunc main() i64 { return helper() }\n"
	cases := []struct {
		name  string
		files map[string]string
		want  string
	}{
		{"calls main", map[string]string{"p.ao": prog, "p_test.ao": "func test_a() { assert(main() == 4) }\n"}, ""},
		{"calls main from a field", map[string]string{"p.ao": prog, "p_test.ao": "func test_a() {\n    t := T{main: main()}\n    assert(t.main == 4)\n}\n"}, ""},
		{"a variable hides it in one block", map[string]string{"p.ao": prog, "p_test.ao": "func test_a() {\n    if true {\n        main := 1\n        assert(main == 1)\n    }\n    assert(main() == 4)\n}\n"}, ""},
		{"calls another function", map[string]string{"p.ao": prog, "p_test.ao": "func test_a() { assert(twice(3) == 6) }\n"}, ""},
		{"no main to call", map[string]string{"p.ao": noMain, "p_test.ao": "func test_a() { assert(twice(2) == 4 && main() == 4) }\n"}, "main"},
		{"scripts side by side", map[string]string{"a.ao": script, "b.ao": script, "p_test.ao": "func helper() i64 { return 2 }\nfunc test_a() { assert(helper() == 2) }\n"}, ""},
		{"tests another package", map[string]string{"q.ao": "package q\n\nfunc One() i64 { return 1 }\n", "p_test.ao": "import \"../q\"\nfunc one() i64 { return 2 }\nfunc test_a() { assert(q.One() == 1 && one() == 2) }\n"}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tree := map[string]string{}
			for n, src := range tc.files {
				if strings.HasSuffix(n, "_test.ao") {
					src = "package main\n\n" + src
				}
				tree["q/"+n] = src
			}
			out, errOut, code := runAionc(t, writeTree(t, tree), "test", "q")
			all := out + errOut
			if tc.want == "" && code != 0 || tc.want != "" && (code == 0 || !strings.Contains(all, tc.want)) || strings.Contains(all, "main__prog") {
				t.Errorf("rc=%d, want %q in\n%s", code, tc.want, all)
			}
		})
	}
}

// Only the runtime's own report is a leak; a program may write that word itself.
func TestRunnerTellsItsLeakReportFromTheProgramsText(t *testing.T) {
	t.Parallel()
	const c = "#include <stdio.h>\n#include <stdint.h>\nint64_t say(int64_t n) { fprintf(stderr, \"aion leak detected: in the pipe\\nno leak\\n\"); return n; }\n"
	dir := writeTree(t, map[string]string{
		"say.c":       c,
		"p/p_test.ao": "package main\n\nextern \"C\" func say(n i64) i64\nfunc test_a() { assert(say(1) == 1) }\n",
	})
	out, errOut, code := runAionc(t, dir, "test", "--c-src", "say.c", "p")
	if code != 0 || strings.Contains(out+errOut, "Perceus") {
		t.Errorf("rc=%d\n%s%s", code, out, errOut)
	}
	ring := writeTree(t, map[string]string{
		"p/p_test.ao": "package main\n\ntype N struct { next Ref[N] }\nfunc test_a() {\n    var a = new(N{next: nil})\n    a.next = a\n}\n",
	})
	if out, errOut, code := runAionc(t, ring, "test", "p"); code == 0 || !strings.Contains(out+errOut, "Perceus RC leak") {
		t.Errorf("a real leak must fail: rc=%d\n%s%s", code, out, errOut)
	}
}

// A variable that only an `||`, `!` or `==>` clause names must be declared too.
func TestSMTDeclaresVariablesOfEveryClause(t *testing.T) {
	t.Parallel()
	z3, err := exec.LookPath("z3")
	if err != nil {
		t.Skip("no z3")
	}
	clauses := []struct{ ensures, want string }{
		{"s.x > 0 || result == n", "unsat"},
		{"!(s.x > 3 && n > 2) || result == n", "unsat"},
		{"(s.x > 5 ==> n > 0) || result == n", "unsat"},
		{"len(xs) > 3 || result == n", "unsat"},
		{"s.x * n > 3 || s.x / 2 > 3 || result == n", "unsat"},
		{"s.x > 0 || result == n + 1", "sat"},
		{"len(xs) > 3 || s.x == result", "sat"},
	}
	for _, tc := range clauses {
		src := "package main\ntype S struct { x i64 }\nfunc f(s S, xs []i64, n i64) i64\n    ensures " + tc.ensures + "\n{ return n }\nfunc main() i64 { return 0 }\n"
		f, d := parseFile("a.ao", src)
		if d == nil {
			d = checkFile(f)
		}
		if d != nil {
			t.Fatalf("%s: %+v", tc.ensures, d)
		}
		q, err := emitSMT(f)
		if err != nil {
			t.Fatalf("%s: emitSMT: %v", tc.ensures, err)
		}
		cmd := exec.Command(z3, "-in")
		cmd.Stdin = strings.NewReader(q)
		ans, _ := cmd.CombinedOutput()
		if strings.TrimSpace(string(ans)) != tc.want {
			t.Errorf("%s: z3 says %s, want %s\n%s", tc.ensures, ans, tc.want, q)
		}
	}
}

// Gno has no `print_i64` or `time_ms`: output that calls them does not compile.
func TestEmitGnoRefusesBuiltinsItCannotExpress(t *testing.T) {
	t.Parallel()
	for _, call := range []string{"print_i64(n)", "print_str(\"x\")", "_ = time_ms()", "_ = args_len()", "_ = flush_stdout()"} {
		dir := writeTree(t, map[string]string{"a.ao": "package main\nfunc f(n i64) i64 {\n    " + call + "\n    return n\n}\n"})
		out, errOut, code := runAionc(t, dir, "emit-gno", "a.ao")
		if code == 0 || !strings.Contains(errOut, "has no Gno equivalent") {
			t.Errorf("%s: rc=%d\n%s%s", call, code, out, errOut)
		}
	}
	// A main that only prints is left out; the rest still comes.
	prog := "package main\nfunc f(n i64) i64 { return n }\nfunc main() i64 {\n    print_i64(f(1))\n    return 0\n}\n"
	out, errOut, code := runAionc(t, writeTree(t, map[string]string{"a.ao": prog}), "emit-gno", "a.ao")
	if code != 0 || strings.Contains(out, "print_i64(") || !strings.Contains(out, "func f(") || !strings.Contains(out, "// main is left out") {
		t.Errorf("rc=%d\n%s%s", code, out, errOut)
	}
	prog = "package main\nfunc f(n i64) i64 { return main() }\nfunc main() i64 {\n    print_i64(1)\n    return 0\n}\n"
	if _, errOut, code := runAionc(t, writeTree(t, map[string]string{"a.ao": prog}), "emit-gno", "a.ao"); code == 0 {
		t.Errorf("a main that is called cannot be left out: %s", errOut)
	}
	own := "package main\nfunc print_twice(n i64) i64 { return n * 2 }\nfunc f(n i64) i64 { return print_twice(len(i64_to_str(n))) }\n"
	if out, errOut, code := runAionc(t, writeTree(t, map[string]string{"a.ao": own}), "emit-gno", "a.ao"); code != 0 {
		t.Errorf("rc=%d\n%s%s", code, out, errOut)
	}
}
