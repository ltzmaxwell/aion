package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// r3Reject expects the Viper translation to be refused or the proof to fail with `want` in the
// message, so a test cannot pass because of an unrelated error.
func r3Reject(t *testing.T, name, want, src string) {
	t.Helper()
	t.Run(name, func(t *testing.T) {
		needLiveSilicon(t)
		info, diag, vpr := runLiveSiliconSrc(t, "r3.ao", src)
		if diag == nil {
			t.Fatalf("expected a failed proof, got %+v\n%s", info, vpr)
		}
		if !strings.Contains(diag.Message, want) {
			t.Fatalf("expected %q in %q", want, diag.Message)
		}
	})
}

func r3Accept(t *testing.T, name, src string) {
	t.Helper()
	t.Run(name, func(t *testing.T) { assertViperAccepts(t, "r3_"+name, src) })
}

const r3Counter = `package main
type Counter struct {
    value i64
    other i64
}
type Box struct {
    r Ref[Counter]
    n i64
}
func (c mut Counter) bump() i64 {
    if c.value < 100 {
        c.value = c.value + 1
    }
    return c.value
}
type Bumper interface { bump() i64 }
func helper(b Bumper) i64 {
    return b.bump()
}
`

// X1: an interface or closure call may change any heap field its code can reach.
func TestR3_ViperIndirectCallForgetsHeap(t *testing.T) {
	r3Reject(t, "iface", "go", r3Counter+`
func go() i64
    ensures result == 1
{
    var c Ref[Counter] = new(Counter{value: 1, other: 0})
    var b Bumper = c
    _ = b.bump()
    return c.value
}
`)
	r3Reject(t, "closure", "go", r3Counter+`
func go() i64
    ensures result == 1
{
    var c Ref[Counter] = new(Counter{value: 1, other: 0})
    var d Ref[Counter] = c
    f := func() i64 {
        c.value = 99
        return 0
    }
    _ = f()
    return d.value
}
`)
	r3Reject(t, "through_named_function", "via", r3Counter+`
func via() i64
    ensures result == 1
{
    var c Ref[Counter] = new(Counter{value: 1, other: 2})
    var b Bumper = c
    _ = helper(b)
    return c.value
}
`)
	r3Reject(t, "loop_and_struct_field", "loopy", r3Counter+`
func loopy(n i64) i64
    ensures result == 1
{
    var s Box = Box{r: new(Counter{value: 1, other: 2}), n: 1}
    var d Bumper = s.r
    var i i64 = 0
    for i < n
        invariant i >= 0
    {
        _ = d.bump()
        i = i + 1
    }
    return s.r.value
}
`)
	r3Accept(t, "facts_set_after_the_call", r3Counter+`
func keep(b Bumper) i64
    ensures result == 12
{
    var c Ref[Counter] = new(Counter{value: 3, other: 2})
    _ = b.bump()
    c.other = 12
    var d i64 = c.other
    return d
}
`)
}

// X2: a closed, empty channel yields the zero value, which the promise does not cover.
func TestR3_ViperChanPromiseOnlyWhenReceived(t *testing.T) {
	r3Reject(t, "closed", "drain", `package main
func drain() i64
    ensures result > 0
{
    var ch Chan[i64] invariant (v) v > 0 = make(Chan[i64], 4)
    _ = chan_close(ch)
    v, ok := chan_recv(ch)
    return v
}
`)
	r3Reject(t, "struct_invariant", "f", `package main
type C struct { v i64 } invariant (c) c.v > 0
func f() i64
    ensures result > 0
{
    var ch Chan[C] = make(Chan[C], 2)
    _ = chan_close(ch)
    c, ok := chan_recv(ch)
    return c.v
}
`)
	r3Reject(t, "param_wrong_branch", "g", `package main
func g(ch Chan[i64] invariant (v) v > 5) i64
    ensures result > 5
{
    v, ok := chan_recv(ch)
    if !ok {
        return v
    }
    return 6
}
`)
	r3Accept(t, "checked_ok", `package main
func g(ch Chan[i64] invariant (v) v > 5) i64
    ensures result > 5
{
    v, ok := chan_recv(ch)
    if ok {
        return v
    }
    return 6
}
`)
}

// X3: a `pure func` that may never return must not hand its promise to the solver as a fact.
func TestR3_ViperPureLoopPromiseNotExported(t *testing.T) {
	const pick = `
func pick(x i64) i64
    ensures result > 0 || result <= 0
{
    return x
}
`
	r3Reject(t, "loop", "f", `package main
pure func idp(n i64) i64 {
    return n
}
pure func spin(n i64) i64
    ensures result == idp(n) && result == idp(n) + 1
{
    var i i64 = 0
    for i < 1
        invariant i == 0
    {
        i = 0
    }
    return 0
}
func f(x i64) i64
    requires x >= 0 && x < 1000
{
    var xs []i64 = make([]i64, 3)
    ghost {
        proof_assert(spin(x) == idp(x))
    }
    return xs[pick(x)]
}
`+pick)
	r3Reject(t, "calls_looping_function", "f", `package main
pure func spin(n i64) i64
    ensures result == n && result == n + 1
{
    var i i64 = 0
    for i < 1
        invariant i == 0
    {
        i = 0
    }
    return 0
}
pure func outer(n i64) i64
    ensures result == n && result == n + 1
{
    return spin(n)
}
func f(x i64) i64
    requires x >= 0 && x < 1000
    ensures result == 42
{
    ghost {
        proof_assert(outer(x) == outer(x))
    }
    return pick(x)
}
`+pick)
}

// X4: a Mutex/Chan promise is part of the type wherever the value goes.
func TestR3_ViperResourcePromiseIsPartOfType(t *testing.T) {
	r3Reject(t, "alias_drops_promise", "get", `package main
func get() i64
    ensures result > 0
{
    var m Mutex[i64] invariant (v) v > 0 = make(Mutex[i64], 5)
    var raw Mutex[i64] = m
    _ = mutex_set(raw, -7)
    return mutex_get(m)
}
`)
	r3Reject(t, "argument_gains_promise", "drive", `package main
func get(m Mutex[i64] invariant (v) v > 0) i64
    ensures result > 0
{
    return mutex_get(m)
}
func drive() i64
    ensures result > 0
{
    var raw Mutex[i64] = make(Mutex[i64], 0 - 5)
    return get(raw)
}
`)
	r3Reject(t, "result_drops_promise", "leak", `package main
func leak(m Mutex[i64] invariant (v) v > 0) Mutex[i64] {
    return m
}
func bad(m Mutex[i64] invariant (v) v > 0) i64
    ensures result > 0
{
    raw := leak(m)
    _ = mutex_set(raw, -7)
    return mutex_get(m)
}
`)
	r3Reject(t, "channel_different_promise", "cross", `package main
func put(ch Chan[i64] invariant (v) v > 5) i64 {
    return chan_send(ch, 6)
}
func cross(ch Chan[i64] invariant (v) v > 10) i64 {
    return put(ch)
}
`)
	r3Accept(t, "same_promise", `package main
func get(m Mutex[i64] invariant (v) v > 0) i64
    ensures result > 0
{
    return mutex_get(m)
}
func drive(m Mutex[i64] invariant (w) w > 0) i64
    ensures result > 0
{
    return get(m)
}
`)
}

// X5: an index or receiver inside old(...) is read in the old state too.
func TestR3_ViperOldCoversPlainVariables(t *testing.T) {
	const head = `package main
type Counter struct {
    value i64
}
func f(mut c Ref[Counter], mut x i64) i64
    requires !is_nil(c) && c.value >= 0 && c.value < 100 && x >= 0 && x < 100
`
	r3Reject(t, "mixed", "f", head+`    ensures c.value == old(c.value + x)
{
    x = x + 1
    c.value = c.value + x
    return 0
}
`)
	r3Reject(t, "product", "f", head+`    ensures c.value == old(x * 2 + c.value)
{
    x = x + 1
    c.value = c.value + x * 2
    return 0
}
`)
	r3Accept(t, "correct", head+`    ensures c.value == old(c.value + x)
{
    c.value = c.value + x
    x = x + 1
    return 0
}
`)
}

// X6: f32 arithmetic rounds to f32 after every operation, unlike f64.
func TestR3_ViperF32Rounding(t *testing.T) {
	r3Reject(t, "sum_then_to_int", "gap", `package main
func gap(a f32, b f32) i64
    ensures result == 0
{
    s := a + b
    d := f64(a) + f64(b)
    if i64(s) == i64(d) {
        return 0
    }
    return 1
}
`)
	r3Reject(t, "product_then_to_int", "gap", `package main
func gap(a f32, b f32) i64
    ensures result == 0
{
    if i64(a * b) == i64(f64(a) * f64(b)) {
        return 0
    }
    return 1
}
`)
	r3Reject(t, "negative_difference", "gap", `package main
func gap(a f32, b f32) i64
    ensures result == 0
{
    var d f64 = a - b
    if i64(d) == i64(f64(a) - f64(b)) {
        return 0
    }
    return 1
}
`)
	r3Reject(t, "add", "same", `package main
func same(a f64, b f64) bool
    requires a == 16777216.0 && b == 1.0
    ensures result == true
{
    var x f32 = 16777216.0
    var y f32 = 1.0
    var p f64 = 16777216.0
    var q f64 = 1.0
    return f64(x + y) == p + q
}
`)
	r3Reject(t, "mixed_literal", "lit", `package main
func lit(x f32) bool
    ensures result == true
{
    return f64(x * 0.1) == f64(x) * 0.1
}
`)
	r3Reject(t, "store_narrows", "narrow", `package main
func narrow(d f64) f64
    ensures result == d
{
    var x f32 = f32(d)
    var back f64 = x
    return back
}
`)
	r3Reject(t, "int_to_f32", "conv", `package main
func conv(i i64) bool
    ensures result == true
{
    return f64(f32(i)) == f64(i)
}
`)
	// Not stated with `result == x + y`, which is false for NaN.
	r3Accept(t, "same_width", `package main
func add32(x f32, y f32) bool
    ensures result == (x + y < 1.0)
{
    z := x + y
    return z < 1.0
}
func add64(x f64, y f64) bool
    ensures result == (x + y < 1.0)
{
    z := x + y
    return z < 1.0
}
func half(x f32) bool
    ensures result == (x * 0.5 < 3.0)
{
    var h f32 = 0.5
    return x * h < 3.0
}
`)
}

const r3Order = `package main
type Box struct {
    xs []i64
    n i64
}
func one(v i64) []i64
    ensures len(result) == 1
    ensures result[0] == v
{
    var t []i64 = make([]i64, 0)
    push(mut t, v)
    return t
}
func cut(mut xs []i64) i64
    ensures len(xs) == 1
    ensures xs[0] == 6
    ensures result == 0
{
    xs = one(6)
    return 0
}
func setb(mut b Box) i64
    ensures b.n == 40
    ensures len(b.xs) == 1
    ensures b.xs[0] == 6
    ensures result == 0
{
    b = Box{xs: one(6), n: 40}
    return 0
}
func inc(mut x i64, by i64) i64
    requires x >= 0 && x < 1000
    requires by >= 0 && by < 1000
    ensures x == old(x) + by
    ensures result == x
{
    x = x + by
    return x
}
`

// X7: values are read left to right and kept; an indexed variable, a `mut` argument and an
// assignment target are located last. These sources skip the shared ordering pass on purpose.
func TestR3_ViperEvaluationOrder(t *testing.T) {
	r3Reject(t, "append_keeps_earlier_value", "f", r3Order+`
func f() i64
    ensures result == 2
{
    var x i64 = 1
    var xs []i64 = make([]i64, 0)
    xs = append(append(xs, x), inc(mut x, 1))
    return xs[0]
}
`)
	r3Reject(t, "map_set_key", "f", r3Order+`
func f() i64
    ensures result == 7
{
    var k i64 = 1
    var m Map[i64, i64] = make(Map[i64, i64])
    _ = map_set(mut m, k, inc(mut k, 6))
    return map_get(m, 7)
}
`)
	r3Reject(t, "assignment_target_bound", "f", r3Order+`
func f() i64 {
    var xs []i64 = make([]i64, 3)
    xs[2] = cut(mut xs)
    return 0
}
`)
	r3Reject(t, "mut_element_bound", "f", r3Order+`
func f() i64 {
    var xs []i64 = make([]i64, 3)
    return inc(mut xs[2], cut(mut xs))
}
`)
	r3Reject(t, "index_base_bound", "f", r3Order+`
func last(mut xs []i64) i64
    ensures len(xs) == 1
    ensures result == 2
{
    xs = one(6)
    return 2
}
func f() i64 {
    var xs []i64 = make([]i64, 3)
    return xs[last(mut xs)]
}
`)
	r3Accept(t, "places_last", r3Order+`
func base() i64
    ensures result == 6
{
    var b Box = Box{xs: one(1), n: 3}
    return b.xs[setb(mut b)]
}
func target() i64
    ensures result == 40
{
    var b Box = Box{xs: one(1), n: 3}
    return inc(mut b.n, setb(mut b))
}
func pushed() i64
    ensures result == 2
{
    var b Box = Box{xs: make([]i64, 5), n: 3}
    push(mut b.xs, setb(mut b))
    return len(b.xs)
}
func earlier() i64
    ensures result == 2
{
    var x i64 = 1
    var xs []i64 = make([]i64, 0)
    xs = append(append(xs, x), inc(mut x, 1))
    return xs[0] + xs[1] - 1
}
`)
}

// X9: `defer` in a loop runs once per pass; the translation models one, so it refuses.
func TestR3_ViperDeferInLoopRefused(t *testing.T) {
	r3Reject(t, "direct", "defer", `package main
func f(mut x i64) i64
    requires x == 0
    ensures x == 1
{
    var i i64 = 0
    for i < 3
        invariant i >= 0 && i <= 3
        invariant x == 0
    {
        defer x = x + 1
        i = i + 1
    }
    return 0
}
`)
	r3Reject(t, "under_if", "defer", `package main
func f(mut x i64) i64
    requires x == 0
    ensures x == 1
{
    var i i64 = 0
    for i < 3
        invariant i >= 0 && i <= 3
        invariant x == 0
    {
        if i >= 0 {
            defer x = x + 1
        }
        i = i + 1
    }
    return 0
}
`)
}

// D3: a struct invariant is checked wherever the struct is built or changed by a literal.
func TestR3_ViperStructInvariantCheckedWhenBuilt(t *testing.T) {
	const head = `package main
type V struct {
    bal i64
    limit i64
} invariant (v) v.bal >= 0 && v.bal <= v.limit
func use(v V) i64
    ensures result >= 0
{
    return v.bal
}
`
	r3Reject(t, "in_main", "main", head+`
func main() i64 {
    var w V = V{bal: 0 - 5, limit: 3}
    return use(w)
}
`)
	r3Reject(t, "argument", "f", head+`
func f(x i64) i64
    ensures result >= 0
{
    return use(V{bal: x, limit: 3})
}
`)
	r3Reject(t, "nested_in_slice", "f", head+`
func f(x i64) i64 {
    var vs []V = make([]V, 0)
    push(mut vs, V{bal: x, limit: 3})
    return len(vs)
}
`)
	r3Accept(t, "valid", head+`
func f(x i64) i64
    requires x >= 0 && x <= 3
    ensures result >= 0
{
    return use(V{bal: x, limit: 3})
}
`)
}

// The body of a closure is checked like any other code.
func TestR3_ViperClosureBodyChecked(t *testing.T) {
	r3Reject(t, "index", "might", `package main
func f() i64 {
    var xs []i64 = make([]i64, 3)
    g := func(i i64) i64 {
        var y i64 = xs[i]
        return y
    }
    return g(7)
}
`)
	r3Reject(t, "callee_requires", "might", `package main
func need(x i64) i64
    requires x > 0
{
    return x
}
func f() i64 {
    g := func(i i64) i64 {
        var y i64 = need(i)
        return y
    }
    return g(0)
}
`)
	r3Reject(t, "division", "might", `package main
func f() i64 {
    g := func(i i64) i64 {
        return 10 / i
    }
    return g(0)
}
`)
}

// A promise the callee needs cannot disappear behind an interface or a plain function type.
func TestR3_ViperHiddenRequires(t *testing.T) {
	r3Reject(t, "interface", "", `package main
type C struct {
    v i64
}
func (c C) inv(x i64) i64
    requires x > 0
    ensures result >= 0
{
    return 10 / x
}
type S interface { inv(x i64) i64 }
func go(s S) i64 {
    return s.inv(0)
}
func main() i64 {
    return go(C{v: 1})
}
`)
	r3Reject(t, "interface_mutex", "", `package main
type C struct {
    v i64
}
func (c C) use(m Mutex[i64] invariant (v) v > 0) i64
    ensures result > 0
{
    return mutex_get(m)
}
type S interface { use(m Mutex[i64]) i64 }
func go(s S) i64 {
    var raw Mutex[i64] = make(Mutex[i64], 0 - 5)
    return s.use(raw)
}
func main() i64 {
    return go(C{v: 1})
}
`)
	r3Reject(t, "function_value", "go", `package main
func inv(x i64) i64
    requires x > 0
    ensures result >= 0
{
    return 10 / x
}
func app(f func(i64) i64) i64 {
    return f(0)
}
func go() i64 {
    return app(inv)
}
`)
	r3Reject(t, "two_closure_types", "two", `package main
func two(f func() u8, h func() i64) i64 {
    var a u8 = f()
    var b i64 = h()
    return 10 / (b + 5)
}
`)
}

// Only an explicit success line with exit status 0 counts as verified.
func TestR3_ViperSolverOutcome(t *testing.T) {
	const ok = "Silicon finished verification successfully in 1.2s.\n"
	if !viperBackendSucceeded(ok, "", 0) || !viperBackendSucceeded("No errors found.\n", "", 0) {
		t.Fatal("explicit success must be accepted")
	}
	for name, c := range map[string]struct {
		out, err string
		code     int
	}{
		"empty":         {"", "", 0},
		"unknown":       {"hello\n", "", 0},
		"exit":          {ok, "", 1},
		"crash":         {ok, "Exception in thread \"main\" java.lang.OutOfMemoryError\n", 0},
		"quoted":        {"// Silicon finished verification successfully\n", "", 0},
		"timed_out":     {"Silicon finished verification with 1 error: timed out\n", "", 0},
		"failed_assert": {ok + "[0] Assert might fail. Assertion x might not hold. (a.vpr@1.1)\n", "", 0},
	} {
		if viperBackendSucceeded(c.out, c.err, c.code) {
			t.Errorf("%s: accepted", name)
		}
	}
}

// X10: a remembered result never comes from a file inside the project.
func TestR3_ViperCacheOutsideProject(t *testing.T) {
	proj := t.TempDir()
	if err := os.WriteFile(filepath.Join(proj, "aion.mod"), []byte("module demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(proj, "a.ao")
	if err := os.WriteFile(src, []byte("package demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(proj, link); err != nil {
		t.Fatal(err)
	}
	for name, dir := range map[string]string{"inside": filepath.Join(proj, "c"), "through_link": filepath.Join(link, "c"), "relative": "c"} {
		t.Setenv("AION_CACHE_DIR", dir)
		if got := viperResolveCacheDir(src, ViperConfig{}); got != "" {
			t.Errorf("%s: cache dir %q is under the project's control", name, got)
		}
	}
	out := t.TempDir()
	t.Setenv("AION_CACHE_DIR", out)
	if got := viperResolveCacheDir(src, ViperConfig{}); got != filepath.Join(out, "viper") {
		t.Errorf("outside: got %q", got)
	}
	t.Setenv("AION_CACHE_DIR", "")
	if got := viperResolveCacheDir(src, ViperConfig{}); strings.HasPrefix(got, proj) {
		t.Errorf("default: got %q", got)
	}
}

// X11: a changed program the solver could not read or finish is not a caught change.
func TestR3_ViperMutantStatus(t *testing.T) {
	failed := func(msg string) (*ViperInfo, *Diagnostic) {
		return &ViperInfo{Verdict: "failed", Diagnostics: []ViperMappedDiag{{Func: "f", VprLine: 3, Message: msg}}},
			&Diagnostic{ErrorCode: "E311_VIPER_FAILED", Message: msg}
	}
	for msg, want := range map[string]string{
		"Assert might fail. Assertion x > 0 might not hold.":     "killed",
		"Postcondition of f might not hold.":                     "killed",
		"Typechecker error: expected Int but found Seq[Int]":     "invalid",
		"Parse error: unexpected token":                          "invalid",
		"Consistency error: f":                                   "invalid",
		"unrecognised output":                                    "invalid",
		"Typechecker error near `assert`: value might not hold.": "invalid",
	} {
		info, diag := failed(msg)
		if got := viperMutantStatus(info, diag); got != want {
			t.Errorf("%q: got %s, want %s", msg, got, want)
		}
	}
	if got := viperMutantStatus(nil, &Diagnostic{ErrorCode: "E311_VIPER_TIMEOUT", Message: "silicon timed out after 5s"}); got != "timed_out" {
		t.Errorf("timeout: got %s", got)
	}
	if got := viperMutantStatus(&ViperInfo{Verdict: "verified"}, nil); got != "survived" {
		t.Errorf("verified: got %s", got)
	}
}

func r3File(t *testing.T, src string) *File {
	t.Helper()
	f, d := parseFile("r3.ao", src)
	if d == nil {
		d = checkFile(f)
	}
	if d != nil {
		t.Fatalf("source does not compile: %s", d.Message)
	}
	return f
}

const r3BigInv = `package main
type P struct {
    v i64
    w i64
} invariant (p) forall k: i64 where k >= 0 && k < 3: p.v > k
func setp(mut a P) void
    ensures a.w == old(a.w)
{
    a.v = 0 - 5
    return
}
`

const r3PureInv = `package main
pure func pos(x i64) bool
    ensures result == (x > 0)
{
    return x > 0
}
type P struct {
    v i64
    w i64
} invariant (p) pos(p.v)
func setp(mut a P) void
    ensures a.w == old(a.w)
{
    a.v = 0 - 5
    return
}
`

// X8, X12: a promise that cannot be written in the target language drops the function loudly.
func TestR3_ExportRefusesUntranslatable(t *testing.T) {
	for name, src := range map[string]string{"quantified_invariant": r3BigInv, "pure_func_invariant": r3PureInv} {
		t.Run("lean/"+name, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "o.lean")
			_, err := exportLeanFileWithOptions(r3File(t, src), out, true)
			raw, _ := os.ReadFile(out)
			if err == nil && strings.Contains(string(raw), "theorem setp_spec") {
				t.Fatalf("setp exported without its invariant:\n%s", raw)
			}
			if err == nil || !strings.Contains(err.Error(), "E311_EXPORT_UNTRANSLATABLE") || !strings.Contains(err.Error(), "setp") {
				t.Fatalf("want a clear refusal of setp, got %v", err)
			}
		})
		t.Run("smt/"+name, func(t *testing.T) {
			dir := t.TempDir()
			res, err := exportSMT2Dir(r3File(t, src), dir)
			if err == nil || !strings.Contains(err.Error(), "E311_EXPORT_UNTRANSLATABLE") {
				t.Fatalf("want a clear refusal, got %v", err)
			}
			for _, p := range res.Files {
				if strings.Contains(filepath.Base(p), "setp") {
					t.Fatalf("setp exported to %s", p)
				}
			}
			var man map[string]any
			raw, rerr := os.ReadFile(filepath.Join(dir, "smt2-manifest.json"))
			if rerr != nil || json.Unmarshal(raw, &man) != nil || !strings.Contains(string(raw), "setp") {
				t.Fatalf("manifest must name the dropped function: %v %s", rerr, raw)
			}
		})
	}
}

// r3LeanVerdict exports src and returns what the Lean kernel said about it.
func r3LeanVerdict(t *testing.T, src string) (string, error) {
	t.Helper()
	if _, err := exec.LookPath("lean"); err != nil {
		home, _ := os.UserHomeDir()
		if _, err := os.Stat(filepath.Join(home, ".elan", "bin", "lean")); err != nil {
			t.Skip("no local Lean")
		}
	}
	out := filepath.Join(t.TempDir(), "o.lean")
	if _, err := exportLeanFileWithOptions(r3File(t, src), out, true); err != nil {
		return "", err
	}
	return verifyLeanFile(out, "")
}

// X8: wrong programs must not come out of the Lean export as proved.
func TestR3_LeanExportRejectsWrongPrograms(t *testing.T) {
	t.Parallel()
	const ident = `package main
type P struct {
    v i64
}
func ident(x i64) i64
    ensures result > 0 || result <= 0
{
    return x
}
`
	for name, src := range map[string]string{
		"returned_struct_invariant": `package main
type Range struct {
    lo i64
    hi i64
} invariant (r) r.lo <= r.hi
func mk(a i64, b i64) Range
    requires a >= 0 && a < 100 && b >= 0 && b < 100
    ensures result.lo == a
{
    return Range{lo: a, hi: b}
}
`,
		"built_struct_invariant": `package main
type Range struct {
    lo i64
    hi i64
} invariant (r) r.lo <= r.hi
func mk(a i64) i64
    requires a >= 0 && a < 100
    ensures result == a
{
    var r Range = Range{lo: a, hi: 10}
    return r.lo
}
`,
		"parameter_named_like_result": ident + `func pick(end i64, end_v i64) i64
    ensures result == end
{
    return ident(end_v)
}
`,
		"parameter_named_like_post_state": ident + `func setp(mut a P, a_post P) void
    ensures a.v == a_post.v
{
    a.v = ident(7)
    return
}
`,
	} {
		t.Run(name, func(t *testing.T) {
			if out, err := r3LeanVerdict(t, src); err == nil {
				t.Fatalf("Lean accepted a wrong program:\n%s", out)
			}
		})
	}
	t.Run("correct", func(t *testing.T) {
		if out, err := r3LeanVerdict(t, `package main
type Range struct {
    lo i64
    hi i64
} invariant (r) r.lo <= r.hi
func mk(a i64, b i64) Range
    requires a >= 0 && a <= b && b < 100
    ensures result.lo == a
{
    return Range{lo: a, hi: b}
}
`); err != nil {
			t.Fatalf("Lean refused a correct program: %v\n%s", err, out)
		}
	})
}

// X8: a Lean file whose theorem lacks a clean axiom report is not a proof.
func TestR3_LeanAxiomReport(t *testing.T) {
	const src = "theorem a_spec : True := by trivial\n#print axioms a_spec\n"
	if err := leanAxiomReport(src, "'a_spec' does not depend on any axioms\n"); err != nil {
		t.Fatalf("clean report refused: %v", err)
	}
	for name, out := range map[string]string{
		"missing": "", "sorry": "'a_spec' depends on axioms: [sorryAx]\n", "own_axiom": "'a_spec' depends on axioms: [propext, cheat]\n",
	} {
		if leanAxiomReport(src, out) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// X13: every builtin in emitted Gno is defined there and gives the same answer as native code.
func TestR3_EmitGnoBuiltins(t *testing.T) {
	src := `package main
func keys() str {
    var m Map[str, i64] = make(Map[str, i64])
    _ = map_set(mut m, "pear", 1)
    _ = map_set(mut m, "apple", 2)
    _ = map_set(mut m, "fig", 3)
    ks := map_keys(m)
    var out str = ""
    var i i64 = 0
    for i < len(ks) {
        out = out + ks[i] + ","
        i = i + 1
    }
    return out
}
func intkeys() i64 {
    var m Map[i64, i64] = make(Map[i64, i64])
    _ = map_set(mut m, 5, 1)
    _ = map_set(mut m, -3, 2)
    _ = map_set(mut m, 4, 3)
    ks := map_keys(m)
    return ks[0] * 100 + ks[1] * 10 + ks[2]
}
func nums() str {
    var low i64 = -9223372036854775807
    return i64_to_str(low - 1) + i64_to_str(0) + i64_to_str(1205) + i64_to_str(str_to_i64(" -42x")) + i64_to_str(str_to_i64("99999999999999999999")) + i64_to_str(str_to_i64("-9223372036854775808"))
}
func strs() i64 {
    _ = assert(str_eq("q", "q") && !str_eq("q", "r"))
    _ = assert(str_byte("abc", 1) == 98)
    _ = assert(len(sha256_hex("abc")) == 64, "length")
    return str_find("hello", "llo") * 1000 + str_find("a", "xyz") * 100 + str_cmp("a", "b") * 10
}
func digest() str {
    return sha256_hex("abc")
}
func main() i64 {
    _ = print_str(digest())
    _ = print_str(keys())
    _ = print_i64(intkeys())
    _ = print_str(nums())
    _ = print_i64(strs())
    return 0
}
`
	want, err := runNativeAion(t, src)
	if err != nil {
		t.Fatalf("native: %v %s", err, want)
	}
	got, err := runEmittedGnoWithHarness(t, src, []string{"digest", "keys", "intkeys", "nums", "strs"}, `package main
import "fmt"
func main() { fmt.Print(digest(), keys(), intkeys(), nums(), strs()) }
`)
	if err != nil {
		t.Fatalf("emitted Gno does not run: %v\n%s", err, got)
	}
	if strings.ReplaceAll(got, " ", "") != strings.ReplaceAll(want, " ", "") {
		t.Fatalf("emitted Gno says %q, native says %q", got, want)
	}
	_, err = emitGno(r3File(t, `package main
func h(s str) str {
    return ed25519_pubkey(s)
}
`))
	if err == nil || !strings.Contains(err.Error(), "ed25519_pubkey") {
		t.Fatalf("a builtin without a Gno form must be refused, got %v", err)
	}
}

// Synthesized clauses land on their own loop or function, whatever comments and strings hold.
func TestR3_ProveAssistPlacesClauses(t *testing.T) {
	inv := []string{"i <= n"}
	for name, c := range map[string]struct {
		src  string
		line int
		col  int
		ens  bool
	}{
		"comment_after_header": {"package main\nfunc count(n i64) i64 {\n    var i i64 = 0\n    for i < n // counts {slowly}\n    {\n        i++\n    }\n    return i\n}\n", 4, 0, false},
		"comment_line_between": {"package main\nfunc count(n i64) i64 {\n    var i i64 = 0\n    for i < n\n    // body {\n    {\n        i++\n    }\n    return i\n}\n", 4, 0, false},
		"string_in_condition":  {"package main\nfunc count(n i64) i64 {\n    var i i64 = 0\n    for i < n && str_find(\"a{b\", \"{\") == 1 {\n        i++\n    }\n    return i\n}\n", 4, 0, false},
		"existing_invariant":   {"package main\nfunc count(n i64) i64 {\n    var i i64 = 0\n    for i < n // invariant {\n        invariant i >= 0 // {\n    {\n        i++\n    }\n    return i\n}\n", 4, 0, false},
		"inner_loop_same_line": {"package main\nfunc count(n i64) i64 {\n    var i i64 = 0\n    for i < 0 { for i < n { i++ } }\n    return i\n}\n", 4, 17, false},
		"function_comment":     {"package main\nfunc count(n i64) i64 // {\n    requires n >= 0 // {\n{\n    return n\n}\n", 2, 0, true},
	} {
		t.Run(name, func(t *testing.T) {
			var li []SynthesizedLoopInv
			var es []SynthesizedEnsures
			if c.ens {
				es = []SynthesizedEnsures{{Fn: "count", Clause: "result == n"}}
			} else {
				li = []SynthesizedLoopInv{{Fn: "count", LoopLine: c.line, Invariants: inv, loopCol: c.col}}
			}
			out, _, err := applyProveAssistToSource("p.ao", c.src, li, es)
			if err != nil {
				t.Fatal(err)
			}
			f, d := parseFile("p.ao", out)
			if d != nil {
				t.Fatalf("does not parse: %s\n%s", d.Message, out)
			}
			was, _ := parseFile("p.ao", c.src)
			if c.ens {
				if len(f.Funcs[0].Contracts) != len(was.Funcs[0].Contracts)+1 {
					t.Fatalf("ensures not added:\n%s", out)
				}
				return
			}
			old, now := collectFnLoops(was.Funcs[0]), collectFnLoops(f.Funcs[0])
			for i := range old {
				want := len(old[i].Invariants)
				if i == len(old)-1 {
					want++
				}
				if len(now[i].Invariants) != want {
					t.Fatalf("loop %d: %d invariants, want %d\n%s", i, len(now[i].Invariants), want, out)
				}
			}
			for _, note := range []string{"counts {slowly}", "// body {"} {
				if strings.Contains(c.src, note) && !strings.Contains(out, note) {
					t.Fatalf("comment %q damaged:\n%s", note, out)
				}
			}
		})
	}
	two := "package main\nfunc f(n i64) i64 {\n    var i i64 = 0\n    for i < 0 { for i < n { i++ } }\n    return i\n}\n"
	if out, _, err := applyProveAssistToSource("p.ao", two, []SynthesizedLoopInv{{Fn: "f", LoopLine: 4, Invariants: inv}}, nil); err == nil {
		t.Fatalf("an unclear place must be refused, got:\n%s", out)
	}
}

// `--apply` writes only the exact text that was verified.
func TestR3_ProveAssistAppliesOnlyVerified(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.ao")
	raw := []byte("package main\n")
	for _, c := range []struct {
		name     string
		onDisk   string
		res      ProveAssistResult
		applied  bool
		note     string
		wantFail bool
	}{
		{"verified", "package main\n", ProveAssistResult{PatchedSource: "package main\n\n", VerifiedAfter: true}, true, "applied verified patch", false},
		{"unverified", "package main\n", ProveAssistResult{PatchedSource: "package main\n\n"}, false, "not applied", false},
		{"same", "package main\n", ProveAssistResult{PatchedSource: "package main\n", VerifiedAfter: true}, false, "nothing to apply", false},
		{"edited_meanwhile", "package other\n", ProveAssistResult{PatchedSource: "package main\n\n", VerifiedAfter: true}, false, "", true},
	} {
		if err := os.WriteFile(path, []byte(c.onDisk), 0o644); err != nil {
			t.Fatal(err)
		}
		err := applyVerifiedPatch(path, raw, &c.res)
		got, _ := os.ReadFile(path)
		want := c.onDisk
		if c.applied {
			want = c.res.PatchedSource
		}
		if (err != nil) != c.wantFail || c.res.Applied != c.applied || string(got) != want || !strings.Contains(c.res.ApplyNote, c.note) {
			t.Errorf("%s: err=%v applied=%t note=%q file=%q", c.name, err, c.res.Applied, c.res.ApplyNote, got)
		}
	}
}

// X4/D3: main is checked whenever it can break a promise that other functions rely on.
func TestR3_ViperMainCheckedWhenItCarriesPromises(t *testing.T) {
	const decls = `package main
type Pos struct {
    val i64
} invariant (p) p.val > 0
type Box struct {
    p Pos
}
type Plain struct {
    n i64
}
func one() Pos {
    return Pos{val: 1}
}
func use(p Pos) i64 {
    return 100 / p.val
}
func bump(mut n i64) {
    n = 0
}
func plain(n i64) i64 {
    return n
}
func recv(ch Chan[i64] invariant (v) v > 0) i64 {
    return chan_recv(ch)
}
func apply(f func(a i64) i64 requires a > 0 ensures result > 0) i64 {
    return f(1)
}
`
	for _, tc := range []struct {
		name, body string
		skip       bool
	}{
		{"plain_channel_to_promised_param", "    var ch Chan[i64] = make(Chan[i64], 1)\n    return recv(ch)\n", false},
		{"closure_to_promised_param", "    return apply(func(a i64) i64 {\n        return 0 - a\n    })\n", false},
		{"nested_zero_value", "    b := Box{}\n    return use(b.p)\n", false},
		{"zero_elements", "    ps := make([]Pos, 1)\n    return use(ps[0])\n", false},
		{"field_write", "    var p = one()\n    p.val = 0\n    return use(p)\n", false},
		{"mut_field", "    var p = one()\n    bump(mut p.val)\n    return use(p)\n", false},
		{"passes_a_checked_value_on", "    p := one()\n    return use(p)\n", true},
		{"no_promises", "    q := Plain{n: 3}\n    return plain(q.n)\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, pd := parseFile(tc.name+".ao", decls+"func main() i64 {\n"+tc.body+"}\n")
			if pd != nil {
				t.Fatalf("parse: %s", pd.Message)
			}
			if cd := checkFile(f); cd != nil {
				t.Fatalf("check: %s", cd.Message)
			}
			if got := viperSkipsMain(f, f.Funcs[len(f.Funcs)-1]); got != tc.skip {
				t.Fatalf("main left out = %v, want %v", got, tc.skip)
			}
		})
	}
	r3Reject(t, "live_plain_channel", "main", `package main
func recv(ch Chan[i64] invariant (v) v >= 0 && v < 4) i64 {
    xs := make([]i64, 4)
    return xs[chan_recv(ch)]
}
func main() i64 {
    var ch Chan[i64] = make(Chan[i64], 1)
    _ = chan_send(ch, 1000000)
    return recv(ch)
}
`)
}

// A length read from a value in memory fits i64; nothing more may follow from that.
func TestR3_ViperLengthReadsFitI64(t *testing.T) {
	r3Accept(t, "grown_by_call_loop_and_push", `package main
type Row struct {
    fields []str
}
func fill(mut buf []u8, n i64) {
    var i i64 = 0
    for i < n
        invariant i >= 0
    {
        push(mut buf, u8(1))
        i++
    }
}
func grow(mut buf []u8, n i64) i64
    ensures result == len(buf)
{
    fill(mut buf, n)
    return len(buf)
}
func size(s str) i64
    ensures result == len(s)
{
    return len(s)
}
func sum(xs []i64, i i64) i64
    requires i >= 0 && i <= len(xs)
    decreases len(xs) - i
{
    if i >= len(xs) {
        return 0
    }
    return wrap_add(xs[i], sum(xs, i + 1))
}
func cells(rows []Row) i64 {
    var last i64 = 0
    var i i64 = 0
    for i < len(rows)
        invariant i >= 0
    {
        fs := rows[i].fields
        var j i64 = 0
        for j < len(fs)
            invariant j >= 0
        {
            last = size(fs[j] + "x")
            j++
        }
        i++
    }
    return last
}
`)
	r3Reject(t, "one_more_than_a_length", "over", `package main
func over(mut buf []u8) i64 {
    push(mut buf, u8(1))
    return len(buf) + 1
}
`)
	r3Reject(t, "sum_of_two_lengths", "both", `package main
func both(a str, b str) i64 {
    return len(a) + len(b)
}
`)
	r3Reject(t, "past_the_last_index", "next", `package main
func next(s str) i64 {
    var i i64 = 0
    for i < len(s)
        invariant i >= 0
    {
        i++
    }
    return i + 1
}
`)
	r3Reject(t, "ghost_sequence", "short", `package main
lemma short(xs []i64)
    ensures len(xs) <= 9223372036854775807
{
}
`)
}

// A Viper crash says nothing about the program: run once more, then report the crash itself.
func TestR3ViperCrashIsRetriedAndReported(t *testing.T) {
	orig := viperExecFn
	defer func() { viperExecFn = orig }()
	const good = "Silicon finished verification successfully (found 0 errors)"
	crash := "  [0] Verification failed: java.util.NoSuchElementException: None.get"
	run := func(crashes int) (int, *Diagnostic) {
		f, d := parseFile("c.ao", "package c\nfunc f(x i64) i64 requires x > 0 ensures result > 0 { return x }\n")
		if d == nil {
			d = checkFile(f)
		}
		if d != nil {
			t.Fatal(d)
		}
		probes := 0
		viperExecFn = func(path, backend string, cfg ViperConfig) (string, string, int, error) {
			if !strings.HasSuffix(path, "vacuity.vpr") {
				return good, "", 0, nil
			}
			if probes++; probes <= crashes {
				return crash, "", 1, nil
			}
			return "  [0] Assert might fail. Assertion false might not hold.", "", 1, nil
		}
		cfg := defaultViperConfig()
		cfg.Incremental, cfg.Vacuity = false, true
		_, _, _, d = runViperVerify(f, cfg)
		return probes, d
	}
	if n, d := run(1); d != nil || n != 2 {
		t.Fatalf("one crash: %d runs, %+v", n, d)
	}
	if _, d := run(9); d == nil || d.ErrorCode != "E311_VIPER_CRASHED" || !strings.Contains(d.Message, "crashed") {
		t.Fatalf("repeated crash: %+v", d)
	}
}

// A function outside the Lean subset is listed as skipped whether or not Lean then checks the file.
func TestR3LeanExportSkipsTheSameWithoutLean(t *testing.T) {
	const src = `package main
type S struct { v i64 }
func sum(xs []i64) i64
    ensures forall i, v in xs: v == xs[i]
{ return 0 }
func set(mut s S, x i64) ensures s.v == old(s.v) + x * x { s.v = s.v + x * x }
func big(xs []i64, n i64) i64 ensures result == sum(xs) * n { return sum(xs) * n }
func one(x i64) i64 ensures result == x { return x }
`
	for _, onlyProved := range []bool{true, false} {
		out := filepath.Join(t.TempDir(), "o.lean")
		sum, err := exportLeanFileWithOptions(r3File(t, src), out, onlyProved)
		if err != nil || sum == nil || sum.ProvedCount != 1 || sum.SkippedCount == 0 {
			t.Errorf("onlyProved=%v: %+v, %v", onlyProved, sum, err)
		}
	}
}

// Each line makes the formula four times larger: the export must stop with a reason, not use
// up the memory (nightly run of 2026-12-22, seed group 5002340).
func TestSMTExportStopsAtTooLargeFormula(t *testing.T) {
	prog := func(step string, n int) string {
		return "func f(a i64) i64\n    requires a >= 0 && a <= 1\n    ensures result <= 1\n{\n    var x i64 = a\n" +
			strings.Repeat(step, n) + "    return x\n}\nfunc main() i64 { return f(1) }\n"
	}
	grow, branch := "    x = x * x + x - x\n", "    if a == 0 {\n        x = 0\n    }\n"
	for _, c := range []struct {
		name, src string
		large     bool
	}{
		{"few lines", prog(grow, 4), false},
		{"many lines", prog(grow, 13), true},
		{"few branches", prog(branch, 4), false},
		{"many branches", prog(branch, 20), true},
		{"checks repeated on many paths", prog(strings.Repeat("    x = a + 1\n", 250)+strings.Repeat(branch, 14), 1), true},
	} {
		t.Run(c.name, func(t *testing.T) {
			res, err := exportSMT2Dir(r3File(t, c.src), t.TempDir())
			if large := err != nil && strings.Contains(err.Error(), "too large"); large != c.large {
				t.Fatalf("too large = %v, want %v (%v)", large, c.large, err)
			}
			if !c.large && len(res.Files) != 1 {
				t.Fatalf("exported %v, want one file", res.Files)
			}
		})
	}
}

// A method with a struct receiver stops when the Ref behind the interface is nil.
func TestR3NilRefBehindInterface(t *testing.T) {
	t.Parallel()
	const types = `
type I interface { get() i64 }
type C struct { v i64 }
type D struct { v i64 }
func (c Ref[C]) get() i64 { if c == nil { return -1 }
    return c.v }
func (d D) get() i64 { return d.v }
func pass(i I) i64 { return i.get() }
`
	r3Accept(t, "takes_the_ref", types+`func f(c Ref[C]) i64 { return pass(c) }
func main() { print_i64(f(nil)) }`)
	r3Accept(t, "not_nil", types+`func f(d Ref[D]) i64 requires d != nil { var i I = d
    return i.get() }
func main() { print_i64(f(new(D{v: 1}))) }`)
	for name, body := range map[string]string{
		"variable": "{ var i I = d\n    return i.get() }", "argument": "{ return pass(d) }",
	} {
		r3Reject(t, name, "Precondition of function __aion_box", types+"func f(d Ref[D]) i64 "+body+"\nfunc main() { print_i64(f(nil)) }")
	}
}

// A function that only returns new objects needs no `ensures result != nil`.
func TestR3NewObjectIsNotNil(t *testing.T) {
	t.Parallel()
	const types = `
type I interface { get() i64 }
type D struct { v i64 }
func (d D) get() i64 { return d.v }
func pass(i I) i64 { return i.get() }
func mk(v i64) Ref[D] { if v < 0 { return new(D{v: 0}) }
    return new(D{v: v}) }
func mk2(v i64) Ref[D] { return mk(v) }
func maybe(v i64) Ref[D] { if v < 0 { return nil }
    return new(D{v: v}) }
func maybe2(v i64) Ref[D] { return maybe(v) }
func loop(v i64) Ref[D] { if v < 0 { return loop(v + 1) }
    return new(D{v: v}) }
`
	const main = "\nfunc main() { print_i64(f(1)) }"
	r3Accept(t, "new", types+"func f(n i64) i64 { x := mk2(n)\n    y := pass(x)\n    if y == x.get() { return y }\n    return 0 }"+main)
	for _, fn := range []string{"maybe", "maybe2"} {
		r3Reject(t, fn, "x != null", types+"func f(n i64) i64 { x := "+fn+"(n)\n    return pass(x) }"+main)
	}
}

func TestNilRefBehindInterfaceRuns(t *testing.T) {
	runsWith(t, `
type S struct { v i64 }
type I interface { M(x i64) i64 }
type J interface { N() i64 }
func (p Ref[S]) M(x i64) i64 { if p == nil { return x }
    return p.v }
func (p mut Ref[S]) N() i64 { if p == nil { return 8 }
    p.v += 1
    return p.v }
func call(i I) i64 { return i.M(3) }
func main() {
    var p Ref[S] = nil
    print_i64(call(p))
    var j J = p
    print_i64(j.N())
    var k I = p
    k = new(S{v: 5})
    print_i64(k.M(1))
    k = p
    var all []I = []I{k, new(S{v: 6})}
    for _, x := range all { print_i64(x.M(2)) }
}`, "38526")
}

// `_ = y` in a closure writes no variable, also where a pattern outside has a `_`.
func TestClosureDropsAValueUnderAPattern(t *testing.T) {
	runsWith(t, `
func mk() func(i64) i64 {
    var _ i64 = 5
    return func(x i64) i64 { y := x
        _ = y
        return y + 1 }
}
func main() {
    match Option[i64].Some(3) {
        Some(_) => {
            f := func(x i64) i64 { y := x
                _ = y
                return y }
            print_i64(f(2))
        }
        None => {}
    }
    f := mk()
    print_i64(f(2))
}`, "23")
}
