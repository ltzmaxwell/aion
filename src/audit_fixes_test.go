package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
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

	// Stands in for verifyLeanFile; leanPremisesFor still runs Lean itself, if installed.
	text, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if err := markLeanProved(out, text); err != nil {
		t.Fatal(err)
	}
	leanBin, _ := findLeanBinary("")
	info, err := leanPremisesFor(sum.ManifestPath, f)
	if err != nil || info.PremiseCount != 1 || info.CheckedByLean != (leanBin != "") {
		t.Fatalf("checked manifest (lean %q): %+v, %v", leanBin, info, err)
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
		{"library", "package lib\nfunc F() i64 {\n let assert = func(b bool) { }\n assert(false)\n}", "E200"},
		{"builtin_assert", "func f() i64 { assert(false) }", ""},
		{"own_assert", "func assert(b bool) { }\nfunc f() i64 { assert(false) }", "E200"},
		{"own_ite", "@pure func ite(c bool, a i64, b i64) i64 { return 7 }\nfunc f() i64 { return ite(true, 1, 2) }", "E200"},
		{"own_cap", "func cap(xs []i64) i64 { return -1 }\nfunc f(xs []i64) i64 { return cap(xs) }", "E200"},
		{"library_wrap_add", "package lib\nfunc wrap_add(a i64, b i64) i64 { return 7 }\nfunc F() i64 ensures result == 3 { return wrap_add(1, 2) }", "E200"},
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

// `break` in a case leaves the switch, also when the case values change something.
func TestBreakLeavesTheSwitchOnly(t *testing.T) {
	runR3Cases(t, []r3RunCase{{"nested", `
enum E { A, B }
func tick(mut n i64) i64 { n = n + 1
 return n }
func f(e E) str {
    var n i64 = 1
    var out str = ""
    var i i64 = 0
    for i < 6 {
        i++
        defer_count(mut n)
        switch i {
        case tick(mut n): break
        case 3: 
            switch n { case tick(mut n), 100: out = out + "x" break default: out = out + "d" if i == 3 { break } out = out + "!" }
            out = out + "a"
            if i == 3 { continue }
        case 4:
            match e { E.A => { break } E.B => { out = out + "B" } }
            out = out + "m"
        default:
            for true { break }
            out = out + "D"
        }
        out = out + i64_to_str(i) + "," + i64_to_str(n) + ";"
        if i == 5 { break }
    }
    return out
}
func defer_count(mut n i64) { if n > 50 { n = 0 } }
func g(n i64) i64 {
    var k i64 = n
    defer print_str("[out]")
    switch {
    case tick(mut k) == 3: if n == 2 { break } return 7
    case k > 5: return 8
    }
    return k
}
func main() i64 { print_str(f(E.A)) print_str(" ") print_str(f(E.B)) print_i64(g(2)) print_i64(g(1)) print_i64(g(9)) return 0 }
`, "D1,2;D2,3;da4,6;D5,7; D1,2;D2,3;daBm4,6;D5,7;[out]3[out]2[out]8", "", ""}})
}

func TestViperBreakLeavesTheSwitchOnly(t *testing.T) {
	const plain = `package main
func h(n i64, k i64) i64 requires n >= 0 && n < 100 && k >= 0 && k < 100 ensures n * k != 12 || n != 3 || result == 2 {
    var x i64 = 1
    switch n {
    case 3:
        if n * k == 12 { break }
        x = 2
    default: x = 2
    }
    return x
}
func main() i64 { print_i64(h(3, 4))
 return 0 }
`
	const inLoop = `package main
func g(n i64) i64 ensures n != 5 || result == 0 {
    var i i64 = 0
    var x i64 = 0 _ = x
    for i < 3 invariant i >= 0 && i <= 3 invariant n == 5 ==> i == 0 decreases 3 - i {
        switch n {
        case 5: break
        default: x = 0
        }
        x = 7
        i = i + 1
    }
    return i
}
func main() i64 { print_i64(g(5))
 return 0 }
`
	r3Reject(t, "rest_of_case_skipped", "Postcondition of h might not hold", plain)
	r3Accept(t, "switch_alone", strings.Replace(plain, "result == 2", "result == 1", 1))
	r3Reject(t, "loop_goes_on", "Loop invariant", inLoop)
	r3Accept(t, "switch_in_loop", strings.NewReplacer("n != 5 || result == 0", "result == 3", " invariant n == 5 ==> i == 0", "").Replace(inLoop))
}

// A Gno match is a Go switch, so a break in an arm must name the loop it leaves.
func TestGnoBreakInMatchLeavesTheLoop(t *testing.T) {
	out, err := runEmittedGnoWithHarness(t, `package main
enum E { A, B }
func g(e E, n i64) i64 {
    var i i64 = 0
    for i < 5 {
        switch n {
        case 1: match e { E.A => { break } E.B => { i = i + 1 } } i = i + 100
        default: match e { E.A => { i = i + 2 } E.B => { i = i + 1 } }
        }
        match e { E.A => { if i > 3 { break } } E.B => { i = i + 1 } }
        i = i + 10
    }
    return i
}
func main() i64 { return 0 }
`, []string{"g"}, `package main
func main() { println(g(E_A, 0), g(E_A, 1), g(E_B, 0), g(E_B, 1)) }
`)
	if err != nil || strings.TrimSpace(out) != "12 10 12 112" {
		t.Fatalf("got %q, %v", out, err)
	}
}

// An index is taken before the value stored there runs, whatever the target looks like.
func TestStoreTargetRunsBeforeItsValue(t *testing.T) {
	runR3Cases(t, []r3RunCase{
		{"all_forms", `
type B struct { xs []i64, n i64 }
type C struct { bs []B, m Map[i64, i64] }
func bump(mut j i64) i64 { j = j + 1
 return 99 }
func next(mut j i64) i64 { j = j + 1
 return j - 1 }
func mk() C {
    var c C = C{bs: make([]B, 0), m: make(Map[i64, i64])}
    push(mut c.bs, B{xs: make([]i64, 3), n: 0})
    push(mut c.bs, B{xs: make([]i64, 3), n: 0})
    return c
}
func show(c C) {
    for_all(c.bs[0].xs) print_str("/") for_all(c.bs[1].xs) print_str(" ")
}
func for_all(xs []i64) { var i i64 = 0
 for i < len(xs) { print_i64(xs[i]) print_str(",") i++ } }
func main() i64 {
    var b B = B{xs: make([]i64, 3), n: 0}
    var j i64 = 0
    b.xs[j] = bump(mut j)
    b.xs[j] += bump(mut j)
    b.xs[next(mut j)] -= j
    for_all(b.xs) print_str(" ")
    var c C = mk()
    j = 0
    c.bs[j].xs[j] = bump(mut j)
    c.bs[j].xs[next(mut j)] = j
    j = 0
    c.bs[j].xs[next(mut j)] += 5
    c.bs[j].xs[j + 1] = bump(mut j) + j
    show(c)
    var xs []i64 = make([]i64, 3)
    j = 0
    xs[j] = bump(mut j)
    xs[j] += bump(mut j)
    xs[next(mut j)]++
    for_all(xs)
    j = 0
    let f = func() i64 { j = j + 1 return j * 10 }
    b.xs[j] = f()
    print_i64(b.xs[0])
    var m Map[i64, i64] = make(Map[i64, i64]) _ = m
    j = 5
    b.n = bump(mut b.n) + b.n
    b.n += bump(mut b.n)
    print_str(" ") print_i64(b.n)
    return 0
}
`, "99,99,-3, 104,0,0,/0,2,101, 99,99,1,10 200", "", ""},
	})
}

// Renaming a local that hides another reaches every use once and takes no name already in use.
func TestRenamedLocalsKeepTheirMeaning(t *testing.T) {
	runR3Cases(t, []r3RunCase{
		{"element_call", `
func main() i64 {
    var fs []func(i64) i64 = make([]func(i64) i64, 0)
    push(mut fs, func(x i64) i64 { return x + 100 })
    push(mut fs, func(x i64) i64 { return x + 200 })
    var i i64 = 1
    if i == 1 {
        var i i64 = 0
        print_i64(fs[i](5))
    }
    return 0
}
`, "105", "", ""},
		{"constant_has_the_name", `
const x__s2 = 99
func main() i64 {
    var x i64 = 1
    if x == 1 {
        var x i64 = 2
        print_i64(x)
        print_str(" ")
        print_i64(x__s2)
    }
    return 0
}
`, "2 99", "", ""},
		{"mixed", `
const K = 1
const tmp__21_9_0 = 77
type W struct { fs []func(i64) i64 }
enum x__s2 { A, B }
func self__(a i64) i64 { return 5 }
func inc(x i64) i64 { return x + 1 }
func dbl(x i64) i64 { return x * 2 }
func twice[T](f func(T) T, v T) T { return f(f(v)) }
func pick(mut i i64) i64 { i = i + 1 return i - 1 }
func main() i64 {
    var fs []func(i64) i64 = make([]func(i64) i64, 0)
    push(mut fs, inc)
    push(mut fs, dbl)
    print_i64(fs[K](5)) print_str(" ")
    print_i64(fs[0](5)) print_str(" ")
    var w W = W{fs: fs}
    var i i64 = 0
    if i == 0 {
        var i i64 = 1
        var xs []i64 = make([]i64, 3)
        xs[pick(mut i)] += 5
        print_i64(xs[1] + tmp__21_9_0) print_str(" ")
        print_i64(fs[i - 1](5)) print_str(" ")
        i--
        print_i64(w.fs[i](5)) print_str(" ")
        xs[i]++ xs[i + 1] -= 2
        xs[i64(i)] += 100
        print_i64(xs[1]) print_str(" ")
    }
    print_i64(twice[i64](inc, 3)) print_str(" ")
    var x i64 = 1
    if x == 1 { var x i64 = 2 match x__s2.A { x__s2.A => { print_i64(x) } x__s2.B => { print_i64(0) } } }
    return 0
}
`, "10 6 82 10 10 106 5 2", "", ""},
		{"element_or_generic_call", `
func fs(x i64) i64 { return x * 1000 }
func gen[T](v T) T { return v }
func g(fs []func(i64) i64, i i64) i64 { return fs[i](5) }
func main() i64 {
    var a []func(i64) i64 = make([]func(i64) i64, 0)
    push(mut a, fs)
    print_i64(g(a, 0))
    if len(a) == 1 {
        let gen = a
        let i64 = 0 _ = i64
        print_i64(gen[0](2))
    }
    print_i64(gen[i64](3))
    return 0
}
`, "500020003", "", ""},
	})
}

// A name the compiler makes while parsing is not one the source uses.
func TestParserTemporariesAvoidSourceNames(t *testing.T) {
	const src = "package main\nconst TMP = 77\nfunc f(mut i i64) i64 { i = i + 1 return 0 }\nfunc main() i64 {\n var i i64 = 0\n var xs []i64 = make([]i64, 2)\n xs[f(mut i)] += 5\n print_i64(TMP + xs[0])\n return 0\n}"
	f, d := parseFile("t.ao", src)
	if d != nil {
		t.Fatal(d.Message)
	}
	name := ""
	for _, st := range f.Funcs[1].Body {
		if v, ok := st.(*VarDeclStmt); ok && strings.HasPrefix(v.Name, "tmp__") {
			name = v.Name
		}
	}
	if name == "" {
		t.Fatal("no temporary found; the test no longer tests anything")
	}
	runR3Cases(t, []r3RunCase{{"same_name", strings.ReplaceAll(strings.Replace(src, "package main\n", "", 1), "TMP", name), "82", "", ""}})
}

// A package's own function used as a value stays its own, whatever the importer declares.
func TestImportedFunctionValueIsItsOwn(t *testing.T) {
	dir := writeTree(t, map[string]string{
		"lib/lib.ao": `package lib
const K = 1
type T struct { xs []i64 }
func add1(x i64) i64 { return x + 1 }
func Add2(x i64) i64 { return x + 2 }
func F() i64 {
    var xs []i64 = make([]i64, 3)
    xs[K] += 5
    xs[K]++
    var t T = T{xs: make([]i64, 3)}
    t.xs[K] += 7
    xs[i64(K)] += 1
    xs[len("ab")] += K
    var fs []func(i64) i64 = make([]func(i64) i64, 0)
    push(mut fs, add1)
    push(mut fs, Add2)
    let k = 0
    return xs[K] * 100 + t.xs[K] * 10 + fs[K](5) + fs[k](1) + xs[2]
}
`,
		"main.ao": `package main
import "./lib"
func add1(x i64) i64 { return x + 1000 }
func add2(x i64) i64 { return x + 2000 }
func main() i64 { print_i64(lib.F()) let g = lib.Add2 print_i64(g(1)) return 0 }
`,
		"plain.ao": "package main\nimport \"./lib\"\nfunc main() i64 { print_i64(lib.F()) return 0 }\n",
	})
	for file, want := range map[string]string{"main.ao": "7803", "plain.ao": "780"} {
		if out, errOut, code := runAionc(t, dir, "run", file); code != 0 || out != want {
			t.Errorf("%s: code %d stdout %q stderr %q, want %q", file, code, out, errOut, want)
		}
	}
}

// The length after append or push is never worked out past the i64 range, which removed this stop.
func TestLongerLengthKeepsTheOverflowStop(t *testing.T) {
	runR3Cases(t, []r3RunCase{
		{"append", `
func f(x i64) i64
    requires x >= -9223372036854775807
    requires x <= -9223372036854775805
{
    xs := make([]i64, x + 9223372036854775807)
    ys := append(xs, 5)
    return len(ys) - x
}
func main() i64 { print_i64(f(str_to_i64("-9223372036854775806"))) return 0 }
`, "", "integer overflow", ""},
		{"push", `
func f(x i64) i64
    requires x >= -9223372036854775807
    requires x <= -9223372036854775805
{
    xs := make([]i64, x + 9223372036854775807)
    var ys []i64 = xs
    push(mut ys, 5)
    return len(ys) - x
}
func main() i64 { print_i64(f(str_to_i64("-9223372036854775806"))) return 0 }
`, "", "integer overflow", ""},
	})
}

// A main that Viper leaves out is named as not checked and never counts as proven.
func TestMainLeftOutIsNotProven(t *testing.T) {
	const src = `package main
func first_pos(xs []i64) i64
    requires len(xs) > 0
    requires forall k, v in xs: v > 0
    ensures result > 0
{
    return xs[0]
}
func main() i64 {
    xs := make([]i64, 1)
    return first_pos(xs)
}
`
	const keeps = `package main
type P struct { n i64 }
func f(mut p P, n i64) i64
    preserves n > 0
{
    return 100 / n
}
func main() i64 {
    var p = P{n: 1}
    return f(mut p, args_len())
}
`
	main := func(t *testing.T, src string) map[string]bool {
		f := r3File(t, src)
		obs, d := proveFile(f)
		if d != nil {
			t.Fatal(d.Message)
		}
		got := map[string]bool{}
		for _, o := range obs {
			if o.Fn == "main" {
				got[o.Kind+" "+o.Status] = true
			}
		}
		return got
	}
	t.Run("pending_without_viper", func(t *testing.T) {
		if got := main(t, src); !got["requires tier2_pending"] {
			t.Fatalf("the forall asked of main is not listed: %v", got)
		}
		if got := main(t, keeps); !got["preserves unknown"] {
			t.Fatalf("the preserves asked of main is not listed: %v", got)
		}
	})
	t.Run("certificate", func(t *testing.T) {
		needLiveSilicon(t)
		dir := writeTree(t, map[string]string{"a.ao": src})
		out, errOut, code := runAionc(t, dir, "check", "--viper", "--report", "--emit-cert", "a.json", "a.ao")
		if code != 0 || !strings.Contains(out, "status=tier2_pending") || !strings.Contains(out, "not_checked=main") {
			t.Fatalf("exit %d, report %q %s", code, out, errOut)
		}
		raw, err := os.ReadFile(filepath.Join(dir, "a.json"))
		if err != nil {
			t.Fatal(err)
		}
		var c Cert
		if err := json.Unmarshal(raw, &c); err != nil {
			t.Fatal(err)
		}
		if c.Status == "proven" || slices.Contains(c.TrustSummary.ProvenFns, "main") || !slices.Contains(c.TrustSummary.RuntimeCheckedFns, "main") || !slices.Contains(c.TrustSummary.ProvenFns, "first_pos") {
			t.Fatalf("certificate says %s, %+v", c.Status, c.TrustSummary)
		}
	})
	r3Reject(t, "channel_inside_a_struct", "main", `package main
type H struct { ch Chan[i64] invariant (v) v >= 0 && v < 4 }
func mk() H {
    let c Chan[i64] invariant (v) v >= 0 && v < 4 = make(Chan[i64], 1)
    return H{ch: c}
}
func at(h H) i64 {
    xs := make([]i64, 4)
    return xs[chan_recv(h.ch)]
}
func main() i64 {
    h := mk()
    _ = chan_send(h.ch, 1000000)
    return at(h)
}
`)
}

// Which arm runs is often not known to the prover; a correct function is not refused for it.
func TestArmsThatReturnDoNotRefuteTheRest(t *testing.T) {
	const decls = "package main\ntype E enum { A, B }\n"
	for _, tc := range []struct{ name, src string }{
		{"match_on_a_local", `func f() i64
    ensures result >= 1
{
    let e = E.A
    match e {
        E.A => { return 1 }
        E.B => { }
    }
    return 0
}
`},
		{"switch_on_text", `func f() i64
    ensures result >= 1
{
    let s = "a"
    switch s {
    case "a": return 1
    }
    return 0
}
`},
		{"case_with_two_values", `func f() i64
    ensures result >= 1
{
    let s = "a"
    switch s {
    case "a", "b": return 1
    default: print_i64(5)
    }
    return 0
}
`},
		{"two_values_of_an_input", `func pick(n i64) i64
    requires n == 1
    ensures result >= 1
{
    switch n {
    case 1, 2: return 1
    }
    return 0
}
func f() i64 { return pick(1) }
`},
		{"match_inside_a_match", `func f() i64
    ensures result >= 1
{
    let e = E.A
    match e {
        E.A => {
            match e {
                E.A => { return 1 }
                E.B => { }
            }
        }
        E.B => { }
    }
    return 0
}
`},
		{"break_from_a_match", `func f() i64
    ensures result >= 1
{
    let e = E.A
    for true {
        match e {
            E.A => { return 1 }
            E.B => { break }
        }
    }
    return 0
}
`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, d := proveFile(r3File(t, decls+tc.src+"func main() i64 { return f() - 1 }\n")); d != nil {
				t.Fatalf("refused: %s", d.Message)
			}
		})
	}
	// A wrong result is still found when it does not depend on the arm.
	wrong := decls + `func f(e E) i64
    ensures result >= 1
{
    var n i64 = 0
    match e {
        E.A => { print_i64(1) }
        E.B => { print_i64(2) }
    }
    return n
}
func main() i64 { return f(E.A) }
`
	if _, d := proveFile(r3File(t, wrong)); d == nil || d.ErrorCode != "E302_POSTCONDITION_UNPROVEN" {
		t.Fatalf("a function that always breaks its promise is accepted: %v", d)
	}
}

// Code outside a library may implement its interfaces and change any object it was given.
func TestLibraryAssumesOutsideWriters(t *testing.T) {
	const keeper = `package lib
type Box struct { v i64 }
type Keeper interface {
    take(b Ref[Box]) i64
    run() i64
}
`
	const node = `package lib
type Node struct { v i64, next Ref[Node] }
`
	r3Reject(t, "object_handed_out_before", "keep", keeper+`func keep(k Keeper) i64
    ensures result == 1
{
    var b = new(Box{v: 0})
    _ = k.take(b)
    b.v = 1
    _ = k.run()
    return b.v
}
`)
	r3Reject(t, "node_the_library_never_changes", "keep", node+`func keep(f func() i64, b Ref[Node]) i64
    requires !is_nil(b) && b.v == 1
    ensures result == 1
{
    _ = f()
    return b.v
}
`)
	r3Accept(t, "value_read_before_the_call", keeper+`func keep(k Keeper) i64
    ensures result == 1
{
    var b = new(Box{v: 1})
    let v = b.v
    _ = k.take(b)
    _ = k.run()
    b.v = v
    return b.v
}
`)
	r3Accept(t, "no_outside_call", node+`func one(b Ref[Node]) i64
    requires !is_nil(b) && b.v == 1
    ensures result == 1
{
    return b.v
}
`)
}
