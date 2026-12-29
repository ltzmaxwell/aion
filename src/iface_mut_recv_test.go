package main

import (
	"crypto/ed25519"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestIfaceMutAndRefReceiverCoercionSites(t *testing.T) {
	t.Parallel()
	const header = `package main
type Counter interface { inc() i64 }
type Getter interface { get() i64 }
type Feeder interface { feed(x Counter) i64 }

type C1 struct { n i64 }
func (c mut C1) inc() i64 { c.n = wrap_add(c.n, 1)
	return c.n }

type C2 struct { n i64 }
func (mut c C2) inc() i64 { c.n = wrap_add(c.n, 1)
	return c.n }

type C3 struct { n i64 }
func (c Ref[C3]) get() i64 { return c.n }

type C4 struct { n i64 }
func (c mut Ref[C4]) inc() i64 { c.n = wrap_add(c.n, 1)
	return c.n }

type Box[T any] struct { v T }
func (b mut Box[T]) inc() i64 { return 1 }

type Holder struct { x Counter }
type Pass struct { k i64 }
func (p Pass) feed(x Counter) i64 { return x.inc() }
enum Wrap { One(Counter), Empty }

func take(x Counter) i64 { return x.inc() }
func takeG(x Getter) i64 { return x.get() }
func mkPair() (C1, i64) { return C1{n: 1}, 2 }
func boxI[T any](x T) Counter { return x }
`
	cases := []struct {
		name string
		body string
		want string
	}{
		{"var_mut_after", "func main() i64 {\n\tvar c = C1{n: 1}\n\tvar x Counter = c\n\treturn x.inc()\n}", `has a mut receiver (use Ref[C1])`},
		{"var_mut_before", "func main() i64 {\n\tvar c = C2{n: 1}\n\tvar x Counter = c\n\treturn x.inc()\n}", `has a mut receiver (use Ref[C2])`},
		{"var_ref_recv", "func main() i64 {\n\tvar c = C3{n: 1}\n\tvar x Getter = c\n\treturn x.get()\n}", `has a Ref[C3] receiver (use Ref[C3])`},
		{"var_mut_ref_recv", "func main() i64 {\n\tvar c = C4{n: 1}\n\tvar x Counter = c\n\treturn x.inc()\n}", `has a mut receiver (use Ref[C4])`},
		{"assign", "func main() i64 {\n\tvar x Counter = nil\n\tvar c = C1{n: 1}\n\tx = c\n\treturn x.inc()\n}", `has a mut receiver (use Ref[C1])`},
		{"multi_assign", "func main() i64 {\n\tvar x Counter = nil\n\tvar y i64 = 0\n\tx, y = mkPair()\n\treturn wrap_add(x.inc(), y)\n}", `has a mut receiver (use Ref[C1])`},
		{"field_assign", "func main() i64 {\n\tvar h = Holder{x: nil}\n\th.x = C1{n: 1}\n\treturn h.x.inc()\n}", `has a mut receiver (use Ref[C1])`},
		{"index_assign", "func main() i64 {\n\tvar xs = []Counter{nil}\n\txs[0] = C1{n: 1}\n\treturn xs[0].inc()\n}", `has a mut receiver (use Ref[C1])`},
		{"ctor_return", "func New() Counter { return C1{n: 1} }\nfunc main() i64 { return New().inc() }", `has a mut receiver (use Ref[C1])`},
		{"multi_return", "func mk() (Counter, i64) { return C1{n: 1}, 2 }\nfunc main() i64 {\n\tx, _ := mk()\n\treturn x.inc()\n}", `has a mut receiver (use Ref[C1])`},
		{"forward_return", "func fwd() (Counter, i64) { return mkPair() }\nfunc main() i64 {\n\tx, _ := fwd()\n\treturn x.inc()\n}", `has a mut receiver (use Ref[C1])`},
		{"closure_return", "func main() i64 {\n\tf := func() Counter { return C1{n: 1} }\n\treturn f().inc()\n}", `has a mut receiver (use Ref[C1])`},
		{"coalesce", "func main() i64 {\n\tvar o Option[Counter] = Option[Counter].None\n\tx := o ?? C1{n: 1}\n\treturn x.inc()\n}", `has a mut receiver (use Ref[C1])`},
		{"struct_lit_named", "func main() i64 {\n\th := Holder{x: C1{n: 1}}\n\treturn h.x.inc()\n}", `has a mut receiver (use Ref[C1])`},
		{"struct_lit_pos", "func main() i64 {\n\th := Holder{C1{n: 1}}\n\treturn h.x.inc()\n}", `has a mut receiver (use Ref[C1])`},
		{"call_arg", "func main() i64 { return take(C1{n: 1}) }", `has a mut receiver (use Ref[C1])`},
		{"call_arg_ref_recv", "func main() i64 { return takeG(C3{n: 1}) }", `has a Ref[C3] receiver (use Ref[C3])`},
		{"iface_method_arg", "func main() i64 {\n\tvar f Feeder = Pass{k: 0}\n\treturn f.feed(C1{n: 1})\n}", `has a mut receiver (use Ref[C1])`},
		{"func_value_arg", "func main() i64 {\n\tf := take\n\treturn f(C1{n: 1})\n}", `has a mut receiver (use Ref[C1])`},
		{"enum_payload", "func main() i64 {\n\tw := Wrap.One(C1{n: 1})\n\tmatch w {\n\t\tOne(x) => { return x.inc() }\n\t\tEmpty => { return 0 }\n\t}\n}", `has a mut receiver (use Ref[C1])`},
		{"slice_lit", "func main() i64 {\n\txs := []Counter{C1{n: 1}}\n\treturn xs[0].inc()\n}", `has a mut receiver (use Ref[C1])`},
		{"push", "func main() i64 {\n\tvar xs = []Counter{}\n\tpush(mut xs, C1{n: 1})\n\treturn xs[0].inc()\n}", `has a mut receiver (use Ref[C1])`},
		{"append", "func main() i64 {\n\tvar xs = []Counter{}\n\txs = append(xs, C1{n: 1})\n\treturn xs[0].inc()\n}", `has a mut receiver (use Ref[C1])`},
		{"map_set", "func main() i64 {\n\tvar m = make(Map[str, Counter])\n\tmap_set(mut m, \"a\", C1{n: 1})\n\treturn map_get(m, \"a\").inc()\n}", `has a mut receiver (use Ref[C1])`},
		{"generic_struct", "func main() i64 {\n\tvar b = Box[i64]{v: 1}\n\tvar x Counter = b\n\treturn x.inc()\n}", `type "Box[i64]" does not implement interface "Counter": method "inc" has a mut receiver (use Ref[Box[i64]])`},
		{"generic_func", "func main() i64 {\n\tx := boxI(C1{n: 1})\n\treturn x.inc()\n}", `has a mut receiver (use Ref[C1])`},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			out, code := checkText(t, header+tc.body+"\n")
			if code == 0 {
				t.Fatalf("expected refusal, but check passed")
			}
			if !strings.Contains(out, "E209_MISSING_METHOD") || !strings.Contains(out, tc.want) {
				t.Fatalf("got:\n%s\nwant E209_MISSING_METHOD and %q", out, tc.want)
			}
		})
	}
}

func TestIfaceMutAndRefReceiverPositiveCases(t *testing.T) {
	runsWith(t, `package main
type Counter interface { inc() i64 }
type Getter interface { get() i64 }
type Shape interface { area() i64 }
type Any interface {}
type WeakIface interface { Value() Ref[C1] }

type C1 struct { n i64 }
func (c mut C1) inc() i64 { c.n = wrap_add(c.n, 1)
	return c.n }

type C3 struct { n i64 }
func (c Ref[C3]) get() i64 { return c.n }

type Sq struct { w i64 }
func (s Sq) area() i64 { return wrap_mul(s.w, s.w) }
func (s mut Sq) grow() { s.w = wrap_add(s.w, 1) }

func NewCounter(n i64) Counter { return new(C1{n: n}) }

func main() i64 {
	var r1 = new(C1{n: 10})
	var c Counter = r1
	_ = c.inc()
	print_i64(r1.n)

	var c2 = NewCounter(20)
	print_i64(c2.inc())

	var r3 = new(C3{n: 7})
	var g Getter = r3
	print_i64(g.get())

	var sq = Sq{w: 3}
	var sh Shape = sq
	print_i64(sh.area())

	w := Weak(r1)
	var a Any = w
	_ = a
	var wi WeakIface = w
	if wi.Value() != nil { print_i64(1) }
	return 0
}
`, "1121791")
}

func TestIfaceNonStructsEmptyAndRefPrefixAndDupMethods(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		src      string
		wantCode string
		wantMsg  string
		wantLine int
	}{
		{
			name: "scalar_into_empty_iface",
			src: `package main
type Any interface {}
func main() i64 {
	var a Any = 5
	_ = a
	return 0
}
`,
			wantCode: "E209_MISSING_METHOD",
			wantMsg:  `only structs and Ref[Struct] satisfy interfaces`,
		},
		{
			name: "enum_missing_method_reports_missing_first",
			src: `package main
type I interface { M() i64 }
enum E { A, B }
func main() i64 {
	var i I = E.A
	return i.M()
}
`,
			wantCode: "E209_MISSING_METHOD",
			wantMsg:  `missing method "M"`,
		},
		{
			name: "enum_plain_method_refused_as_non_struct",
			src: `package main
type I interface { M() i64 }
enum E { A(i64), B }
func (e E) M() i64 {
	match e {
		A(x) => { return x }
		B => { return 0 }
	}
}
func main() i64 {
	var i I = E.A(7)
	return i.M()
}
`,
			wantCode: "E209_MISSING_METHOD",
			wantMsg:  `only structs and Ref[Struct] satisfy interfaces`,
		},
		{
			name: "enum_mut_method_refused_as_non_struct_not_ref",
			src: `package main
type I interface { M() i64 }
enum E { A(i64), B }
func (e mut E) M() i64 {
	e = E.B
	return 1
}
func main() i64 {
	var i I = E.A(7)
	return i.M()
}
`,
			wantCode: "E209_MISSING_METHOD",
			wantMsg:  `only structs and Ref[Struct] satisfy interfaces`,
		},
		{
			name: "incompatible_iface_upcast_uses_iface_msg",
			src: `package main
type Small interface { get() i64 }
type Big interface { get() i64; extra() i64 }
func f(s Small) {
	var b Big = s
	_ = b
}
func main() i64 { return 0 }
`,
			wantCode: "E209_MISSING_METHOD",
			wantMsg:  `interface "Small" cannot upcast to interface "Big": missing method "extra"`,
		},
		{
			name: "unresolved_call_into_empty_iface_not_empty_type",
			src: `package main
type Any interface {}
func main() i64 {
	var a Any = missing_fn()
	_ = a
	return 0
}
`,
			wantCode: "E100_UNBOUND_VAR",
			wantMsg:  `undefined function "missing_fn"`,
		},
		{
			name: "ref_prefix_struct_refused",
			src: `package main
type Ref_H struct { a i64 }
func main() i64 { return 0 }
`,
			wantCode: "E200_TYPE_ERROR",
			wantMsg:  `cannot start with "Ref_"`,
		},
		{
			name: "ref_prefix_enum_refused",
			src: `package main
enum Ref_E { A, B }
func main() i64 { return 0 }
`,
			wantCode: "E200_TYPE_ERROR",
			wantMsg:  `cannot start with "Ref_"`,
		},
		{
			name: "ref_prefix_iface_refused",
			src: `package main
type Ref_I interface { m() i64 }
func main() i64 { return 0 }
`,
			wantCode: "E200_TYPE_ERROR",
			wantMsg:  `cannot start with "Ref_"`,
		},
		{
			name: "dup_method_t_and_ref_t",
			src: `package main
type C struct { n i64 }
func (c C) bump() i64 { return c.n }
func (c mut Ref[C]) bump() i64 {
	c.n = wrap_add(c.n, 1)
	return c.n
}
func main() i64 { return 0 }
`,
			wantCode: "E200_TYPE_ERROR",
			wantMsg:  `duplicate method "C.bump"`,
		},
		{
			name: "dup_method_generic_t_and_ref_t",
			src: `package main
type Pair[A any, B any] struct { a A
	b B }
func (p Pair[A, B]) first() A { return p.a }
func (p Ref[Pair[X, Y]]) first() X { return p.a }
func main() i64 { return 0 }
`,
			wantCode: "E200_TYPE_ERROR",
			wantMsg:  `duplicate method "Pair.first"`,
		},
		{
			name: "derive_debug_conflict_with_ref_method_line",
			src: `package main
@derive(Debug)
type S struct { v i64 }
func (r Ref[S]) debug() str { return "mine" }
func main() i64 { return 0 }
`,
			wantCode: "E200_TYPE_ERROR",
			wantMsg:  `@derive(Debug) conflicts with existing method "Ref[S].debug"`,
			wantLine: 2,
		},
		{
			name: "derive_json_conflict_with_ref_method_line",
			src: `package main
@derive(Json)
type S struct { v i64 }
func (r Ref[S]) to_json() str { return "{}" }
func main() i64 { return 0 }
`,
			wantCode: "E200_TYPE_ERROR",
			wantMsg:  `@derive(Json) conflicts with existing method "Ref[S].to_json"`,
			wantLine: 2,
		},
		{
			name: "derive_debug_generic_unused_conflict_with_ref_method_line",
			src: `package main
@derive(Debug)
type G[T any] struct { v T }
func (g Ref[G[T]]) debug() str { return "mine" }
func main() i64 { return 0 }
`,
			wantCode: "E200_TYPE_ERROR",
			wantMsg:  `@derive(Debug) conflicts with existing method "Ref[G].debug"`,
			wantLine: 2,
		},
		{
			name: "derive_debug_generic_used_conflict_with_ref_method_line",
			src: `package main
@derive(Debug)
type G[T any] struct { v T }
func (g Ref[G[T]]) debug() str { return "mine" }
func main() i64 {
	var g = G[i64]{v: 1}
	_ = g
	return 0
}
`,
			wantCode: "E200_TYPE_ERROR",
			wantMsg:  `@derive(Debug) conflicts with existing method "Ref[G].debug"`,
			wantLine: 2,
		},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			out, code := checkText(t, tc.src)
			if code == 0 {
				t.Fatalf("expected failure, got exit 0")
			}
			if !strings.Contains(out, tc.wantCode) || !strings.Contains(out, tc.wantMsg) {
				t.Fatalf("got:\n%s\nwant %s and %q", out, tc.wantCode, tc.wantMsg)
			}
			if tc.name == "enum_mut_method_refused_as_non_struct_not_ref" && strings.Contains(out, "use Ref[E]") {
				t.Fatalf("enum refusal must not suggest Ref[E]:\n%s", out)
			}
			if tc.wantLine > 0 {
				wantPos := ":" + string(rune('0'+tc.wantLine)) + ":"
				if !strings.Contains(out, wantPos) {
					t.Fatalf("expected error at line %d, got:\n%s", tc.wantLine, out)
				}
			}
		})
	}
}

func TestIfaceMutRootContextAwareHints(t *testing.T) {
	t.Parallel()
	const base = `package main
type Swapper interface { swap() }
type H struct { n i64 }
func (h mut H) swap() { h.n = wrap_add(h.n, 1) }
type Outer struct { inner H
	items []H }
func run(s Swapper) { s.swap() }
`
	cases := []struct {
		name     string
		body     string
		wantHint string
	}{
		{"mut_receiver", "func (h mut H) sort() { run(h) }\nfunc main() i64 { return 0 }", "take `Swapper` directly or hold `Ref[H]` at the owner"},
		{"mut_param_field", "func (o mut Outer) sort() { run(o.inner) }\nfunc main() i64 { return 0 }", "take `Swapper` directly or hold `Ref[H]` at the owner"},
		{"mut_param_elem", "func (o mut Outer) sort() { run(o.items[0]) }\nfunc main() i64 { return 0 }", "take `Swapper` directly or hold `Ref[H]` at the owner"},
		{"with_mut_proj", "func (o mut Outer) sort() { with mut p := o.inner { run(p) } }\nfunc main() i64 { return 0 }", "take `Swapper` directly or hold `Ref[H]` at the owner"},
		{"plain_local", "func main() i64 {\n\tvar h = H{n: 0}\n\trun(h)\n\treturn h.n\n}", "declare the value as a Ref"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			p := filepath.Join(dir, "m.ao")
			src := base + tc.body + "\n"
			if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
				t.Fatal(err)
			}
			f, d := parseFile(p, src)
			if d != nil {
				t.Fatalf("parseFile: %+v", d)
			}
			if d := lowerUnit(f); d != nil {
				t.Fatalf("lowerUnit: %+v", d)
			}
			d = checkFile(f)
			if d == nil {
				t.Fatalf("expected diagnostic")
			}
			if !strings.Contains(d.SuggestedEdit, tc.wantHint) {
				t.Fatalf("SuggestedEdit = %q, want %q", d.SuggestedEdit, tc.wantHint)
			}
		})
	}
}

func TestGnoNewCopiesMatchingC(t *testing.T) {
	const src = `package main
type I interface { up() }
type H struct { n i64 }
func (h mut H) up() { h.n = wrap_add(h.n, 1) }
type W struct { h H }
type S struct { xs []i64 }
type SI interface { swap() }
func (s mut S) swap() {
	var xs = s.xs
	t := xs[0]
	xs[0] = xs[1]
	xs[1] = t
	s.xs = xs
}
func run(x I) { x.up() }
func runS(x SI) { x.swap() }

func testLocal() i64 {
	var h = H{n: 1}
	r := new(h)
	run(r)
	return wrap_add(wrap_mul(h.n, 10), r.n)
}
func testMutParam(mut h H) i64 {
	r := new(h)
	run(r)
	return wrap_add(wrap_mul(h.n, 10), r.n)
}
func testReadParam(h H) i64 {
	r := new(h)
	run(r)
	return wrap_add(wrap_mul(h.n, 10), r.n)
}
func testField() i64 {
	var w = W{h: H{n: 1}}
	r := new(w.h)
	run(r)
	return wrap_add(wrap_mul(w.h.n, 10), r.n)
}
func testElem() i64 {
	var xs = []H{H{n: 1}}
	r := new(xs[0])
	run(r)
	return wrap_add(wrap_mul(xs[0].n, 10), r.n)
}
func testSliceStruct() i64 {
	var s = S{xs: []i64{3, 1}}
	r := new(s)
	runS(r)
	return wrap_add(wrap_mul(s.xs[0], 10), r.xs[0])
}
func all() i64 {
	var h = H{n: 1}
	a := testLocal()
	b := testMutParam(mut h)
	c := testReadParam(h)
	d := testField()
	e := testElem()
	f := testSliceStruct()
	return wrap_add(wrap_add(wrap_add(a, b), wrap_add(c, d)), wrap_add(wrap_add(e, f), h.n))
}
func main() i64 {
	print_i64(all())
	return 0
}
`
	// Each of a..e is 12 (5*12=60), f is 31, h.n is 1 => 92 in both C and Gno.
	runsWith(t, src, "92")

	dir := t.TempDir()
	gnoSrc := strings.Replace(src, "\tprint_i64(all())\n\treturn 0", "\treturn all()", 1)
	aoPath := filepath.Join(dir, "main.ao")
	if err := os.WriteFile(aoPath, []byte(gnoSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	u, diag, err := loadUnit(aoPath, nil)
	if err != nil || diag != nil {
		t.Fatalf("loadUnit: err=%v diag=%+v", err, diag)
	}
	if d := checkAndLower(u.File); d != nil {
		t.Fatalf("checkAndLower: %+v", d)
	}
	gnoCode, err := emitGno(u.File)
	if err != nil {
		t.Fatalf("emitGno: %v", err)
	}
	gnoCode = strings.Replace(gnoCode, "func main() int64 {", "func _aion_main() int64 {", 1)
	goPath := filepath.Join(dir, "main.go")
	if err := os.WriteFile(goPath, []byte(gnoCode+"\nfunc main() { println(all()) }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("go", "run", goPath).CombinedOutput()
	if err != nil {
		t.Fatalf("go run emitted gno failed: %v\n%s\n%s", err, out, gnoCode)
	}
	if got := strings.TrimSpace(string(out)); got != "92" {
		t.Fatalf("emitted gno printed %q, want 92", got)
	}
}

func TestGnoForVerifyNewStructRules(t *testing.T) {
	t.Parallel()
	// Number-only struct: ForVerify emits _aion_new_H with ensures res != nil && *res == v.
	numSrc := `package main
type H struct { n i64 }
func f(h H) i64 {
	r := new(h)
	return r.n
}
func main() i64 { return f(H{n: 1}) }
`
	dir := t.TempDir()
	p1 := filepath.Join(dir, "num.ao")
	if err := os.WriteFile(p1, []byte(numSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	u1, d1, err := loadUnit(p1, nil)
	if err != nil || d1 != nil {
		t.Fatalf("loadUnit: err=%v diag=%+v", err, d1)
	}
	if d := checkAndLower(u1.File); d != nil {
		t.Fatalf("checkAndLower: %+v", d)
	}
	gno1, err := emitGnoWithOptions(u1.File, GnoEmitOptions{ForVerify: true})
	if err != nil {
		t.Fatalf("emitGno ForVerify num struct failed: %v", err)
	}
	if !strings.Contains(gno1, "// @ nopanic") || !strings.Contains(gno1, "// @ ensures res != nil && owns(res.n) && *res == v") || !strings.Contains(gno1, "func _aion_new_H(v H) (res *H)") {
		t.Fatalf("expected _aion_new_H with Gobra nopanic + owns + ensures, got:\n%s", gno1)
	}

	// Struct holding a slice: ForVerify refuses new(h) to prevent false proofs on shallow copy.
	sliceSrc := `package main
type H struct { xs []i64 }
func f(h H) i64 {
	r := new(h)
	return len(r.xs)
}
func main() i64 { return f(H{xs: []i64{1}}) }
`
	p2 := filepath.Join(dir, "slice.ao")
	if err := os.WriteFile(p2, []byte(sliceSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	u2, d2, err := loadUnit(p2, nil)
	if err != nil || d2 != nil {
		t.Fatalf("loadUnit: err=%v diag=%+v", err, d2)
	}
	if d := checkAndLower(u2.File); d != nil {
		t.Fatalf("checkAndLower: %+v", d)
	}
	if _, err := emitGnoWithOptions(u2.File, GnoEmitOptions{ForVerify: true}); err == nil || !strings.Contains(err.Error(), "unsupported in --gnoprove mode") {
		t.Fatalf("expected ForVerify refusal on new(h) with slice field, got: %v", err)
	}
}

func TestSignedDepIfaceMutBackendGuards(t *testing.T) {
	t.Parallel()
	dir := writeTree(t, map[string]string{
		"aion.mod": "module demo\n",
		"dep/dep.ao": `package dep
type Counter interface { Inc() i64 }
type C struct { N i64 }
func (c mut C) Inc() i64 {
	c.N = wrap_add(c.N, 1)
	return c.N
}
func Bad() i64 {
	var x Counter = C{N: 1}
	return x.Inc()
}
`,
		"main.ao": `package main
import "demo/dep"
func Run() i64 { return dep.Bad() }
func main() i64 {
	print_i64(Run())
	return 0
}
`,
	})
	depDir := filepath.Join(dir, "dep")
	mainPath := filepath.Join(dir, "main.ao")

	// Forge a trusted signed cert for dep (simulating a package signed before ADR 0004).
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	_, fhash, pd := loadPackage(depDir)
	if pd != nil {
		t.Fatalf("loadPackage: %+v", pd)
	}
	c := buildCertFull(fhash, "dep", nil, nil, &TrustSummary{}, nil)
	if err := signCert(&c, priv); err != nil {
		t.Fatal(err)
	}
	certBytes, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	certPath := filepath.Join(dir, "dep.cert.json")
	if err := os.WriteFile(certPath, certBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	u, diag, err := loadUnitTrusted(mainPath, []string{certPath}, nil, DepTrust{PubKey: pub})
	if err != nil || diag != nil {
		t.Fatalf("expected signed dep to load past ensureDep, got err=%v diag=%+v", err, diag)
	}
	if d := checkAndLower(u.File); d != nil {
		t.Fatalf("expected lenient check of signed dep body to pass checker, got: %+v", d)
	}

	// C backend guard must refuse with dep file and line 9.
	if _, err := genC(u.File); err == nil {
		t.Fatalf("expected C backend guard to refuse signed dep plain-struct coercion")
	} else if !strings.Contains(err.Error(), "dep.ao") || !strings.Contains(err.Error(), "9:") || !strings.Contains(err.Error(), "requires Ref[") {
		t.Fatalf("C backend guard error missing file/line/reason: %v", err)
	}

	// Gno backend guard must refuse too.
	if _, err := emitGnoWithOptions(u.File, GnoEmitOptions{Complete: true}); err == nil {
		t.Fatalf("expected Gno backend guard to refuse signed dep plain-struct coercion")
	} else if !strings.Contains(err.Error(), "requires Ref[") {
		t.Fatalf("Gno backend guard error missing reason: %v", err)
	}
}

func TestRefParamToMutIfaceStopSplitAndViper(t *testing.T) {
	// Split-at-owner workaround works cleanly in C.
	runsWith(t, `package main
type Swapper interface { swap() }
type H struct { n i64 }
func (h mut H) swap() { h.n = wrap_add(h.n, 1) }
func run(s Swapper) { s.swap() }
func prep(mut h Ref[H]) { h.n = wrap_add(h.n, 10) }
func main() i64 {
	var r = new(H{n: 0})
	prep(mut r)
	run(r)
	print_i64(r.n)
	return 0
}
`, "11")

	// Ref[H] param forwarded to mut-method interface passes Viper (SPEC §7.2 leaves Ref call locks out)
	// and stops at runtime in C with exclusivity violation.
	const src = `package main
type Swapper interface { swap() }
type H struct { n i64 }
func (h mut H) swap() { h.n = 1 }
func run(s Swapper) { s.swap() }
func process(h Ref[H]) requires h != nil { run(h) }
func main() i64 {
	var r = new(H{n: 0})
	process(r)
	print_i64(r.n)
	return 0
}
`
	dir := t.TempDir()
	p := filepath.Join(dir, "lock.ao")
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	u, d, err := loadUnit(p, nil)
	if err != nil || d != nil {
		t.Fatalf("loadUnit: err=%v diag=%+v", err, d)
	}
	if d := checkAndLower(u.File); d != nil {
		t.Fatalf("checkAndLower: %+v", d)
	}
	bin := filepath.Join(dir, "lock")
	if err := buildNative(u.File, bin, nil); err != nil {
		t.Fatalf("buildNative: %v", err)
	}
	out, err := exec.Command(bin).CombinedOutput()
	if err == nil || !strings.Contains(string(out), "exclusivity violation: Ref[T] is already borrowed") {
		t.Fatalf("expected runtime exclusivity violation, err=%v out=%s", err, out)
	}

	if findExecOnCommonPath("java") != "" && findViperLocalJar("") != "" {
		cfg := defaultViperConfig()
		cfg.Enabled = true
		cfg.Backend = "silicon"
		cfg.CheckOverflow = true
		cfg.StrictAI = true
		_, vinfo, _, vdiag := runViperVerify(u.File, cfg)
		if vdiag != nil || vinfo == nil || vinfo.Verdict != "verified" {
			t.Fatalf("expected Viper to verify process(h Ref[H]) per SPEC §7.2, got diag=%+v info=%+v", vdiag, vinfo)
		}
	}
}

func TestIfaceMutRefUpcastPreservesMutationInCAndGno(t *testing.T) {
	const src = `package main
type Small interface { inc() i64 }
type Big interface {
	inc() i64
	get() i64
}
type C struct { n i64 }
func (c mut C) inc() i64 {
	c.n = wrap_add(c.n, 1)
	return c.n
}
func (c C) get() i64 { return c.n }
func bump_small(s Small) i64 { return s.inc() }
func run_mut_upcast() i64 {
	var r = new(C{n: 10})
	var b Big = r
	var s Small = b
	_ = bump_small(s)
	return r.n
}
func main() i64 {
	print_i64(run_mut_upcast())
	return 0
}
`
	// Verify native C execution mutates original Ref[C] through Big -> Small upcast.
	runsWith(t, src, "11")

	// Verify emit-gno compiles and runs with identical mutation semantics.
	const gnoSrc = `package main
type Small interface { inc() i64 }
type Big interface {
	inc() i64
	get() i64
}
type C struct { n i64 }
func (c mut C) inc() i64 {
	c.n = wrap_add(c.n, 1)
	return c.n
}
func (c C) get() i64 { return c.n }
func bump_small(s Small) i64 { return s.inc() }
func run_mut_upcast() i64 {
	var r = new(C{n: 10})
	var b Big = r
	var s Small = b
	_ = bump_small(s)
	return r.n
}
`
	dir := t.TempDir()
	p := filepath.Join(dir, "upcast_mut.ao")
	if err := os.WriteFile(p, []byte(gnoSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	u, d, err := loadUnit(p, nil)
	if err != nil || d != nil {
		t.Fatalf("loadUnit: err=%v diag=%+v", err, d)
	}
	if d := checkAndLower(u.File); d != nil {
		t.Fatalf("checkAndLower: %+v", d)
	}
	gnoCode, err := emitGnoWithOptions(u.File, GnoEmitOptions{Complete: true})
	if err != nil {
		t.Fatalf("emitGnoWithOptions: %v", err)
	}
	gnoDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(gnoDir, "upcast.go"), []byte(gnoCode), 0o644); err != nil {
		t.Fatal(err)
	}
	harness := "package main\nimport \"fmt\"\nfunc main() { fmt.Println(run_mut_upcast()) }\n"
	if err := os.WriteFile(filepath.Join(gnoDir, "main.go"), []byte(harness), 0o644); err != nil {
		t.Fatal(err)
	}
	goBin := findExecOnCommonPath("go")
	if goBin == "" {
		goBin = "go"
	}
	cmd := exec.Command(goBin, "run", "upcast.go", "main.go")
	cmd.Dir = gnoDir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go run emitted Gno failed: %v\n%s\n--- source ---\n%s", err, string(out), gnoCode)
	}
	if strings.TrimSpace(string(out)) != "11" {
		t.Fatalf("expected Gno output 11, got %q", strings.TrimSpace(string(out)))
	}
}
