package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func runAioncWithLeakCheck(t *testing.T, bin string, extraArgs []string, src string) (string, error) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "prog.ao")
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	args := append(append([]string{"run"}, extraArgs...), p)
	cmd := exec.Command(bin, args...)
	cmd.Env = append(os.Environ(), "AION_CHECK_LEAKS=1")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func checkSrcDiag(t *testing.T, src string) *Diagnostic {
	t.Helper()
	f, pdiag := parseFile("test.ao", src)
	if pdiag != nil {
		t.Fatalf("parse error: %s", pdiag.Message)
	}
	if mdiag := monomorphizeFile(f); mdiag != nil {
		return mdiag
	}
	return checkFile(f)
}

func TestBlindW4_ControlFlowAndRC(t *testing.T) {
	t.Parallel()
	bin := toolsAionc(t)

	t.Run("match_break_in_while_no_double_free", func(t *testing.T) {
		src := `package main
enum BoxStr {
    Some(str)
    None
}
func main() i64 {
    var i i64 = 0
    while i < 3 {
        s := "hello_" + i64_to_str(i)
        e := BoxStr.Some(s)
        match e {
            Some(v) => {
                _ = v
                break
            }
            None => {}
        }
        i = i + 1
    }
    print_i64(i)
    return 0
}
`
		out, err := runAioncWithLeakCheck(t, bin, nil, src)
		if err != nil || strings.TrimSpace(out) != "0" {
			t.Fatalf("expected clean exit with output '0', got err=%v out=%q", err, out)
		}
	})

	t.Run("switch_dynamic_str_no_leak", func(t *testing.T) {
		src := `package main
func main() i64 {
    s := "foo_" + i64_to_str(1)
    switch s {
    case "nope":
        return 1
    case "foo_" + i64_to_str(1):
        print_str("MATCHED")
    }
    return 0
}
`
		out, err := runAioncWithLeakCheck(t, bin, nil, src)
		if err != nil || strings.TrimSpace(out) != "MATCHED" {
			t.Fatalf("expected clean exit with MATCHED, got err=%v out=%q", err, out)
		}
	})

	t.Run("switch_continue_targets_enclosing_while", func(t *testing.T) {
		src := `package main
func main() i64 {
    var i i64 = 0
    var reached i64 = 0
    while i < 2 {
        s := "loop_" + i64_to_str(i)
        _ = s
        i = i + 1
        switch i {
        case 1, 2:
            continue
        }
        reached = 1
    }
    print_i64(reached)
    return 0
}
`
		out, err := runAioncWithLeakCheck(t, bin, nil, src)
		if err != nil || strings.TrimSpace(out) != "0" {
			t.Fatalf("expected reached=0 with 0 leaks, got err=%v out=%q", err, out)
		}
	})

	t.Run("defer_inside_switch_and_with", func(t *testing.T) {
		src := `package main
type Box struct {
    x i64
}
func main() i64 {
    var x i64 = 1
    var b Box = Box{x: 10}
    switch x {
    case 1:
        defer print_str("SW")
    }
    with p := b {
        _ = p
        defer print_str("WITH-")
    }
    return 0
}
`
		out, err := runAioncWithLeakCheck(t, bin, nil, src)
		if err != nil || strings.TrimSpace(out) != "WITH-SW" {
			t.Fatalf("expected LIFO 'WITH-SW', got err=%v out=%q", err, out)
		}
	})
}

func TestBlindW4_MutScopedAndFnWrap(t *testing.T) {
	t.Run("same_pkg_mut_immutable_rejected", func(t *testing.T) {
		src := `package main
func clobber(mut v i64) i64 {
    v = 99
    return v
}
func main() i64 {
    a := 1
    return clobber(a)
}
`
		d := checkSrcDiag(t, src)
		if d == nil || d.ErrorCode != "E103_IMMUTABLE_MUT" {
			t.Fatalf("expected E103_IMMUTABLE_MUT, got %v", d)
		}
	})

	t.Run("same_pkg_mut_alias_rejected", func(t *testing.T) {
		src := `package main
type Pair struct {
    x i64
    y i64
}
func alias_mut(mut p Pair, mut py i64) i64 {
    p.y = 42
    py = py + 1
    return p.y
}
func main() i64 {
    var p Pair = Pair{x: 1, y: 2}
    return alias_mut(p, p.y)
}
`
		d := checkSrcDiag(t, src)
		if d == nil || d.ErrorCode != "E102_MUT_ALIAS" {
			t.Fatalf("expected E102_MUT_ALIAS, got %v", d)
		}
	})

	t.Run("same_pkg_mut_under_with_read_rejected", func(t *testing.T) {
		src := `package main
type Box struct {
    s str
}
func clobber(mut b Box) i64 {
    b.s = "x"
    return 0
}
func main() i64 {
    var b Box = Box{s: "a"}
    with p := b.s {
        _ = clobber(b)
        _ = p
    }
    return 0
}
`
		d := checkSrcDiag(t, src)
		if d == nil || d.ErrorCode != "E102_MUT_ALIAS" {
			t.Fatalf("expected E102_MUT_ALIAS, got %v", d)
		}
	})

	t.Run("readonly_param_passed_mut_rejected", func(t *testing.T) {
		src := `package main
func replace_slice(mut xs []i64) i64 {
    xs = make([]i64, 1)
    return len(xs)
}
func wrapper(s []i64) i64 {
    return replace_slice(mut s)
}
func main() i64 {
    return wrapper(make([]i64, 2))
}
`
		d := checkSrcDiag(t, src)
		if d == nil || d.ErrorCode != "E103_IMMUTABLE_MUT" {
			t.Fatalf("expected E103_IMMUTABLE_MUT, got %v", d)
		}
	})

	t.Run("mut_ref_rebind_rejected", func(t *testing.T) {
		src := `package main
type Node struct {
    val i64
}
func clobber(mut r Ref[Node]) i64 {
    r = new(Node{val: 99})
    return r.val
}
func main() i64 {
    var a Ref[Node] = new(Node{val: 1})
    return clobber(mut a)
}
`
		d := checkSrcDiag(t, src)
		if d == nil || d.ErrorCode != "E103_IMMUTABLE_MUT" {
			t.Fatalf("expected E103_IMMUTABLE_MUT, got %v", d)
		}
	})

	t.Run("scoped_closure_inner_block_escape_rejected", func(t *testing.T) {
		src := `package main
func main() i64 {
    var f scoped func(i64) i64 = func(x i64) i64 { return x }
    if 1 == 1 {
        var y i64 = 10
        f = func(x i64) i64 {
            y = y + x
            return y
        }
    }
    return f(5)
}
`
		d := checkSrcDiag(t, src)
		if d == nil || d.ErrorCode != "E105_SCOPED_ESCAPE" {
			t.Fatalf("expected E105_SCOPED_ESCAPE, got %v", d)
		}
	})

	t.Run("scoped_closure_mut_param_escape_rejected", func(t *testing.T) {
		src := `package main
func install(mut dst scoped func(i64) i64) i64 {
    var local i64 = 42
    dst = func(x i64) i64 {
        local = local + x
        return local
    }
    return 0
}
func main() i64 {
    var f scoped func(i64) i64 = func(x i64) i64 { return x }
    _ = install(mut f)
    return f(1)
}
`
		d := checkSrcDiag(t, src)
		if d == nil || d.ErrorCode != "E105_SCOPED_ESCAPE" {
			t.Fatalf("expected E105_SCOPED_ESCAPE, got %v", d)
		}
	})

	t.Run("fnwrap_mut_param_rejected", func(t *testing.T) {
		src := `package main
func replace_slice(mut s []i64) i64 {
    s = make([]i64, 1)
    return len(s)
}
func main() i64 {
    var f func([]i64) i64 = replace_slice
    s := make([]i64, 2)
    return f(s)
}
`
		d := checkSrcDiag(t, src)
		if d == nil || d.ErrorCode != "E200_TYPE_ERROR" {
			t.Fatalf("expected E200_TYPE_ERROR, got %v", d)
		}
	})
}

func TestBlindW4_RefBorrowAndOldSnapshotRC(t *testing.T) {
	t.Parallel()
	bin := toolsAionc(t)

	t.Run("ensures_old_struct_str_no_uaf_no_leak", func(t *testing.T) {
		src := `package main
type Box struct {
    name str
}
func rename(mut b Box) i64
    ensures old(b.name) == "alpha_0"
{
    b.name = "beta"
    return 0
}
func main() i64 {
    var b Box = Box{name: "alpha_" + i64_to_str(0)}
    return rename(mut b)
}
`
		out, err := runAioncWithLeakCheck(t, bin, nil, src)
		if err != nil {
			t.Fatalf("expected clean exit with 0 leaks, got err=%v out=%q", err, out)
		}
	})

	t.Run("ref_slice_elem_alias_traps", func(t *testing.T) {
		src := `package main
type Item struct {
    val i64
}
type Holder struct {
    items []Item
}
func smash(mut it Item, mut h Ref[Holder]) i64 {
    push(mut h.items, Item{val: 1})
    it.val = 12345
    return it.val
}
func main() i64 {
    var s []Item = make([]Item, 1)
    var h1 Ref[Holder] = new(Holder{items: s})
    var h2 Ref[Holder] = h1
    return smash(mut h1.items[0], mut h2)
}
`
		out, err := runAioncProg(t, bin, nil, src)
		if err == nil || !strings.Contains(out, "exclusivity violation") {
			t.Fatalf("expected exclusivity violation trap, got err=%v out=%q", err, out)
		}
	})

	t.Run("nested_ref_chain_alias_traps", func(t *testing.T) {
		src := `package main
type Leaf struct {
    val i64
}
type Mid struct {
    leaf Ref[Leaf]
}
type Outer struct {
    mid Ref[Mid]
}
func uaf_nested(mut x i64, mut m Ref[Mid]) i64 {
    m.leaf = nil
    x = 777
    return x
}
func main() i64 {
    var m Ref[Mid] = new(Mid{leaf: new(Leaf{val: 1})})
    var w Ref[Outer] = new(Outer{mid: m})
    return uaf_nested(mut w.mid.leaf.val, mut m)
}
`
		out, err := runAioncProg(t, bin, nil, src)
		if err == nil || !strings.Contains(out, "exclusivity violation") {
			t.Fatalf("expected exclusivity violation trap, got err=%v out=%q", err, out)
		}
	})

	t.Run("readonly_ref_param_holds_borrow_read_across_call", func(t *testing.T) {
		src := `package main
type Node struct {
    val i64
}
func read_while_cb(r Ref[Node], cb scoped func() i64) i64 {
    before := r.val
    _ = cb()
    return before + r.val
}
func main() i64 {
    var r Ref[Node] = new(Node{val: 10})
    var r2 Ref[Node] = r
    return read_while_cb(r, func() i64 {
        r2.val = 999
        return 0
    })
}
`
		out, err := runAioncProg(t, bin, nil, src)
		if err == nil || !strings.Contains(out, "exclusivity violation") {
			t.Fatalf("expected exclusivity violation trap, got err=%v out=%q", err, out)
		}
	})
}

func TestBlindW4_ZeroInitNullChecksAndAppendCoW(t *testing.T) {
	t.Parallel()
	bin := toolsAionc(t)

	t.Run("zero_init_nested_slice_and_missing_map_slice_safe", func(t *testing.T) {
		src := `package main
func main() i64 {
    s := make([][]i64, 1)
    if len(s[0]) != 0 { return 1 }
    var m Map[str, []i64] = make(Map[str, []i64])
    ms := map_get(m, "missing")
    if len(ms) != 0 { return 2 }
    s2 := append(ms, 77)
    if len(s2) != 1 || s2[0] != 77 { return 3 }
    print_str("ZERO_OK")
    return 0
}
`
		out, err := runAioncWithLeakCheck(t, bin, nil, src)
		if err != nil || strings.TrimSpace(out) != "ZERO_OK" {
			t.Fatalf("expected ZERO_OK with 0 leaks, got err=%v out=%q", err, out)
		}
	})

	t.Run("mut_ref_nil_read_traps_cleanly", func(t *testing.T) {
		src := `package main
type Node struct {
    val i64
}
func read_mut(mut r Ref[Node]) i64 {
    return r.val
}
func main() i64 {
    var r Ref[Node] = nil
    return read_mut(mut r)
}
`
		out, err := runAioncProg(t, bin, nil, src)
		if err == nil || !strings.Contains(out, "nil Ref[T] dereference") {
			t.Fatalf("expected nil Ref[T] dereference trap, got err=%v out=%q", err, out)
		}
	})

	t.Run("nil_iface_fnptr_mutex_trap_cleanly", func(t *testing.T) {
		cases := []struct {
			name string
			src  string
			want string
		}{
			{
				name: "nil_iface",
				src: `package main
type Greeter interface {
    hi() i64
}
type A struct {
    x i64
}
func (a A) hi() i64 { return a.x }
func main() i64 {
    var g Greeter = nil
    return g.hi()
}
`,
				want: "nil interface method call",
			},
			{
				name: "nil_fnptr",
				src: `package main
func main() i64 {
    fs := make([]func() i64, 1)
    f := fs[0]
    return f()
}
`,
				want: "nil function value call",
			},
			{
				name: "nil_mutex_with",
				src: `package main
func main() i64 {
    ms := make([]Mutex[i64], 1)
    with mut v := ms[0] {
        v = 1
    }
    return 0
}
`,
				want: "nil Mutex[T] dereference",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				out, err := runAioncProg(t, bin, nil, tc.src)
				if err == nil || !strings.Contains(out, tc.want) {
					t.Fatalf("expected trap %q, got err=%v out=%q", tc.want, err, out)
				}
			})
		}
	})

	t.Run("append_does_not_mutate_immutable_slice", func(t *testing.T) {
		src := `package main
func pure_helper(xs []i64) i64 {
    ys := append(xs, 99)
    return len(ys)
}
func main() i64 {
    a := make([]i64, 2)
    b := append(a, 55)
    if len(a) != 2 || len(b) != 3 { return 1 }
    if pure_helper(a) != 3 { return 2 }
    if len(a) != 2 { return 3 }
    print_str("APPEND_OK")
    return 0
}
`
		out, err := runAioncWithLeakCheck(t, bin, nil, src)
		if err != nil || strings.TrimSpace(out) != "APPEND_OK" {
			t.Fatalf("expected APPEND_OK with 0 leaks, got err=%v out=%q", err, out)
		}
	})
}

func TestBlindW4_SecretFlowBypassesClosed(t *testing.T) {
	cases := []struct {
		name string
		src  string
	}{
		{
			name: "closure_print_and_return",
			src: `package main
func leak(@secret pin i64) i64 {
    f := func() i64 {
        print_i64(pin)
        return 0
    }
    return f()
}
func main() i64 { return leak(1) }
`,
		},
		{
			name: "closure_return_secret",
			src: `package main
func leak(@secret pin i64) i64 {
    f := func() i64 {
        return pin
    }
    return f()
}
func main() i64 { return leak(1) }
`,
		},
		{
			name: "multi_var_decl",
			src: `package main
func pair_id(@secret x i64) (i64, i64) {
    return 0, 0
}
func leak(@secret pin i64) i64 {
    a, _ := pair_id(pin)
    print_i64(a)
    return 0
}
func main() i64 { return leak(1) }
`,
		},
		{
			name: "multi_assign_under_secret_pc",
			src: `package main
func two() (i64, i64) { return 1, 2 }
func leak(@secret pin i64) i64 {
    var a i64 = 0
    var b i64 = 0
    if pin == 1 {
        a, b = two()
    }
    return a + b
}
func main() i64 { return leak(1) }
`,
		},
		{
			name: "returned_struct_secret_field",
			src: `package main
type Creds struct {
    @secret token i64
}
func make_creds() Creds {
    return Creds{token: 9001}
}
func main() i64 {
    c := make_creds()
    print_i64(c.token)
    return 0
}
`,
		},
		{
			name: "implicit_flow_via_mut_call",
			src: `package main
func set_one(mut out i64) i64 {
    out = 1
    return 0
}
func leak(@secret flag i64) i64 {
    var out i64 = 0
    if flag == 1 {
        set_one(mut out)
    }
    return out
}
func main() i64 { return leak(1) }
`,
		},
		{
			name: "switch_case_secret_cond",
			src: `package main
func leak(@secret flag i64) i64 {
    switch {
    case flag == 1:
        print_str("leaked")
    }
    return 0
}
func main() i64 { return leak(1) }
`,
		},
		{
			name: "generic_struct_secret_preserved",
			src: `package main
type Vault[T] struct {
    @secret key T
}
func main() i64 {
    v := Vault[i64]{key: 7777}
    print_i64(v.key)
    return 0
}
`,
		},
		{
			name: "map_set_secret_key",
			src: `package main
func leak(mut m Map[str, i64], @secret k str) i64 {
    map_set(mut m, k, 1)
    return 0
}
func main() i64 {
    var m Map[str, i64] = make(Map[str, i64])
    return leak(mut m, "secret")
}
`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := checkSrcDiag(t, tc.src)
			if d == nil || d.ErrorCode != "E109_SECRET_FLOW_LEAK" {
				t.Fatalf("expected E109_SECRET_FLOW_LEAK for %s, got %v", tc.name, d)
			}
		})
	}
}
