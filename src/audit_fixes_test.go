package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const leanClampSrc = `package main
func clamp(n i64) i64
    requires n >= 0 && n < 100
    ensures result >= 1
{
    return n + 1
}
func main() i64 { return 0 }
`

// A Lean manifest counts only when Lean accepted every premise, and only for the source it was made from.
func TestLeanManifestMustBeCheckedByLean(t *testing.T) {
	f := r3File(t, leanClampSrc)
	out := filepath.Join(t.TempDir(), "clamp.lean")
	sum, err := exportLeanFileWithOptions(f, out, true)
	if err != nil {
		t.Fatal(err)
	}
	refuse := func(name string, f *File, want string) {
		t.Helper()
		if info, err := leanPremisesFor(sum.ManifestPath, f); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %+v, %v; want an error with %q", name, info, err, want)
		}
	}
	refuse("never checked", f, "has not checked")

	// The whole run refuses it too, before any solver starts.
	cfg := defaultViperConfig()
	cfg.Enabled, cfg.LeanManifest = true, sum.ManifestPath
	if _, _, _, d := runViperVerify(f, cfg); d == nil || d.ErrorCode != "E311_VIPER_LEAN_MANIFEST" {
		t.Errorf("runViperVerify accepted an unchecked manifest: %+v", d)
	}

	// Stands in for verifyLeanFile, so the test needs no Lean.
	text, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if err := markLeanProved(out, text); err != nil {
		t.Fatal(err)
	}
	info, err := leanPremisesFor(sum.ManifestPath, f)
	if err != nil || info.PremiseCount != 1 || !info.CheckedByLean {
		t.Fatalf("checked manifest: %+v, %v", info, err)
	}
	refuse("other promise", r3File(t, strings.Replace(leanClampSrc, "result >= 1", "result >= 0", 1)), "different source")

	raw, err := os.ReadFile(sum.ManifestPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ name, old, new, want string }{
		{"one premise unchecked", `"proved_no_sorry"`, `"unchecked"`, "has not checked"},
		{"status missing", `"proof_status"`, `"status"`, "has not checked"},
		{"count unchecked", `"unchecked_count": 0`, `"unchecked_count": 1`, "has not checked"},
		{"count sorry", `"sorry_count": 0`, `"sorry_count": 2`, "has not checked"},
		{"renamed premise", `"name": "clamp"`, `"name": "main"`, "different source"},
		{"extra axiom", `"axioms": []`, `"axioms": ["all_good"]`, "different source"},
	} {
		changed := strings.Replace(string(raw), c.old, c.new, 1)
		if changed == string(raw) {
			t.Fatalf("%s: the manifest has no %s", c.name, c.old)
		}
		if err := os.WriteFile(sum.ManifestPath, []byte(changed), 0o644); err != nil {
			t.Fatal(err)
		}
		refuse(c.name, f, c.want)
	}

	// A manifest from another tool is kept, but marked as not checked.
	other := `{"premises": [{"name": "sum_monotone", "sha256": "abc"}], "axioms": []}`
	if err := os.WriteFile(sum.ManifestPath, []byte(other), 0o644); err != nil {
		t.Fatal(err)
	}
	if info, err := leanPremisesFor(sum.ManifestPath, f); err != nil || info.CheckedByLean {
		t.Errorf("manifest from another tool: %+v, %v", info, err)
	}
}

// Only the built-in `assert` ends a path; a user's own function of that name may return.
func TestOwnNamesDoNotActAsBuiltins(t *testing.T) {
	const unclear = "is also a built-in function"
	r3Run(t, []r3Case{
		{"local_assert", "func f() i64 {\n let assert = func(b bool) { }\n assert(false)\n}", "E200"},
		{"param_assert", "func f(assert func(bool)) i64 { assert(false) }", "E200"},
		{"closure_body", "func f() i64 {\n let assert = func(b bool) { }\n let g = func() i64 { assert(false) }\n return g()\n}", "E200"},
		{"in_a_loop", "func f() i64 {\n let assert = func(b bool) { }\n for true { assert(false)\n break }\n}", "E200"},
		{"library", "package lib\nfunc f() i64 {\n let assert = func(b bool) { }\n assert(false)\n}", "E200"},
		{"builtin_assert", "func f() i64 { assert(false) }", ""},
		{"own_assert", "func assert(b bool) { }\nfunc f() i64 { assert(false) }", "E200"},
		{"own_ite", "@pure func ite(c bool, a i64, b i64) i64 { return 7 }\nfunc f() i64 { return ite(true, 1, 2) }", "E200"},
		{"own_cap", "func cap(xs []i64) i64 { return -1 }\nfunc f(xs []i64) i64 { return cap(xs) }", "E200"},
		{"library_wrap_add", "package lib\nfunc wrap_add(a i64, b i64) i64 { return 7 }\nfunc f() i64 ensures result == 3 { return wrap_add(1, 2) }", "E200"},
		{"declared_only", "func has(m Map[str, i64]) bool { return map_has(m, \"a\") }", ""},
	})
	runR3Cases(t, []r3RunCase{
		{"local_wins", `
func pick(ite func(bool, i64, i64) i64) i64 { return ite(true, 1, 2) }
func main() i64 {
    let cap = func(xs []i64) i64 { return -1 }
    let assert = func(b bool) i64 { return 5 }
    let has = func(a i64) bool { return a == 3 }
    print_i64(cap(make([]i64, 2))) print_str(" ")
    print_i64(assert(false)) print_str(" ")
    if has(3) { print_i64(pick(func(c bool, a i64, b i64) i64 { return a + b })) }
    return 0
}`, "-1 5 3", "", ""},
		{"own_fold", "func fold(a i64) i64 { print_str(\"fold\") return a }\nfunc main() i64 { fold(1) return 0 }", "fold", "", unclear},
	})
}

// A body with a result that runs past its end stops instead of returning a zero.
func TestEndWithoutResultStops(t *testing.T) {
	f := r3File(t, "package main\nfunc f(n i64) i64 { if n > 0 { return 1 } else { return 2 } }\nfunc main() i64 {\n let g = func() i64 { if f(1) > 0 { return 1 } else { return 2 } }\n return g()\n}")
	c, err := genC(f)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"f ended without returning a value", "a closure ended without returning a value"} {
		if !strings.Contains(c, want) {
			t.Errorf("no stop %q in the C output", want)
		}
	}
	if strings.Contains(c, "main ended without") {
		t.Error("a body whose last statement is a return needs no stop")
	}
}
