package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestGnoproveFullSpecEmission(t *testing.T) {
	src := `package main

type Counter struct {
	count i64
} invariant (c) c.count >= 0

enum Mode {
	Inc
	Reset
}

enum Res {
	Ok(i64)
	Err(i64)
}

func Step(mut c Counter, m Mode, d i64) Res
	nopanic
	requires c.count >= 0 && d >= 0 && d <= 1000 && c.count <= 1000000
	ensures c.count >= 0
{
	match m {
		Mode.Inc => {
			c.count = c.count + d
			return Res.Ok(c.count)
		}
		Mode.Reset => {
			c.count = 0
			return Res.Ok(0)
		}
	}
	return Res.Err(1)
}

func sum_rec(n i64) i64
	nopanic
	requires n >= 0 && n <= 100
	decreases n
	ensures result >= n
{
	if n == 0 {
		return 0
	}
	return n + sum_rec(n - 1)
}

func all_pos(s []i64) i64
	ensures result >= 0 && result <= 1
	ensures result == 1 ==> forall k, x in s: x > 0
{
	var i i64 = 0
	for i < len(s)
		invariant 0 <= i && i <= len(s)
		invariant forall k, x in s where i64(k) < i: x > 0
		decreases len(s) - i
	{
		if s[i] <= 0 {
			return 0
		}
		i = i + 1
	}
	return 1
}

func bump_map(mut m Map[str, i64], k str) i64
	requires has(m, k) ==> (m[k] >= 0 && m[k] <= 1000)
	ensures has(m, k) && result >= 1
	ensures forall other: str where other != k: has(m, other) == old(has(m, other)) && m[other] == old(m[other])
{
	var v i64 = 1
	if map_has(m, k) == 1 {
		v = map_get(m, k) + 1
	}
	map_set(mut m, k, v)
	return v
}
`
	f, diag := parseFile("test_gnoprove.ao", src)
	if diag != nil {
		t.Fatalf("parseFile failed: %s", diag.Message)
	}
	if diag := checkFile(f); diag != nil {
		t.Fatalf("checkFile failed: %s", diag.Message)
	}
	obs, diag := proveFile(f)
	if diag != nil {
		t.Fatalf("proveFile failed: %s", diag.Message)
	}
	tier2Pending := 0
	for _, o := range obs {
		if o.Status == "tier2_pending" {
			tier2Pending++
		}
	}
	if tier2Pending == 0 {
		t.Fatalf("expected tier2_pending obligations for forall/has specs, got 0")
	}

	gno, err := emitGnoWithOptions(f, GnoEmitOptions{ForVerify: true})
	if err != nil {
		t.Fatalf("emitGnoWithOptions failed: %v", err)
	}
	wants := []string{
		"// @ invariant Counter(c): c.count >= 0",
		"// @ nopanic",
		"// @ decreases n",
		"// @ decreases int64(len(s)) - i",
		"func _aion_map_has_str_i64(m map[string]int64, k string) int64",
		"forall k int :: {view(s)[k]}",
		"forall other string :: {has(m, other)}",
		"type Mode int64",
		"type Res struct",
		"p_Ok  int64",
	}
	for _, w := range wants {
		if !strings.Contains(gno, w) {
			t.Errorf("emitted Gno missing %q\n--- GNO ---\n%s", w, gno)
		}
	}
}

func TestGnoParenRightAndCPostStateEnsures(t *testing.T) {
	src := `package test
type Sec struct {
	depth i64
}

func restore_depth(mut st Sec, target i64) i64
	requires target >= 0
	ensures st.depth == target
	ensures result == 1
{
	st.depth = target
	return 1
}

func sub_assoc(a i64, b i64, c i64) i64
	requires b >= c
	requires a >= b - c
	ensures result == a - (b - c)
{
	return a - (b - c)
}

func main() i64 {
	var st Sec = Sec{depth: 0}
	_ = restore_depth(mut st, 3)
	return sub_assoc(10, 5, 2)
}
`
	f, diag := parseFile("test_paren_post.ao", src)
	if diag != nil {
		t.Fatalf("parseFile failed: %s", diag.Message)
	}
	if diag := checkFile(f); diag != nil {
		t.Fatalf("checkFile failed: %s", diag.Message)
	}
	if _, diag := proveFile(f); diag != nil {
		t.Fatalf("proveFile failed: %s", diag.Message)
	}
	gno, err := emitGnoWithOptions(f, GnoEmitOptions{ForVerify: true})
	if err != nil {
		t.Fatalf("emitGnoWithOptions failed: %v", err)
	}
	if !strings.Contains(gno, "a - (b - c)") {
		t.Fatalf("expected right-hand parens preserved as `a - (b - c)`, got:\n%s", gno)
	}
	csrc, err := genC(f)
	if err != nil {
		t.Fatalf("genC failed: %v", err)
	}
	if strings.Contains(csrc, "_pre_st->v_depth") {
		t.Fatalf("ensures without old() must check post-state st->depth, not _pre_st->depth:\n%s", csrc)
	}
	if !strings.Contains(csrc, "v_st->v_depth") {
		t.Fatalf("expected post-state st->depth check in C codegen:\n%s", csrc)
	}
}

func TestGnoSourceMapClauseAndStmtResolution(t *testing.T) {
	// Line numbers are explicit and checked below:
	src := `package vault

func helper_pos(x i64) i64
	requires x > 0
	ensures result == x
{
	return x
}

func withdraw_demo(a i64, b i64, n i64) i64
	requires a >= 0
	requires b >= 0
	requires n >= 0
	ensures result >= 0
	ensures result == a + b
{
	var i i64 = 0
	for i < n
		invariant i >= 0
		invariant i <= n
	{
		i = i + 1
	}
	proof_assert(i == n)
	sum := a + b
	checked := helper_pos(sum)
	return checked
}
`
	f, diag := parseFile("packages/demo/vault.ao", src)
	if diag != nil {
		t.Fatalf("parseFile failed: %s", diag.Message)
	}
	if diag := checkFile(f); diag != nil {
		t.Fatalf("checkFile failed: %s", diag.Message)
	}
	emitted, err := emitGnoWithSourceMap(f, GnoEmitOptions{ForVerify: true})
	if err != nil {
		t.Fatalf("emitGnoWithSourceMap failed: %v", err)
	}
	sm := emitted.SourceMap
	if sm == nil {
		t.Fatalf("expected non-nil source map")
	}
	hdr := sm.FnHeader["withdraw_demo"]
	if hdr.File != "packages/demo/vault.ao" || hdr.Line != 10 {
		t.Fatalf("expected withdraw_demo header at vault.ao:10, got %+v", hdr)
	}

	// 1. Postcondition failure pins to exact second `ensures` line (line 15), NOT line 10!
	locPost := sm.ResolveDiagnostic(gnoproveJSONDiag{
		Kind:    "verification_failure",
		Func:    "withdraw_demo",
		Line:    hdr.GnoLine,
		Message: "Postcondition of withdraw_demo might not hold. Assertion result == a + b might not hold.",
	}, f.Path)
	if locPost.File != "packages/demo/vault.ao" || locPost.Line != 15 {
		t.Fatalf("expected postcondition mapped to vault.ao:15, got %+v", locPost)
	}

	// 2. Loop invariant failure pins to exact second `invariant` line (line 20).
	locInv := sm.ResolveDiagnostic(gnoproveJSONDiag{
		Kind:    "verification_failure",
		Func:    "withdraw_demo",
		Line:    hdr.GnoLine,
		Message: "Loop invariant i <= n might not be preserved.",
	}, f.Path)
	if locInv.Line != 20 {
		t.Fatalf("expected loop invariant mapped to line 20, got %+v", locInv)
	}

	// 3. Explicit proof_assert failure pins to exact proof_assert line (line 24).
	locAssert := sm.ResolveDiagnostic(gnoproveJSONDiag{
		Kind:    "verification_failure",
		Func:    "withdraw_demo",
		Line:    hdr.GnoLine,
		Message: "Assert might fail. Assertion i == n might not hold.",
	}, f.Path)
	if locAssert.Line != 24 {
		t.Fatalf("expected proof_assert mapped to line 24, got %+v", locAssert)
	}

	// 4. Overflow failure pins to exact `sum := a + b` statement (line 25).
	locOvf := sm.ResolveDiagnostic(gnoproveJSONDiag{
		Kind:      "verification_failure",
		Func:      "withdraw_demo",
		Line:      hdr.GnoLine,
		Message:   "Assert might fail. Assertion -9223372036854775808 <= a + b && a + b <= 9223372036854775807 might not hold.",
		Generated: "assert -9223372036854775808 <= a + b && a + b <= 9223372036854775807 // overflow",
	}, f.Path)
	if locOvf.Line != 25 {
		t.Fatalf("expected overflow mapped to line 25, got %+v", locOvf)
	}

	// 5. Callee precondition failure pins to exact `helper_pos(sum)` call-site (line 26).
	locCall := sm.ResolveDiagnostic(gnoproveJSONDiag{
		Kind:    "verification_failure",
		Func:    "withdraw_demo",
		Line:    hdr.GnoLine,
		Message: "Precondition of helper_pos might not hold.",
	}, f.Path)
	if locCall.Line != 26 {
		t.Fatalf("expected callee precond mapped to line 26, got %+v", locCall)
	}

	// 6. Counterexample parsing + Aion hint adaptation.
	cex := parseGnoproveCounterexample("a = 9223372036854775807, b = 1, ok = false")
	if cex["a"] != int64(9223372036854775807) || cex["b"] != int64(1) || cex["ok"] != false {
		t.Fatalf("unexpected parsed counterexample: %#v", cex)
	}
	hint := adaptHintToAion("Strengthen `//@ requires` or add `//@ invariant`.")
	if strings.Contains(hint, "//@") || !strings.Contains(hint, "`requires`") || !strings.Contains(hint, "`invariant`") {
		t.Fatalf("unexpected adapted hint: %q", hint)
	}

	// 7. SARIF 2.1.0 remapping from temp unit.gno -> packages/demo/vault.ao:15.
	rawSarif := `{"version":"2.1.0","runs":[{"results":[{"ruleId":"gnoprove/verification-failure","message":{"text":"withdraw_demo: Postcondition of withdraw_demo might not hold. Assertion result == a + b might not hold. hint: strengthen ` + "`//@ requires`" + `"},"locations":[{"physicalLocation":{"artifactLocation":{"uri":"/tmp/aion-gnoprove-123/unit.gno"},"region":{"startLine":` + jsonLineStr(hdr.GnoLine) + `}}}]}]}]}`
	remapped := remapSARIFToAion([]byte(rawSarif), sm, f.Path)
	var doc map[string]any
	if err := json.Unmarshal(remapped, &doc); err != nil {
		t.Fatalf("invalid remapped SARIF JSON: %v", err)
	}
	runs := doc["runs"].([]any)
	res0 := runs[0].(map[string]any)["results"].([]any)[0].(map[string]any)
	phys := res0["locations"].([]any)[0].(map[string]any)["physicalLocation"].(map[string]any)
	uri := phys["artifactLocation"].(map[string]any)["uri"].(string)
	startLine := int(phys["region"].(map[string]any)["startLine"].(float64))
	if uri != "packages/demo/vault.ao" || startLine != 15 {
		t.Fatalf("expected SARIF remapped to packages/demo/vault.ao:15, got %s:%d\n%s", uri, startLine, string(remapped))
	}
	msgTxt := res0["message"].(map[string]any)["text"].(string)
	if strings.Contains(msgTxt, "//@") {
		t.Fatalf("expected SARIF message hint adapted to Aion syntax, got: %s", msgTxt)
	}
}

func jsonLineStr(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func TestPhase0TypedHIRAndCertHonestyAndEmitGnoFailClosed(t *testing.T) {
	// 1. Checker populates ExprTypes and ResolvedCalls; tier2_pending does NOT mark cert as "proven".
	src := `package demo

func helper(x u8) i64
	ensures result >= 0 && result <= 255
{
	return i64(x)
}

func all_pos(s []i64) bool
	ensures result ==> forall x in s: x > 0
{
	var i i64 = 0
	for i < len(s) {
		if s[i] <= 0 {
			return false
		}
		i = i + 1
	}
	return true
}

func caller(a u8) i64 {
	return helper(a)
}
`
	f, diag := parseFile("demo.ao", src)
	if diag != nil {
		t.Fatalf("parseFile: %s", diag.Message)
	}
	if diag := checkFile(f); diag != nil {
		t.Fatalf("checkFile: %s", diag.Message)
	}
	if len(f.ExprTypes) == 0 {
		t.Fatalf("expected Checker to populate File.ExprTypes")
	}
	if len(f.ResolvedCalls) == 0 {
		t.Fatalf("expected Checker to populate File.ResolvedCalls")
	}
	foundHelperCall := false
	for ce, fn := range f.ResolvedCalls {
		if ce.Callee == "helper" && fn != nil && fn.Name == "helper" {
			foundHelperCall = true
		}
	}
	if !foundHelperCall {
		t.Fatalf("expected ResolvedCalls to contain helper call")
	}

	obs, diag := proveFile(f)
	if diag != nil {
		t.Fatalf("proveFile: %s", diag.Message)
	}
	c := buildCert("sha256:test", "demo", nil, obs)
	if c.Status != "tier2_pending" {
		t.Fatalf("expected Cert.Status == \"tier2_pending\" when unresolved tier2 specs exist, got %q", c.Status)
	}

	// 2. emit-gno restores make([]T, n), make(Map[K,V]), skips generic templates, and preserves u64 max literals.
	srcMake := `package demo

func id[T](x T) T {
	return x
}

func use_containers() u64 {
	var xs []i64 = make([]i64, 4)
	var m Map[i64, str] = make(Map[i64, str])
	_ = id[i64](len(xs))
	_ = len(m)
	var big u64 = 18446744073709551615
	return big
}
`
	fm, diag := parseFile("make_demo.ao", srcMake)
	if diag != nil {
		t.Fatalf("parseFile make_demo: %s", diag.Message)
	}
	if diag := resolveConsts(fm); diag != nil {
		t.Fatalf("resolveConsts: %s", diag.Message)
	}
	if diag := monomorphizeFile(fm); diag != nil {
		t.Fatalf("monomorphizeFile: %s", diag.Message)
	}
	if diag := checkFile(fm); diag != nil {
		t.Fatalf("checkFile make_demo: %s", diag.Message)
	}
	gnoOut, err := emitGno(fm)
	if err != nil {
		t.Fatalf("emitGno make_demo failed: %v", err)
	}
	for _, want := range []string{"make([]int64, 4)", "make(map[int64]string)", "18446744073709551615", "func id__i64("} {
		if !strings.Contains(gnoOut, want) {
			t.Errorf("emitGno make_demo missing %q:\n%s", want, gnoOut)
		}
	}
	if strings.Contains(gnoOut, "func id(x T)") || strings.Contains(gnoOut, "make_slice_") || strings.Contains(gnoOut, "make_map:") {
		t.Errorf("emitGno leaked generic template or internal desugared name:\n%s", gnoOut)
	}

	// 3. emit-gno fails closed on mut scalar, with mut, and closures instead of silently mis-lowering.
	failCases := []struct {
		name string
		src  string
		want string
	}{
		{
			name: "mut_scalar",
			src:  "package p\nfunc bump(mut x i64) { x = x + 1 }\n",
			want: "mut scalar/value parameter",
		},
		{
			name: "with_mut",
			src:  "package p\ntype A struct { v i64 }\nfunc f(mut xs []A) { with mut a := xs[0] { a.v = 1 } }\n",
			want: "with mut projection",
		},
		{
			name: "closure",
			src:  "package p\nfunc f() i64 { g := func(x i64) i64 { return x + 1 }\n return g(1) }\n",
			want: "closure is unsupported",
		},
	}
	for _, fc := range failCases {
		t.Run(fc.name, func(t *testing.T) {
			ff, d := parseFile(fc.name+".ao", fc.src)
			if d != nil {
				t.Fatalf("parse: %s", d.Message)
			}
			if d := checkFile(ff); d != nil {
				t.Fatalf("check: %s", d.Message)
			}
			if _, err := emitGno(ff); err == nil || !strings.Contains(err.Error(), fc.want) {
				t.Fatalf("expected fail-closed error containing %q, got %v", fc.want, err)
			}
		})
	}
}
