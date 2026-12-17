package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const gnoRulesHarness = `package main

import "fmt"

func print_i64(v int64) { fmt.Print(v) }
func print_str(s string) { fmt.Print(s) }
func try(f func()) {
	defer func() { fmt.Printf(" => %%v\n", recover()) }()
	f()
}
func main() {
%s}
`

var unusedVar = regexp.MustCompile(`(?m)^\t+var (\w+) .* = .*$`)

// runGnoRules runs f for each body; a nil result is a clear refusal.
func runGnoRules(t *testing.T, src, body string) ([]string, error) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "m.ao")
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	if d := checkAndProve(t, p); d != nil {
		return nil, fmt.Errorf("%s", d.Message)
	}
	gno, err := emitGnoWithOptions(compileAndParseForGnoTest(t, "m.ao", src), GnoEmitOptions{})
	if err != nil {
		return nil, err
	}
	gno = unusedVar.ReplaceAllString(gno, "$0\n_ = $1") // Go refuses a variable that is never read
	dir := writeTree(t, map[string]string{"u.go": gno, "h.go": fmt.Sprintf(gnoRulesHarness, body)})
	cmd := exec.Command("go", "run", "u.go", "h.go")
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go run: %v\n%s\n%s\n%s", err, out, src, gno)
	}
	return strings.Split(strings.TrimSuffix(string(out), "\n"), "\n"), nil
}

// The cases of TestStructRulesRun in runnable Gno: the same stop, or a clear refusal.
func TestStructRulesInGno(t *testing.T) {
	t.Parallel()
	// Not about rules: Gno output gives methods a pointer receiver, so a struct cannot be boxed.
	// Rule arithmetic is 64-bit in Gno.
	want := map[string]string{"boxed": "", "exact arithmetic": "integer overflow"}
	ran := 0
	for _, tc := range ruleCases {
		w, special := want[tc.name]
		if special && w == "" {
			continue
		}
		head := ruleHead
		if !strings.Contains(tc.body, "spoil") {
			head = strings.Replace(head, "func spoil(mut v i64) { v = neg() }\n", "", 1)
		}
		src := head + strings.Replace(tc.body, "func main()", "func prog()", 1) + "\n"
		got, err := runGnoRules(t, src, "\ttry(func() { prog() })\n")
		if err != nil {
			if !strings.Contains(err.Error(), "is unsupported in Gno lowering") && !strings.Contains(err.Error(), "struct invariant of "+tc.want) {
				t.Errorf("%s: unclear refusal: %v", tc.name, err)
			}
			continue
		}
		ran++
		if !special {
			w = "<nil>"
			if tc.want != "" {
				w = "struct invariant of " + tc.want
			}
		}
		out, stop, _ := strings.Cut(strings.Join(got, "\n"), " => ")
		if !strings.HasPrefix(stop, w) || tc.want == "" && !special && strings.TrimSpace(out) != tc.out {
			t.Errorf("%s: got %q stop %q, want %q stop %q", tc.name, out, stop, tc.out, w)
		}
	}
	if ran < 30 {
		t.Errorf("only %d cases ran", ran)
	}
}

// In Gno the checks come after defers and before `ensures`, and not while another panic is under way.
func TestStructRulesGnoOrder(t *testing.T) {
	src := `package main
type A struct { x i64 } invariant (a) a.x >= 0
type B struct {
    xs []A
    n i64
} invariant (b) b.n <= len(b.xs)
func give(mut a A, v i64) (i64, i64)
    ensures a.x != 5
    ensures r0 == v
{
    defer a.x = v
    a.x = 0 - 1
    return v, 2
}
func stop(mut a A, v i64, n i64) i64 {
    a.x = v
    return 10 / n
}
func one(a A) i64 { return a.x }
func last(mut xs []A) A {
    a := xs[0]
    xs[0] = A{x: 9}
    return a
}
func drop(mut bs []B, i i64) { push(mut bs[i].xs, A{x: 1}) }
func grow(mut bs []B, i i64) i64 {
    drop(mut bs, i)
    var b B = bs[i]
    return len(b.xs)
}
func next(mut xs []A) i64 {
    push(mut xs, A{x: 1})
    return 0
}
func bad(mut bs []B, mut xs []A) { push(mut bs[next(mut xs)].xs, A{x: 2}) }
`
	ok, bad, found := strings.Cut(src, "func bad(")
	if !found {
		t.Fatal("no bad function")
	}
	got, err := runGnoRules(t, ok, `	try(func() { a := A{1}; x, y := give(&a, 3); fmt.Print(a.x, x, y) })
	try(func() { a := A{1}; give(&a, -3) })
	try(func() { a := A{1}; give(&a, 5) })
	try(func() { a := A{1}; stop(&a, -1, 0) })
	try(func() { xs := []A{{4}}; fmt.Print(last(&xs).x, xs[0].x) })
	try(func() { bs := []B{{nil, 0}}; fmt.Print(grow(&bs, 0)) })
	try(func() { bs := []B{{nil, 4}}; fmt.Print(grow(&bs, 0)) })
`)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"3 3 2 => <nil>",
		" => struct invariant of A failed",
		" => postcondition failed",
		" => division by zero",
		"4 9 => <nil>",
		"1 => <nil>",
		" => struct invariant of B failed",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if _, err := runGnoRules(t, ok+"func bad("+bad, ""); err == nil || !strings.Contains(err.Error(), "put the index in a variable first") {
		t.Errorf("want a clear refusal, got %v", err)
	}
}

func TestStructRulesGnoMatchesTheModel(t *testing.T) {
	t.Parallel()
	first, count := int64(1), 6
	if v := os.Getenv("AION_RULES_FUZZ"); v != "" {
		_, _ = fmt.Sscanf(v, "%d,%d", &first, &count)
	}
	inputs := [][2]int64{{0, 0}, {5, 1}, {-3, 2}, {2, 7}, {9, -4}}
	ran, stops := 0, 0
	for seed := first; seed < first+int64(count); seed++ {
		src, model := rulesProgram(seed, true)
		body, want := "", []string(nil)
		for _, in := range inputs {
			body += fmt.Sprintf("\ttry(func() { print_i64(body(%d, %d)) })\n", in[0], in[1])
			out, stop := runRulesModel(model, in[0], in[1], map[int]bool{})
			end := "<nil>"
			if stop != "" {
				end = "struct invariant of " + stop + " failed"
				stops++
			}
			want = append(want, strings.ReplaceAll(out, "\n", "")+" => "+end)
		}
		got, err := runGnoRules(t, src, body)
		if err != nil {
			if !strings.Contains(err.Error(), "always false") {
				t.Fatalf("seed %d: %v\n%s", seed, err, src)
			}
			continue
		}
		ran++
		if strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Fatalf("seed %d\n--- got\n%s\n--- want\n%s\n%s", seed, strings.Join(got, "\n"), strings.Join(want, "\n"), src)
		}
	}
	t.Logf("ran %d of %d programs, %d stops", ran, count, stops)
	if ran == 0 || stops == 0 {
		t.Fatal("the generator no longer reaches both outcomes")
	}
}
