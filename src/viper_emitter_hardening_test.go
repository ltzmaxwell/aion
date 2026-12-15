package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Phase 17 Gate: verifies bitwise width axioms (u64/u8), str->[]u8 byte bounds,
// Ref[T] auto-deref value/mut method calls, and u8 slice push preservation in live Silicon.
func TestViperPhase17EmitterHardening(t *testing.T) {
	src := `package p17_hardening

type Counter struct {
    n i64
}

func new_counter() Ref[Counter]
    ensures !is_nil(result)
{
    return new(Counter{n: 0})
}

func (c mut Counter) add(x i64) i64
    requires c.n >= 0 && c.n <= 1000 && x >= 0 && x <= 100
    ensures result >= 0 && c.n >= 0
{
    c.n = c.n + x
    return c.n
}

func (c Counter) val() i64
    ensures result == c.n
{
    return c.n
}

func test_ref_auto_deref() i64
    ensures result >= 0
{
    var h = new_counter()
    h.n = 10
    _ = h.add(5)
    return h.val()
}

func test_u64_bitops(a u64, b u64) u64 {
    return ((a << u64(1)) | (b & u64(1))) ^ u64(3)
}

func count_bytes_u8(bs []u8) i64
    ensures result >= 0
{
    return len(bs)
}

func test_str_to_bytes_u8(s str) i64
    ensures result >= 0
{
    return count_bytes_u8(str_to_bytes(s))
}

func test_push_u8_bitop(mut buf []u8, x i64) i64
    requires x >= 0 && len(buf) <= 1000
    ensures result >= 0
{
    push(mut buf, (x & 127) | 128)
    return len(buf)
}

type Rater interface {
    rate(x i64) i64
        requires x >= 0 && x <= 100
        ensures result >= 0 && result <= x
}

type HalfRater struct {
    tag i64
}

func (r HalfRater) rate(x i64) i64
    requires x >= 0 && x <= 100
    ensures result >= 0 && result <= x
{
    return x / 2
}

func make_rater() Rater {
    var r Rater = HalfRater{tag: 1}
    r = HalfRater{tag: 2}
    return r
}

func test_iface_boxing(v i64) i64
    requires v >= 0 && v <= 100
    ensures result >= 0 && result <= v
{
    r := make_rater()
    return r.rate(v)
}
`
	vInfo, vDiag, vpr := runLiveSiliconSrc(t, "p17_hardening.ao", src)
	if !hasLiveNativeSilicon() {
		t.Skip("live native Silicon unavailable")
	}
	if vDiag != nil || vInfo == nil || vInfo.Verdict != "verified" {
		t.Fatalf("Phase 17 emitter hardening failed in live Silicon: diag=%+v info=%+v\nVPR:\n%s", vDiag, vInfo, vpr)
	}
}

// Verifies recursive Ref[T] structs automatically use RefInv_<T> predicates even when AutoFold=false.
func TestViperRecursiveRefDefaultPredicate(t *testing.T) {
	src := `package rec_default

type Link struct {
    val  i64
    next Ref[Link]
} invariant (n) n.val >= 0

func push_link(v i64, sink prev Ref[Link]) Ref[Link]
    requires v >= 0
    ensures !is_nil(result)
{
    return new(Link{val: v, next: prev})
}
`
	f, d := parseFile("rec_default.ao", src)
	if d != nil {
		t.Fatalf("parseFile: %+v", d)
	}
	if cd := checkFile(f); cd != nil {
		t.Fatalf("checkFile: %+v", cd)
	}
	emitted, err := emitViperWithSourceMap(f, ViperEmitOptions{CheckOverflow: true, AutoFold: false, ForVerify: true})
	if err != nil {
		t.Fatalf("emitViper: %v", err)
	}
	if !hasLiveNativeSilicon() {
		return
	}
	cfg := defaultViperConfig()
	cfg.Enabled = true
	cfg.AutoFold = false
	_, vInfo, _, vDiag := runViperVerify(f, cfg)
	if vDiag != nil || vInfo == nil || vInfo.Verdict != "verified" {
		t.Fatalf("recursive Ref[T] failed with AutoFold=false: diag=%+v info=%+v\nVPR:\n%s", vDiag, vInfo, emitted.Source)
	}
}

// Phase 21 Gate: verifies persistent immutable Ref[T] shared-subtree rotations (wildcard perms),
// loop str inU8 preservation, Map[str,i64] keys inU8/len bounds, and u64 shift-1<<63 wrap safety.
func TestViperPhase21PersistentRefAndWrapAxioms(t *testing.T) {
	src := `package p21_hardening

type TreeNode struct {
    key   str
    val   i64
    left  Ref[TreeNode]
    right Ref[TreeNode]
}

func make_tree(k str, v i64, l Ref[TreeNode], r Ref[TreeNode]) Ref[TreeNode] {
    return new(TreeNode{key: k, val: v, left: l, right: r})
}

func rotate_right(y Ref[TreeNode]) Ref[TreeNode] {
    if is_nil(y) {
        return y
    }
    x := y.left
    if is_nil(x) {
        return y
    }
    ny := make_tree(y.key, y.val, x.right, y.right)
    return make_tree(x.key, x.val, x.left, ny)
}

func join_repeated(s str, n i64) str
    requires n >= 0 && n <= 16
{
    var out str = ""
    var i i64 = 0
    for i < n
        invariant i >= 0 && i <= n
    {
        out = out + s
        i = i + 1
    }
    return out
}

func u64_mag_mask(x u64) u64 {
    var sign u64 = u64(1) << u64(63)
    var mask u64 = sign - u64(1)
    return x & mask
}

func map_str_keys_roundtrip(m Map[str, i64]) str {
    ks := map_keys(m)
    var out str = ""
    var i i64 = 0
    for i < len(ks)
        invariant i >= 0
    {
        out = out + ks[i]
        i = i + 1
    }
    return out
}
`
	vInfo, vDiag, vpr := runLiveSiliconSrc(t, "p21_hardening.ao", src)
	if !hasLiveNativeSilicon() {
		t.Skip("live native Silicon unavailable")
	}
	if vDiag != nil || vInfo == nil || vInfo.Verdict != "verified" {
		t.Fatalf("Phase 21 emitter hardening failed in live Silicon: diag=%+v info=%+v\nVPR:\n%s", vDiag, vInfo, vpr)
	}
}

func TestProtocolReversePolishTier1Handshake(t *testing.T) {
	src := `package rp_tier1

type Pool struct {
    rx i64
    ry i64
} invariant (p) p.rx >= 1 && p.rx <= 10000000 && p.ry >= 1 && p.ry <= 10000000

@pure func newer(h i64, r i64, lh i64, lr i64) bool {
    if h > lh {
        return true
    }
    return h == lh && r > lr
}

func quote_bounded(p Pool, dx i64) i64
    requires dx >= 1 && dx <= 10000000 - p.rx
    ensures result >= 0 && result < p.ry
{
    num := dx * p.ry
    den := p.rx + dx
    return num / den
}

func guard_negated_compound(h i64, r i64, lh i64, lr i64) bool
    requires h >= 1 && r >= 0 && lh >= 0 && lr >= 0
    ensures result ==> newer(h, r, lh, lr)
{
    if !(h > lh || (h == lh && r > lr)) {
        return false
    }
    return true
}
`
	f, d := parseFile("rp_tier1.ao", src)
	if d != nil {
		t.Fatalf("parse failed: %v", d)
	}
	if d := checkFile(f); d != nil {
		t.Fatalf("checkFile failed: %v", d)
	}
	obs, pd := proveFile(f)
	if pd != nil {
		t.Fatalf("Tier-1 falsely rejected valid protocol code (expected proven or tier2_pending): %v", pd)
	}
	if len(obs) == 0 {
		t.Fatalf("expected Tier-1 obligations, got 0")
	}
}

func TestProtocolReversePolishViperEmitterAndStrCat(t *testing.T) {
	src := `package rp_viper

type Box struct {
    h i64
}

type Node struct {
    key   str
    hash  str
    left  Ref[Node]
    right Ref[Node]
}

@pure ghost func all_lt(n Ref[Node], hi str) bool {
    if is_nil(n) {
        return true
    }
    return str_cmp(n.key, hi) < 0 && all_lt(n.left, hi) && all_lt(n.right, hi)
}

@pure ghost func nh(n Ref[Node]) i64
    ensures result >= 0
{
    if is_nil(n) {
        return 0
    }
    lh := nh(n.left)
    rh := nh(n.right)
    if lh >= rh {
        return 1 + lh
    }
    return 1 + rh
}

lemma all_lt_trans(n Ref[Node], k1 str, k2 str)
    requires all_lt(n, k1)
    requires str_cmp(k1, k2) < 0
    ensures all_lt(n, k2)
    decreases nh(n)
{
    if !is_nil(n) {
        all_lt_trans(n.left, k1, k2)
        all_lt_trans(n.right, k1, k2)
    }
}

func make_box() Box
    ensures result.h == 1
{
    return Box{h: 1}
}

func digest(k str, v str) str
    ensures result == sha256_hex("pfx|" + k + "|" + v)
{
    return sha256_hex("pfx|" + k + "|" + v)
}
`
	vInfo, vDiag, vpr := runLiveSiliconSrc(t, "rp_viper.ao", src)
	for _, want := range []string{
		"domain AionStrOrder",
		"domain AionStrCat",
		"strCat(",
		"r != null ==> (",
		"decreases RefInv_Node(n)",
		"res0.T_Box_f_h",
	} {
		if !strings.Contains(vpr, want) {
			t.Errorf("expected emitted Viper to contain %q\nVPR:\n%s", want, vpr)
		}
	}
	if !hasLiveNativeSilicon() {
		t.Skip("live native Silicon unavailable")
	}
	if vDiag != nil || vInfo == nil || vInfo.Verdict != "verified" {
		t.Fatalf("expected live Silicon verification pass: diag=%+v info=%+v\nVPR:\n%s", vDiag, vInfo, vpr)
	}
}

func TestProtocolReversePolishPrettifyAndArith(t *testing.T) {
	raw := "Assertion get_T_Pool_T_Pool_f_total_shares(pool_out) == pfn_seq_sum(shares_out, |shares_out|) && res0 >= 0 might not hold."
	pretty := prettifyViperExpr(raw)
	for _, want := range []string{"pool.total_shares", "seq_sum(", "result >= 0"} {
		if !strings.Contains(pretty, want) {
			t.Errorf("prettifyViperExpr(%q) = %q, expected %q", raw, pretty, want)
		}
	}

	src := `package rp_amm

type Pool struct {
    rx i64
    ry i64
} invariant (p) p.rx >= 1 && p.rx <= 10000000 && p.ry >= 1 && p.ry <= 10000000

func swap_k(mut p Pool, dx i64) i64
    requires dx >= 1 && dx <= 10000000 - p.rx
    ensures result >= 0 && result < old(p.ry)
    ensures p.rx * p.ry >= old(p.rx) * old(p.ry)
{
    num := dx * 9970 * p.ry
    den := p.rx * 10000 + dx * 9970
    dy := num / den
    if dy <= 0 || dy >= p.ry {
        return 0
    }
    p.rx = p.rx + dx
    p.ry = p.ry - dy
    return dy
}
`
	vInfo, vDiag, vpr := runLiveSiliconSrc(t, "rp_amm.ao", src)
	if !strings.Contains(vpr, "domain AionArith") {
		t.Errorf("expected domain AionArith in emitted Viper")
	}
	if !hasLiveNativeSilicon() {
		t.Skip("live native Silicon unavailable")
	}
	if vDiag != nil || vInfo == nil || vInfo.Verdict != "verified" {
		t.Fatalf("expected nonlinear AMM k' >= k to verify in Silicon: diag=%+v info=%+v", vDiag, vInfo)
	}
}

func TestProtocolReversePolishLeanHelpersAndProveAssistInsert(t *testing.T) {
	// 1. Lean 4 composed pure helper unfolding (0 sorry)
	src := `package rp_lean

@pure func supermaj(v i64, tot i64) bool
    requires tot >= 3 && tot <= 1000000
    requires v >= 0 && v <= tot
    ensures result == (3 * v > 2 * tot)
{
    return 3 * v > 2 * tot
}

func check_commit(v i64, tot i64) bool
    requires tot >= 3 && tot <= 1000000
    requires v >= 0 && v <= tot
    ensures result == supermaj(v, tot)
{
    if !supermaj(v, tot) {
        return false
    }
    return true
}
`
	f, d := parseFile("rp_lean.ao", src)
	if d != nil || checkFile(f) != nil {
		t.Fatalf("parse/check failed: %v", d)
	}
	leanPath := filepath.Join(t.TempDir(), "RpLean.lean")
	sum, err := exportLeanFileWithOptions(f, leanPath, true)
	if err != nil {
		t.Fatalf("exportLeanFileWithOptions failed: %v", err)
	}
	rawLean, err := os.ReadFile(leanPath)
	if err != nil {
		t.Fatalf("read exported Lean failed: %v", err)
	}
	leanSrc := string(rawLean)
	if !strings.Contains(leanSrc, "dsimp only [supermaj] at *") {
		t.Errorf("expected Lean proof to unfold pure helper `supermaj`, got:\n%s", leanSrc)
	}
	if sum.SorryCount != 0 || strings.Contains(leanSrc, "sorry") {
		t.Errorf("expected 0-sorry Lean export for composed pure helper (sum=%+v), got:\n%s", sum, leanSrc)
	}
	if leanBin, _ := findLeanBinary(""); leanBin != "" {
		if _, verr := verifyLeanFile(leanPath, leanBin); verr != nil {
			t.Fatalf("Lean 4 kernel rejected composed helper proof: %v\n%s", verr, leanSrc)
		}
	}

	// 2. applyProveAssistToSource inserts candidate invariants ahead of existing invariant lines
	loopSrc := `package rp_pa

func f(n i64) i64
    requires n >= 0 && n <= 100
{
    var i i64 = 0
    for i < n
        invariant i >= 0
    {
        i = i + 1
    }
    return i
}
`
	patched, diff, perr := applyProveAssistToSource("rp_pa.ao", loopSrc, []SynthesizedLoopInv{
		{Fn: "f", LoopLine: 7, Invariants: []string{"i <= n"}, Verified: true},
	}, nil)
	if perr != nil {
		t.Fatalf("applyProveAssistToSource failed: %v", perr)
	}
	if !strings.Contains(patched, "invariant i <= n\n        invariant i >= 0") {
		t.Fatalf("expected synthesized invariant inserted ahead of existing invariant:\n%s\ndiff:\n%s", patched, diff)
	}
}

