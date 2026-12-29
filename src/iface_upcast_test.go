package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestIfaceUpcastPositiveNilAndASanZeroLeaks(t *testing.T) {
	src := `package main

type Any interface {}

type Sized interface {
	size() i64
}

type NamedSized interface {
	size() i64
	name() str
}

type Full interface {
	size() i64
	name() str
	pair() (i64, str)
}

type Paired interface {
	pair() (i64, str)
}

type EqA interface {
	tag() i64
}

type EqB interface {
	tag() i64
}

type SafeA interface {
	@pure score(x i64) i64
		nopanic
		requires x >= 0 && x <= 100
		ensures result >= x
}

type SafeB interface {
	@pure score(y i64) i64
		nopanic
		requires y >= -10 && y <= 100
		ensures result >= y + 1
	extra() i64
}

type Item struct {
	n     i64
	label str
}

func (it Item) size() i64 { return it.n }
func (it Item) name() str { return it.label }
func (it Item) pair() (i64, str) { return it.n, it.label }
func (it Item) tag() i64 { return it.n }

type NilRefItem struct {
	n i64
}

func (r Ref[NilRefItem]) size() i64 {
	if r == nil { return -7 }
	return r.n
}
func (r Ref[NilRefItem]) name() str { return "ref" }

type GoodSafe struct { pad i64 }

@pure
func (g GoodSafe) score(x i64) i64
	nopanic
	requires x >= -10 && x <= 100
	ensures result >= x + 1
{
	return x + 1
}
func (g GoodSafe) extra() i64 { return 9 }

func take_sized(s Sized) i64 { return s.size() }
func make_full(n i64, s str) Full { return Item{n: n, label: s} }
func upcast_ret(f Full) Sized { return f }

func main() i64 {
	// 1. Direct upcast + rvalue temporary upcast + return upcast + slice push
	var f Full = Item{n: 42, label: "hello"}
	var ns NamedSized = f
	var s Sized = ns
	var sDirect Sized = f
	assert(s.size() == 42, "multi-hop C -> B -> A")
	assert(sDirect.size() == 42, "direct C -> A")
	assert(take_sized(ns) == 42, "call arg upcast")
	assert(take_sized(make_full(99, "temp")) == 99, "rvalue temp upcast")
	assert(upcast_ret(f).size() == 42, "return upcast")

	// 2. Multi-return interface method upcast
	var pr Paired = f
	pn, ps := pr.pair()
	assert(pn == 42 && ps == "hello", "multi-return upcast")

	// 3. Container stores (slice, [2]Sized, Map, reassignment, empty interface)
	var xs []Sized = make([]Sized, 0)
	push(mut xs, ns)
	push(mut xs, f)
	assert(len(xs) == 2 && xs[0].size() == 42 && xs[1].size() == 42, "slice push upcast")
	var arr [2]Sized = [2]Sized{ns, f}
	assert(arr[0].size() == 42 && arr[1].size() == 42, "array literal upcast")
	var mp Map[str, Sized] = make(Map[str, Sized])
	map_set(mut mp, "k", f)
	assert(map_get(mp, "k").size() == 42, "map_set upcast")
	s = f
	assert(s.size() == 42, "reassignment upcast (same self)")
	var anyVal Any = f
	assert(anyVal != nil, "empty interface upcast non-nil")

	// 4. Mutual structurally equivalent interfaces
	var ea EqA = Item{n: 7, label: "eq"}
	var eb EqB = ea
	var ea2 EqA = eb
	assert(ea2.tag() == 7, "mutual upcast")

	// 5. Nil preservation: nil B -> nil A (never non-nil wrapper!)
	var nilFull Full = nil
	var nilSized Sized = nilFull
	var nilAny Any = nilFull
	assert(nilSized == nil, "nil upcast preserves nil")
	assert(nilAny == nil, "nil upcast to empty iface preserves nil")

	// 6. Typed-nil Ref[S] behind B stays non-nil as A (Go semantics)
	var nilRef Ref[NilRefItem] = nil
	var bNilRef NamedSized = nilRef
	var sNilRef Sized = bNilRef
	assert(sNilRef != nil, "typed-nil Ref behind iface stays non-nil after upcast")
	assert(sNilRef.size() == -7, "typed-nil Ref method runs after upcast")

	// 7. Contracted + @pure + nopanic refinement upcast
	var sb SafeB = GoodSafe{pad: 0}
	var sa SafeA = sb
	assert(sa.score(10) == 11, "contracted pure nopanic upcast")

	print_str("UPCAST_OK\n")
	return 0
}
`
	tmp := t.TempDir()
	path := filepath.Join(tmp, "upcast_ok.ao")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	wrapper := makeSanitizerCCWrapper(t)
	for _, noOpt := range []bool{false, true} {
		out, err, _, _ := compileAndRunConformance(t, path, nil, false, noOpt, wrapper)
		if err != nil {
			t.Fatalf("noOpt=%v failed: %v\n%s", noOpt, err, out)
		}
		if hasSanitizerViolation(out) {
			t.Fatalf("noOpt=%v sanitizer violation:\n%s", noOpt, out)
		}
		if !strings.Contains(out, "UPCAST_OK") {
			t.Fatalf("noOpt=%v missing UPCAST_OK: %q", noOpt, out)
		}
	}
}

func TestIfaceUpcastNilCallTraps(t *testing.T) {
	assertTrapsBothModes(t, `package main
type Big interface { size() i64; name() str }
type Sized interface { size() i64 }
func main() i64 {
	var b Big = nil
	var s Sized = b
	return s.size()
}
`, "nil interface method call")
}

func TestIfaceUpcastMustRejectCases(t *testing.T) {
	cases := []struct {
		name     string
		src      string
		wantCode string
	}{
		{
			name: "missing_method_E209",
			src: `package main
type Small interface { size() i64 }
type Big interface { size() i64; name() str }
func bad(s Small) Big { return s }
func main() i64 { return 0 }`,
			wantCode: "E209_MISSING_METHOD",
		},
		{
			name: "wrong_return_type_E200",
			src: `package main
type A interface { size() i64 }
type B interface { size() str }
func bad(b B) A { return b }
func main() i64 { return 0 }`,
			wantCode: "E200_TYPE_ERROR",
		},
		{
			name: "wrong_mut_param_mode_E200",
			src: `package main
type A interface { fill(mut xs []i64) i64 }
type B interface { fill(xs []i64) i64 }
func bad(b B) A { return b }
func main() i64 { return 0 }`,
			wantCode: "E200_TYPE_ERROR",
		},
		{
			name: "stricter_requires_rejected_E301",
			src: `package main
type A interface {
	read(n i64) i64
}
type B interface {
	read(n i64) i64
		requires n > 0
}
func bad(b B) A { return b }
func main() i64 { return 0 }`,
			wantCode: "E301_CONTRACT_VIOLATION",
		},
		{
			name: "weaker_ensures_rejected_E301",
			src: `package main
type A interface {
	read(n i64) i64
		requires n >= 0
		ensures result >= 10
}
type B interface {
	read(n i64) i64
		requires n >= 0
		ensures result >= 0
}
func bad(b B) A { return b }
func main() i64 { return 0 }`,
			wantCode: "E301_CONTRACT_VIOLATION",
		},
		{
			name: "impure_to_pure_rejected_E106",
			src: `package main
type PureA interface {
	@pure get(x i64) i64
}
type ImpureB interface {
	get(x i64) i64
}
func bad(b ImpureB) PureA { return b }
func main() i64 { return 0 }`,
			wantCode: "E106_IMPURE_EFFECT",
		},
		{
			name: "panicking_to_nopanic_rejected_E314",
			src: `package main
type SafeA interface {
	get(x i64) i64
		nopanic
}
type RiskyB interface {
	get(x i64) i64
}
func bad(b RiskyB) SafeA { return b }
func main() i64 { return 0 }`,
			wantCode: "E314_NOPANIC_UNPROVEN",
		},
		{
			name: "slice_invariance_rejected_E200",
			src: `package main
type Sized interface { size() i64 }
type Full interface { size() i64; name() str }
func bad(fs []Full) []Sized { return fs }
func main() i64 { return 0 }`,
			wantCode: "E200_TYPE_ERROR",
		},
		{
			name: "mut_param_invariance_rejected_E200",
			src: `package main
type Sized interface { size() i64 }
type Full interface { size() i64; name() str }
func overwrite(mut s Sized) {}
func bad(mut f Full) { overwrite(mut f) }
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
				t.Fatalf("expected %s, but program passed!", tc.wantCode)
			}
			if d.ErrorCode != tc.wantCode {
				t.Fatalf("got %s (%s), want %s", d.ErrorCode, d.Message, tc.wantCode)
			}
		})
	}
}

func TestIfaceUpcastZeroAllocCAndGnoExecution(t *testing.T) {
	src := `package main
type Sized interface { size() i64 }
type Big interface { size() i64; name() str }
type Box struct { n i64; s str }
func (b Box) size() i64 { return b.n }
func (b Box) name() str { return b.s }

func run_upcast(v i64) i64 {
	var b Big = Box{n: v, s: "ok"}
	var s Sized = b
	var nb Big = nil
	var ns Sized = nb
	if ns != nil { return -1 }
	return s.size()
}
func main() i64 { return run_upcast(123) }
`
	dir := t.TempDir()
	p := filepath.Join(dir, "upcast_be.ao")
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
	if _, d := proveFile(u.File); d != nil {
		t.Fatalf("proveFile: %+v", d)
	}

	// Verify Viper handles interface upcast cleanly
	if _, vErr := emitViperWithSourceMap(u.File, ViperEmitOptions{CheckOverflow: true}); vErr != nil {
		t.Fatalf("emitViper failed on interface upcast: %v", vErr)
	}

	// Verify C11 uses zero-allocation static vtable projection (`x.vt->as_Sized`), never heap wrapper alloc
	cCode, cErr := genC(u.File)
	if cErr != nil {
		t.Fatalf("genC: %v", cErr)
	}
	fnIdx := strings.Index(cCode, "aion_iface_Sized_from_iface_Big(")
	if fnIdx < 0 {
		t.Fatalf("missing aion_iface_Sized_from_iface_Big helper in C11 output")
	}
	fnEnd := strings.Index(cCode[fnIdx:], "\n}\n")
	if fnEnd < 0 {
		t.Fatalf("unterminated helper in C11 output")
	}
	fnBody := cCode[fnIdx : fnIdx+fnEnd+3]
	if !strings.Contains(fnBody, "x.vt->as_Sized") || strings.Contains(fnBody, "alloc") {
		t.Fatalf("expected zero-alloc static vtable projection in helper, got:\n%s", fnBody)
	}

	// Verify emitted Gno compiles and runs cleanly via `go run` (without conflicting `func main() int64`)
	gnoSrc := strings.Replace(src, "func main() i64 { return run_upcast(123) }\n", "", 1)
	gp := filepath.Join(dir, "upcast_gno.ao")
	if err := os.WriteFile(gp, []byte(gnoSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	ug, dg, errg := loadUnit(gp, nil)
	if errg != nil || dg != nil {
		t.Fatalf("loadUnit gno: %v %+v", errg, dg)
	}
	if dg := checkAndLower(ug.File); dg != nil {
		t.Fatalf("checkAndLower gno: %+v", dg)
	}
	gnoCode, gErr := emitGnoWithOptions(ug.File, GnoEmitOptions{Complete: true})
	if gErr != nil {
		t.Fatalf("emitGno: %v", gErr)
	}
	gnoDir := t.TempDir()
	harness := "package main\nimport \"fmt\"\nfunc main() { fmt.Println(run_upcast(123)) }\n"
	if err := os.WriteFile(filepath.Join(gnoDir, "u.go"), []byte(gnoCode), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gnoDir, "h.go"), []byte(harness), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "run", "u.go", "h.go")
	cmd.Dir = gnoDir
	out, rErr := cmd.CombinedOutput()
	if rErr != nil || strings.TrimSpace(string(out)) != "123" {
		t.Fatalf("go run emitted Gno failed: err=%v out=%q\n%s", rErr, string(out), gnoCode)
	}
}

func TestIfaceUpcastCrossPkgPrivateMethodRejected(t *testing.T) {
	// Condition 1: A private method `hidden()` on `q.Sub` belongs to package `q` and MUST NOT
	// satisfy a private method `hidden()` on `main.Sup` even inside package `main`.
	dir := t.TempDir()
	qDir := filepath.Join(dir, "q")
	if err := os.MkdirAll(qDir, 0o755); err != nil {
		t.Fatal(err)
	}
	qSrc := `package q
type Sub interface {
	hidden() i64
}
type Impl struct { v i64 }
func (im Impl) hidden() i64 { return im.v }
func Make() Sub { return Impl{v: 1} }
`
	if err := os.WriteFile(filepath.Join(qDir, "q.ao"), []byte(qSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	mainPath := filepath.Join(dir, "main.ao")
	mainSrc := `package main
import "./q"
type Sup interface {
	hidden() i64
}
func main() i64 {
	var b q.Sub = q.Make()
	var a Sup = b
	return a.hidden()
}
`
	if err := os.WriteFile(mainPath, []byte(mainSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	certs, cleanup, cd, cerr := autoProveDeps(mainPath, nil)
	if cerr != nil {
		t.Fatalf("autoProveDeps io err: %v", cerr)
	}
	if cleanup != nil {
		defer cleanup()
	}
	d := cd
	if d == nil {
		u, ld, lerr := loadUnit(mainPath, certs)
		if lerr != nil {
			t.Fatalf("loadUnit io err: %v", lerr)
		}
		d = ld
		if d == nil {
			d = checkAndLower(u.File)
		}
	}
	if d == nil || d.ErrorCode != "E209_MISSING_METHOD" {
		t.Fatalf("expected E209_MISSING_METHOD for cross-pkg private interface method upcast, got %+v", d)
	}
}
