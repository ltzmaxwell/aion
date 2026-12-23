package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

type m85RCStats struct {
	allocs int64
	frees  int64
	incs   int64
	decs   int64
	live   int64
}

var m85RCStatsRe = regexp.MustCompile(`\[aion rc-stats\] allocs=(\d+) frees=(\d+) incs=(\d+) decs=(\d+) live=(\d+)`)

func parseM85RCStats(t *testing.T, out string) m85RCStats {
	t.Helper()
	m := m85RCStatsRe.FindStringSubmatch(out)
	if len(m) != 6 {
		t.Fatalf("missing [aion rc-stats] line in output:\n%s", out)
	}
	must := func(s string) int64 {
		v, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			t.Fatalf("parse rc-stats int %q: %v", s, err)
		}
		return v
	}
	return m85RCStats{
		allocs: must(m[1]),
		frees:  must(m[2]),
		incs:   must(m[3]),
		decs:   must(m[4]),
		live:   must(m[5]),
	}
}

func runM85Sanitized(t *testing.T, src string, withStats bool) (string, m85RCStats) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "main.ao")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	certs, cleanup, d, err := autoProveDeps(path, nil)
	if err != nil {
		t.Fatalf("autoProveDeps: %v", err)
	}
	if d != nil {
		t.Fatalf("unexpected diagnostic: %s: %s", d.ErrorCode, d.Message)
	}
	t.Cleanup(cleanup)

	wrapper := makeSanitizerCCWrapper(t)
	origStats := rcStatsFlag
	rcStatsFlag = withStats
	defer func() { rcStatsFlag = origStats }()

	out, runErr, _, _ := compileAndRunConformance(t, path, certs, true, false, wrapper)
	if runErr != nil {
		t.Fatalf("ASan+UBSan run failed: %v\noutput:\n%s", runErr, out)
	}
	var st m85RCStats
	if withStats {
		st = parseM85RCStats(t, out)
		if st.live != 0 || st.allocs != st.frees {
			t.Fatalf("RC imbalance: %+v", st)
		}
	}
	return out, st
}

// TestM85PerceusTryZeroInc verifies that a tight `?` loop returning owned `str` through
// `Result[str, str].Ok(s)` -> `return` -> `match`/`?` -> binding -> drop achieves
// literal 0 `rc_inc` operations and exact 1:1 alloc/free/dec parity under ASan+UBSan.
func TestM85PerceusTryZeroInc(t *testing.T) {
	src := `package main

func make_ok_str() Result[str, str] {
    s := str_slice("abcdefghijklmnopqrstuvwxyz0123456789", 0, 16)
    return Result[str, str].Ok(s)
}

func make_ok_temp() Result[str, str] {
    return Result[str, str].Ok(str_slice("abcdefghijklmnopqrstuvwxyz0123456789", 0, 12))
}

func try_step(i i64) Result[i64, str] {
    a := make_ok_str()?
    b := make_ok_temp()?
    return Result[i64, str].Ok(len(a) + len(b))
}

func main(o OS) i64 {
    out := o.io()
    var acc i64 = 0
    var i i64 = 0
    while i < 1000 {
        match try_step(i) {
            Ok(v) => { acc = acc + v }
            Err(_) => { return 1 }
        }
        i = i + 1
    }
    assert(acc == 28000, "try loop acc")
    _ = out.println("TRY_ZERO_INC_OK")
    return 0
}
`
	out, st := runM85Sanitized(t, src, true)
	if !strings.Contains(out, "TRY_ZERO_INC_OK") {
		t.Fatalf("expected TRY_ZERO_INC_OK, got:\n%s", out)
	}
	if st.incs != 0 {
		t.Fatalf("expected 0 rc_inc ops on pure ownership-transfer ? loop, got %+v", st)
	}
	if st.allocs != 2000 || st.frees != 2000 || st.decs != 2000 {
		t.Fatalf("expected exact 2000 allocs/frees/decs, got %+v", st)
	}
}

// TestM85ReturnLocalMoveAndHazards exercises every subtle ownership/aliasing edge case
// outside `region` under ASan+UBSan so any UAF or double-free traps immediately:
//   - `return x` in conditional branches and early loop exits
//   - `return x` with `defer` present (must disable move so defer cannot mutate returned slice)
//   - `return param` (must never move a parameter)
//   - `return x` inside `region` (arena live_refs must survive region exit)
//   - `match v` on a named local where arm body reassigns `v`
//   - read-only `struct`/`enum` local args (no rc_inc) vs `Ref`-bearing struct (still protected)
func TestM85ReturnLocalMoveAndHazards(t *testing.T) {
	src := `package main

type Pair struct {
    a str
    b []i64
}

enum Msg {
    Text(str)
    Empty
}

type Boxed struct {
    r Ref[Pair]
}

func branch_ret(cond bool) str {
    a := str_slice("alpha_branch", 0, 5)
    b := str_slice("beta_branch", 0, 4)
    if cond {
        return a
    }
    return b
}

func loop_early_ret(target i64) str {
    var i i64 = 0
    while i < 5 {
        s := str_slice("item_payload", 0, 4 + i)
        if i == target {
            return s
        }
        i = i + 1
    }
    return ""
}

func defer_slice_ret() []i64 {
    var xs []i64 = make([]i64, 0)
    push(mut xs, 1)
    push(mut xs, 2)
    defer push(mut xs, 99)
    return xs
}

func param_ret(s str) str {
    return s
}

func region_ret() str {
    region r {
        s := str_slice("arena_value_survives", 0, 11)
        return s
    }
}

func match_reassign_local() str {
    var m Msg = Msg.Text(str_slice("original_msg", 0, 8))
    var out str = ""
    match m {
        Text(s) => {
            m = Msg.Empty
            out = s
        }
        Empty => {
            out = "empty"
        }
    }
    return out
}

func read_pair(p Pair) i64 {
    return len(p.a) + len(p.b)
}

func read_msg(m Msg) i64 {
    match m {
        Text(s) => { return len(s) }
        Empty => { return 0 }
    }
}

func read_boxed(bx Boxed) i64 {
    return len(bx.r.a)
}

func main(o OS) i64 {
    out := o.io()
    assert(branch_ret(true) == "alpha", "branch true")
    assert(branch_ret(false) == "beta", "branch false")
    assert(loop_early_ret(3) == "item_pa", "loop early ret")
    xs := defer_slice_ret()
    // defer push(mut xs, 99) runs on xs after _ret took an independent RC ref (COW detaches on push!)
    assert(len(xs) == 2 && xs[0] == 1 && xs[1] == 2, "defer did not corrupt returned slice")
    p0 := str_slice("param_val", 0, 5)
    assert(param_ret(p0) == "param" && p0 == "param", "param ret preserved")
    assert(region_ret() == "arena_value", "region ret survives")
    assert(match_reassign_local() == "original", "match reassign local safe")

    var nums []i64 = make([]i64, 0)
    push(mut nums, 10)
    push(mut nums, 20)
    pair := Pair{a: str_slice("hello_world", 0, 5), b: nums}
    assert(read_pair(pair) == 7, "read_pair")
    msg := Msg.Text(str_slice("greeting", 0, 8))
    assert(read_msg(msg) == 8, "read_msg")
    bx := Boxed{r: new(Pair{a: str_slice("boxed_str", 0, 5), b: make([]i64, 0)})}
    assert(read_boxed(bx) == 5, "read_boxed")

    _ = out.println("HAZARDS_OK")
    return 0
}
`
	out, _ := runM85Sanitized(t, src, true)
	if !strings.Contains(out, "HAZARDS_OK") {
		t.Fatalf("expected HAZARDS_OK, got:\n%s", out)
	}
}

// TestM85ReturnLocalMovePreservesStructInvariant verifies that `canMoveReturnLocal`
// never bypasses deferred struct invariant checks on either `return a` or
// `return Result.Ok(a)` when a local ruled struct with RC fields was mutated.
func TestM85ReturnLocalMovePreservesStructInvariant(t *testing.T) {
	wrapper := makeSanitizerCCWrapper(t)
	checkTrap := func(name, src string, wantTrap bool) {
		t.Helper()
		dir := t.TempDir()
		path := filepath.Join(dir, "main.ao")
		if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		certs, cleanup, d, err := autoProveDeps(path, nil)
		if err != nil {
			t.Fatalf("%s: autoProveDeps: %v", name, err)
		}
		if d != nil {
			t.Fatalf("%s: unexpected diag: %s: %s", name, d.ErrorCode, d.Message)
		}
		t.Cleanup(cleanup)
		out, runErr, _, _ := compileAndRunConformance(t, path, certs, true, false, wrapper)
		if wantTrap {
			if runErr == nil {
				t.Fatalf("%s: expected runtime struct invariant trap, but program succeeded:\n%s", name, out)
			}
			if !strings.Contains(out, "invariant") && !strings.Contains(out, "rule") {
				t.Fatalf("%s: expected invariant failure message, got err=%v output:\n%s", name, runErr, out)
			}
		} else {
			if runErr != nil {
				t.Fatalf("%s: expected success, got err=%v output:\n%s", name, runErr, out)
			}
		}
	}

	directTrap := `package main

type Acct struct {
    bal  i64
    name str
} invariant (a) a.bal >= 0

func make_acct(d i64) Acct {
    var a Acct = Acct{bal: 0, name: "x"}
    a.bal = d
    return a
}

func main(o OS) i64 {
    out := o.io()
    a := make_acct(-5)
    _ = out.println(i64_to_str(a.bal))
    return 0
}
`
	checkTrap("direct_return_violated_invariant", directTrap, true)

	enumTrap := `package main

type Acct struct {
    bal  i64
    name str
} invariant (a) a.bal >= 0

func make_acct_res(d i64) Result[Acct, str] {
    var a Acct = Acct{bal: 0, name: "x"}
    a.bal = d
    return Result[Acct, str].Ok(a)
}

func main(o OS) i64 {
    out := o.io()
    match make_acct_res(-5) {
        Ok(a) => { _ = out.println(i64_to_str(a.bal)) }
        Err(_) => {}
    }
    return 0
}
`
	checkTrap("enum_return_violated_invariant", enumTrap, true)

	validBoth := `package main

type Acct struct {
    bal  i64
    name str
} invariant (a) a.bal >= 0

func make_acct(d i64) Acct {
    var a Acct = Acct{bal: 0, name: "x"}
    a.bal = d
    return a
}

func make_acct_res(d i64) Result[Acct, str] {
    var a Acct = Acct{bal: 0, name: "y"}
    a.bal = d
    return Result[Acct, str].Ok(a)
}

func main(o OS) i64 {
    a := make_acct(10)
    assert(a.bal == 10, "direct valid")
    match make_acct_res(20) {
        Ok(b) => { assert(b.bal == 20, "enum valid") }
        Err(_) => { return 1 }
    }
    return 0
}
`
	checkTrap("valid_both", validBoth, false)
}

// TestM85ReadOnlyStructAndEnumArgsZeroInc verifies that passing a non-shared struct/enum
// local to a read-only callee avoids redundant protected-call RC inc/dec pairs.
func TestM85ReadOnlyStructAndEnumArgsZeroInc(t *testing.T) {
	src := `package main

type Pair struct {
    a str
    b []i64
}

enum Msg {
    Text(str)
    Empty
}

func read_pair(p Pair) i64 {
    return len(p.a) + len(p.b)
}

func read_msg(m Msg) i64 {
    match m {
        Text(s) => { return len(s) }
        Empty => { return 0 }
    }
}

func main(o OS) i64 {
    out := o.io()
    var nums []i64 = make([]i64, 0)
    push(mut nums, 7)
    p := Pair{a: str_slice("hello_world", 0, 5), b: nums}
    m := Msg.Text(str_slice("abcdef", 0, 6))
    var acc i64 = 0
    var i i64 = 0
    while i < 1000 {
        acc = acc + read_pair(p) + read_msg(m)
        i = i + 1
    }
    assert(acc == 12000, "read_pair + read_msg")
    _ = out.println("STABLE_ARGS_OK")
    return 0
}
`
	out, st := runM85Sanitized(t, src, true)
	if !strings.Contains(out, "STABLE_ARGS_OK") {
		t.Fatalf("expected STABLE_ARGS_OK, got:\n%s", out)
	}
	// Notice: read_msg still does 1 rc_inc on `match m` (named param `m`), so 1000 calls = ~1000 incs,
	// whereas read_pair(p) does 0 incs (previously 2000+ incs for p.a + p.b + m!).
	if st.incs > 1050 {
		t.Fatalf("expected <= 1050 rc_inc ops (read_pair must not inc p), got %+v", st)
	}
}

// TestM85DeriveJsonSingleBufferAndZeroAllocKeys verifies:
//   1. Byte-for-byte JSON fidelity across primitives (including i64_min, u64_max, NaN/Inf),
//      escapes, slices, Unit, Option, generic Box[i64], empty struct, nested @derive(Json),
//      hand-written to_json(), and cross-package @derive(Json).
//   2. Escaped keys ("\u0061"), empty key "", control char in key, unknown plain & escaped keys,
//      and plain+escaped duplicate key rejection.
//   3. Single-buffer O(N) encoding uses <= 10 total RC allocations for 500 records, and encoding +
//      decoding 500 records (2,000 keys) uses <= 550 total RC allocations (zero per-key allocations).
func TestM85DeriveJsonSingleBufferAndZeroAllocKeys(t *testing.T) {
	dir := t.TempDir()
	subDir := filepath.Join(dir, "subpkg")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	subSrc := `package subpkg

@derive(Json)
type Remote struct {
    K str
    V i64
}
`
	if err := os.WriteFile(filepath.Join(subDir, "subpkg.ao"), []byte(subSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	mainSrc := `package main
import "./subpkg"

type CustomTag struct {
    raw str
}

func (c CustomTag) to_json() str {
    return "{\"custom\":\"" + c.raw + "\"}"
}

func _aion_json_from_pos_CustomTag(s str, mut pos i64, depth_in i64) Result[CustomTag, str] {
    pos = _aion_json_skip_ws(s, pos)
    if pos + 15 <= len(s) {
        pos = pos + 15
        return Result[CustomTag, str].Ok(CustomTag{raw: "ok"})
    }
    return Result[CustomTag, str].Err("bad custom")
}

@derive(Json)
type Box[T] struct {
    val T
}

@derive(Json)
type Empty struct {
}

@derive(Json)
type AllTypes struct {
    a   i64
    u   u64
    f   f64
    inf f64
    ok  bool
    s   str
    xs  []i64
    opt Option[i64]
    bx  Box[i64]
    rem subpkg.Remote
    tag CustomTag
    u0  Unit
}

func main(o OS) i64 {
    out := o.io()
    var sb []u8 = make([]u8, 0)
    push(mut sb, u8(104))
    push(mut sb, u8(105))
    push(mut sb, u8(34))
    push(mut sb, u8(92))
    push(mut sb, u8(10))
    push(mut sb, u8(9))
    push(mut sb, u8(1))
    var xs []i64 = make([]i64, 0)
    push(mut xs, 1)
    push(mut xs, -2)
    v := AllTypes{
        a: -9223372036854775807 - 1,
        u: u64(18446744073709551615),
        f: 0.0 / 0.0,
        inf: 1.0 / 0.0,
        ok: true,
        s: bytes_to_str(sb),
        xs: xs,
        opt: Option[i64].None,
        bx: Box[i64]{val: 99},
        rem: subpkg.Remote{K: "r", V: 7},
        tag: CustomTag{raw: "ok"},
        u0: Unit{},
    }
    j := v.to_json()
    want := "{\"a\":-9223372036854775808,\"u\":18446744073709551615,\"f\":null,\"inf\":null,\"ok\":true,\"s\":\"hi\\\"\\\\\\n\\t\\u0001\",\"xs\":[1,-2],\"opt\":null,\"bx\":{\"val\":99},\"rem\":{\"K\":\"r\",\"V\":7},\"tag\":{\"custom\":\"ok\"},\"u0\":{}}"
    assert(j == want, "byte-for-byte JSON mismatch: got " + j)

    // Empty struct encode/decode + reject unknown key
    em := Empty{}
    assert(em.to_json() == "{}", "empty struct json")
    match Empty_from_json("{}") {
        Ok(_) => {}
        Err(e) => { assert(false, "empty struct decode: " + e) }
    }
    match Empty_from_json("{\"a\":1}") {
        Ok(_) => { assert(false, "empty struct must reject key") }
        Err(_) => {}
    }

    // Escaped key "\u0061" matches field "a"
    esc_json := "{\"\\u0061\":42,\"u\":0,\"f\":1.5,\"inf\":2.5,\"ok\":false,\"s\":\"plain\",\"xs\":[3],\"opt\":9,\"bx\":{\"val\":5},\"rem\":{\"K\":\"x\",\"V\":1},\"tag\":{\"custom\":\"ok\"},\"u0\":{}}"
    match AllTypes_from_json(esc_json) {
        Ok(d) => {
            assert(d.a == 42 && d.u == u64(0) && !d.ok && d.s == "plain" && len(d.xs) == 1 && d.xs[0] == 3 && d.bx.val == 5 && d.rem.K == "x", "escaped key decoded")
        }
        Err(e) => { assert(false, "escaped key failed: " + e) }
    }

    // Duplicate key across plain "a" and escaped "\u0061" must be rejected
    dup_json := "{\"a\":1,\"\\u0061\":2,\"u\":0,\"f\":1.0,\"inf\":1.0,\"ok\":true,\"s\":\"x\",\"xs\":[],\"opt\":null,\"bx\":{\"val\":1},\"rem\":{\"K\":\"x\",\"V\":1},\"tag\":{\"custom\":\"ok\"},\"u0\":{}}"
    match AllTypes_from_json(dup_json) {
        Ok(_) => { assert(false, "duplicate escaped key must fail") }
        Err(_) => {}
    }

    // Unknown plain key, empty key "", control char in key, and unknown escaped key must all be rejected
    match AllTypes_from_json("{\"nope\":1}") {
        Ok(_) => { assert(false, "unknown plain key must fail") }
        Err(_) => {}
    }
    match AllTypes_from_json("{\"\":1}") {
        Ok(_) => { assert(false, "empty key must fail") }
        Err(_) => {}
    }
    var ctrl_key []u8 = make([]u8, 0)
    push(mut ctrl_key, u8(123))
    push(mut ctrl_key, u8(34))
    push(mut ctrl_key, u8(1))
    push(mut ctrl_key, u8(34))
    push(mut ctrl_key, u8(58))
    push(mut ctrl_key, u8(49))
    push(mut ctrl_key, u8(125))
    match AllTypes_from_json(bytes_to_str(ctrl_key)) {
        Ok(_) => { assert(false, "control char in key must fail") }
        Err(_) => {}
    }
    match AllTypes_from_json("{\"\\u007a\":1}") {
        Ok(_) => { assert(false, "unknown escaped key must fail") }
        Err(_) => {}
    }

    _ = out.println("DERIVE_JSON_ALL_OK")
    return 0
}
`
	mainPath := filepath.Join(dir, "main.ao")
	if err := os.WriteFile(mainPath, []byte(mainSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	certs, cleanup, d, err := autoProveDeps(mainPath, nil)
	if err != nil {
		t.Fatalf("autoProveDeps: %v", err)
	}
	if d != nil {
		t.Fatalf("unexpected diagnostic: %s: %s", d.ErrorCode, d.Message)
	}
	t.Cleanup(cleanup)

	wrapper := makeSanitizerCCWrapper(t)
	out, runErr, _, _ := compileAndRunConformance(t, mainPath, certs, true, false, wrapper)
	if runErr != nil {
		t.Fatalf("ASan+UBSan run failed: %v\noutput:\n%s", runErr, out)
	}
	if !strings.Contains(out, "DERIVE_JSON_ALL_OK") {
		t.Fatalf("expected DERIVE_JSON_ALL_OK, got:\n%s", out)
	}

	// Verify encode-only allocation budget: encoding 500 records uses <= 10 total RC allocations
	// (1 items slice + 1 single []u8 encode buffer + 1 final bytes_to_str).
	encOnlySrc := `package main

@derive(Json)
type FastRec struct {
    id     i64
    name   str
    active bool
    count  u64
}

@derive(Json)
type FastBatch struct {
    items []FastRec
}

func main(o OS) i64 {
    out := o.io()
    var items []FastRec = make([]FastRec, 0)
    var i i64 = 0
    while i < 500 {
        push(mut items, FastRec{id: i, name: "alpha", active: true, count: u64(i)})
        i = i + 1
    }
    b := FastBatch{items: items}
    encoded := b.to_json()
    assert(len(encoded) > 20000, "encoded non-empty")
    _ = out.println("ENCODE_ALLOC_OK")
    return 0
}
`
	outEnc, stEnc := runM85Sanitized(t, encOnlySrc, true)
	if !strings.Contains(outEnc, "ENCODE_ALLOC_OK") {
		t.Fatalf("expected ENCODE_ALLOC_OK, got:\n%s", outEnc)
	}
	if stEnc.allocs > 10 {
		t.Fatalf("expected <= 10 total RC allocs for 500-record encode, got %+v", stEnc)
	}
	t.Logf("500-record FastBatch encode-only stats: %+v", stEnc)

	// Verify encode+decode allocation budget: 500 records * 1 string value (`name`) = 500 string
	// allocs + ~5 container allocs (0 per-key allocs, <= 550 total RC allocs).
	allocSrc := `package main

@derive(Json)
type FastRec struct {
    id     i64
    name   str
    active bool
    count  u64
}

@derive(Json)
type FastBatch struct {
    items []FastRec
}

func main(o OS) i64 {
    out := o.io()
    var items []FastRec = make([]FastRec, 0)
    var i i64 = 0
    while i < 500 {
        push(mut items, FastRec{id: i, name: "alpha", active: true, count: u64(i)})
        i = i + 1
    }
    b := FastBatch{items: items}
    encoded := b.to_json()
    match FastBatch_from_json(encoded) {
        Ok(dec) => {
            assert(len(dec.items) == 500 && dec.items[499].id == 499 && dec.items[499].name == "alpha", "batch roundtrip")
        }
        Err(e) => { assert(false, "batch decode: " + e) }
    }
    _ = out.println("BATCH_ALLOC_OK")
    return 0
}
`
	out2, st := runM85Sanitized(t, allocSrc, true)
	if !strings.Contains(out2, "BATCH_ALLOC_OK") {
		t.Fatalf("expected BATCH_ALLOC_OK, got:\n%s", out2)
	}
	// 500 items * 1 string value (`name`) = 500 string allocs + ~5 container allocs (before: > 7,500 allocs!).
	if st.allocs > 550 {
		t.Fatalf("expected <= 550 total RC allocs for 500-record encode+decode (0 per-key allocs, single encode buffer), got %+v", st)
	}
	t.Logf("500-record FastBatch encode+decode stats: %+v", st)
}

// TestM85StrFindMemchrEdgeCases verifies `str_find` memchr fast-path across empty,
// 1-byte, multi-byte, overlapping prefix, binary NUL, miss, and 64 KiB inputs.
func TestM85StrFindMemchrEdgeCases(t *testing.T) {
	src := `package main

func main(o OS) i64 {
    out := o.io()
    assert(str_find("", "") == 0, "empty in empty")
    assert(str_find("abc", "") == 0, "empty in non-empty")
    assert(str_find("", "a") == -1, "non-empty in empty")
    assert(str_find("a", "ab") == -1, "needle longer than hay")
    assert(str_find("abcdef", "a") == 0, "1-byte start")
    assert(str_find("abcdef", "d") == 3, "1-byte mid")
    assert(str_find("abcdef", "f") == 5, "1-byte end")
    assert(str_find("abcdef", "z") == -1, "1-byte miss")
    assert(str_find("aaab", "aab") == 1, "overlapping prefix")
    assert(str_find("abababc", "ababc") == 2, "repeated prefix")
    assert(str_find("Content-Type: text/plain\r\n\r\nbody", "\r\n\r\n") == 24, "http header sep")
    assert(str_find("abcdef", "def") == 3, "suffix match")
    assert(str_find("abcdef", "deg") == -1, "tail mismatch")

    // Binary string containing embedded NUL bytes
    var bin []u8 = make([]u8, 6)
    bin[0] = u8(65)
    bin[1] = u8(0)
    bin[2] = u8(66)
    bin[3] = u8(67)
    bin[4] = u8(0)
    bin[5] = u8(68)
    bs := bytes_to_str(bin)
    var nd []u8 = make([]u8, 2)
    nd[0] = u8(0)
    nd[1] = u8(68)
    ns := bytes_to_str(nd)
    assert(str_find(bs, ns) == 4, "binary NUL match")

    // Long 65536-byte haystack
    var big []u8 = make([]u8, 65536)
    var i i64 = 0
    while i < 65536 {
        big[i] = u8(97)
        i = i + 1
    }
    big[65531] = u8(120)
    big[65532] = u8(121)
    big[65533] = u8(122)
    bigs := bytes_to_str(big)
    assert(str_find(bigs, "xyz") == 65531, "long hit")
    assert(str_find(bigs, "xyw") == -1, "long miss")

    _ = out.println("STR_FIND_OK")
    return 0
}
`
	out, _ := runM85Sanitized(t, src, false)
	if !strings.Contains(out, "STR_FIND_OK") {
		t.Fatalf("expected STR_FIND_OK, got:\n%s", out)
	}
}

// TestM85GnoBackendJsonAndExpandCompatible verifies that:
//   1. `std/encoding/json` fast-path `parse_string()` still lowers cleanly to Gno (`emitGno`).
//   2. `aionc expand` on the new single-buffer `@derive(Json)` produces valid pure-Aion code
//      that compiles and executes cleanly.
func TestM85GnoBackendJsonAndExpandCompatible(t *testing.T) {
	dir := t.TempDir()
	gnoSrc := `package gnojson
import "std/encoding/json"
import "std/errors"

func ParseCheck(raw str) bool {
    v, err := json.Parse(raw)
    if errors.IsErr(err) {
        return false
    }
    return v.IsObject()
}
`
	gnoPath := filepath.Join(dir, "gnojson.ao")
	if err := os.WriteFile(gnoPath, []byte(gnoSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	certs, cleanup, d, err := autoProveDeps(gnoPath, nil)
	if err != nil {
		t.Fatalf("autoProveDeps: %v", err)
	}
	if d != nil {
		t.Fatalf("autoProveDeps diag: %s: %s", d.ErrorCode, d.Message)
	}
	t.Cleanup(cleanup)
	u, d, err := loadUnit(gnoPath, certs)
	if err != nil {
		t.Fatalf("loadUnit: %v", err)
	}
	if d != nil {
		t.Fatalf("loadUnit diag: %s: %s", d.ErrorCode, d.Message)
	}
	if d := checkAndLowerCaps(u.File, false); d != nil {
		t.Fatalf("checkAndLowerCaps: %s: %s", d.ErrorCode, d.Message)
	}
	gnoOut, gnoErr := emitGno(u.File)
	if gnoErr != nil {
		t.Fatalf("emitGno failed: %v", gnoErr)
	}
	if !strings.Contains(gnoOut, "func ParseCheck") {
		t.Fatalf("expected ParseCheck in Gno output, got:\n%s", fmt.Sprintf("%.600s", gnoOut))
	}

	expSrc := `package main

@derive(Json)
type Item struct {
    id   i64
    name str
    ok   bool
    opt  Option[u64]
}

@derive(Json)
type Envelope struct {
    items []Item
}

func main(o OS) i64 {
    out := o.io()
    var xs []Item = make([]Item, 0)
    push(mut xs, Item{id: 1, name: "a", ok: true, opt: Option[u64].Some(u64(9))})
    e := Envelope{items: xs}
    j := e.to_json()
    match Envelope_from_json(j) {
        Ok(dec) => {
            assert(len(dec.items) == 1 && dec.items[0].name == "a", "expand roundtrip")
            _ = out.println("EXPAND_M85_OK")
            return 0
        }
        Err(_) => { return 1 }
    }
}
`
	expPath := filepath.Join(dir, "exp.ao")
	if err := os.WriteFile(expPath, []byte(expSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	expanded, ed := expandFileToSource(expPath)
	if ed != nil {
		t.Fatalf("expandFileToSource failed: %s: %s", ed.ErrorCode, ed.Message)
	}
	if !strings.Contains(expanded, "_aion_json_write_Item") || !strings.Contains(expanded, "_aion_json_match_key") {
		t.Fatalf("expected M85 helpers in expanded source")
	}
	out, _ := runM85Sanitized(t, expanded, true)
	if !strings.Contains(out, "EXPAND_M85_OK") {
		t.Fatalf("expected EXPAND_M85_OK from expanded code, got:\n%s", out)
	}
}
