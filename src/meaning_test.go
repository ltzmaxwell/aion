package main

import (
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestCheckKindTableIntegrity(t *testing.T) {
	seenNames := map[string]bool{}
	for _, info := range checkKindTable {
		if info.Kind == CheckInvalid {
			t.Fatalf("table contains CheckInvalid")
		}
		if info.Name == "" || info.Message == "" || info.Spec == "" {
			t.Fatalf("incomplete checkKindTable entry: %+v", info)
		}
		if seenNames[info.Name] {
			t.Fatalf("duplicate check kind name %q", info.Name)
		}
		seenNames[info.Name] = true
	}
	wantViper := []string{
		"exclusivity violation: Ref[T] is already borrowed",
		"exclusivity violation: cannot read Ref[T] while mutably borrowed",
		"exclusivity violation: cannot mutate borrowed Ref[T]",
		"stack overflow: recursion depth limit exceeded",
		"stack overflow: thread stack exhausted",
		"nil interface method call",
		"nil function value call",
		"number too large in a struct invariant",
		"nil Mutex[T] dereference",
		"invalid enum tag",
		"send on closed channel",
		"close of closed channel",
		"deadlock: a channel waits and no other thread runs",
	}
	if !slices.Equal(viperLeavesOut, wantViper) {
		t.Fatalf("viperLeavesOut out of sync with checkKindTable:\ngot:  %v\nwant: %v", viperLeavesOut, wantViper)
	}
	wantLean := []string{
		"number too large in a struct invariant",
	}
	if !slices.Equal(leanLeavesOut, wantLean) {
		t.Fatalf("leanLeavesOut out of sync with checkKindTable:\ngot:  %v\nwant: %v", leanLeavesOut, wantLean)
	}
	for _, callee := range []string{
		"simd_load_u8x16", "simd_load_u8x32", "simd_load_f32x4", "simd_load_i32x4",
		"simd_load_str_u8x16", "simd_load_str_u8x32",
		"simd_store_u8x16", "simd_store_u8x32", "simd_store_f32x4", "simd_store_i32x4",
	} {
		ck, ok := simdCheckKind(callee)
		if !ok || checkKindMsg(ck) == "" {
			t.Fatalf("missing CheckKind mapping for %q", callee)
		}
	}
}

func TestGenCFailsOnUnloweredFile(t *testing.T) {
	src := `package main
func main() i64 { return 1 + 2 }
`
	f, d := parseFile("unlowered.ao", src)
	if d != nil {
		t.Fatalf("parse: %+v", d)
	}
	if d := lowerUnit(f); d != nil {
		t.Fatalf("lowerUnit: %+v", d)
	}
	if d := checkFileRaw(f, false); d != nil {
		t.Fatalf("checkFileRaw: %+v", d)
	}
	if f.Meaning != nil {
		t.Fatalf("checkFileRaw unexpectedly populated f.Meaning")
	}
	if _, err := genC(f); err == nil || !strings.Contains(err.Error(), "unlowered") {
		t.Fatalf("genC on unlowered file: want error mentioning unlowered, got %v", err)
	}
}

func TestMeaningNodeLinkAndNonStopModes(t *testing.T) {
	src := `package main
type I interface { get() i64 }
type C struct { v i64 } invariant (c) i8(c.v + c.v) >= 0 && (c.v / 2) >= 0
func (c C) get() i64 { return c.v }
func helper(a i64, b i64, s str, f f64, fnv func(i64) i64) i64
    requires a >= 0 && b > 0
    ensures result >= 0
{
    x := a + b
    y := a / b
    z := a % b
    sh := a << 1
    w := wrap_add(x, y)
    n := i8(x)
    wide := i64(n)
    fi := i64(f)
    var xs = make([]i64, 4)
    xs[0] = z + sh + w + wide + fi
    push(mut xs, 1)
    sub := xs[0:2]
    ss := str_slice(s, 0, 1)
    sb := str_byte(ss, 0)
    var m = make(Map[str, i64])
    map_set(mut m, "k", sb)
    mv := map_get(m, "k")
    var r = new(C{v: 1})
    r.v = 2
    var iface I = C{v: 3}
    iv := iface.get()
    fv := fnv(iv)
    var i i64 = 0
    for i < 2
        invariant i >= 0
    {
        i = i + 1
    }
    assert(i >= 0)
    return mv + fv + len(sub) + r.v + r.get()
}
func id(x i64) i64 { return x }
func main() i64 { return helper(1, 2, "ab", 1.5, id) }
`
	f, d := parseFile("meaning_test.ao", src)
	if d != nil {
		t.Fatalf("parse: %+v", d)
	}
	if d := lowerUnit(f); d != nil {
		t.Fatalf("lowerUnit: %+v", d)
	}
	if d := checkAndLower(f); d != nil {
		t.Fatalf("checkAndLower: %+v", d)
	}
	m := f.Meaning
	if m == nil {
		t.Fatal("checkAndLower left f.Meaning nil")
	}

	// Verify unique CheckIDs and consistent OriginChecks reverse links.
	seenID := map[CheckID]bool{}
	seenKinds := map[CheckKind]bool{}
	for _, c := range m.AllChecks {
		if c.ID == 0 || seenID[c.ID] {
			t.Fatalf("invalid or duplicate CheckID %d", c.ID)
		}
		seenID[c.ID] = true
		seenKinds[c.Kind] = true
		if c.Origin != nil && !slices.Contains(m.ChecksForOrigin(c.Origin), c) {
			t.Fatalf("CheckNode %d (%s) missing from OriginChecks", c.ID, checkKindInfo(c.Kind).Name)
		}
	}

	// Verify every expected stop kind was lowered.
	for _, want := range []CheckKind{
		CheckIntOverflow, CheckDivZero, CheckShiftRange,
		CheckStructInvTooLarge, CheckStructInvDivZero, CheckStructInvNarrow,
		CheckSliceBounds, CheckStrBounds, CheckMakeSliceLen,
		CheckNilRef, CheckBorrowRead, CheckBorrowMutate,
		CheckNilInterface, CheckNilFunc,
		CheckRequires, CheckEnsures, CheckLoopInvEntry, CheckLoopInvBody,
		CheckAssert, CheckRecursionLimit,
	} {
		if !seenKinds[want] {
			t.Errorf("expected lowered CheckKind %s not found", checkKindInfo(want).Name)
		}
	}

	// Verify all §6 non-stop modes are explicitly represented.
	var sawWrapping, sawExact, sawModZero bool
	for _, am := range m.Arith {
		if am.Mode == ArithWrapping {
			sawWrapping = true
		}
		if am.Mode == ArithExact {
			sawExact = true
		}
		if am.DivMod == ModMinNeg1Zero {
			sawModZero = true
		}
	}
	if !sawWrapping || !sawExact || !sawModZero {
		t.Fatalf("missing ArithMeaning modes: wrapping=%v exact=%v modMinNeg1Zero=%v", sawWrapping, sawExact, sawModZero)
	}
	var sawCastWrap, sawCastWiden, sawCastF2I, sawCastExact bool
	for _, cm := range m.Casts {
		switch cm.Mode {
		case CastIntWrapping:
			sawCastWrap = true
		case CastIntWidening:
			sawCastWiden = true
		case CastFloatToIntZero:
			sawCastF2I = true
		case CastExactFit:
			sawCastExact = true
		}
	}
	if !sawCastWrap || !sawCastWiden || !sawCastF2I || !sawCastExact {
		t.Fatalf("missing CastMeaning modes: wrap=%v widen=%v f2i=%v exact=%v", sawCastWrap, sawCastWiden, sawCastF2I, sawCastExact)
	}
	if len(m.Slices) < 2 {
		t.Fatalf("expected at least 2 clamping SliceMeanings (xs[0:2] and str_slice), got %d", len(m.Slices))
	}
	var sawMapMiss, sawMapCoW bool
	for _, mm := range m.Maps {
		if mm.MissReturnsZero {
			sawMapMiss = true
		}
		if mm.CoW {
			sawMapCoW = true
		}
	}
	if !sawMapMiss || !sawMapCoW {
		t.Fatalf("missing MapMeaning flags: missZero=%v cow=%v", sawMapMiss, sawMapCoW)
	}
	if len(m.Copies) < 3 {
		t.Fatalf("expected explicit CoW CopyMeanings for slice write/push/map_set, got %d", len(m.Copies))
	}

	// Verify marking one check proven never affects another check (isolated CheckNode links).
	if len(m.AllChecks) >= 2 {
		c0, c1 := m.AllChecks[0], m.AllChecks[1]
		c0.Mark(true)
		if !c0.IsProven() || c1.IsProven() {
			t.Fatalf("CheckNode isolation broken: c0=%v c1=%v", c0.IsProven(), c1.IsProven())
		}
		c0.Mark(false)
		if c0.IsProven() {
			t.Fatalf("unsafe verdict failed to dominate proven on CheckNode %d", c0.ID)
		}
	}
}

func TestProveFileFailsOnUnloweredFile(t *testing.T) {
	src := `package main
func main() i64 { return 1 + 2 }
`
	f, d := parseFile("unlowered_prove.ao", src)
	if d != nil {
		t.Fatalf("parse: %+v", d)
	}
	if d := lowerUnit(f); d != nil {
		t.Fatalf("lowerUnit: %+v", d)
	}
	if d := checkFileRaw(f, false); d != nil {
		t.Fatalf("checkFileRaw: %+v", d)
	}
	if _, pd := proveFile(f); pd == nil || !strings.Contains(pd.Message, "unlowered") {
		t.Fatalf("proveFile on unlowered file: want diagnostic mentioning unlowered, got %+v", pd)
	}
}

func TestProverElidesExactCheckNodeOnly(t *testing.T) {
	src := `package main
func f(a i64, b i64, xs []i64, k i64) i64
    requires a >= 0 && a <= 10 && len(xs) >= 2
{
    safe_sum := a + 1
    unsafe_sum := b + 1
    safe_elem := xs[0]
    unsafe_elem := xs[k]
    return wrap_add(wrap_add(safe_sum, unsafe_sum), wrap_add(safe_elem, unsafe_elem))
}
func main() i64 { return f(1, 2, make([]i64, 2), 0) }
`
	f, d := parseFile("elide_exact.ao", src)
	if d != nil {
		t.Fatalf("parse: %+v", d)
	}
	if d := lowerUnit(f); d != nil {
		t.Fatalf("lowerUnit: %+v", d)
	}
	if d := checkAndLower(f); d != nil {
		t.Fatalf("checkAndLower: %+v", d)
	}
	if _, pd := proveFile(f); pd != nil {
		t.Fatalf("proveFile: %+v", pd)
	}
	stats := f.Meaning.SummaryStats()
	if stats.OverflowElided != 1 || stats.OverflowKept != 1 {
		t.Fatalf("want 1 overflow elided + 1 kept, got %+v", stats)
	}
	if stats.BoundsElided != 1 || stats.BoundsKept != 1 {
		t.Fatalf("want 1 bounds elided + 1 kept, got %+v", stats)
	}
	csrc, err := genC(f)
	if err != nil {
		t.Fatalf("genC: %v", err)
	}
	if !strings.Contains(csrc, "aion_add_i64(") || !strings.Contains(csrc, "AionSliceI64_get_unchecked(") || !strings.Contains(csrc, "AionSliceI64_get(") {
		t.Fatalf("expected both checked and unchecked ops in C output")
	}
}

// Regression test: multi-return chan_recv on Chan[u8] must preserve u8 arithmetic width
// so `v + 1` emits `aion_add_u8` and stops on 255 + 1 instead of widening to i64.
func TestMeaningMultiReturnChanU8ArithWidth(t *testing.T) {
	src := `package main
func main() i64 {
    ch := make(Chan[u8], 1)
    chan_send(ch, u8(255))
    v, ok := chan_recv(ch)
    if !ok { return 0 }
    c := v + 1
    return i64(c)
}
`
	f, d := parseFile("chan_u8.ao", src)
	if d != nil {
		t.Fatalf("parse: %+v", d)
	}
	if d := lowerUnit(f); d != nil {
		t.Fatalf("lowerUnit: %+v", d)
	}
	if d := checkAndLower(f); d != nil {
		t.Fatalf("checkAndLower: %+v", d)
	}
	var sawU8Add bool
	for _, am := range f.Meaning.Arith {
		if am.Op == "+" && am.IntType == "u8" {
			sawU8Add = true
		}
	}
	if !sawU8Add {
		t.Fatalf("expected lowered ArithMeaning for `+` with IntType=u8")
	}
	csrc, err := genC(f)
	if err != nil {
		t.Fatalf("genC: %v", err)
	}
	if !strings.Contains(csrc, "aion_add_u8(") {
		t.Fatalf("expected aion_add_u8 in generated C, got:\n%s", csrc)
	}
	bin := filepath.Join(t.TempDir(), "chan_u8")
	if err := buildNative(f, bin, nil); err != nil {
		t.Fatalf("buildNative: %v", err)
	}
	out, err := exec.Command(bin).CombinedOutput()
	if err == nil {
		t.Fatalf("expected u8 overflow stop on 255 + 1, got exit 0")
	}
	if !strings.Contains(string(out), "integer overflow") {
		t.Fatalf("expected integer overflow message, got: %s", out)
	}
}

func TestGenCFailsOnMissingFnMeaningOrLoopInv(t *testing.T) {
	src := `package main
func f(n i64) i64
    requires n >= 0
    ensures result >= 0
{
    var i i64 = 0
    for i < n
        invariant i >= 0
    {
        i = i + 1
    }
    return i
}
func main() i64 { return f(3) }
`
	parseChecked := func() *File {
		f, d := parseFile("missing_fn_inv.ao", src)
		if d != nil {
			t.Fatalf("parse: %+v", d)
		}
		if d := lowerUnit(f); d != nil {
			t.Fatalf("lowerUnit: %+v", d)
		}
		if d := checkAndLower(f); d != nil {
			t.Fatalf("checkAndLower: %+v", d)
		}
		return f
	}
	// 1. Missing FnMeaning must fail loudly rather than dropping requires/ensures.
	f1 := parseChecked()
	delete(f1.Meaning.Fns, f1.Funcs[0])
	if _, err := genC(f1); err == nil || !strings.Contains(err.Error(), "missing lowered FnMeaning") {
		t.Fatalf("expected genC failure on missing FnMeaning, got: %v", err)
	}
	// 2. Missing non-spec-only loop invariant check must fail loudly.
	f2 := parseChecked()
	for k := range f2.Meaning.InvLink {
		delete(f2.Meaning.InvLink, k)
	}
	if _, err := genC(f2); err == nil || !strings.Contains(err.Error(), "missing lowered loop invariant") {
		t.Fatalf("expected genC failure on missing loop invariant check, got: %v", err)
	}
}

func TestLowerMeaningPreserveProvenAfterSplice(t *testing.T) {
	src := `package main
func f(a i64) i64
    requires a >= 0 && a <= 10
{
    return a + 1
}
func main() i64 { return f(1) }
`
	f, d := parseFile("splice_preserve.ao", src)
	if d != nil {
		t.Fatalf("parse: %+v", d)
	}
	if d := lowerUnit(f); d != nil {
		t.Fatalf("lowerUnit: %+v", d)
	}
	if d := checkAndLower(f); d != nil {
		t.Fatalf("checkAndLower: %+v", d)
	}
	if _, pd := proveFile(f); pd != nil {
		t.Fatalf("proveFile: %+v", pd)
	}
	// Splice a new statement at the front of f.Body (mimicking test_runner.go).
	splicedAdd := &BinaryExpr{Op: "+", Left: &IdentExpr{Name: "a"}, Right: &IntLitExpr{Val: 2}}
	splicedStmt := &VarDeclStmt{Name: "__spliced", Init: splicedAdd}
	origRet := f.Funcs[0].Body[0].(*ReturnStmt)
	origAdd := origRet.Value
	f.Funcs[0].Body = append([]Stmt{splicedStmt}, f.Funcs[0].Body...)
	lowerMeaningPreserveProven(f)
	if am := f.Meaning.Arith[origAdd]; am == nil || !am.AllChecksProven() {
		t.Fatalf("expected original proven add check to stay proven after splice")
	}
	if am := f.Meaning.Arith[splicedAdd]; am == nil || am.AllChecksProven() {
		t.Fatalf("expected newly spliced add check to remain unproven")
	}
}

func TestEmitGnoFailsOnUnloweredFile(t *testing.T) {
	src := `package main
func main() i64 { return 1 + 2 }
`
	f, d := parseFile("unlowered_gno.ao", src)
	if d != nil {
		t.Fatalf("parse: %+v", d)
	}
	if d := lowerUnit(f); d != nil {
		t.Fatalf("lowerUnit: %+v", d)
	}
	if d := checkFileRaw(f, false); d != nil {
		t.Fatalf("checkFileRaw: %+v", d)
	}
	if _, err := emitGno(f); err == nil || !strings.Contains(err.Error(), "unlowered") {
		t.Fatalf("emitGno on unlowered file: want error mentioning unlowered, got %v", err)
	}
}

func TestExportSMTAndLeanFailOnUnloweredFile(t *testing.T) {
	src := `package main
func f(x i64) i64 requires x >= 0 && x <= 10 ensures result == x + 1 { return x + 1 }
func main() i64 { return f(1) }
`
	f, d := parseFile("unlowered_export.ao", src)
	if d != nil {
		t.Fatalf("parse: %+v", d)
	}
	if d := lowerUnit(f); d != nil {
		t.Fatalf("lowerUnit: %+v", d)
	}
	if d := checkFileRaw(f, false); d != nil {
		t.Fatalf("checkFileRaw: %+v", d)
	}
	if _, err := emitSMT(f); err == nil || !strings.Contains(err.Error(), "unlowered") {
		t.Fatalf("emitSMT on unlowered file: want error mentioning unlowered, got %v", err)
	}
	td := t.TempDir()
	if _, err := exportSMT2Dir(f, filepath.Join(td, "smt")); err == nil || !strings.Contains(err.Error(), "unlowered") {
		t.Fatalf("exportSMT2Dir on unlowered file: want error mentioning unlowered, got %v", err)
	}
	if _, err := exportLeanFileWithOptions(f, filepath.Join(td, "out.lean"), true); err == nil || !strings.Contains(err.Error(), "unlowered") {
		t.Fatalf("exportLeanFileWithOptions on unlowered file: want error mentioning unlowered, got %v", err)
	}
}

func TestEmitViperFailsOnUnloweredFile(t *testing.T) {
	src := `package main
func f(x i64) i64 requires x >= 0 && x <= 10 ensures result == x + 1 { return x + 1 }
func main() i64 { return f(1) }
`
	f, d := parseFile("unlowered_viper.ao", src)
	if d != nil {
		t.Fatalf("parse: %+v", d)
	}
	if d := lowerUnit(f); d != nil {
		t.Fatalf("lowerUnit: %+v", d)
	}
	if d := checkFileRaw(f, false); d != nil {
		t.Fatalf("checkFileRaw: %+v", d)
	}
	if _, err := emitViper(f); err == nil || !strings.Contains(err.Error(), "unlowered") {
		t.Fatalf("emitViper on unlowered file: want error mentioning unlowered, got %v", err)
	}
}

func TestGenCFailsOnMissingStructInvOwner(t *testing.T) {
	src := `package main
type Pos struct { x i64 } invariant (p) p.x > 0
func main() i64 {
    p := Pos{x: 1}
    return p.x
}
`
	f, d := parseFile("missing_struct_inv.ao", src)
	if d != nil {
		t.Fatalf("parse: %+v", d)
	}
	if d := lowerUnit(f); d != nil {
		t.Fatalf("lowerUnit: %+v", d)
	}
	if d := checkAndLower(f); d != nil {
		t.Fatalf("checkAndLower: %+v", d)
	}
	delete(f.Meaning.StructInvOwners, f.Structs[0])
	if _, err := genC(f); err == nil || !strings.Contains(err.Error(), "missing lowered FnMeaning for struct invariant") {
		t.Fatalf("expected genC failure on missing StructInvOwners entry, got: %v", err)
	}
}

func TestGnoPanicMsgAndCallDepthGuard(t *testing.T) {
	if got := gnoPanicMsg(CheckStrBounds, int64(5), int64(3)); got != "str index 5 out of bounds (len 3)" {
		t.Fatalf("gnoPanicMsg with %%lld args = %q", got)
	}
	if got := gnoPanicMsg(CheckStrBounds); strings.Contains(got, "%") {
		t.Fatalf("gnoPanicMsg without args leaked format verb: %q", got)
	}
	src := `package main
func rec(n i64) i64 {
    if n <= 0 { return 0 }
    return rec(n - 1) + 1
}
func main() i64 { return rec(3) }
`
	f, d := parseFile("gno_depth.ao", src)
	if d != nil {
		t.Fatalf("parse: %+v", d)
	}
	if d := lowerUnit(f); d != nil {
		t.Fatalf("lowerUnit: %+v", d)
	}
	if d := checkAndLower(f); d != nil {
		t.Fatalf("checkAndLower: %+v", d)
	}
	gno, err := emitGno(f)
	if err != nil {
		t.Fatalf("emitGno: %v", err)
	}
	if !strings.Contains(gno, "if _aionCallDepth >= 4096 {") {
		t.Fatalf("expected _aion_enter_call to check >= 4096 before increment; got:\n%s", gno)
	}
}
