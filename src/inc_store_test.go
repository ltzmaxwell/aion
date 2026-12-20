package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func parseAndCheckForIncTest(t *testing.T, src string) *File {
	t.Helper()
	f, d := parseFile("test.ao", src)
	if d != nil {
		t.Fatalf("parse failed: %s: %s", d.ErrorCode, d.Message)
	}
	if cd := checkFile(f); cd != nil {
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
