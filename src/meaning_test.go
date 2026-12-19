package main

import (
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
	wantViper := checkKindMsgsFor(func(k CheckKindInfo) bool { return k.ViperLeftOut })
	if !slices.Equal(viperLeavesOut, wantViper) {
		t.Fatalf("viperLeavesOut out of sync with checkKindTable:\ngot:  %v\nwant: %v", viperLeavesOut, wantViper)
	}
	wantLean := checkKindMsgsFor(func(k CheckKindInfo) bool { return k.LeanLeftOut })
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
