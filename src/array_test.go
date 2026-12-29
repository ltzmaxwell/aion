package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestArrayPositiveAndASanZeroLeaks(t *testing.T) {
	src := `package main

const K = 3

type StrHolder struct {
	items [2]str
}

type Box struct {
	v i64
}

func first3[T](a [3]T) T {
	return a[0]
}

func sum_proven(a [4]i64) i64 {
	var total i64 = 0
	var i i64 = 0
	for i < 4
		invariant i >= 0 && i <= 4
	{
		total = total + a[i]
		i = i + 1
	}
	return total
}

func bump_first(mut a [3]i64) {
	a[0] = a[0] + 10
}

func make_escaped_slice() []str {
	var words [3]str = [3]str{"alpha", "beta", "gamma"}
	return words[1:3]
}

func zero_len_ok() i64 {
	var empty [0]i64 = [0]i64{}
	var empty2 [0]i64 = [0]i64{}
	assert(empty == empty2, "zero eq")
	sl := empty[0:0]
	assert(len(sl) == 0, "zero slice")
	var cnt i64 = 0
	for _, _ := range empty {
		cnt = cnt + 1
	}
	return len(empty) + cnt
}

func make_rc_arr() [2]str {
	return [2]str{"tmpA", "tmpB"}
}

func main() i64 {
	var a [4]i64 = [4]i64{1, 2, 3, 4}
	var b [4]i64 = a
	b[0] = 99
	assert(a[0] == 1 && b[0] == 99, "value copy")
	assert(a != b, "array neq")
	var a2 [4]i64 = [4]i64{1, 2, 3, 4}
	assert(a == a2, "array eq")
	assert(len(a) == 4, "len")
	assert(sum_proven(a) == 10, "sum_proven")

	var z [K]i64 = [K]i64{}
	assert(z[0] == 0 && z[2] == 0, "zero init")
	bump_first(mut z)
	assert(z[0] == 10, "mut writeback")

	var rsum i64 = 0
	for i, v := range a {
		rsum = rsum + i + v
	}
	assert(rsum == 16, "range")

	// RC-managed elements & escaped sub-slice copy (must have 0 leaks & 0 UAF under ASan)
	sl := make_escaped_slice()
	assert(len(sl) == 2 && sl[0] == "beta" && sl[1] == "gamma", "escaped slice")

	// Nested arrays + nested index write + with mut projection + RC self-assignment + structs + generics
	var mat [2][2]i64 = [2][2]i64{[2]i64{1, 2}, [2]i64{3, 4}}
	assert(mat[1][0] == 3, "nested")
	mat[1][0] = 42
	assert(mat[1][0] == 42, "nested write")
	with mut slot := a[1] {
		slot = 77
	}
	assert(a[1] == 77, "with mut")

	// Zero-initialized RC array + element overwrite + self-assignment
	var sarr [3]str = [3]str{}
	assert(sarr[0] == "" && sarr[2] == "", "zero str array")
	sarr[0] = "hello"
	sarr[0] = sarr[0]
	sarr[1] = sarr[0] + "_world"
	assert(sarr[0] == "hello" && sarr[1] == "hello_world", "rc elem assign")

	// Struct containing array and array of structs (value copy, ==, RC 0-leaks)
	var holder StrHolder = StrHolder{items: [2]str{"x", "y"}}
	var holder2 StrHolder = holder
	holder2.items[0] = "z"
	assert(holder.items[0] == "x" && holder2.items[0] == "z", "struct array copy")
	assert(holder != holder2, "struct array neq")
	var pair [2]StrHolder = [2]StrHolder{holder, holder2}
	assert(pair[0] == holder && pair[1] == holder2, "array of structs")

	// Generic function over [3]T
	assert(first3(z) == 10, "generic array")
	assert(first3(sarr) == "hello", "generic str array")

	// V9: temporary RC-element arrays in len(), index, ==, and break inside range (0 leaks under ASan)
	assert(len(make_rc_arr()) == 2, "len temp rc arr")
	assert(make_rc_arr()[1] == "tmpB", "index temp rc arr")
	assert(make_rc_arr() == make_rc_arr(), "eq temp rc arr")
	var foundStr str = ""
	for _, item := range make_rc_arr() {
		foundStr = item
		break
	}
	assert(foundStr == "tmpA", "break range temp rc arr")

	// V2: clamped slicing on array must match runtime length
	var small [3]i64 = [3]i64{10, 20, 30}
	clamped := small[0:5]
	assert(len(clamped) == 3 && clamped[2] == 30, "clamped slice")
	emptyRev := small[2:1]
	assert(len(emptyRev) == 0, "reversed slice")

	// [2]Ref[Box]{} zero-init produces nil Refs cleanly (0 leaks, is_nil == true)
	var refs [2]Ref[Box] = [2]Ref[Box]{}
	assert(is_nil(refs[0]) && is_nil(refs[1]), "zero ref array")

	// V12: mutating a[j] does not let prover keep stale element facts, while length remains known
	var mutArr [3]i64 = [3]i64{1, 2, 3}
	assert(mutArr[0] == 1, "before mut")
	mutArr[0] = 5
	assert(mutArr[0] == 5 && len(mutArr) == 3, "after mut")

	assert(zero_len_ok() == 0, "zero len")

	print_str("ARRAY_OK\n")
	return 0
}
`
	tmp := t.TempDir()
	path := filepath.Join(tmp, "arr_ok.ao")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	wrapper := makeSanitizerCCWrapper(t)
	for _, noOpt := range []bool{false, true} {
		out, err, u, _ := compileAndRunConformance(t, path, nil, false, noOpt, wrapper)
		if err != nil {
			t.Fatalf("noOpt=%v failed: %v\n%s", noOpt, err, out)
		}
		if hasSanitizerViolation(out) {
			t.Fatalf("noOpt=%v sanitizer violation:\n%s", noOpt, out)
		}
		if strings.TrimSpace(out) != "ARRAY_OK" {
			t.Fatalf("noOpt=%v unexpected stdout: %q", noOpt, out)
		}
		if !noOpt {
			if u.File.Elisions == nil || u.File.Elisions.Stats.BoundsElided == 0 {
				t.Fatalf("expected proven array bounds check elision in sum_proven, got %+v", u.File.Elisions)
			}
		}
	}
}

func TestArrayOOBTrapsBothModes(t *testing.T) {
	assertTrapsBothModes(t, `package main
func get(a [3]i64, i i64) i64 {
	return a[i]
}
func main() i64 {
	var a [3]i64 = [3]i64{1, 2, 3}
	print_i64(get(a, 3))
	return 0
}
`, "out of bounds")
}

func TestArrayClampedSliceOOBTrapsBothModes(t *testing.T) {
	assertTrapsBothModes(t, `package main
func main() i64 {
	var a [3]i64 = [3]i64{1, 2, 3}
	s := a[0:5]
	print_i64(s[4])
	return 0
}
`, "out of bounds")
}

func TestArrayElementInvariantViolationTraps(t *testing.T) {
	assertTrapsBothModes(t, `package main
type Pos struct { v i64 } invariant (p) p.v > 0
func poke(x i64) i64 {
	var a [2]Pos = [2]Pos{Pos{v: 1}, Pos{v: 2}}
	a[0].v = x
	return a[0].v
}
func main() i64 {
	print_i64(poke(-1))
	return 0
}
`, "invariant")
}

func TestArrayMutationForgetsElementFactV12(t *testing.T) {
	assertTrapsBothModes(t, `package main
func main() i64 {
	var mutArr [3]i64 = [3]i64{1, 2, 3}
	assert(mutArr[0] == 1, "before")
	mutArr[0] = 5
	assert(mutArr[0] == 1, "stale_fact_must_trap")
	return 0
}
`, "stale_fact_must_trap")
	assertTrapsBothModes(t, `package main
func bump(mut a [3]i64) { a[0] = 5 }
func main() i64 {
	var mutArr [3]i64 = [3]i64{1, 2, 3}
	assert(mutArr[0] == 1, "before")
	bump(mut mutArr)
	assert(mutArr[0] == 1, "stale_mut_fact_must_trap")
	return 0
}
`, "stale_mut_fact_must_trap")
}

func TestArrayMustRejectCases(t *testing.T) {
	cases := []struct {
		name     string
		src      string
		wantCode string
	}{
		{
			name: "size_exceeds_stack_limit",
			src: `package main
func main() i64 {
	var big [10000]i64 = [10000]i64{}
	return len(big)
}`,
			wantCode: "E200_TYPE_ERROR",
		},
		{
			name: "wrong_literal_count",
			src: `package main
func main() i64 {
	var a [3]i64 = [3]i64{1, 2}
	return len(a)
}`,
			wantCode: "E200_TYPE_ERROR",
		},
		{
			name: "immutable_element_write",
			src: `package main
func main() i64 {
	a := [2]i64{1, 2}
	a[0] = 9
	return a[0]
}`,
			wantCode: "E103_IMMUTABLE_MUT",
		},
		{
			name: "capability_element_forbidden",
			src: `package main
func main(os OS) i64 {
	var ds [2]IO = [2]IO{}
	return len(ds)
}`,
			wantCode: "E107_CAPABILITY_FORGE",
		},
		{
			name: "non_send_array_in_chan",
			src: `package main
type Box struct { v i64 }
func main() i64 {
	var ch Chan[[2]Ref[Box]] = make(Chan[[2]Ref[Box]], 1)
	return chan_len(ch)
}`,
			wantCode: "E112_THREAD_UNSAFE_CAPTURE",
		},
		{
			name: "secret_element_leak",
			src: `package main
func leak(@secret x i64) i64 {
	var a [2]i64 = [2]i64{x, 0}
	return a[0]
}
func main() i64 { return leak(7) }`,
			wantCode: "E109_SECRET_FLOW_LEAK",
		},
		{
			name: "idmap_in_array_forbidden",
			src: `package main
func main() i64 {
	var a [2]IdMap = [2]IdMap{}
	return len(a)
}`,
			wantCode: "E200_TYPE_ERROR",
		},
		{
			name: "negative_const_length",
			src: `package main
const NEG = -1
func main() i64 {
	var a [NEG]i64 = [NEG]i64{}
	return len(a)
}`,
			wantCode: "E200_TYPE_ERROR",
		},
		{
			name: "length_mismatch_assign",
			src: `package main
func main() i64 {
	var a [3]i64 = [4]i64{1, 2, 3, 4}
	return len(a)
}`,
			wantCode: "E200_TYPE_ERROR",
		},
		{
			name: "oversized_struct_array",
			src: `package main
type Big struct { a i64; b i64; c i64; d i64; e i64; f i64; g i64; h i64 }
func main() i64 {
	var arr [2000]Big = [2000]Big{}
	return len(arr)
}`,
			wantCode: "E200_TYPE_ERROR",
		},
		{
			name: "zero_init_invariant_forbidden_H1",
			src: `package main
type Pos struct { v i64 } invariant (p) p.v > 0
func main() i64 {
	var a [2]Pos = [2]Pos{}
	return a[0].v
}`,
			wantCode: "E200_TYPE_ERROR",
		},
		{
			name: "padded_struct_exceeds_64k_M1",
			src: `package main
type Padded struct { a u8; b i64 }
func main() i64 {
	var arr [5000]Padded = [5000]Padded{}
	return len(arr)
}`,
			wantCode: "E200_TYPE_ERROR",
		},
		{
			name: "struct_embedding_two_64k_arrays_H2",
			src: `package main
type Huge struct { a [65536]u8; b [65536]u8 }
func main() i64 {
	var h Huge = Huge{}
	return len(h.a)
}`,
			wantCode: "E200_TYPE_ERROR",
		},
		{
			name: "func_total_stack_arrays_exceeds_budget_H2",
			src: `package main
func main() i64 {
	var a [60000]u8 = [60000]u8{}
	var b [60000]u8 = [60000]u8{}
	var c [60000]u8 = [60000]u8{}
	return len(a) + len(b) + len(c)
}`,
			wantCode: "E200_TYPE_ERROR",
		},
		{
			name: "recursive_value_through_array_V11",
			src: `package main
type Node struct { kids [2]Node }
func main() i64 { return 0 }`,
			wantCode: "E200_TYPE_ERROR",
		},
		{
			name: "secret_index_read_V10",
			src: `package main
func lookup(@secret idx i64) i64 {
	var tbl [4]i64 = [4]i64{10, 20, 30, 40}
	return tbl[idx]
}
func main() i64 { return lookup(1) }`,
			wantCode: "E109_SECRET_FLOW_LEAK",
		},
		{
			name: "secret_index_write_V10",
			src: `package main
func poke(@secret idx i64) i64 {
	var tbl [4]i64 = [4]i64{10, 20, 30, 40}
	tbl[idx] = 99
	return tbl[0]
}
func main() i64 { return poke(1) }`,
			wantCode: "E109_SECRET_FLOW_LEAK",
		},
		{
			name: "mut_alias_array_V6",
			src: `package main
func swap(mut x [2]i64, y [2]i64) { x[0] = y[1] }
func main() i64 {
	var a [2]i64 = [2]i64{1, 2}
	swap(mut a, a)
	return a[0]
}`,
			wantCode: "E102_MUT_ALIAS",
		},
		{
			name: "static_array_elem_invariant_violation_V4",
			src: `package main
type Pos struct { v i64 } invariant (p) p.v > 0
func main() i64 {
	var a [2]Pos = [2]Pos{Pos{v: 1}, Pos{v: 2}}
	a[0].v = -1
	return a[0].v
}`,
			wantCode: "E301_CONTRACT_VIOLATION",
		},
		{
			name: "generic_zero_init_invariant_H1",
			src: `package main
type Pos struct { v i64 } invariant (p) p.v > 0
func mk2[T]() [2]T { return [2]T{} }
func main() i64 {
	a := mk2[Pos]()
	return a[0].v
}`,
			wantCode: "E200_TYPE_ERROR",
		},
		{
			name: "generic_cap_array_V5",
			src: `package main
func mk2[T]() [2]T { return [2]T{} }
func main(os OS) i64 {
	a := mk2[IO]()
	return len(a)
}`,
			wantCode: "E107_CAPABILITY_FORGE",
		},
		{
			name: "generic_non_send_array_in_chan_V5",
			src: `package main
type Box struct { v i64 }
func mk_ch[T]() Chan[[2]T] { return make(Chan[[2]T], 1) }
func main() i64 {
	ch := mk_ch[Ref[Box]]()
	return chan_len(ch)
}`,
			wantCode: "E112_THREAD_UNSAFE_CAPTURE",
		},
		{
			name: "secret_slice_bounds_V10",
			src: `package main
func leak_slice(@secret lo i64) i64 {
	var tbl [4]i64 = [4]i64{10, 20, 30, 40}
	s := tbl[lo:3]
	return len(s)
}
func main() i64 { return leak_slice(1) }`,
			wantCode: "E109_SECRET_FLOW_LEAK",
		},
		{
			name: "call_returned_arrays_budget_H2",
			src: `package main
func big() [50000]u8 { return [50000]u8{} }
func take3(a [50000]u8, b [50000]u8, c [50000]u8) i64 { return len(a) + len(b) + len(c) }
func main() i64 { return take3(big(), big(), big()) }`,
			wantCode: "E200_TYPE_ERROR",
		},
		{
			name: "call_returned_struct_embedding_array_budget_H2",
			src: `package main
type BigWrap struct { a [50000]u8 }
func mkBig() BigWrap { return BigWrap{a: [50000]u8{}} }
func take3(a BigWrap, b BigWrap, c BigWrap) i64 { return len(a.a) + len(b.a) + len(c.a) }
func main() i64 { return take3(mkBig(), mkBig(), mkBig()) }`,
			wantCode: "E200_TYPE_ERROR",
		},
		{
			name: "range_loop_oversized_array_budget_H2",
			src: `package main
func scan(rows [][50000]u8) i64 {
	var a [50000]u8 = [50000]u8{}
	var b [50000]u8 = [50000]u8{}
	var tot i64 = len(a) + len(b)
	for _, x := range rows {
		tot = tot + len(x)
	}
	return tot
}
func main() i64 { return 0 }`,
			wantCode: "E200_TYPE_ERROR",
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			p := filepath.Join(dir, tc.name+".ao")
			if err := os.WriteFile(p, []byte(tc.src), 0o644); err != nil {
				t.Fatal(err)
			}
			u, d, err := loadUnit(p, nil)
			if err != nil {
				t.Fatalf("io err: %v", err)
			}
			if d == nil {
				d = checkAndLower(u.File)
			}
			if d == nil {
				_, d = proveFile(u.File)
			}
			if d == nil {
				t.Fatalf("expected error %s, but program passed!", tc.wantCode)
			}
			if d.ErrorCode != tc.wantCode {
				t.Fatalf("got %s (%s), want %s", d.ErrorCode, d.Message, tc.wantCode)
			}
		})
	}
}

func TestArrayBackendsRefuseOrSupport(t *testing.T) {
	src := `package main
func f(a [3]i64) i64 {
	return a[0] + len(a)
}
func main() i64 {
	var a [3]i64 = [3]i64{4, 5, 6}
	return f(a)
}
`
	dir := t.TempDir()
	p := filepath.Join(dir, "arr_be.ao")
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	u, d, err := loadUnit(p, nil)
	if err != nil || d != nil {
		t.Fatalf("loadUnit: %v %+v", err, d)
	}
	if d := checkAndLower(u.File); d != nil {
		t.Fatalf("checkAndLower: %+v", d)
	}
	// Gno must emit valid Go for [3]int64
	if gnoOut, gErr := emitGnoWithOptions(u.File, GnoEmitOptions{Complete: true}); gErr != nil || !strings.Contains(gnoOut, "[3]int64") {
		t.Fatalf("emitGno failed or missing [3]int64: err=%v\n%s", gErr, gnoOut)
	}
	// Viper, SMT, Lean must explicitly refuse `[N]T` (never silently skip)
	if _, vErr := emitViperWithSourceMap(u.File, ViperEmitOptions{CheckOverflow: true}); vErr == nil {
		t.Fatalf("expected Viper to explicitly refuse [N]T")
	}
	if _, sErr := emitSMT(u.File); sErr == nil {
		t.Fatalf("expected SMT to explicitly refuse [N]T")
	}
	if _, lErr := exportLeanFileWithOptions(u.File, filepath.Join(dir, "out.lean"), false); lErr == nil {
		t.Fatalf("expected Lean exporter to explicitly refuse [N]T")
	}
}
