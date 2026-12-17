package main

import "testing"

const secretPre = `type P struct { n i64 }
type W struct { r Ref[P]
n i64 }
type T struct { s func(str) i64 }
type K struct { @secret key i64
n i64 }
type KK struct { k K }
type Plain struct { a i64 }
type G interface { get() Ref[P] }
type GG struct { r Ref[P] }
func (g GG) get() Ref[P] { return g.r }
enum E { V(Ref[P]), N }
enum EK { V(K), N }
extern "C" func c_k(k K) i64
extern "C" func c_kk(k KK) i64
extern "C" func c_ks(k []K) i64
extern "C" func c_km(k Map[str, K]) i64
extern "C" func c_ke(k EK) i64
extern "C" func c_kr(k Ref[K]) i64
extern "C" func c_mut(mut k K) i64
extern "C" func c_sec(@secret k K) i64
extern "C" func c_plain(k Plain) i64
func id(r Ref[P]) Ref[P] { return r }
func same[T](x T) T { return x }
func two(r Ref[P]) (Ref[P], i64) { return r, 1 }
func pack(r Ref[P], @secret k i64) E { return E.V(r) }
extern "C" func c_kc(k Chan[K]) i64
func mk(n i64) Ref[P] { return new(P{n: n}) }
func fresh(w Plain) Ref[P] { return new(P{n: w.a}) }
func of(g G) Ref[P] { return g.get() }
func show(s str) i64 { print_str(s)
return 0 }
func (p mut P) set(v i64) { p.n = v }
func touch(w W) { var q = w.r
q.set(1) }
func touch2(mut w W) { touch(w) }
func fill(r Ref[XS]) { var q = r
push(mut q.xs, 1) }
type XS struct { xs []i64 }
func local() i64 { var p = P{n: 1}
p.set(4)
var xs = make([]i64, 0)
push(mut xs, 1)
return p.n + len(xs) }
func keep(@secret r Ref[P], @secret k i64) { var q = r
q.n = k }
`

func secretBody(b string) string {
	return secretPre + "func f(pub i64, @secret key i64, @secret ks str) i64 {\n" + b + "\nreturn 0\n}\n" + r3Body("print_i64(1)")
}

// A secret must not reach a public place through another name, a helper or C.
func TestSecretsDoNotLeakThroughOtherNames(t *testing.T) {
	bad := map[string]string{
		// A local that shares its name with a declassifying built-in.
		"own_sha256":         "let sha256 = func(s str) i64 { print_str(s)\nreturn 0 }\nsha256(ks)",
		"own_declassify":     "let sha256_bytes = func(s i64) i64 { return s }\nprint_i64(sha256_bytes(key))",
		"own_in_closure":     "let sha256 = show\ng := func() i64 { return sha256(ks) }",
		"own_in_struct":      "t := T{s: show}\nt.s(ks)",
		"own_in_inner_block": "if pub > 0 { let sha256_bytes = show\nsha256_bytes(ks) }",
		"own_parameter":      "g := func(sha256 func(str) i64) i64 { return sha256(ks) }",

		// A public shared object under a secret name.
		"share_call":          "p := mk(1)\n@secret var s = id(p)\ns.n = key",
		"share_generic_call":  "p := mk(1)\n@secret var s = same(p)\ns.n = key",
		"share_call_secret":   "p := mk(1)\n@secret var s = mk(2)\ns = id(p)",
		"share_struct":        "p := mk(1)\n@secret var w = W{r: p, n: 1}",
		"share_struct_call":   "p := mk(1)\n@secret var w = W{r: id(p), n: 1}",
		"share_enum":          "p := mk(1)\n@secret var e = E.V(p)",
		"share_new":           "p := mk(1)\n@secret var w = new(W{r: p, n: 1})",
		"share_slice":         "xs := append(make([]Ref[P], 0), mk(1))\n@secret var r = xs[0]",
		"share_slice_secret":  "xs := append(make([]Ref[P], 0), mk(1))\n@secret var r = xs[key]",
		"share_slice_part":    "xs := append(make([]Ref[P], 0), mk(1))\n@secret var r = xs[0:1]",
		"share_append":        "p := mk(1)\n@secret var xs = append(make([]Ref[P], 0), p)",
		"share_push":          "p := mk(1)\n@secret var xs = make([]Ref[P], 0)\npush(mut xs, p)",
		"share_map_set":       "p := mk(1)\n@secret var m = make(Map[str, Ref[P]])\nmap_set(mut m, \"a\", p)",
		"share_map_get":       "p := mk(1)\nvar m = make(Map[str, Ref[P]])\nmap_set(mut m, \"a\", p)\n@secret var r = map_get(m, \"a\")",
		"share_multi":         "p := mk(1)\nif key > 1 { a, b := two(p)\nvar q = a\nq.n = 1 }",
		"share_multi_assign":  "p := mk(1)\n@secret var a = mk(2)\n@secret var b = 1\na, b = two(p)",
		"share_interface":     "@secret var r = of(GG{r: mk(1)})\np := GG{r: mk(1)}\n@secret var q = of(p)",
		"share_closure":       "p := mk(1)\ng := func() Ref[P] { return p }\n@secret var q = g()",
		"share_parameter":     "p := mk(1)\nkeep(id(p), key)",
		"share_match":         "e := E.V(mk(1))\nif key > 1 { match e { E.V(r) => { var q = r\nq.n = 1 }\nE.N => { } } }",
		"share_secret_branch": "p := mk(1)\nif key > 1 { var q = id(p)\nq.n = 1 }",
		"share_interface_var": "var i G = GG{r: mk(1)}\n@secret var q = i.get()",
		"share_match_call":    "p := mk(1)\nmatch pack(p, key) { E.V(r) => { var q = r\nq.n = key }\nE.N => { } }",
		"share_secret_field":  "@secret var w = new(W{r: mk(1), n: 1})\np := mk(1)\nw.r = p",

		// A helper that changes a shared object, run or not run because of a secret.
		"helper_method":    "w := W{r: mk(1), n: 1}\nif key > 1 { touch(w) }",
		"helper_of_helper": "w := W{r: mk(1), n: 1}\n@secret var v = 1\nif key > 1 { same(1)\ntouch(w) }",
		"helper_mut":       "@secret var w = W{r: mk(1), n: 1}\nvar w2 = W{r: mk(1), n: 1}\nif key > 1 { touch2(mut w2) }",
		"helper_push":      "x := new(XS{xs: make([]i64, 0)})\nif key > 1 { fill(x) }",
		"method_on_field":  "var w = W{r: mk(1), n: 1}\nif key > 1 { w.r.set(1) }",

		// C code can read every field.
		"c_struct":  "k := K{key: key, n: 1}\nc_k(k)",
		"c_literal": "c_k(K{key: key, n: 1})",
		"c_nested":  "c_kk(KK{k: K{key: key, n: 1}})",
		"c_slice":   "c_ks(append(make([]K, 0), K{key: key, n: 1}))",
		"c_map":     "var m = make(Map[str, K])\nmap_set(mut m, \"a\", K{key: key, n: 1})\nc_km(m)",
		"c_enum":    "c_ke(EK.V(K{key: key, n: 1}))",
		"c_ref":     "c_kr(new(K{key: key, n: 1}))",
		"c_mut":     "var k = K{key: key, n: 1}\nc_mut(mut k)",
		"c_chan":    "c := make(Chan[K], 1)\nc_kc(c)",
	}
	good := map[string]string{
		"own_public":        "let sha256 = show\nsha256(\"x\")",
		"builtin_digest":    "print_str(sha256_hex(ks))",
		"fresh_call":        "@secret var s = mk(1)\ns.n = key",
		"fresh_from_struct": "a := Plain{a: 1}\n@secret var s = fresh(a)\ns.n = key",
		"fresh_struct":      "@secret var w = W{r: mk(1), n: 1}",
		"fresh_other_type":  "x := new(XS{xs: make([]i64, 0)})\n@secret var s = mk(len(x.xs))\ns.n = key",
		"secret_call":       "@secret var p = mk(1)\nkeep(p, key)",
		"scalar_of_shared":  "p := mk(1)\n@secret var n = p.n\nn = key",
		"public_share":      "p := mk(1)\nvar q = id(p)\nq.n = 2",
		"public_match":      "e := E.V(mk(1))\nmatch e { E.V(r) => { var q = r\nq.n = 1 }\nE.N => { } }",
		"read_in_branch":    "e := E.V(mk(1))\n@secret var o = 0\nif key > 1 { match e { E.V(r) => { o = r.n }\nE.N => { } } }",
		"quiet_locals":      "@secret var o = 0\nif key > 1 { o = local() }",
		"c_marked":          "c_sec(K{key: key, n: 1})",
		"c_declassified":    "c_k(declassify(K{key: key, n: 1}))",
		"c_plain":           "c_plain(Plain{a: 1})",
	}
	var cases []r3Case
	for name, b := range bad {
		cases = append(cases, r3Case{name, secretBody(b), "E109"})
	}
	for name, b := range good {
		cases = append(cases, r3Case{name, secretBody(b), ""})
	}
	r3Run(t, cases)
}
