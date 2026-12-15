package main

import (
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
