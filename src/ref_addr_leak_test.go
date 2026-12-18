package main

import (
	"path/filepath"
	"strings"
	"testing"
)

const refLeakPrelude = `type Node struct {
    x i64
}

func same(m Map[str, i64]) Map[str, i64] {
    return m
}

func samexs(xs []i64) []i64 {
    return xs
}

func sameid(m IdMap) IdMap {
    return m
}

`

// expectE200 asserts each body (inside main) fails the checker with E200 mentioning msg.
// pre, if given, replaces the `func main() i64 {` opener (it must end with it).
func expectE200(t *testing.T, cases map[string]string, msg string, pre ...string) {
	t.Helper()
	opener := "func main() i64 {\n"
	if len(pre) > 0 {
		opener = pre[0]
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			src := refLeakPrelude + opener + body + "\n    return 0\n}\n"
			f, pd := parseFile(name+".ao", src)
			if pd != nil {
				t.Fatalf("parseFile: %+v", pd)
			}
			if md := monomorphizeFile(f); md != nil {
				t.Fatalf("monomorphize: %+v", md)
			}
			cd := checkFileEx(f, false)
			if cd == nil || cd.ErrorCode != "E200_TYPE_ERROR" || !strings.Contains(cd.Message, msg) {
				t.Fatalf("expected E200_TYPE_ERROR mentioning %q, got %+v", msg, cd)
			}
		})
	}
}

// A Ref's address must not become a number, string or container key.
func TestNoRefAddrLeakConversions(t *testing.T) {
	a := "    a := new(Node{x: 5})\n"
	expectE200(t, map[string]string{
		"i64_cast":    a + "    var k i64 = i64(a)",
		"u64_cast":    a + "    var k u64 = u64(a)",
		"i32_cast":    a + "    var k i32 = i32(a)",
		"f64_cast":    a + "    var k f64 = f64(a)",
		"i64_to_str":  a + "    var s str = i64_to_str(a)",
		"wrap_add":    a + "    var k i64 = wrap_add(a, 0)",
		"push_i64":    a + "    var xs []i64 = make([]i64, 0)\n    push(mut xs, a)",
		"map_key_i64": a + "    var m Map[i64, i64] = make(Map[i64, i64])\n    map_set(mut m, a, 1)",
		"map_val_i64": a + "    var m Map[str, i64] = make(Map[str, i64])\n    map_set(mut m, \"k\", a)",
	}, "cannot pass Ref[T] to")
}

// Ordering, arithmetic and non-Ref equality on a Ref are refused.
func TestNoRefAddrLeakOperators(t *testing.T) {
	ab := "    a := new(Node{x: 5})\n    b := new(Node{x: 6})\n"
	expectE200(t, map[string]string{
		"lt":       ab + "    var t bool = a < b",
		"ge_nil":   ab + "    var t bool = a >= nil",
		"add":      ab + "    var k i64 = i64(a + 8)",
		"concat":   ab + "    var s str = \"x\" + a",
		"neg":      ab + "    var t i64 = -a",
		"eq_int":   ab + "    var t bool = a == 3",
		"ordering": ab + "    if a > b {\n        return 1\n    }",
	}, "Ref[T] heap address differs per run")
}

// Identity equality, nil tests and Ref-typed container slots still work.
func TestNoRefAddrLeakAllowed(t *testing.T) {
	src := refLeakPrelude + `func main(os OS) i64 {
    var io IO = os.io()
    a := new(Node{x: 5})
    b := new(Node{x: 5})
    var n Ref[Node] = nil
    var rs []Ref[Node] = make([]Ref[Node], 0)
    push(mut rs, a)
    rs2 := append(rs, b)
    var mr Map[str, Ref[Node]] = make(Map[str, Ref[Node]])
    map_set(mut mr, "k", b)
    if a != b && a == rs2[0] && n == nil && nil != a && !is_nil(map_get(mr, "k")) {
        io.println("ok")
    }
    return 0
}
`
	out, rc := buildAndRunA2(t, "ref_allowed", src)
	if rc != 0 || !strings.Contains(out, "ok") {
		t.Fatalf("rc=%d out=%q", rc, out)
	}
}

// Mutating builtins need a place: a call result may share the caller's buffer.
func TestMutCallResultRefused(t *testing.T) {
	m := "    var m Map[str, i64] = make(Map[str, i64])\n"
	expectE200(t, map[string]string{
		"map_set_mut":   m + "    map_set(mut same(m), \"a\", 9)",
		"map_set_plain": m + "    map_set(same(m), \"a\", 9)",
		"map_del_mut":   m + "    map_del(mut same(m), \"a\")",
		"push_mut":      "    var xs []i64 = make([]i64, 0)\n    push(mut samexs(xs), 1)",
	}, "not a temporary value")
	expectE200(t, map[string]string{
		"idmap_put": "    var m IdMap = idmap_new()\n    idmap_put(mut sameid(m), new(Node{x: 1}), 1)",
	}, "not a temporary value")
}

// A user function's mut parameter fed a call result writes to a copy only.
func TestMutCallResultUserFnCopies(t *testing.T) {
	src := refLeakPrelude + `func put(mut m Map[str, i64]) i64 {
    map_set(mut m, "a", 77)
    return 0
}

func setx(mut xs []i64) i64 {
    xs[0] = 55
    return 0
}

func main(os OS) i64 {
    var io IO = os.io()
    var m Map[str, i64] = make(Map[str, i64])
    map_set(mut m, "a", 1)
    put(mut same(m))
    var xs []i64 = make([]i64, 1)
    setx(mut samexs(xs))
    io.println("m " + i64_to_str(map_get(m, "a")) + " xs " + i64_to_str(xs[0]))
    return 0
}
`
	out, rc := buildAndRunA2(t, "mut_call_user", src)
	if rc != 0 || !strings.Contains(out, "m 1 xs 0") {
		t.Fatalf("rc=%d out=%q", rc, out)
	}
}

// A Ref flowing into an i64 slot is refused on every road, not only declarations.
func TestNoRefAddrLeakSlots(t *testing.T) {
	pre := `type B struct {
    v i64
}

func (b B) add(v i64) i64 {
    return b.v + v
}

type Sh interface {
    add(v i64) i64
}

type Box[T] struct {
    v T
}

enum E {
    None,
    Some(i64)
}

func h(k i64, j i64) i64 {
    return k + j
}

func main() i64 {
    a := new(Node{x: 1})
`
	expectE200(t, map[string]string{
		"index_set":    "    var xs []i64 = make([]i64, 1)\n    xs[0] = a",
		"struct_named": "    b := B{v: a}",
		"struct_pos":   "    b := B{a}",
		"generic_inst": "    var b Box[i64] = Box[i64]{v: a}",
		"enum_payload": "    e := E.Some(a)",
		"closure_call": "    f := func(x i64) i64 { return x }\n    k := f(a)",
		"func_value":   "    g := h\n    k := g(a, a)",
		"iface_method": "    var s Sh = B{v: 0}\n    k := s.add(a)",
	}, "cannot assign Ref[Node] to i64", pre)
	expectE200(t, map[string]string{
		"make_len":   "    var xs []i64 = make([]i64, a)",
		"index_read": "    var xs []i64 = make([]i64, 3)\n    k := xs[a]",
	}, "must be an integer", pre)
}

// Number conversions take numbers only: no heap-backed value converts.
func TestNoRefAddrLeakHeapCasts(t *testing.T) {
	pre := `type Sh interface {
    size() i64
}

type P struct {
    n i64
}

func (p P) size() i64 {
    return p.n
}

func main() i64 {
`
	expectE200(t, map[string]string{
		"slice":   "    var xs []i64 = make([]i64, 1)\n    k := i64(xs)",
		"map":     "    var m Map[str, i64] = make(Map[str, i64])\n    k := u64(m)",
		"closure": "    f := func(x i64) i64 { return x }\n    k := i64(f)",
		"iface":   "    var s Sh = P{n: 1}\n    k := i64(s)",
		"str":     "    k := i64(\"abc\")",
		"nested":  "    var zs []i64 = make([]i64, 1)\n    zs[0] = zs",
	}, "", pre)
	expectE200(t, map[string]string{
		"idmap": "    var m IdMap = idmap_new()\n    k := i64(m)",
	}, "IdMap", pre)
}

// A field reached through a Ref returned by a call is a place, and CoW still holds.
func TestMutCallResultThroughRef(t *testing.T) {
	src := `type H struct {
    xs []i64
    m Map[str, i64]
}

func geth(h Ref[H]) Ref[H] {
    return h
}

func main(os OS) i64 {
    var io IO = os.io()
    h := new(H{xs: make([]i64, 1), m: make(Map[str, i64])})
    ys := h.xs
    mm := h.m
    push(mut geth(h).xs, 4)
    map_set(mut geth(h).m, "a", 4)
    io.println("r " + i64_to_str(len(h.xs)) + " " + i64_to_str(len(ys)) + " " + i64_to_str(map_has(mm, "a")) + " " + i64_to_str(map_has(h.m, "a")))
    return 0
}
`
	out, rc := buildAndRunA2(t, "mut_through_ref", src)
	if rc != 0 || !strings.Contains(out, "r 2 1 0 1") {
		t.Fatalf("rc=%d out=%q", rc, out)
	}
}

// No slice, Map, Chan or Mutex address becomes a number: builtin number slots,
// operators and typed element slots accept numbers only.
func TestNoRefAddrLeakHeapNumbers(t *testing.T) {
	pre := "func main() i64 {\n    var xs []i64 = make([]i64, 2)\n    var ys []i64 = make([]i64, 2)\n" +
		"    var m Map[str, i64] = make(Map[str, i64])\n    ch := make(Chan[i64], 1)\n    mu := make(Mutex[i64], 0)\n"
	cases := map[string][2]string{
		"wrap_add_slice":  {"    k := wrap_add(xs, 0)", "argument 1 of wrap_add must be a number"},
		"i64_to_str_sl":   {"    s := i64_to_str(xs)", "argument 1 of i64_to_str must be a number"},
		"order_slices":    {"    t := xs < ys", "operator < needs number operands"},
		"wrap_mul_slice":  {"    k := wrap_mul(xs, 1) + wrap_sub(xs, 0)", "argument 1 of wrap_mul must be a number"},
		"wrap_add_chan":   {"    k := wrap_add(ch, 0)", "argument 1 of wrap_add must be a number"},
		"i64_to_str_mu":   {"    s := i64_to_str(mu)", "argument 1 of i64_to_str must be a number"},
		"slice_plus_one":  {"    k := xs + 1", "operator + needs number operands"},
		"str_byte_slice":  {"    k := str_byte(\"abc\", xs)", "argument 2 of str_byte must be a number"},
		"compound_assign": {"    var k i64 = 0\n    k += xs", "operator + needs number operands"},
		"wrap_add_map":    {"    k := wrap_add(m, 0)", "argument 1 of wrap_add must be a number"},
		"chan_send_slice": {"    chan_send(ch, xs)", "chan_send value: cannot assign []i64 to i64"},
		"mutex_init":      {"    mu2 := make(Mutex[i64], xs)", "Mutex initial value: cannot assign []i64 to i64"},
		"mutex_set_slice": {"    mutex_set(mu, xs)", "mutex_set value: cannot assign []i64 to i64"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			expectE200(t, map[string]string{name: tc[0]}, tc[1], pre)
		})
	}
}

const addrEqVars = "    var xs []i64 = make([]i64, 2)\n    var m Map[str, i64] = make(Map[str, i64])\n" +
	"    ch := make(Chan[i64], 1)\n    mu := make(Mutex[i64], 0)\n    var rs []Ref[Node] = make([]Ref[Node], 1)\n    var k i64 = 5\n"

// == / != between a handle and a number would reveal the handle's address.
func TestNoAddrEqExpr(t *testing.T) {
	expectE200(t, map[string]string{
		"slice_eq_k": addrEqVars + "    t := xs == k",
		"k_eq_slice": addrEqVars + "    t := k == xs",
		"slice_lit":  addrEqVars + "    t := xs == 5",
		"map_ne_k":   addrEqVars + "    t := m != k",
		"k_ne_map":   addrEqVars + "    t := k != m",
		"chan_eq_k":  addrEqVars + "    t := ch == k",
		"mutex_ne_k": addrEqVars + "    t := mu != k",
		"refs_eq_k":  addrEqVars + "    t := rs == k",
		"k_ne_refs":  addrEqVars + "    t := k != rs",
		"if_loop":    addrEqVars + "    var n i64 = 0\n    if xs == k {\n        n = k\n    }",
	}, "needs operands of one type")
}

// A switch compares each case value with the scrutinee by the same rule.
func TestNoAddrEqSwitch(t *testing.T) {
	sw := func(scr, cv string) string {
		return addrEqVars + "    switch " + scr + " {\n    case " + cv + ":\n        k = 1\n    default:\n        k = 2\n    }"
	}
	expectE200(t, map[string]string{
		"k_case_slice": sw("k", "xs"),
		"chan_case_k":  sw("ch", "k"),
		"k_case_chan":  sw("k", "ch"),
		"map_case_k":   sw("m", "k"),
		"k_case_map":   sw("k", "m"),
		"mutex_case_k": sw("mu", "k"),
		"k_case_mutex": sw("k", "mu"),
	}, "needs operands of one type")
}

// requires / ensures clauses go through the body's full expression checker.
func TestNoAddrEqContracts(t *testing.T) {
	fn := func(params, clause string) string {
		return "func f(" + params + ") i64\n    " + clause + "\n{\n    return 0\n}\n\nfunc main() i64 {\n"
	}
	const sk, rk = "xs []i64, k i64", "r Ref[Node], k i64"
	const eq, ord, ref = "needs operands of one type", "needs number operands", "Ref[T] heap address differs per run"
	for name, tc := range map[string][2]string{
		"requires_ne":     {fn(sk, "requires xs != k"), eq},
		"requires_eq":     {fn(sk, "requires xs == k"), eq},
		"ensures_ne":      {fn(sk, "ensures xs != k"), eq},
		"requires_map":    {fn("m Map[str, i64], k i64", "requires k == m"), eq},
		"slice_k_plus_0":  {fn(sk, "requires xs != k + 0"), eq},
		"slice_k_times_1": {fn(sk, "requires xs != k * 1"), eq},
		"slice_neg_neg":   {fn(sk, "requires xs != -(-k)"), eq},
		"slice_cast":      {fn(sk, "requires xs != i64(k)"), eq},
		"slice_wrap_add":  {fn(sk, "requires xs != wrap_add(k, 0)"), eq},
		"ref_k_plus_0":    {fn(rk, "requires r != k + 0"), ref},
		"ref_order":       {fn(rk, "requires k < r"), ref},
		"slice_order":     {fn(sk, "requires k < xs"), ord},
		"slice_minus":     {fn(sk, "requires xs - k != 0"), ord},
		"ensures_order":   {fn(sk, "ensures result < xs"), ord},
	} {
		expectE200(t, map[string]string{name: "    var z i64 = 0"}, tc[1], tc[0])
	}
}

// A bool compared with a number is accepted (as before T9): a bool is never an address.
func TestNoAddrEqBoolNumber(t *testing.T) {
	cases := map[string]string{
		"u8_eq_true": "    var u u8 = 3\n    t := u == true",
		"cmp_eq_one": "    var u u8 = 3\n    t := (u == 3) == 1",
		"true_ne_k":  "    var k i64 = 1\n    t := true != k",
		"is_nan_eq1": "    var f f64 = 1.5\n    if f64_is_nan(f) == 1 {\n        return 1\n    }",
		"switch_b":   "    var k i64 = 1\n    switch k {\n    case true:\n        return 1\n    }",
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			f, pd := parseFile(name+".ao", refLeakPrelude+"func main() i64 {\n"+body+"\n    return 0\n}\n")
			if pd != nil {
				t.Fatalf("parseFile: %+v", pd)
			}
			if md := monomorphizeFile(f); md != nil {
				t.Fatalf("monomorphize: %+v", md)
			}
			if cd := checkFileEx(f, false); cd != nil {
				t.Fatalf("bool vs number must be accepted, got %+v", cd)
			}
		})
	}
	src := "package main\n\nfunc g(k i64, b bool) i64\n    requires b == 1 && k != true\n{\n    return k\n}\n"
	f, pd := parseFile("bool_req.ao", src)
	if pd != nil {
		t.Fatalf("parseFile: %+v", pd)
	}
	if cd := checkFileEx(f, false); cd != nil {
		t.Fatalf("bool vs number in requires must be accepted, got %+v", cd)
	}
}

// Same-type identity, nil, mixed numbers, str and bool equality stay legal.
func TestNoAddrEqAllowed(t *testing.T) {
	src := refLeakPrelude + `func g(k i64, b u8) i64
    requires k == 5 && b == 3
{
    return k
}

func main(os OS) i64 {
    var io IO = os.io()
    var xs []i64 = make([]i64, 2)
    ys := xs
    var zs []i64 = make([]i64, 2)
    var m Map[str, i64] = make(Map[str, i64])
    var b u8 = 3
    var f f64 = 1.5
    a := new(Node{x: 1})
    var n Ref[Node] = nil
    var cnt i64 = 0
    if xs == ys && xs != zs && m == m && b == 3 && f == 1.5 && "a" == "a" && true != false && a != n && n == nil {
        cnt = cnt + 1
    }
    switch b {
    case 3:
        cnt = cnt + 1
    default:
        cnt = cnt + 100
    }
    io.println("eq " + i64_to_str(cnt + g(5, b)))
    return 0
}
`
	out, rc := buildAndRunA2(t, "addr_eq_allowed", src)
	if rc != 0 || !strings.Contains(out, "eq 7") {
		t.Fatalf("rc=%d out=%q", rc, out)
	}
}

// A one-file check of a multi-file package: a callee from a sibling file is
// unresolved, so == skips it; building still refuses the unknown function.
func TestNoAddrEqUnresolvedCallee(t *testing.T) {
	src := `package main

func main() i64 {
    var d str = "x"
    if helper_elsewhere("a") == "b" || getenv_or("K", d) == d {
        return 1
    }
    hdrs := parse_headers(d)
    if map_get(hdrs, "k") == "v" {
        return 3
    }
    var xs []i64 = make([]i64, 2)
    if xs == helper_elsewhere(1) {
        return 2
    }
    return 0
}
`
	f, pd := parseFile("unresolved.ao", src)
	if pd != nil {
		t.Fatalf("parseFile: %+v", pd)
	}
	if md := monomorphizeFile(f); md != nil {
		t.Fatalf("monomorphize: %+v", md)
	}
	if cd := checkFileEx(f, false); cd != nil {
		t.Fatalf("one-file check: unexpected %+v", cd)
	}
	err := buildNative(f, filepath.Join(t.TempDir(), "unresolved_bin"), nil)
	if err == nil || !strings.Contains(err.Error(), "unknown function") {
		t.Fatalf("build must refuse the unresolved callee, got %v", err)
	}
	// In a contract an unresolved callee is refused outright.
	cf, pd := parseFile("unresolved_req.ao", "package main\n\nfunc g(k i64) i64\n    requires helper_elsewhere(k) == k\n{\n    return k\n}\n")
	if pd != nil {
		t.Fatalf("parseFile: %+v", pd)
	}
	if cd := checkFileEx(cf, false); cd == nil {
		t.Fatalf("contract with an unresolved callee must be refused")
	}
}
