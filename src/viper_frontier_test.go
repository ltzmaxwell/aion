package main

import (
	"strings"
	"testing"
)

// noLiveSilicon says why the real Viper is not run, or "" when it is.
func noLiveSilicon() string {
	if testing.Short() {
		return "real Viper runs are left out with -short"
	}
	javaBin, _ := findViperJava("")
	if javaBin == "" || findViperLocalJar("") == "" || findViperZ3("") == "" {
		return "native Viper (Silicon) is not installed"
	}
	return ""
}

func hasLiveNativeSilicon(t *testing.T) bool {
	t.Helper()
	why := noLiveSilicon()
	if why != "" {
		t.Log(why)
	}
	return why == ""
}

func needLiveSilicon(t *testing.T) {
	t.Helper()
	if why := noLiveSilicon(); why != "" {
		t.Skip(why)
	}
}

func runLiveSiliconSrc(t *testing.T, filename, src string) (*ViperInfo, *Diagnostic, string) {
	t.Helper()
	f, d := parseFile(filename, src)
	if d != nil {
		t.Fatalf("parseFile(%s): %+v", filename, d)
	}
	if cd := checkFile(f); cd != nil {
		t.Fatalf("checkFile(%s): %+v", filename, cd)
	}
	emitted, err := emitViperWithSourceMap(f, ViperEmitOptions{CheckOverflow: true, AutoFold: true, ForVerify: true})
	if err != nil {
		t.Fatalf("emitViper(%s): %v", filename, err)
	}
	if !hasLiveNativeSilicon(t) {
		return nil, nil, emitted.Source
	}
	cfg := defaultViperConfig()
	cfg.Enabled = true
	cfg.AutoFold = true
	_, vInfo, _, vDiag := runViperVerify(f, cfg)
	return vInfo, vDiag, emitted.Source
}

func TestViperFrontierRecursiveRefPredicates(t *testing.T) {
	goodSrc := `package rec_heap

type Node struct {
	val  i64
	next Ref[Node]
} invariant (n) n.val >= 0

@pure ghost func list_len(r Ref[Node]) i64
	ensures result >= 0
{
	if is_nil(r) {
		return 0
	}
	return 1 + list_len(r.next)
}

func push_front(v i64, sink tail Ref[Node]) Ref[Node]
	requires v >= 0
	ensures !is_nil(result)
	ensures result.val == v
	ensures list_len(result) == 1 + old(list_len(tail))
{
	return new(Node{val: v, next: tail})
}

func bump_head(mut r Ref[Node]) i64
	requires !is_nil(r)
	requires r.val <= 1000
	ensures result == old(r.val) + 1
	ensures r.val == result
{
	r.val = r.val + 1
	return r.val
}

func read_head_explicit(r Ref[Node]) i64
	requires !is_nil(r)
	ensures result >= 0
{
	ghost {
		unfold(r)
	}
	v := r.val
	ghost {
		fold(r)
	}
	return v
}
`
	vInfo, vDiag, vpr := runLiveSiliconSrc(t, "rec_heap.ao", goodSrc)
	for _, want := range []string{
		"predicate RefInv_Node(r: Ref)",
		"(r.H_Node_next != null ==> RefInv_Node(r.H_Node_next))",
		"function pfn_list_len(r: Ref): Int",
		"unfolding acc(RefInv_Node(r), 1/2) in",
		"fold RefInv_Node(",
		"unfold RefInv_Node(r)",
	} {
		if !strings.Contains(vpr, want) {
			t.Fatalf("emitted Viper missing %q:\n%s", want, vpr)
		}
	}
	if hasLiveNativeSilicon(t) {
		if vDiag != nil || vInfo == nil || vInfo.Verdict != "verified" {
			t.Fatalf("live Silicon failed on valid recursive Ref[Node] proofs: diag=%+v info=%+v\n--- VPR ---\n%s", vDiag, vInfo, vpr)
		}

		// Negative: mutating r.val to -1 breaks Node's invariant on auto-fold -> MUST be rejected!
		badSrc := `package rec_heap_bad
type Node struct {
	val  i64
	next Ref[Node]
} invariant (n) n.val >= 0

func break_inv(mut r Ref[Node]) i64
	requires !is_nil(r)
{
	r.val = -1
	return r.val
}
`
		bInfo, bDiag, _ := runLiveSiliconSrc(t, "rec_heap_bad.ao", badSrc)
		if bDiag == nil || (bInfo != nil && bInfo.Verdict == "verified") {
			t.Fatalf("expected live Silicon to reject invariant-breaking Ref[Node] mutation, got info=%+v", bInfo)
		}
	}
}

func TestViperFrontierInterfaceBehavioralSubtyping(t *testing.T) {
	goodSrc := `package iface_sub

type Scorer interface {
	score(x i64) i64
		requires x >= 0 && x <= 1000
		ensures result >= x
}

type DoubleScorer struct {
	bonus i64
} invariant (s) s.bonus >= 0 && s.bonus <= 100

func (s DoubleScorer) score(x i64) i64
	requires x >= 0 && x <= 1000
	ensures result == x * 2 + s.bonus
{
	return x * 2 + s.bonus
}

func use_scorer(s Scorer, v i64) i64
	requires v >= 0 && v <= 1000
	ensures result >= v
{
	return s.score(v)
}
`
	vInfo, vDiag, vpr := runLiveSiliconSrc(t, "iface_sub.ao", goodSrc)
	for _, want := range []string{
		"method __iface_Scorer_score(",
		"method __iface_refines_Scorer_DoubleScorer_score(",
	} {
		if !strings.Contains(vpr, want) {
			t.Fatalf("emitted Viper missing %q:\n%s", want, vpr)
		}
	}
	if hasLiveNativeSilicon(t) {
		if vDiag != nil || vInfo == nil || vInfo.Verdict != "verified" {
			t.Fatalf("live Silicon failed on valid interface behavioral subtyping: diag=%+v info=%+v\n--- VPR ---\n%s", vDiag, vInfo, vpr)
		}

		// Negative 1: implementation violates covariant postcondition (returns x - 1 < x).
		badPostSrc := `package iface_bad_post
type Scorer interface {
	score(x i64) i64
		requires x >= 0 && x <= 1000
		ensures result >= x
}
type BadScorer struct { tag i64 }
func (s BadScorer) score(x i64) i64
	requires x >= 0 && x <= 1000
	ensures result == x - 1
{
	return x - 1
}
`
		bpInfo, bpDiag, _ := runLiveSiliconSrc(t, "iface_bad_post.ao", badPostSrc)
		if bpDiag == nil || (bpInfo != nil && bpInfo.Verdict == "verified") {
			t.Fatalf("expected live Silicon to reject postcondition-violating interface impl, got info=%+v", bpInfo)
		}

		// Negative 2: implementation strengthens precondition (requires x >= 10 instead of x >= 0).
		badPreSrc := `package iface_bad_pre
type Scorer interface {
	score(x i64) i64
		requires x >= 0 && x <= 1000
		ensures result >= x
}
type StrictScorer struct { tag i64 }
func (s StrictScorer) score(x i64) i64
	requires x >= 10 && x <= 1000
	ensures result >= x
{
	return x + 1
}
`
		bprInfo, bprDiag, _ := runLiveSiliconSrc(t, "iface_bad_pre.ao", badPreSrc)
		if bprDiag == nil || (bprInfo != nil && bprInfo.Verdict == "verified") {
			t.Fatalf("expected live Silicon to reject precondition-strengthening interface impl, got info=%+v", bprInfo)
		}
	}
}

func TestViperFrontierClosureContracts(t *testing.T) {
	goodSrc := `package main

func good_inc(a i64) i64
	requires a >= 0 && a <= 100
	ensures result == a + 1
{
	return a + 1
}

func apply_inc(f func(x i64) i64 requires x >= 0 && x <= 100 ensures result > x, v i64) i64
	requires v >= 0 && v <= 100
	ensures result > v
{
	return f(v)
}

func use_closures(n i64) i64
	requires n >= 0 && n <= 100
	ensures result > n
{
	a := apply_inc(good_inc, n)
	b := apply_inc(func(y i64) i64 { return y + 2 }, n)
	if a > b {
		return a
	}
	return b
}

func main() i64 {
	r := use_closures(10)
	print_i64(r)
	return 0
}
`
	vInfo, vDiag, vpr := runLiveSiliconSrc(t, "clos_good.ao", goodSrc)
	for _, want := range []string{
		"__aion_call_cfn_apply_inc_f_",
		"__closure_refines_apply_inc_",
	} {
		if !strings.Contains(vpr, want) {
			t.Fatalf("emitted Viper missing %q:\n%s", want, vpr)
		}
	}
	// Verify runtime execution compiles and runs with 0 leaks too!
	stdout, stderr, rc, _ := runAionCode(t, goodSrc)
	if rc != 0 || strings.TrimSpace(stdout) != "12" {
		t.Fatalf("closure contract program runtime failed: rc=%d stdout=%q stderr=%q", rc, stdout, stderr)
	}

	if hasLiveNativeSilicon(t) {
		if vDiag != nil || vInfo == nil || vInfo.Verdict != "verified" {
			t.Fatalf("live Silicon failed on valid closure contracts: diag=%+v info=%+v\n--- VPR ---\n%s", vDiag, vInfo, vpr)
		}

		// Negative: passing a closure returning `y` (not `> y`) MUST fail Silicon!
		badSrc := `package clos_bad
func apply_inc(f func(x i64) i64 requires x >= 0 && x <= 100 ensures result > x, v i64) i64
	requires v >= 0 && v <= 100
	ensures result > v
{
	return f(v)
}
func call_bad(n i64) i64
	requires n >= 0 && n <= 100
	ensures result > n
{
	return apply_inc(func(y i64) i64 { return y }, n)
}
`
		bInfo, bDiag, _ := runLiveSiliconSrc(t, "clos_bad.ao", badSrc)
		if bDiag == nil || (bInfo != nil && bInfo.Verdict == "verified") {
			t.Fatalf("expected live Silicon to reject broken closure contract, got info=%+v", bInfo)
		}
	}
}

// TestViperRecursiveStructWFExcludesStructInvariant verifies that the inductive
// well-formedness domain `WF_T_<S>` emitted for recursive structs encodes pure type
// bounds only and never smuggles `inv_<S>` back into `sharedClauses` / by-ref closure havoc.
func TestViperRecursiveStructWFExcludesStructInvariant(t *testing.T) {
	badSrc := `package rec_inv_clos_bad

type Node struct {
	val i64
	kids []Node
} invariant (n) n.val >= 0

func bad_closure() i64
	ensures result >= 0
{
	var n Node = Node{val: 1, kids: make([]Node, 0)}
	f := func() {
		n.val = -1
	}
	f()
	return n.val
}
`
	bInfo, bDiag, vpr := runLiveSiliconSrc(t, "rec_inv_clos_bad.ao", badSrc)
	start := strings.Index(vpr, "domain WF_T_Node {")
	if start < 0 {
		t.Fatalf("expected domain WF_T_Node in emitted Viper:\n%s", vpr)
	}
	end := strings.Index(vpr[start:], "\n}\n")
	if end < 0 {
		t.Fatalf("unterminated domain WF_T_Node in emitted Viper")
	}
	wfBlock := vpr[start : start+end]
	if strings.Contains(wfBlock, "inv_Node") || strings.Contains(wfBlock, "inv_T_Node") {
		t.Fatalf("WF_T_Node must NOT reference struct invariant inv_Node:\n%s", wfBlock)
	}
	if hasLiveNativeSilicon(t) {
		if bDiag == nil || (bInfo != nil && bInfo.Verdict == "verified") {
			t.Fatalf("expected live Silicon to reject broken recursive-struct invariant after by-ref closure write, got info=%+v\n--- VPR ---\n%s", bInfo, vpr)
		}
		if !strings.Contains(bDiag.Error(), "Postcondition of bad_closure might not hold") {
			t.Fatalf("expected Postcondition failure on bad_closure, got: %v", bDiag)
		}

		// Positive counterpart: when the closure preserves `n.val >= 0` and restores it,
		// Silicon verifies `good_closure` cleanly.
		goodSrc := `package rec_inv_clos_good

type Node struct {
	val i64
	kids []Node
} invariant (n) n.val >= 0

func good_closure() i64
	ensures result >= 0
{
	var n Node = Node{val: 1, kids: make([]Node, 0)}
	f := func() {
		n.val = 2
	}
	f()
	if n.val < 0 {
		return 0
	}
	return n.val
}
`
		gInfo, gDiag, gvpr := runLiveSiliconSrc(t, "rec_inv_clos_good.ao", goodSrc)
		if gDiag != nil || gInfo == nil || gInfo.Verdict != "verified" {
			t.Fatalf("expected live Silicon to verify valid recursive-struct closure, got diag=%v info=%+v\n--- VPR ---\n%s", gDiag, gInfo, gvpr)
		}
	}
}
