package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const nopanicHead = `package main
type Two struct { a i64 b i64 }
type Cell struct {
    v i64
    next Ref[Cell]
}
type Pos struct { x i64 } invariant (p) p.x > 0
type Sh interface { area(x i64) i64 }
type Sq struct { k i64 }
func (s Sq) area(x i64) i64 { return 1 / x }
enum Opt { None Some(i64) }
func boom(x i64) i64 { return 1 / x }
func show(x i64) nopanic { if x > 0 { print_i64(1 / x) } }
func half(x i64) i64 requires x >= 0 nopanic { return x / 2 }
func safe_inv(x i64) i64 nopanic if x > 0 { return 100 / x }
func bump(mut a i64, mut b i64) nopanic { a = 1 b = 2 }
func get(r Ref[Cell]) i64 requires !is_nil(r) nopanic { return r.v }
func set(mut r Ref[Cell], v i64) requires !is_nil(r) nopanic { r.v = v }
func both(mut r Ref[Cell], q Ref[Cell]) i64 requires !is_nil(r) && !is_nil(q) nopanic { r.v = 1 return q.v }
func pick[T](xs []T, i i64) T requires i >= 0 && i < len(xs) nopanic { return xs[i] }
func raw[T](xs []T, i i64) T nopanic { return xs[i] }
extern "C" func labs(x i64) i64 nopanic
extern "C" func llabs(x i64) i64
func main() i64 { return 0 }
`

// judge runs the steps of `aionc check` with the built-in prover only.
func judge(t *testing.T, src string) (*File, []Obligation, *Diagnostic) {
	t.Helper()
	f, d := parseFile("np.ao", src)
	if d == nil {
		d = lowerUnit(f)
	}
	if d == nil {
		d = checkFile(f)
	}
	if d != nil {
		t.Fatalf("parse and check: %+v", d)
	}
	obs, d := proveFile(f)
	if d != nil {
		t.Fatalf("prove: %+v", d)
	}
	return f, obs, refuseNopanic(f)
}

// Each line is one way to stop. The error must name the operation, and the repaired twin must pass.
func TestNopanicRefusesEachKindOfStop(t *testing.T) {
	cases := []struct{ name, bad, want, good string }{
		{"index", `func f(xs []i64, i i64) i64 nopanic { return xs[i] }`, "`xs[i]` may be out of range",
			`func f(xs []i64, i i64) i64 requires i >= 0 && i < len(xs) nopanic { return xs[i] }`},
		{"index write", `func f(mut xs []i64, i i64) nopanic { xs[i] = 1 }`, "`xs[i]` may be out of range",
			`func f(mut xs []i64, i i64) nopanic { if i >= 0 && i < len(xs) { xs[i] = 1 } }`},
		{"add", `func f(x i64) i64 nopanic { return x + 1 }`, "`x + 1` may overflow",
			`func f(x i64) i64 requires x < 100 nopanic { return x + 1 }`},
		{"narrow mul", `func f(x i32) i32 nopanic { return x * x }`, "may overflow",
			`func f(x i32) i32 requires x >= 0 && x < 100 nopanic { return x * x }`},
		{"negate", `func f(x i64) i64 nopanic { return -x }`, "may overflow",
			`func f(x i64) i64 requires x > 0 nopanic { return -x }`},
		{"divide", `func f(x i64) i64 nopanic { return 10 / x }`, "may divide by zero",
			`func f(x i64) i64 nopanic { if x == 0 { return 0 } return 10 / x }`},
		{"divide minimum", `func f(x i64) i64 nopanic { return x / (0 - 1) }`, "may divide by zero or overflow",
			`func f(x i64) i64 requires x > 0 nopanic { return x / (0 - 1) }`},
		{"rest", `func f(x i64, y i64) i64 nopanic { return x % y }`, "may divide by zero",
			`func f(x i64, y i64) i64 requires y > 0 nopanic { return x % y }`},
		{"shift", `func f(x i64) i64 nopanic { return 1 << x }`, "may shift",
			`func f(x i64) i64 requires x >= 0 && x < 64 nopanic { return 1 << x }`},
		{"assert", `func f(x i64) i64 nopanic { assert(x > 0) return x }`, "`assert(x > 0)` may fail",
			`func f(x i64) i64 requires x > 5 nopanic { assert(x > 0) return x }`},
		{"own ensures", `func f(x i64, y i64) i64 ensures result >= x * y nopanic { return wrap_mul(x, y) }`, "ensures",
			`func f(x i64) i64 ensures result >= 0 nopanic { if x < 0 { return 0 } return x }`},
		{"size", `func f(n i64) i64 nopanic { xs := make([]i64, n) return len(xs) }`, "may get a negative size",
			`func f(n i64) i64 requires n >= 0 && n < 9 nopanic { xs := make([]i64, n) return len(xs) }`},
		{"byte of text", `func f(s str, i i64) i64 nopanic { return i64(str_byte(s, i)) }`, "may be out of range",
			`func f(s str, i i64) i64 requires i >= 0 && i < len(s) nopanic { return i64(str_byte(s, i)) }`},
		{"nil", `func f(r Ref[Cell]) i64 nopanic { return r.v }`, "`r` may be nil",
			`func f(r Ref[Cell]) i64 nopanic { if is_nil(r) { return 0 } return r.v }`},
		{"nil write", `func f(mut r Ref[Cell]) nopanic { r.v = 1 }`, "`r` may be nil",
			`func f(mut r Ref[Cell]) nopanic { if !is_nil(r) { r.v = 1 } }`},
		{"shared object", `func f(r Ref[Cell]) i64 requires !is_nil(r) nopanic { q := r.next if is_nil(q) { return 0 } return q.v }`, "may be in use",
			`func f(r Ref[Cell]) i64 requires !is_nil(r) nopanic { q := new(Cell{v: 3, next: nil}) return q.v }`},
		{"struct rule", `func f(x i64) Pos nopanic { return Pos{x: x} }`, "struct invariant of Pos",
			`func f(x i64) Pos requires x > 3 nopanic { return Pos{x: x} }`},
		{"callee", `func f(x i64) i64 nopanic { return boom(x) }`, "\"boom\" is called but is not `nopanic`",
			`func f(x i64) i64 nopanic { return labs(x) }`},
		{"callee requires", `func f(x i64) i64 nopanic { return half(x) }`, "the `requires` of \"half\"",
			`func f(x i64) i64 nopanic { if x < 0 { return 0 } return half(x) }`},
		{"callee nil", `func f(r Ref[Cell]) i64 nopanic { return get(r) }`, "the `requires` of \"get\"",
			`func f(r Ref[Cell]) i64 requires !is_nil(r) nopanic { return get(r) }`},
		{"callee condition", `func f(x i64) i64 nopanic { return safe_inv(x) }`, "the condition of `nopanic if` on \"safe_inv\"",
			`func f(x i64) i64 requires x > 2 nopanic { return safe_inv(x) }`},
		{"condition too weak", `func f(xs []i64, i i64) i64 nopanic if i >= 0 { return xs[i] }`, "`xs[i]` may be out of range",
			`func f(xs []i64, i i64) i64 nopanic if i >= 0 && i < len(xs) { return xs[i] }`},
		{"same mut twice", `func f(mut p Two, mut q Two) nopanic { bump(mut p.a, mut q.a) }`, "may be the same place",
			`func f(mut p Two) nopanic { var y = 0 bump(mut p.a, mut y) }`},
		{"same object", `func f(mut r Ref[Cell], q Ref[Cell]) i64 requires !is_nil(r) && !is_nil(q) nopanic { return both(mut r, q) }`, "may be the same shared object",
			`func f(mut r Ref[Cell]) requires !is_nil(r) nopanic { set(mut r, 4) }`},
		{"unknown extern", `func f(x i64) i64 nopanic { return llabs(x) }`, "\"llabs\" is called but is not `nopanic`",
			`func f(x i64) i64 nopanic { return labs(x) }`},
		{"function value", `func f(g func(i64) i64) i64 nopanic { return g(1) }`, "`g` may run any function",
			`func f(g func(i64) i64) i64 nopanic { h := g _ = h return half(8) }`},
		{"interface", `func f(s Sh) i64 nopanic { return s.area(0) }`, "`s.area` may run any function",
			`func f(s Sh) i64 nopanic { t := s _ = t return 1 }`},
		{"generic use", `func f(xs []i64) i64 { return raw(xs, 4) }`, "may be out of range",
			`func f(xs []i64) i64 nopanic { if len(xs) < 3 { return 0 } return pick(xs, 2) }`},
		{"loop rule", `func f(n i64) i64 nopanic { var s = 0 var i = 0 for i < 9 { s = s + n i = i + 1 } return s }`, "`s + n` may overflow",
			`func f(n i64) i64 requires n >= 0 && n < 99 nopanic { var i = 0 for i < n invariant i >= 0 && i <= 99 { i = i + 1 } return i }`},
		{"deferred", `func f(x i64) i64 nopanic { defer print_i64(1 / x) return 0 }`, "may divide by zero",
			`func f(x i64) i64 nopanic { defer show(x) return 0 }`},
		{"match arm", `func f(o Opt) i64 nopanic { match o { Opt.Some(v) => { return 1 / v } Opt.None => { return 0 } } }`, "may divide by zero",
			`func f(o Opt) i64 nopanic { match o { Opt.Some(v) => { if v == 0 { return 0 } return 1 / v } Opt.None => { return 0 } } }`},
		{"unused argument", `func f(x i64) i64 nopanic { _ = 1 / x return 0 }`, "may divide by zero",
			`func f(x i64) i64 nopanic { if false { return 1 / x } return 0 }`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, obs, d := judge(t, nopanicHead+tc.bad+"\n")
			if d == nil {
				t.Fatalf("accepted: %s", tc.bad)
			}
			if d.ErrorCode != "E314_NOPANIC_UNPROVEN" || !strings.Contains(d.Message, tc.want) || d.SuggestedEdit == "" {
				t.Errorf("got %s: %s", d.ErrorCode, d.Message)
			}
			if d.Span.Line != strings.Count(nopanicHead, "\n")+1 && tc.name != "generic use" {
				t.Errorf("the error is on line %d, not on that of f", d.Span.Line)
			}
			proven := true
			for _, ob := range obs {
				proven = proven && (ob.Kind != "nopanic" || ob.Status == "proven")
			}
			if proven {
				t.Error("no `nopanic` obligation is open")
			}
			if _, _, d := judge(t, nopanicHead+tc.good+"\n"); d != nil {
				t.Errorf("the repaired function is refused: %s", d.Message)
			}
		})
	}
}

// A builtin that is not known to be harmless is refused, so a new one is refused until it is listed.
func TestNopanicRefusesOtherBuiltins(t *testing.T) {
	for _, call := range []string{"args_get(0)", "csprng_bytes(8)"} {
		_, _, d := judge(t, nopanicHead+"func f() nopanic { _ = "+call+" }\n")
		if d == nil || !strings.Contains(d.Message, "can stop the program") {
			t.Errorf("%s: %+v", call, d)
		}
	}
}

// What the extra walk learns must not remove a check, and must not change the other obligations.
func TestNopanicLeavesOtherResultsAlone(t *testing.T) {
	const f = "func f(xs []i64, i i64) i64 %s { if i > 3 { return xs[i] } return i + 1 }\n"
	var elided [2]ProofElisionStats
	for k, word := range []string{"", "nopanic if i >= 0 && i < len(xs)"} {
		file, _, _ := judge(t, nopanicHead+strings.Replace(f, "%s", word, 1))
		elided[k] = file.Elisions.SummaryStats()
	}
	if elided[0] != elided[1] {
		t.Errorf("checks removed without `nopanic`: %+v, with it: %+v", elided[0], elided[1])
	}
}

func TestNopanicSettledByViper(t *testing.T) {
	if !hasLiveNativeSilicon(t) {
		t.Skip("no live Viper")
	}
	for _, tc := range []struct{ name, src, want string }{
		{"quantified requires", `func f(ix []i64, xs []i64, i i64) i64
  requires i >= 0 && i < len(ix)
  requires forall k: i64 where k >= 0 && k < len(ix): ix[k] >= 0 && ix[k] < len(xs)
  nopanic { return xs[ix[i]] }`, ""},
		{"not modelled", `func f(ix []i64, xs []i64, i i64, g func(i64) i64) i64
  requires i >= 0 && i < len(ix)
  requires forall k: i64 where k >= 0 && k < len(ix): ix[k] >= 0 && ix[k] < len(xs)
  nopanic { return xs[ix[i]] + 0 * g(1) }`, "E314"},
		{"refuted", `func f(x i64) i64 nopanic { return 10 / x }`, "E311"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, obs, d := judge(t, "package main\n"+tc.src+"\nfunc main() i64 { return 0 }\n")
			if d == nil {
				t.Fatal("the built-in prover settled it; the case tests nothing")
			}
			cfg := defaultViperConfig()
			cfg.Enabled = true
			d = settleNopanic(f, obs, &cfg)
			if tc.want != "" {
				if d == nil || !strings.HasPrefix(d.ErrorCode, tc.want) {
					t.Fatalf("got %+v", d)
				}
				return
			}
			if d != nil {
				t.Fatal(d.Message)
			}
			for _, ob := range obs {
				if ob.Kind == "nopanic" && (ob.Status != "proven" || !strings.HasPrefix(ob.Solver, "viper")) {
					t.Errorf("obligation: %+v", ob)
				}
			}
		})
	}
}

// A verified function can hold operations that Viper skipped: each gap needs its own mark.
func TestNopanicViperNeedsAMarkForEachGap(t *testing.T) {
	f, obs, _ := judge(t, "package main\nfunc f(x i64, y i64) i64 nopanic { return x / y }\nfunc main() i64 { return 0 }\n")
	info := &ViperInfo{Verdict: "verified", Backend: "silicon", CheckOverflow: true, Vacuity: true, StrictAI: true, VerifiedFns: []string{"f"}}
	em := &ViperEmitResult{SourceMap: &ViperSourceMap{ByFunc: map[string][]ViperSourceLoc{}}}
	dischargeNopanic(f, obs, em, info)
	if refuseNopanic(f) == nil {
		t.Fatal("settled without a mark on the division")
	}
	em.SourceMap.ByFunc["f"] = []ViperSourceLoc{{Kind: "div0", ASTNode: f.Nopanic[0].Gaps[0].Node}}
	for _, weak := range []func(*ViperInfo){
		func(i *ViperInfo) { i.Dropped = 1 }, func(i *ViperInfo) { i.Vacuity = false },
		func(i *ViperInfo) { i.CheckOverflow = false }, func(i *ViperInfo) { i.Verdict = "failed" }, func(i *ViperInfo) { i.VerifiedFns = nil },
	} {
		c := *info
		weak(&c)
		if dischargeNopanic(f, obs, em, &c); refuseNopanic(f) == nil {
			t.Fatalf("settled by a weak run: %+v", c)
		}
	}
	if dischargeNopanic(f, obs, em, info); refuseNopanic(f) != nil {
		t.Error("a full run with a mark does not settle it")
	}
}

// No command that runs or builds code may accept it, and an import needs its certificate.
func TestNopanicInEveryCommand(t *testing.T) {
	const bad = "func Div(x i64) i64 nopanic { return 10 / x }\n"
	const good = "func Div(x i64) i64 nopanic if x > 0 { return 10 / x }\n"
	user := "package main\nimport \"./lib\"\nfunc main() i64 { print_i64(lib.Div(5)) return 0 }\n"
	dir := writeTree(t, map[string]string{
		"bad.ao":        "package main\n" + bad + "func main() i64 { print_i64(Div(2)) return 0 }\n",
		"quiet.ao":      "package main\n" + bad + "func main() i64 { return Div(2) - 5 }\n",
		"use/lib/l.ao":  "package lib\n" + bad,
		"use/main.ao":   user,
		"ok/lib/l.ao":   "package lib\n" + good,
		"ok/main.ao":    user,
		"ext/lib/l.ao":  "package lib\n" + good + "extern \"C\" func labs(x i64) i64 nopanic\n",
		"ext/main.ao":   user,
		"ts/p.ao":       "package p\n" + bad,
		"ts/p_test.ao":  "package p\nfunc test_a() { assert(Div(2) == 5) }\n",
		"tok/p.ao":      "package p\n" + good,
		"tok/p_test.ao": "package p\nfunc test_a() { assert(Div(2) == 5) }\n",
	})
	for _, args := range [][]string{
		{"check", "bad.ao"}, {"run", "bad.ao"}, {"build", "bad.ao", "-o", "x"}, {"test", "ts"},
		{"check", "bad.ao", "--emit-cert", "c.json"}, {"run", "use/main.ao"}, {"check", "use/lib"},
		{"sim", "quiet.ao"}, {"sandbox", "quiet.ao"}, {"emit-ssa", "quiet.ao"}, {"mod", "verify", "use/main.ao"},
	} {
		out, errOut, code := runAionc(t, dir, args...)
		if code == 0 || !strings.Contains(out+errOut, "E314_NOPANIC_UNPROVEN") {
			t.Errorf("%v: code %d\n%s%s", args, code, out, errOut)
		}
	}
	for _, gone := range []string{"x", "c.json"} {
		if _, err := os.Stat(filepath.Join(dir, gone)); err == nil {
			t.Errorf("a refused program left %s behind", gone)
		}
	}
	for _, args := range [][]string{{"run", "ok/main.ao"}, {"test", "tok"}} {
		if out, errOut, code := runAionc(t, dir, args...); code != 0 {
			t.Errorf("%v: code %d\n%s%s", args, code, out, errOut)
		}
	}
	if _, errOut, code := runAionc(t, dir, "emit-gno", "bad.ao"); code != 0 || !strings.Contains(errOut, "is not proven") {
		t.Errorf("emit-gno: code %d, %s", code, errOut)
	}

	// Cut the proof or the trust note out of the certificate: the import must fail.
	_, depHash, d := loadPackage(filepath.Join(dir, "ext/lib"))
	if d != nil {
		t.Fatal(d.Message)
	}
	u, d, err := loadUnit(filepath.Join(dir, "ext/lib"), nil)
	if d != nil || err != nil {
		t.Fatal(d, err)
	}
	if d := checkFile(u.File); d != nil {
		t.Fatal(d.Message)
	}
	obs, d := proveFile(u.File)
	if d != nil {
		t.Fatal(d.Message)
	}
	full := computeTrustSummary(u.File, obs)
	if len(full.TrustedNopanic) != 1 || full.TrustedNopanic[0] != "labs" {
		t.Errorf("trusted: %v", full.TrustedNopanic)
	}
	silent := *full
	silent.TrustedNopanic = nil
	for _, tc := range []struct {
		name  string
		obs   []Obligation
		trust *TrustSummary
		ok    bool
	}{{"whole", obs, full, true}, {"no proof", nil, full, false}, {"no trust note", obs, &silent, false}} {
		c := filepath.Join(dir, "cert.json")
		cert := buildCertFull(depHash, "lib", nil, tc.obs, tc.trust, nil)
		if tc.ok {
			cert = certFor(u, obs) // an unsigned dep cert is only taken when proved here
		}
		raw, _ := json.Marshal(cert)
		if err := os.WriteFile(c, raw, 0o644); err != nil {
			t.Fatal(err)
		}
		_, d, err := loadUnit(filepath.Join(dir, "ext/main.ao"), []string{c})
		if err != nil || (d == nil) != tc.ok || d != nil && (d.ErrorCode != "E304_CERT_INVALID" || !strings.Contains(d.Message, "nopanic")) {
			t.Errorf("%s: %+v %v", tc.name, d, err)
		}
	}
}

// Building is the last gate: a route that forgets to ask must not get a program.
func TestNopanicStopsTheBuild(t *testing.T) {
	const src = "package main\nfunc f(x i64) i64 nopanic { return 1 / x }\nfunc main() i64 { return 0 }\n"
	f, _, _ := judge(t, src)
	if err := buildNative(f, filepath.Join(t.TempDir(), "x"), nil); err == nil || !strings.Contains(err.Error(), "E314") {
		t.Errorf("judged and open: %v", err)
	}
	f.Nopanic = nil
	if err := buildNative(f, filepath.Join(t.TempDir(), "x"), nil); err == nil || !strings.Contains(err.Error(), "has not looked at it") {
		t.Errorf("never judged: %v", err)
	}
}
