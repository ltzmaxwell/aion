package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func parseAndCheckForIncTest(t *testing.T, src string) *File {
	t.Helper()
	f, d := parseFile("test.ao", src)
	if d != nil {
		t.Fatalf("parse failed: %s: %s", d.ErrorCode, d.Message)
	}
	if rd := resolveConsts(f); rd != nil {
		t.Fatalf("resolveConsts failed: %s: %s", rd.ErrorCode, rd.Message)
	}
	if cd := checkAndLower(f); cd != nil {
		t.Fatalf("check failed: %s: %s", cd.ErrorCode, cd.Message)
	}
	return f
}

func TestDefGraphCommentWhitespaceAndSecretInvalidation(t *testing.T) {
	src1 := `package main
func inc(x i64) i64
	requires x >= 0
	ensures result == x + 1
{
	return x + 1
}
func test_inc() {
	assert(inc(4) == 5)
}
`
	src2 := `package main
// Comment should not change AST identity.
func inc(x i64) i64
	requires x >= 0
	ensures result == x + 1
{
	// inner comment
	return   x + 1
}
func test_inc() {
	assert(inc(4) == 5)
}
`
	srcSecret := `package main
func inc(@secret x i64) i64
	requires x >= 0
	ensures result >= 0
{
	return 0
}
func test_inc() {
	assert(inc(4) == 0)
}
`
	dg1 := buildDefGraph(parseAndCheckForIncTest(t, src1))
	dg2 := buildDefGraph(parseAndCheckForIncTest(t, src2))
	dgS := buildDefGraph(parseAndCheckForIncTest(t, srcSecret))

	if dg1.FnSigHash["inc"] != dg2.FnSigHash["inc"] || dg1.FnBodyHash["inc"] != dg2.FnBodyHash["inc"] {
		t.Fatalf("comment/whitespace edit changed AST hash")
	}
	if dg1.ProveKey("inc") != dg2.ProveKey("inc") || dg1.ViperKey("inc", "s") != dg2.ViperKey("inc", "s") {
		t.Fatalf("comment/whitespace edit changed prove/viper key")
	}
	if dg1.TestKey("test_inc", "salt") != dg2.TestKey("test_inc", "salt") {
		t.Fatalf("comment/whitespace edit changed TestKey")
	}
	if dg1.FnSigHash["inc"] == dgS.FnSigHash["inc"] || dg1.ProveKey("inc") == dgS.ProveKey("inc") || dg1.ViperKey("inc", "s") == dgS.ViperKey("inc", "s") {
		t.Fatalf("@secret annotation change MUST invalidate SigHash, ProveKey, and ViperKey")
	}
}

func TestDefGraphSelectiveInvalidationTier1Tier2AndTests(t *testing.T) {
	base := `package main
func helper_a(x i64) i64
	requires x >= 0
	ensures result >= x
{
	return x + 1
}
func helper_b(x i64) i64
	requires x >= 0
	ensures result >= x
{
	return x + 2
}
func caller_a(n i64) i64
	requires n >= 0
	ensures result >= n
{
	return helper_a(n)
}
func test_a() {
	assert(caller_a(10) >= 10)
}
func test_b() {
	assert(helper_b(10) >= 10)
}
`
	edited := strings.Replace(base, "return x + 1", "return x + 3", 1)
	dg1 := buildDefGraph(parseAndCheckForIncTest(t, base))
	dg2 := buildDefGraph(parseAndCheckForIncTest(t, edited))

	if dg1.FnBodyHash["helper_a"] == dg2.FnBodyHash["helper_a"] {
		t.Fatalf("expected helper_a BodyHash to change")
	}
	if dg1.FnSigHash["helper_a"] != dg2.FnSigHash["helper_a"] {
		t.Fatalf("expected helper_a SigHash to remain stable across body-only edit")
	}
	if dg1.ProveKey("helper_a") == dg2.ProveKey("helper_a") || dg1.ViperKey("helper_a", "v") == dg2.ViperKey("helper_a", "v") {
		t.Fatalf("expected helper_a ProveKey and ViperKey to change")
	}
	// Modular proof caching: caller_a only depends on helper_a's signature + contracts!
	if dg1.ProveKey("caller_a") != dg2.ProveKey("caller_a") || dg1.ViperKey("caller_a", "v") != dg2.ViperKey("caller_a", "v") {
		t.Fatalf("expected caller_a ProveKey and ViperKey to stay cached when callee sig/contracts are unchanged")
	}
	// Affected-only tests: test_a calls helper_a transitively; test_b does not!
	if dg1.TestKey("test_a", "s") == dg2.TestKey("test_a", "s") {
		t.Fatalf("expected test_a TestKey to change when transitive callee body changed")
	}
	if dg1.TestKey("test_b", "s") != dg2.TestKey("test_b", "s") {
		t.Fatalf("expected unaffected test_b TestKey to stay cached")
	}
}

func TestIncrementalProveCacheAndSoundness(t *testing.T) {
	store := &IncStore{Root: t.TempDir()}
	good := `package main
func f1(x i64) i64
	requires x >= 0
	ensures result >= 1
{
	return x + 1
}
func f2(y i64) i64
	requires y >= 0
	ensures result >= 2
{
	return y + 2
}
`
	f1 := parseAndCheckForIncTest(t, good)
	obs1, st1, d1 := proveFileCtxWithCache(context.Background(), f1, store, false)
	if d1 != nil {
		t.Fatalf("unexpected diag: %s", d1.Message)
	}
	if st1.Hits != 0 || st1.Misses != 2 || len(obs1) == 0 {
		t.Fatalf("cold prove stats mismatch: %+v obs=%d", st1, len(obs1))
	}

	f2 := parseAndCheckForIncTest(t, good)
	obs2, st2, d2 := proveFileCtxWithCache(context.Background(), f2, store, false)
	if d2 != nil {
		t.Fatalf("unexpected diag on warm run: %s", d2.Message)
	}
	if st2.Hits != 2 || st2.Misses != 0 || len(obs2) != len(obs1) {
		t.Fatalf("warm prove stats mismatch: %+v obs=%d vs %d", st2, len(obs2), len(obs1))
	}

	// Break f1's body -> MUST miss cache and return E302_POSTCONDITION_UNPROVEN!
	broken := strings.Replace(good, "return x + 1", "return x", 1)
	f3 := parseAndCheckForIncTest(t, broken)
	_, st3, d3 := proveFileCtxWithCache(context.Background(), f3, store, false)
	if d3 == nil || d3.ErrorCode != "E302_POSTCONDITION_UNPROVEN" {
		t.Fatalf("expected E302_POSTCONDITION_UNPROVEN on broken fn, got %+v (stats=%+v)", d3, st3)
	}
}

func TestIncrementalTestRunnerAffectedOnly(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("AION_CACHE_DIR", filepath.Join(tmp, "cache"))
	pkgDir := filepath.Join(tmp, "mathdemo")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}

	writePkg := func(addBody string) {
		src := `package mathdemo
func add(a i64, b i64) i64 {
	` + addBody + `
}
func mul(a i64, b i64) i64 {
	return a * b
}
`
		testSrc := `package mathdemo
func test_add() {
	assert(add(2, 3) == 5)
}
func test_mul() {
	assert(mul(3, 4) == 12)
}
`
		if err := os.WriteFile(filepath.Join(pkgDir, "ops.ao"), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(pkgDir, "ops_test.ao"), []byte(testSrc), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	prevDev := devBuildFlag
	devBuildFlag = true
	defer func() { devBuildFlag = prevDev }()

	testFiles := []string{filepath.Join(pkgDir, "ops_test.ao")}

	// Run 1: cold -> both tests run.
	writePkg("return a + b")
	r1 := runSingleTestGroup(testFiles, nil, nil, "", nil, nil)
	if r1.failed || r1.ranTests != 2 || r1.cachedTests != 0 {
		t.Fatalf("run 1 unexpected: %+v", r1)
	}

	// Run 2: unchanged -> both cached, 0 ran!
	r2 := runSingleTestGroup(testFiles, nil, nil, "", nil, nil)
	if r2.failed || r2.ranTests != 0 || r2.cachedTests != 2 {
		t.Fatalf("run 2 unexpected: %+v", r2)
	}

	// Run 3: edit add() body -> ONLY test_add runs, test_mul stays cached!
	writePkg("res := a + b\n\treturn res")
	r3 := runSingleTestGroup(testFiles, nil, nil, "", nil, nil)
	if r3.failed || r3.ranTests != 1 || r3.cachedTests != 1 {
		t.Fatalf("run 3 unexpected (expected 1 ran, 1 cached): %+v", r3)
	}

	// Run 4: break add() -> MUST fail!
	writePkg("return a - b")
	r4 := runSingleTestGroup(testFiles, nil, nil, "", nil, nil)
	if !r4.failed {
		t.Fatalf("run 4 expected failure on broken add(), got pass: %+v", r4)
	}
}

func TestPCHBuildAndZeroLeaks(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("AION_CACHE_DIR", filepath.Join(tmp, "cache"))
	src := `package main
func main() i64 {
	var xs []i64 = make([]i64, 0)
	var i i64 = 0
	for i < 10 {
		xs = append(xs, i * i)
		i = i + 1
	}
	s := str_concat("sum=", i64_to_str(xs[9]))
	print_str(s)
	return 0
}
`
	f := parseAndCheckForIncTest(t, src)
	if _, d := proveFile(f); d != nil {
		t.Fatalf("prove failed: %s", d.Message)
	}
	prevDev := devBuildFlag
	devBuildFlag = true
	defer func() { devBuildFlag = prevDev }()
	bin := filepath.Join(tmp, "pch_demo")
	if err := buildNative(f, bin, nil); err != nil {
		t.Fatalf("buildNative failed: %v", err)
	}
	out, err := exec.Command(bin).CombinedOutput()
	if err != nil {
		t.Fatalf("run failed: %v\n%s", err, string(out))
	}
	if strings.TrimSpace(string(out)) != "sum=81" {
		t.Fatalf("unexpected output: %q", string(out))
	}
}

// Moving a function down/up in a file must hit IncStore and rebase obligation lines for certs.
func TestIncrementalProveCacheRebasesMovedContractLines(t *testing.T) {
	store := &IncStore{Root: t.TempDir()}
	base := `package lib
func f(x i64) i64
	requires x >= 0
	ensures result >= 1
{
	return x + 1
}
`
	shifted := "\n\n\n" + base
	f1 := parseAndCheckForIncTest(t, base)
	obs1, st1, d1 := proveFileCtxWithCache(context.Background(), f1, store, false)
	if d1 != nil || st1.Misses != 1 {
		t.Fatalf("cold prove: diag=%v stats=%+v obs=%d", d1, st1, len(obs1))
	}
	f2 := parseAndCheckForIncTest(t, shifted)
	obs2, st2, d2 := proveFileCtxWithCache(context.Background(), f2, store, false)
	if d2 != nil || st2.Hits != 1 || st2.Misses != 0 {
		t.Fatalf("shifted warm prove: diag=%v stats=%+v", d2, st2)
	}
	if gap := depCoverageGap(f2, Cert{Obligations: obs2}); gap != "" {
		t.Fatalf("stale cached line broke depCoverageGap: %s (obs=%+v)", gap, obs2)
	}
}

func TestDefGraphTransitiveStructConstMutAndClosureContractInvalidation(t *testing.T) {
	// 1. Transitive struct invariant: Outer embeds Inner; editing Inner's invariant must invalidate users of Outer.
	s1 := `package main
type Inner struct {
	v i64
} invariant (x) x.v >= 0
type Outer struct {
	in Inner
}
func read_outer(o Outer) i64
	ensures result >= 0
{
	return o.in.v
}
func test_outer() {
	o := Outer{in: Inner{v: 3}}
	assert(read_outer(o) == 3)
}
`
	s2 := strings.Replace(s1, "x.v >= 0", "x.v >= -5", 1)
	dg1 := buildDefGraph(parseAndCheckForIncTest(t, s1))
	dg2 := buildDefGraph(parseAndCheckForIncTest(t, s2))
	if dg1.ProveKey("read_outer") == dg2.ProveKey("read_outer") {
		t.Fatalf("editing transitive Inner struct invariant MUST invalidate ProveKey(read_outer)")
	}
	if dg1.ViperKey("read_outer", "s") == dg2.ViperKey("read_outer", "s") {
		t.Fatalf("editing transitive Inner struct invariant MUST invalidate ViperKey(read_outer)")
	}
	if dg1.TestKey("test_outer", "s") == dg2.TestKey("test_outer", "s") {
		t.Fatalf("editing transitive Inner struct invariant MUST invalidate TestKey(test_outer)")
	}

	// 2. Chained consts: A = B + 1; editing B must invalidate users of A.
	c1 := `package main
const B i64 = 10
const A i64 = B + 1
func use_a() i64
	ensures result == 11
{
	return A
}
func test_a() {
	assert(use_a() == 11)
}
`
	c2 := strings.Replace(c1, "const B i64 = 10", "const B i64 = 20", 1)
	dc1 := buildDefGraph(parseAndCheckForIncTest(t, c1))
	dc2 := buildDefGraph(parseAndCheckForIncTest(t, c2))
	if dc1.ProveKey("use_a") == dc2.ProveKey("use_a") || dc1.ViperKey("use_a", "s") == dc2.ViperKey("use_a", "s") || dc1.TestKey("test_a", "s") == dc2.TestKey("test_a", "s") {
		t.Fatalf("editing chained const B MUST invalidate ProveKey/ViperKey/TestKey for use_a/test_a")
	}

	// 3. Transitive mut callees: top -> mid(mut) -> leaf(mut); editing leaf body must invalidate ProveKey(top).
	m1 := `package main
type Counter struct { n i64 }
func leaf(mut c Counter) {
	c.n = c.n + 1
}
func mid(mut c Counter) {
	leaf(mut c)
}
func top() i64
	ensures result >= 0
{
	var c Counter = Counter{n: 0}
	mid(mut c)
	return c.n
}
`
	m2 := strings.Replace(m1, "c.n = c.n + 1", "c.n = c.n - 5", 1)
	dm1 := buildDefGraph(parseAndCheckForIncTest(t, m1))
	dm2 := buildDefGraph(parseAndCheckForIncTest(t, m2))
	if dm1.ProveKey("top") == dm2.ProveKey("top") {
		t.Fatalf("editing transitive mut callee leaf() MUST invalidate ProveKey(top)")
	}

	// 4. Closure contract edit must invalidate FnBodyHash/ProveKey/ViperKey.
	cl1 := `package main
func make_fn() i64 {
	f := func(x i64) i64
		requires x >= 0
		ensures result >= 0
	{
		return x
	}
	return f(1)
}
`
	cl2 := strings.Replace(cl1, "requires x >= 0", "requires x >= 1", 1)
	dcl1 := buildDefGraph(parseAndCheckForIncTest(t, cl1))
	dcl2 := buildDefGraph(parseAndCheckForIncTest(t, cl2))
	if dcl1.FnBodyHash["make_fn"] == dcl2.FnBodyHash["make_fn"] || dcl1.ProveKey("make_fn") == dcl2.ProveKey("make_fn") {
		t.Fatalf("editing FnLitExpr contract MUST invalidate FnBodyHash and ProveKey")
	}

	// 5. ViperKey: non-ghost callee's contract references a ghost helper; editing ghost body must invalidate caller's ViperKey.
	vg1 := `package main
ghost func spec_val(x i64) i64 {
	return x + 1
}
func helper(x i64) i64
	requires x >= 0
	ensures result == spec_val(x)
{
	return x + 1
}
func caller(n i64) i64
	requires n >= 0
	ensures result >= 1
{
	return helper(n)
}
`
	vg2 := strings.Replace(vg1, "return x + 1", "return x + 2", 1)
	dvg1 := buildDefGraph(parseAndCheckForIncTest(t, vg1))
	dvg2 := buildDefGraph(parseAndCheckForIncTest(t, vg2))
	if dvg1.ViperKey("caller", "v") == dvg2.ViperKey("caller", "v") {
		t.Fatalf("editing ghost helper referenced by non-ghost callee contract MUST invalidate ViperKey(caller)")
	}
}

func TestIncrementalProveCacheMutualRecursionTerminationNotStale(t *testing.T) {
	store := &IncStore{Root: t.TempDir()}
	nonRec := `package main
func a(n i64) i64 {
	return b(n)
}
func b(n i64) i64 {
	return n + 1
}
`
	f1 := parseAndCheckForIncTest(t, nonRec)
	if _, st1, d1 := proveFileCtxWithCache(context.Background(), f1, store, false); d1 != nil || st1.Misses != 2 {
		t.Fatalf("cold non-recursive prove failed: diag=%v stats=%+v", d1, st1)
	}
	if _, not1 := endsOf(f1); len(not1) != 0 {
		t.Fatalf("expected non-recursive a/b to have 0 termination gaps, got %+v", not1)
	}

	// Edit ONLY b's body to create mutual recursion a <-> b while keeping b's signature identical.
	mutRec := strings.Replace(nonRec, "return n + 1", "return a(n)", 1)
	f2 := parseAndCheckForIncTest(t, mutRec)
	if _, _, d2 := proveFileCtxWithCache(context.Background(), f2, store, false); d2 != nil {
		t.Fatalf("mutual recursion prove unexpected diag: %v", d2)
	}
	_, gaps := endsOf(f2)
	foundA := false
	for _, g := range gaps {
		if g.Fn == "a" {
			foundA = true
		}
	}
	if !foundA {
		t.Fatalf("warm IncStore cache hid mutual recursion termination gap for a(): gaps=%+v", gaps)
	}
}

func TestIncStoreConcurrentAndCorruptRecovery(t *testing.T) {
	store := &IncStore{Root: t.TempDir()}
	const key = "deadbeefcafebabe0123456789abcdef"

	// Truncated / corrupt JSON must fail closed as a cache miss.
	p := store.provePath(key)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(`{"key":"`+key+`","fn":"f","oblig`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := store.LookupProve(key); ok {
		t.Fatalf("truncated JSON cache entry must not hit")
	}

	// Concurrent writers and readers must not race or return corrupt entries.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 25; j++ {
				store.PutProve(key, &CachedProveEntry{Fn: "f", FnLine: id + 1})
				if ent, ok := store.LookupProve(key); ok && ent.Fn != "f" {
					t.Errorf("corrupt entry read concurrently: %+v", ent)
				}
			}
		}(i)
	}
	wg.Wait()
}
