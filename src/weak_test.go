package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const weakTypes = "package main\n\ntype N struct { V i64  Next Ref[N]  Up Weak[N] }\n\ntype M struct { V i64 }\n\n" +
	"func live(w Weak[N]) {\n    if w.Value() == nil {\n        print_str(\"0\")\n    } else {\n        print_str(\"1\")\n    }\n}\n\n" +
	"func mk(v i64) Ref[N] { return new(N{V: v}) }\n\n"

// Each program prints 1 for an object that is still there and 0 for one that is gone.
var weakRuns = []struct{ name, src, want string }{
	{"parent links", `type Node struct { Val i64  Kids []Ref[Node]  Parent Weak[Node] }

func main() i64 {
    var root Ref[Node] = new(Node{Val: 1})
    kid := new(Node{Val: 2, Parent: Weak(root)})
    push(mut root.Kids, kid)
    print_i64(kid.Parent.Value().Val)
    root = nil
    if kid.Parent.Value() == nil { print_str(" gone") }
    return 0
}`, "1 gone"},
	{"variables and blocks", `func main() i64 {
    var r Ref[N] = mk(1)
    var w Weak[N] = Weak(r)
    live(w)
    s := r
    r = nil
    live(w)
    if s.V == 1 {
        t := mk(2)
        w = Weak(t)
        live(w)
    }
    live(w)
    return 0
}`, "1110"},
	{"temporaries", `func one(v i64) i64 { return v + 1 }

func both(w Weak[N], x i64) i64 {
    live(w)
    return x
}

func main() i64 {
    a := Weak(new(N{V: 1}))
    live(a)
    b := Weak(mk(one(2)))
    live(b)
    live(Weak(mk(one(2))))
    c := both(Weak(new(N{V: one(1)})), one(2))
    print_i64(c)
    return 0
}`, "00113"},
	{"return, defer and loops", `func early(k i64) Weak[N] {
    r := mk(k)
    defer live(Weak(r))
    if k > 2 { return Weak(r) }
    return Weak(r)
}

func main() i64 {
    live(early(1))
    live(early(3))
    var w Weak[N] = Weak[N]{}
    var i i64 = 0
    for i < 3 {
        q := mk(i)
        live(w)
        w = Weak(q)
        i++
        if i == 1 { continue }
    }
    live(w)
    return 0
}`, "10100000"},
	{"containers", `enum E { No, Yes(Weak[N]) }

type T struct { W Weak[N] }

func set(mut t T, r Ref[N]) { t.W = Weak(r) }

func main() i64 {
    r := mk(4)
    var xs []Weak[N] = make([]Weak[N], 2)
    xs[1] = Weak(r)
    live(xs[0])
    live(xs[1])
    var m Map[str, Weak[N]] = make(Map[str, Weak[N]])
    map_set(mut m, "x", Weak(r))
    live(map_get(m, "x"))
    live(map_get(m, "y"))
    e := E.Yes(Weak(r))
    match e {
        Yes(w) => { live(w) }
        No => { print_str("?") }
    }
    f := func() i64 { return xs[1].Value().V }
    print_i64(f())
    var t T = T{}
    live(t.W)
    set(mut t, r)
    live(t.W)
    set(mut t, nil)
    live(t.W)
    return 0
}`, "011014010"},
	{"regions, rings and self links", `func main() i64 {
    var out Weak[N] = Weak[N](nil)
    region scratch {
        var a Ref[N] = mk(1)
        var b Ref[N] = new(N{V: 2, Next: a})
        a.Up = Weak(b)
        b.Up = Weak(b)
        out = Weak(a)
        print_i64(a.Up.Value().V + b.Up.Value().V)
        live(out)
    }
    live(out)
    k := mk(3)
    ww := new(Weak(k))
    print_i64(Weak(ww).Value().Value().V)
    return 0
}`, "4103"},
	{"long chain", `func main() i64 {
    var head Ref[N] = mk(0)
    first := Weak(head)
    var i i64 = 1
    for i < 200000 {
        var n Ref[N] = new(N{V: i, Next: head})
        head.Up = Weak(n)
        head = n
        i++
    }
    live(first)
    head = nil
    live(first)
    return 0
}`, "10"},
	{"locals of that name", `func each(Weak func(Ref[N]), n Ref[N]) { Weak(n) }

func main() i64 {
    each(func(r Ref[N]) { print_i64(r.V) }, mk(7))
    Weak := func(r Ref[N]) i64 { return 9 }
    print_i64(Weak(mk(1)))
    return 0
}`, "79"},
	{"left to right", `func set(w Weak[N], v i64) i64 {
    var p Ref[N] = w.Value()
    p.V = v
    return v
}

func get(w Weak[N]) i64 { return w.Value().V }

func add(a i64, b i64, c i64) i64 { return a * 100 + b * 10 + c }

func main() i64 {
    r := mk(1)
    w := Weak(r)
    print_i64(add(get(w), set(w, 5), get(w)))
    print_i64(get(w) * 100 + set(w, 2) * 10 + get(w))
    return 0
}`, "155522"},
	{"interface", `type Holder interface { Value() Ref[N] }

func get(h Holder) i64 { return h.Value().V }

func main() i64 {
    r := mk(6)
    print_i64(get(Weak(r)))
    return 0
}`, "6"},
}

// The answers are the same in every build mode, with no leak and no bad memory access.
func TestWeakRuns(t *testing.T) {
	for _, c := range weakRuns {
		c := c
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			dir := writeTree(t, map[string]string{"main.ao": weakTypes + c.src + "\n"})
			for _, mode := range []string{"", "--dev", "--no-proof-opt", "--atomic-rc"} {
				args := []string{"run", "main.ao"}
				if mode != "" {
					args = []string{"run", mode, "main.ao"}
				}
				if out, errs, code := runAionc(t, dir, args...); code != 0 || out != c.want {
					t.Errorf("%s: exit %d, got %q, want %q\n%s", mode, code, out, c.want, errs)
				}
			}
		})
	}
}

func TestWeakRunsUnderSanitizer(t *testing.T) {
	useSanitizerCC(t)
	for _, c := range weakRuns {
		c := c
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			p := filepath.Join(writeTree(t, map[string]string{"main.ao": weakTypes + c.src + "\n"}), "main.ao")
			if out, err := runSanitizedHere(t, p); err != nil || out != c.want {
				t.Errorf("%v, got %q, want %q", err, out, c.want)
			}
		})
	}
}

func TestWeakRefused(t *testing.T) {
	const w = "    w := Weak(mk(1))\n"
	for _, c := range []struct{ name, src, want string }{
		{"wrong type", "func main() i64 {\n    var w Weak[M] = Weak(mk(1))\n    return 0\n}", "E200_TYPE_ERROR"},
		{"a number", "func main() i64 {\n    w := Weak(3)\n    return 0\n}", "E200_TYPE_ERROR"},
		{"field through it", "func main() i64 {\n" + w + "    return w.V\n}", "E200_TYPE_ERROR"},
		{"equality", "func main() i64 {\n" + w + "    if w == w { return 1 }\n    return 0\n}", "E200_TYPE_ERROR"},
		{"inside", "func main() i64 {\n" + w + "    c := w.cell\n    return 0\n}", "E316_PRIVATE_NAME"},
		{"forged", "func main() i64 {\n" + w + "    x := Weak[M]{cell: w.cell}\n    return 0\n}", "E316_PRIVATE_NAME"},
		{"hidden name", "func main() i64 {\n    w := #weak_new(mk(1))\n    return 0\n}", "E001_PARSE_ERROR"},
		{"own method", "func (w Weak[N]) Foo() i64 { return 1 }\n\nfunc main() i64 { return 0 }", "E317_FOREIGN_METHOD"},
		{"channel", "func main() i64 {\n    c := make(Chan[Weak[N]], 1)\n    return 0\n}", "E112_THREAD_UNSAFE_CAPTURE"},
		{"ticket behind it", "type H struct { D Net }\n\ntype P struct { W Weak[H] }\n\nfunc main() i64 {\n    c := make(Chan[P], 1)\n    return 0\n}", "E107_CAPABILITY_FORGE"},
		{"contract", "func f(w Weak[N]) i64\n    requires w.Value() != nil\n{ return 1 }\n\nfunc main() i64 { return 0 }", "E106_IMPURE_EFFECT"},
		{"pure", "@pure\nfunc f(w Weak[N]) bool { return w.Value() == nil }\n\nfunc main() i64 { return 0 }", `"Weak.Value"`},
		{"kernel", "@kernel\nfunc k(w Weak[N], mut x []f32) { x[0] = 1.0 }\n\nfunc main() i64 { return 0 }", "E108_KERNEL_UNSUPPORTED"},
		{"secret behind it", "type K struct { @secret S i64 }\n\nfunc f(w Weak[K]) { print_i64(w.Value().S) }\n\nfunc main() i64 { return 0 }", "E109_SECRET_FLOW_LEAK"},
		{"secret written through it", "func f(@secret s i64) {\n    r := mk(0)\n" + "    w := Weak(r)\n    @secret var p Ref[N] = w.Value()\n    p.V = s\n    print_i64(r.V)\n}\n\nfunc main() i64 { return 0 }", "E109_SECRET_FLOW_LEAK"},
		{"secret for C", "type K struct { @secret S i64 }\n\nextern \"C\" func peek(w Weak[K]) i64\n\nfunc main() i64 { return peek(Weak(new(K{S: 1}))) }", "E109_SECRET_FLOW_LEAK"},
		{"unknown type in a field", "type Q struct { Up Weak[Nope] }\n\nfunc main() i64 { return 0 }", `unknown type "Nope"`},
		{"unknown type in a call", "func main() i64 {\n    w := Weak[Nope]{}\n    return 0\n}", `main.ao:18:10: [E200_TYPE_ERROR] unknown type "Nope"`},
		{"unknown type in a conversion", "func main() i64 {\n    w := Weak[Nope](nil)\n    return 0\n}", `main.ao:18:10: [E200_TYPE_ERROR] unknown type "Nope"`},
		{"no type", "func f(w Weak) {}\n\nfunc main() i64 { return 0 }", "e.g. `Weak[Node]`"},
		{"two answers", "func f(w Weak[N]) i64 {\n    a := w.Value() == nil\n    b := w.Value() == nil\n    proof_assert(a == b)\n    return 0\n}\n\nfunc main() i64 { return 0 }", "E301_CONTRACT_VIOLATION"},
		{"write through it", "func main() i64 {\n    var r Ref[N] = mk(1)\n    var p Ref[N] = Weak(r).Value()\n    r.V = 1\n    p.V = 2\n    proof_assert(r.V == 1)\n    return 0\n}", "E301_CONTRACT_VIOLATION"},
		{"nopanic use", "func f(w Weak[N]) i64 nopanic { return w.Value().V }\n\nfunc main() i64 { return 0 }", "E314_NOPANIC_UNPROVEN"},
	} {
		c := c
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			_, errs, code := runAionc(t, writeTree(t, map[string]string{"main.ao": weakTypes + c.src + "\n"}), "check", "main.ao")
			if code == 0 || !strings.Contains(errs, c.want) {
				t.Errorf("exit %d, want %s\n%s", code, c.want, errs)
			}
		})
	}
}

// A package called `prelude` is a user's package: its generic code is judged, the hidden cell stays hidden.
func TestPackageNamedPrelude(t *testing.T) {
	for _, c := range []struct{ name, lib, want string }{
		{"cell", "type A struct { V i64 }\n\ntype B struct { S str }\n\nfunc F(a Ref[A]) str { return Weak[B]{cell: Weak(a).cell}.Value().S }", "E316_PRIVATE_NAME"},
		{"secret", "func F[T any](x T, @secret s i64) { print_i64(s) }\n\nfunc G(n i64) { F(n, n) }", "E109_SECRET_FLOW_LEAK"},
		{"nopanic", "func F[T any](x T, xs []i64, n i64) i64 nopanic { return xs[n] }\n\nfunc G(xs []i64) i64 { return F(1, xs, 9) }", "E314_NOPANIC_UNPROVEN"},
	} {
		c := c
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			dir := writeTree(t, map[string]string{"aion.mod": "module demo\n", "prelude/p.ao": "package prelude\n\n" + c.lib + "\n", "main.ao": "package main\n\nimport \"prelude\"\n\nfunc main() i64 { return 0 }\n"})
			for _, args := range [][]string{{"check", "prelude"}, {"run", "main.ao"}} {
				if _, errs, code := runAionc(t, dir, args...); code == 0 || !strings.Contains(errs, c.want) {
					t.Errorf("%v: exit %d, want %s\n%s", args, code, c.want, errs)
				}
			}
		})
	}
}

func TestWeakGoneStops(t *testing.T) {
	src := weakTypes + "func main() i64 {\n    w := Weak(mk(1))\n    return w.Value().V\n}\n"
	_, errs, code := runAionc(t, writeTree(t, map[string]string{"main.ao": src}), "run", "main.ao")
	if code == 0 || !strings.Contains(errs, "nil Ref[T] dereference") {
		t.Errorf("exit %d\n%s", code, errs)
	}
}

// The built-in's own code is not the user's: no report counts it, and `nopanic` code may use it.
func TestWeakInCertificate(t *testing.T) {
	src := weakTypes + "func gone(w Weak[N]) bool nopanic { return w.Value() == nil }\n\nfunc calm(r Ref[N]) Weak[N] nopanic { return Weak(r) }\n\nfunc main() i64 { return 0 }\n"
	dir := writeTree(t, map[string]string{"main.ao": src})
	if _, errs, code := runAionc(t, dir, "check", "--emit-cert", "c.json", "main.ao"); code != 0 {
		t.Fatalf("exit %d\n%s", code, errs)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "c.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cert struct {
		Trust map[string]any `json:"trust_summary"`
	}
	if err := json.Unmarshal(raw, &cert); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(cert.Trust)
	if strings.Contains(string(b), "Weak") || !strings.Contains(string(b), "calm") {
		t.Errorf("trust_summary: %s", b)
	}
}

func TestWeakOtherBackends(t *testing.T) {
	dir := writeTree(t, map[string]string{"main.ao": weakTypes + "func main() i64 {\n    live(Weak(mk(1)))\n    return 0\n}\n"})
	if _, errs, code := runAionc(t, dir, "emit-gno", "main.ao"); code == 0 || !strings.Contains(errs, "Weak[T] is unsupported") {
		t.Errorf("emit-gno: exit %d\n%s", code, errs)
	}
	u, d, err := loadUnit(filepath.Join(dir, "main.ao"), nil)
	if err != nil || d != nil {
		t.Fatalf("%v %+v", err, d)
	}
	if d := checkFile(u.File); d != nil {
		t.Fatalf("%+v", d)
	}
	res, err := emitViperWithSourceMap(u.File, ViperEmitOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range res.SkippedFns {
		got = append(got, s.Func+": "+s.Reason)
	}
	if s := strings.Join(got, "; "); s != "live: Weak[T]; main: Weak[T]" {
		t.Errorf("viper refuses %q", s)
	}
}

func TestWeakNameAcrossPackages(t *testing.T) {
	const lib = "package lib\n\ntype Box struct { N i64 }\n\nfunc Alive(b Ref[Box]) i64 {\n    w := Weak(b)\n    if w.Value() == nil { return 0 }\n    return 1\n}\n"
	const use = "    print_i64(lib.Alive(new(lib.Box{N: 2})))\n"
	for _, c := range []struct{ name, lib, main, want string }{
		{"both use it", lib, "func main() i64 {\n" + use + "    b := new(lib.Box{N: 3})\n    print_i64(Weak(b).Value().N)\n    return 0\n}", "13"},
		{"own function", lib, "func Weak(x i64) i64 { return x }\n\nfunc main() i64 {\n" + use + "    return Weak(0)\n}", "E312_TYPE_NAME_CLASH"},
		{"own type", lib, "type Weak struct { N i64 }\n\nfunc main() i64 {\n" + use + "    return 0\n}", "E312_TYPE_NAME_CLASH"},
		{"library has its own", "package lib\n\ntype Weak struct { N i64 }\n\nfunc Mk(n i64) Weak { return Weak{N: n} }\n",
			"type B struct { N i64 }\n\nfunc main() i64 {\n    print_i64(lib.Mk(3).N)\n    b := new(B{N: 4})\n    print_i64(Weak(b).Value().N)\n    return 0\n}", "34"},
		{"library function of that name", "package lib\n\ntype T struct { Up Weak[T]  N i64 }\n\nfunc Weak(n i64) i64 { return n + 1 }\n\nfunc Two() i64 { return Weak(1) }\n",
			"func main() i64 {\n    r := new(lib.T{N: 4})\n    k := lib.T{Up: Weak(r)}\n    print_i64(k.Up.Value().N)\n    print_i64(lib.Two())\n    return 0\n}", "42"},
	} {
		c := c
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			dir := writeTree(t, map[string]string{"aion.mod": "module demo\n", "lib/lib.ao": c.lib, "main.ao": "package main\n\nimport \"lib\"\n\n" + c.main + "\n"})
			out, errs, code := runAionc(t, dir, "run", "main.ao")
			if out != c.want && !(code != 0 && strings.Contains(errs, c.want)) {
				t.Errorf("exit %d, want %s\n%s%s", code, c.want, out, errs)
			}
		})
	}
}

func TestWeakInEditor(t *testing.T) {
	src := weakTypes + "func main() i64 {\n    r := mk(1)\n    w := Weak(r)\n    p := w.Value()\n    q := w.Up\n    return p.V\n}\n"
	dir := writeTree(t, map[string]string{"main.ao": src})
	h := startTestLSP(t, dir)
	uri := pathToURI(filepath.Join(dir, "main.ao"))
	h.notify("textDocument/didOpen", map[string]any{"textDocument": map[string]any{"uri": uri, "languageId": "aion", "version": 1, "text": src}})
	ask := func(method, at string, off int) string {
		pos := findPosInText(t, src, at)
		pos.Character += off
		return string(h.call(method, map[string]any{"textDocument": map[string]any{"uri": uri}, "position": pos}))
	}
	for at, want := range map[string]string{"Weak(r)": "without keeping it alive", "Value()\n    q": "once nothing else keeps it alive", "p.V": "Ref[N]"} {
		if got := ask("textDocument/hover", at, 0); !strings.Contains(got, want) {
			t.Errorf("hover on %q: %s", at, got)
		}
	}
	if got := ask("textDocument/completion", "w.Up", 2); !strings.Contains(got, `"Value"`) {
		t.Errorf("completion after `w.`: %s", got)
	}
}
