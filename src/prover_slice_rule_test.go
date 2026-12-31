package main

import (
	"context"
	"strings"
	"testing"
)

func TestSliceElementStructInvariantSoundnessAndTraceElision(t *testing.T) {
	// 1. Positive: reading s[i] of []S where S has a runnable linear invariant assumes the
	// linear conjuncts in Tier-1 and elides downstream overflow checks.
	t.Run("assumes_linear_run_invariant_on_index", func(t *testing.T) {
		src := `package main
type Small struct {
    v i64
} invariant (s) s.v >= 0 && s.v <= 100

func sum_two(xs []Small) i64
    requires len(xs) >= 2
{
    a := xs[0]
    b := xs[1]
    return a.v + b.v
}

func main() i64 {
    return sum_two([]Small{Small{v: 1}, Small{v: 2}})
}
`
		f, diag := checkAndProveSource(t, src)
		if diag != nil {
			t.Fatalf("unexpected diag: %+v", diag)
		}
		csrc, err := genC(f)
		if err != nil {
			t.Fatalf("genC failed: %v", err)
		}
		fnBody := extractCFunction(csrc, "aion_fn_sum_two")
		if strings.Contains(fnBody, "aion_add_i64") {
			t.Fatalf("expected a.v + b.v overflow check elided from Small invariant:\n%s", fnBody)
		}
	})

	// 2. Negative (bad zero value): make([]Pos, n) where Pos{} violates `v >= 1` MUST NOT
	// silently skip the make invariant check.
	t.Run("bad_zero_value_make_checked_or_refused", func(t *testing.T) {
		src := `package main
type Pos struct {
    v i64
} invariant (p) p.v >= 1

func make_pos(n i64) []Pos
    requires n >= 1 && n <= 10
{
    return make([]Pos, n)
}
`
		f, diag := parseFile("test.ao", src)
		if diag != nil {
			t.Fatalf("parse failed: %+v", diag)
		}
		lowerPackage(f)
		if d := lowerUnit(f); d != nil {
			t.Fatalf("lowerUnit failed: %+v", d)
		}
		if d := checkAndLower(f); d != nil {
			return // static rejection is sound
		}
		_, _, pdiag := proveFileCtxWithCache(context.Background(), f, nil, true)
		if pdiag == nil {
			t.Fatalf("expected make([]Pos, n) with n >= 1 and violating zero value to be rejected by prover")
		}
	})

	// 3. Negative (inRule function): a helper called FROM inside S's invariant must NOT
	// assume S's invariant on slice elements (would be circular).
	t.Run("in_rule_fn_does_not_assume_struct_invariant", func(t *testing.T) {
		src := `package main
func helper_in_rule(xs []Bounded) bool {
    if len(xs) > 0 {
        x := xs[0]
        _ = x.v + 1
    }
    return true
}

type Bounded struct {
    v i64
} invariant (b) b.v >= 0 && b.v <= 100 && helper_in_rule(make([]Bounded, 0))

func main() i64 {
    b := Bounded{v: 1}
    if helper_in_rule([]Bounded{b}) {
        return 1
    }
    return 0
}
`
		f, diag := checkAndProveSource(t, src)
		if diag != nil {
			t.Fatalf("unexpected diag: %+v", diag)
		}
		csrc, err := genC(f)
		if err != nil {
			t.Fatalf("genC failed: %v", err)
		}
		fnBody := extractCFunction(csrc, "aion_fn_helper_in_rule")
		if !strings.Contains(fnBody, "aion_add_i64") {
			t.Fatalf("inRule function must NOT assume Bounded invariant on xs[0]; expected overflow check kept:\n%s", fnBody)
		}
	})

	// 4. Negative (spec-only rule part): ghost/spec invariant conjuncts must NOT be assumed by Tier-1.
	t.Run("spec_only_rule_not_assumed_by_tier1", func(t *testing.T) {
		src := `package main
ghost func spec_bound(v i64) bool {
    return v >= 0 && v <= 100
}

type SpecOnly struct {
    v i64
} invariant (s) spec_bound(s.v)

func use_spec(xs []SpecOnly) i64
    requires len(xs) >= 1
{
    x := xs[0]
    return x.v + 1
}

func main() i64 {
    return use_spec([]SpecOnly{SpecOnly{v: 1}})
}
`
		f, diag := checkAndProveSource(t, src)
		if diag != nil {
			t.Fatalf("unexpected diag: %+v", diag)
		}
		csrc, err := genC(f)
		if err != nil {
			t.Fatalf("genC failed: %v", err)
		}
		fnBody := extractCFunction(csrc, "aion_fn_use_spec")
		if !strings.Contains(fnBody, "aion_add_i64") {
			t.Fatalf("spec-only invariant must NOT elide Tier-1 overflow check on x.v + 1:\n%s", fnBody)
		}
	})

	// 5. Trace-line omission soundness: proven non-trapping value-struct FieldAssignStmt and
	// CoW-elided bounds-proven IndexAssignStmt omit aion_trace_set_line, while trapping or
	// CoW-kept statements KEEP aion_trace_set_line.
	t.Run("trace_line_elision_field_and_index_assign", func(t *testing.T) {
		src := `package main
type Pair struct {
    a i64
    b i64
}

func fast_update(n i64) i64
    requires n >= 1 && n <= 100
{
    var ps []Pair = make([]Pair, n)
    var p Pair = ps[0]
    p.a = 7
    ps[0] = p
    var x i64 = ps[0].a
    return x
}

func trapping_update(mut ps []Pair, idx i64, v i64) {
    ps[idx] = Pair{a: v, b: v}
}

func main() i64 {
    var ps []Pair = make([]Pair, 2)
    trapping_update(mut ps, 0, 1)
    return fast_update(2)
}
`
		f, diag := checkAndProveSource(t, src)
		if diag != nil {
			t.Fatalf("unexpected diag: %+v", diag)
		}
		csrc, err := genC(f)
		if err != nil {
			t.Fatalf("genC failed: %v", err)
		}
		fastBody := extractCFunction(csrc, "aion_fn_fast_update")
		// Lines 12 (p.a = 7), 13 (ps[0] = p), 14 (ps[0].a) must not emit trace stores.
		for _, line := range []string{"aion_trace_set_line(12LL)", "aion_trace_set_line(13LL)", "aion_trace_set_line(14LL)"} {
			if strings.Contains(fastBody, line) {
				t.Fatalf("expected non-trapping statement %s omitted from fast_update:\n%s", line, fastBody)
			}
		}
		trapBody := extractCFunction(csrc, "aion_fn_trapping_update")
		if !strings.Contains(trapBody, "aion_trace_set_line(19LL)") {
			t.Fatalf("expected trapping IndexAssignStmt to keep aion_trace_set_line(19LL):\n%s", trapBody)
		}
	})

	// 6. Trace-line soundness for nested ruled structs, omitted allocating/ruled struct fields,
	// and interface-typed fields (all can trap at runtime and MUST keep aion_trace_set_line).
	t.Run("trace_line_kept_for_nested_rule_omitted_alloc_and_iface_field", func(t *testing.T) {
		src := `package main
type Pos struct {
    x i64
} invariant (p) p.x > 0

type Holder struct {
    p Pos
    n i64
}

type WithSlice struct {
    xs []i64
    n i64
}

type Greeter interface {
    greet() i64
}

type Bot struct {
    v i64
}

func (b Bot) greet() i64 {
    return b.v
}

type IfaceBox struct {
    g Greeter
}

func assign_mutated_ruled(x i64) i64 {
    var p Pos = Pos{x: 1}
    var h Holder = Holder{p: Pos{x: 1}, n: 0}
    p.x = x
    h.p = p
    return h.n
}

func omitted_alloc_field() i64 {
    var w WithSlice = WithSlice{n: 3}
    return w.n
}

func assign_iface_field() i64 {
    var b Bot = Bot{v: 4}
    var box IfaceBox = IfaceBox{g: b}
    box.g = b
    return box.g.greet()
}

func main() i64 {
    return assign_mutated_ruled(2) + omitted_alloc_field() + assign_iface_field()
}
`
		f, diag := checkAndProveSource(t, src)
		if diag != nil {
			t.Fatalf("unexpected diag: %+v", diag)
		}
		csrc, err := genC(f)
		if err != nil {
			t.Fatalf("genC failed: %v", err)
		}
		assignBody := extractCFunction(csrc, "aion_fn_assign_mutated_ruled")
		if !strings.Contains(assignBody, "aion_trace_set_line(36LL)") {
			t.Fatalf("h.p = p checks Pos rule on whole use of mutated p; MUST keep aion_trace_set_line(36LL):\n%s", assignBody)
		}
		omitBody := extractCFunction(csrc, "aion_fn_omitted_alloc_field")
		if !strings.Contains(omitBody, "aion_trace_set_line(41LL)") {
			t.Fatalf("WithSlice{n: 3} allocates omitted slice field; MUST keep aion_trace_set_line(41LL):\n%s", omitBody)
		}
		ifaceBody := extractCFunction(csrc, "aion_fn_assign_iface_field")
		if !strings.Contains(ifaceBody, "aion_trace_set_line(48LL)") {
			t.Fatalf("box.g = b converts struct to interface; MUST keep aion_trace_set_line(48LL):\n%s", ifaceBody)
		}
	})

	// 7. Trace-line soundness for mut-param exit rule checks (both returning & void functions)
	// and interface boxing via VarDeclStmt, AssignStmt, and ReturnStmt.
	t.Run("trace_line_kept_for_mut_param_exit_rule_and_iface_boxing", func(t *testing.T) {
		src := `package main
type Pos struct {
    x i64
} invariant (p) p.x > 0

type Greeter interface {
    greet() i64
}

type Bot struct {
    v i64
}

func (b Bot) greet() i64 {
    return b.v
}

func set_ret(mut p Pos, x i64) i64 {
    p.x = x
    return 0
}

func set_void(mut p Pos, x i64) {
    p.x = x
}

func box_ret(b Bot) Greeter {
    return b
}

func box_var_assign(b Bot) i64 {
    var g Greeter = b
    g = b
    return g.greet()
}

func main() i64 {
    var p Pos = Pos{x: 1}
    _ = set_ret(mut p, 2)
    set_void(mut p, 3)
    var g Greeter = box_ret(Bot{v: 4})
    return g.greet() + box_var_assign(Bot{v: 5})
}
`
		f, diag := checkAndProveSource(t, src)
		if diag != nil {
			t.Fatalf("unexpected diag: %+v", diag)
		}
		csrc, err := genC(f)
		if err != nil {
			t.Fatalf("genC failed: %v", err)
		}
		retBody := extractCFunction(csrc, "aion_fn_set_ret")
		if !strings.Contains(retBody, "aion_trace_push(") || !strings.Contains(retBody, "aion_trace_set_line(19LL)") || !strings.Contains(retBody, "aion_trace_set_line(20LL)") {
			t.Fatalf("set_ret MUST push trace frame and keep line 19 (p.x = x) & line 20 (return 0 exit rule):\n%s", retBody)
		}
		voidBody := extractCFunction(csrc, "aion_fn_set_void")
		if !strings.Contains(voidBody, "aion_trace_push(") || !strings.Contains(voidBody, "aion_trace_set_line(24LL)") {
			t.Fatalf("set_void MUST push trace frame and keep line 24 (p.x = x before void exit rule):\n%s", voidBody)
		}
		boxRetBody := extractCFunction(csrc, "aion_fn_box_ret")
		if !strings.Contains(boxRetBody, "aion_trace_push(") || !strings.Contains(boxRetBody, "aion_trace_set_line(28LL)") {
			t.Fatalf("box_ret MUST push trace frame and keep line 28 (interface boxing on return):\n%s", boxRetBody)
		}
		boxAssignBody := extractCFunction(csrc, "aion_fn_box_var_assign")
		if !strings.Contains(boxAssignBody, "aion_trace_set_line(32LL)") || !strings.Contains(boxAssignBody, "aion_trace_set_line(33LL)") {
			t.Fatalf("box_var_assign MUST keep line 32 (var g Greeter = b) and line 33 (g = b):\n%s", boxAssignBody)
		}
	})
}

func checkAndProveSource(t *testing.T, src string) (*File, *Diagnostic) {
	t.Helper()
	f, diag := parseFile("test.ao", src)
	if diag != nil {
		return nil, diag
	}
	lowerPackage(f)
	if d := lowerUnit(f); d != nil {
		return nil, d
	}
	if d := checkAndLower(f); d != nil {
		return nil, d
	}
	_, _, pdiag := proveFileCtxWithCache(context.Background(), f, nil, true)
	return f, pdiag
}

func extractCFunction(csrc, fnName string) string {
	idx := strings.Index(csrc, fnName+"(")
	if idx < 0 {
		return ""
	}
	// Skip forward prototype ending in ';'
	for idx >= 0 {
		semi := strings.IndexByte(csrc[idx:], ';')
		brace := strings.IndexByte(csrc[idx:], '{')
		if brace >= 0 && (semi < 0 || brace < semi) {
			break
		}
		next := strings.Index(csrc[idx+len(fnName):], fnName+"(")
		if next < 0 {
			return ""
		}
		idx = idx + len(fnName) + next
	}
	body := csrc[idx:]
	depth := 0
	started := false
	for i := 0; i < len(body); i++ {
		if body[i] == '{' {
			depth++
			started = true
		} else if body[i] == '}' {
			depth--
			if started && depth == 0 {
				return body[:i+1]
			}
		}
	}
	return body
}
