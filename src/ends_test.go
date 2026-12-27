package main

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const endsHead = `package main
type P struct { n i64 m i64 }
type Node struct {
    v i64
    next Ref[Node]
}
type Sh interface { area() i64 }
type Sq struct { s i64 }
func (q Sq) area() i64 { return q.s }
func (q Sq) spin() i64 { for q.s > 0 { } return 1 }
func forever() i64 { for true { } return 1 }
func reset(mut x i64) { x = 0 }
func step_back(mut i i64, n i64) i64 { i = i - 1 return n }
func endless[T](x T) i64 { for true { } return 1 }
func counted[T](x T, n i64) i64 { var i = 0 for i < n { i = i + 1 } return i }
extern "C" func labs(x i64) i64
func main() i64 { return 0 }
`

func certOf(t *testing.T, src string) Cert {
	t.Helper()
	f, obs, _ := judge(t, src)
	return certFor(&Unit{File: f}, obs)
}

func TestEndsOfEachFunction(t *testing.T) {
	const end = ""
	for _, c := range []struct{ src, want string }{
		{`func f(n i64) i64 { var i = 0 for i < n { i = i + 1 } return i }`, end},
		{`func f(n i64) i64 { var i = n for i >= 0 { i = i - 1 } return i }`, end},
		{`func f(n i64) i64 { var i = 0 for i != n { if i > n { break } i = i + 1 } return i }`, end},
		{`func f(n i64, b bool) i64 { var i = 0 for i < n { i = i + 1 if b { continue } } return i }`, end},
		{`func f(n i64) i64 { var i = 0 for i < n { var j = 0 for j < i { j = j + 1 } i = i + 1 } return i }`, end},
		{`func f(x i64) i64 { var n = x for n > 0 { n = n / 10 } return n }`, end},
		{`func f() i64 { for true { return 1 } return 2 }`, end},
		{`func f(mut p P) { for p.n < p.m { p.n = p.n + 1 } }`, end},
		{`func f(n i64) i64 { var i = 0 for i < 2 * n decreases 2 * n - i { i = i + 1 } return i }`, end},
		{`func f(n i64, m i64) i64 { var i = 0 for i < n decreases m - i decreases n - i { i = i + 1 } return i }`, end},
		{`func f(n i64) i64 { if n <= 0 { return 1 } return wrap_mul(n, f(n - 1)) }`, end},
		{`func f(mut n i64) i64 { if n <= 0 { return 0 } n = n - 1 return f(mut n) }`, end},
		{`func f(xs []i64, i i64) i64 requires i >= 0 && i <= len(xs) { if i == len(xs) { return 0 } return f(xs, i + 1) }`, end},
		{`func f(n i64) i64 requires n >= 0 decreases n { if n == 0 { return 1 } return g(n - 1) }
func g(n i64) i64 requires n >= 0 decreases n { if n == 0 { return 0 } return f(n - 1) }`, end},
		{`func f(q Sq) i64 { return q.area() }`, end},
		{`func f() i64 { return counted[i64](1, 5) }`, end},

		{`func f(n i64, b bool) i64 { var i = 0 for i < n { if b { continue } i = i + 1 } return i }`, "this loop has no `decreases`"},
		{`func f(n i64, b bool) i64 { var i = 0 for i < n decreases n - i { if b { continue } i = i + 1 } return i }`, "the `decreases` of this loop is not proven"},
		{`func f(n i64) i64 { var i = 0 for i < n { var j = 0 for j < 3 { j = j + 1 i = 0 } i = i + 1 } return i }`, "this loop has no `decreases`"},
		{`func f(n i64) i64 { var i = 0 for i < n decreases n - i { for true { } i = i + 1 } return i }`, "this loop has no `decreases`"},
		{`func f(n i64) i64 { var i = 0 for i < n { i = i + 1 reset(mut i) } return i }`, "this loop has no `decreases`"},
		{`func f(n i64) i64 { var i = 0 for i < step_back(mut i, n) { i = i + 1 } return i }`, "this loop has no `decreases`"},
		{`func f(n i64) i64 { var i = 0 for i < n { var i = 5 i = i + 1 } return i }`, "this loop has no `decreases`"},
		{`func f(n i64) i64 { var i = 0 for i < n { i = wrap_add(i, 1) } return i }`, "this loop has no `decreases`"},
		{`func f(mut xs []i64) i64 { var i = 0 for i < len(xs) { push(mut xs, 1) i = i + 1 } return i }`, "this loop has no `decreases`"},
		{`func f(n i64) i64 { var i = 0 for i != n { i = i + 1 } return i }`, "this loop has no `decreases`"},
		{`func f(x f64) i64 { var y = x for y > 0.0 decreases y { y = y / 2.0 } return 1 }`, "the `decreases` of this loop is not proven"},
		{`func f(n i64) i64 { if n == 0 { return 1 } return f(n - 1) }`, "there is no `decreases`"},
		{`func f(n i64) i64 decreases n { if n == 0 { return 1 } return f(n - 1) }`, "the `decreases` is not proven at this call"},
		{`func f(n i64) i64 requires n >= 0 { if n == 0 { return 1 } return g(n - 1) }
func g(n i64) i64 requires n >= 0 { if n == 0 { return 0 } return f(n - 1) }`, "there is no `decreases`"},
		{`func f(mut n i64) i64 { if n <= 0 { return 0 } n = n - 1 _ = f(mut n) n = n + 5 return f(mut n) }`, "there is no `decreases`"},
		{`func f(h Ref[Node]) i64 { if is_nil(h) { return 0 } return f(h.next) }`, "there is no `decreases`"},
		{`func f(n i64) i64 { if n > 3 { return forever() } return 1 }`, `it calls "forever", which is not shown to end`},
		{`func f(n i64) i64 { defer forever() return n }`, `it calls "forever"`},
		{`func f(q Sq) i64 { return q.spin() }`, `it calls "Sq.spin"`},
		{`func f() i64 { return endless[i64](1) }`, `which is not shown to end`},
		{`func f(g func(i64) i64) i64 { return g(1) }`, "may run any function"},
		{`func f(s Sh) i64 { return s.area() }`, "may run any function"},
		{`func f(n i64) i64 { return labs(n) }`, `"labs" is not written in Aion`},
		{`func f() i64 { sleep_ms(1) return 0 }`, "`sleep_ms` may wait"},
		{`func f(x i64) i64 requires ok(x) { return x }
func ok(x i64) bool { for x > 0 { } return true }`, `it calls "ok"`},
		{`func f(x i64) i64 { return x }
type R struct { n i64 } invariant (r) fine(r.n)
func fine(n i64) bool { for true { } return n >= 0 }`, `it calls "fine"`},
	} {
		ts := certOf(t, endsHead+c.src+"\n").TrustSummary
		i := slices.IndexFunc(ts.NotShownToEnd, func(u UnshownEnd) bool { return u.Fn == "f" })
		switch {
		case c.want == end && (i >= 0 || !slices.Contains(ts.AlwaysEnds, "f")):
			t.Errorf("not shown to end: %s\n%+v", c.src, ts.NotShownToEnd)
		case c.want != end && i < 0:
			t.Errorf("shown to end: %s", c.src)
		case c.want != end && !strings.Contains(ts.NotShownToEnd[i].Why, c.want):
			t.Errorf("%s\n got %q\nwant %q", c.src, ts.NotShownToEnd[i].Why, c.want)
		}
	}
}

func TestFalseDecreasesIsRefused(t *testing.T) {
	const ok = ""
	for _, c := range []struct{ src, want string }{
		{`func f(n i64) i64 { var i = 0 for i < n decreases i { i = i + 1 } return i }`, "`decreases i` in \"f\" is false: every time round this loop"},
		{`func f(n i64) i64 { var i = 0 for i < n decreases n { i = i + 1 } return i }`, "`decreases n` in \"f\" is false"},
		{`func f(n i64) i64 decreases n { if n == 0 { return 0 } return f(n + 1) }`, "`decreases n` in \"f\" is false: at each call"},
		{`func f(n i64) i64 decreases n { return g(n) }
func g(n i64) i64 decreases n { return f(n) }`, "is false: at each call"},
		// Not certainly false, so accepted with a warning.
		{`func f(n i64, b bool) i64 { var i = 0 for i < n decreases n - i { if b { continue } i = i + 1 } return i }`, ok},
		{`func f(n i64) i64 decreases n { if n == 0 { return 1 } return f(n - 1) }`, ok},
		{`func f(n i64) i64 { var i = 0 for i < n decreases i { return 1 } return i }`, ok},
	} {
		f, d := parseFile("e.ao", "package main\n"+c.src+"\nfunc main() i64 { return 0 }\n")
		if d == nil {
			d = checkFile(f)
		}
		if d != nil {
			t.Fatalf("%s: %+v", c.src, d)
		}
		_, d = proveFile(f)
		switch {
		case c.want == ok && d != nil:
			t.Errorf("refused: %s: %s", c.src, d.Message)
		case c.want != ok && (d == nil || d.ErrorCode != "E315_DECREASES_FALSE" || !strings.Contains(d.Message, c.want)):
			t.Errorf("%s: got %+v, want %q", c.src, d, c.want)
		}
	}
}

func TestUnprovenDecreasesWarns(t *testing.T) {
	dir := writeTree(t, map[string]string{"a.ao": "package main\nfunc f(n i64) i64 decreases n { if n == 0 { return 1 } return f(n - 1) }\nfunc main() i64 { return 0 }\n"})
	out, errOut, code := runAionc(t, dir, "check", "--report", "a.ao")
	if code != 0 || !strings.Contains(errOut, "a.ao:2:63: warning: in \"f\" the `decreases` is not proven at this call of \"f\"") {
		t.Errorf("exit %d, %q", code, errOut)
	}
	if !strings.Contains(out, "not shown to end: f (line 2: ") || !strings.Contains(out, "always ends: main") {
		t.Errorf("report: %s", out)
	}
}

func TestViperSettlesDecreases(t *testing.T) {
	needLiveSilicon(t)
	dir := writeTree(t, map[string]string{"a.ao": `package main
func bin(n i64, k i64) i64 requires n >= 0 && n < 1000 {
    var lo = 0
    var hi = n
    for lo < hi invariant lo >= 0 invariant hi <= n decreases hi - lo {
        mid := lo + (hi - lo) / 2
        if mid < k { lo = mid + 1 } else { hi = mid }
    }
    return lo
}
func two(n i64) i64 requires n >= 0 && n < 100 {
    var i = 0
    for i < n invariant i <= n decreases n - i { for true { } i = i + 1 }
    return i
}
func main() i64 { return 0 }
`})
	ends := func(args ...string) []string {
		t.Helper()
		if _, errOut, code := runAionc(t, dir, append(args, "--emit-cert", "a.json", "a.ao")...); code != 0 {
			t.Fatalf("exit %d: %s", code, errOut)
		}
		return readCert(t, filepath.Join(dir, "a.json")).TrustSummary.AlwaysEnds
	}
	if got := ends("check"); slices.Contains(got, "bin") {
		t.Fatalf("settled without Viper, so this test shows nothing: %v", got)
	}
	if got := ends("check", "--viper"); !slices.Contains(got, "bin") || slices.Contains(got, "two") {
		t.Errorf("with Viper: %v, want bin and not two", got)
	}
	if _, errOut, code := runAionc(t, dir, "verify-cert", "--viper", "a.ao", "a.json"); code != 0 {
		t.Errorf("verify-cert: %s", errOut)
	}
}

func readCert(t *testing.T, path string) (c Cert) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(b, &c)
	}
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestEndsFollowsImports(t *testing.T) {
	dir := writeTree(t, map[string]string{
		"lib/lib.ao": `package lib
func Spin(n i64) i64 ensures result == n { for n > 0 { } return n }
func Good(n i64) i64 ensures result == n { return n }
func Gspin[T](x T) i64 { for true { } return 1 }
`,
		"main.ao": `package main
import "./lib"
func a() i64 { return lib.Spin(1) }
func b() i64 { return lib.Good(1) }
func c() i64 { return lib.Gspin[i64](1) }
func main() i64 { return 0 }
`})
	for _, args := range [][]string{
		{"check", "--emit-cert", "lib.json", "lib"},
		{"check", "--dep-cert", "lib.json", "--emit-cert", "main.json", "main.ao"},
		{"verify-cert", "--dep-cert", "lib.json", "main.ao", "main.json"},
	} {
		if _, errOut, code := runAionc(t, dir, args...); code != 0 {
			t.Fatalf("%v: %s", args, errOut)
		}
	}
	ts := readCert(t, filepath.Join(dir, "main.json")).TrustSummary
	if got := strings.Join(ts.AlwaysEnds, " "); got != "b main" {
		t.Errorf("always ends: %q, want b and main", got)
	}
	if got := strings.Join(ts.AssumedFns, " "); got != "lib.Good lib.Spin" {
		t.Errorf("assumed from imports: %q", got)
	}
}

// `status` speaks of the listed promises; the lists and `fully_proven` speak of every function.
func TestCertificateListsWhatIsNotProven(t *testing.T) {
	const f = "func f(x i64) i64 requires x < 9 ensures result == x + 1 { return x + 1 }\n"
	c := certOf(t, "package main\n"+f+"func main() i64 { return 0 }\n")
	if c.Status != "proven" || c.FullyProven || strings.Join(c.TrustSummary.NothingStated, " ") != "main" {
		t.Errorf("f proven, main plain: %s fully=%t %+v", c.Status, c.FullyProven, c.TrustSummary)
	}
	if c = certOf(t, "package main\n"+f); !c.FullyProven {
		t.Errorf("only f: %+v", c.TrustSummary)
	}
	if c = certOf(t, "package main\n"+f+"extern \"C\" func labs(x i64) i64\n"); c.FullyProven {
		t.Error("fully proven with an extern function")
	}

	c = certOf(t, `package main
type V struct { a i64 b i64 }
func mv(mut v V) preserves v.a + v.b == 10 { v.a = 7 }
func fl(x f64) f64 requires x > 0.5 { return x }
func use(y f64) f64 { return fl(y) }
`)
	var got []string
	for _, o := range c.Obligations {
		got = append(got, fmt.Sprintf("%s %s `%s` %s", o.Fn, o.Kind, o.Claim, o.Status))
	}
	want := "mv preserves `v.a + v.b == 10` tier2_pending"
	if s := strings.Join(got, "\n"); s != want || c.Status != "tier2_pending" {
		t.Errorf("status %s, obligations:\n%s\nwant:\n%s", c.Status, s, want)
	}
	if u := c.TrustSummary.UnprovenCalls; len(u) != 1 || u[0] != (UnprovenCall{"use", 5, "fl", "x > 0.5"}) {
		t.Errorf("unproven calls: %+v", u)
	}

	// A proven `ensures` does not hide an unproven call in the same function.
	c = certOf(t, `package main
func fl(x f64) f64 requires x > 0.5 { return x }
func g(y f64) i64 ensures result == 1 { _ = fl(y) return 1 }
`)
	if c.Status != "proven" || c.FullyProven || slices.Contains(c.TrustSummary.ProvenFns, "g") || !slices.Contains(c.TrustSummary.RuntimeCheckedFns, "g") {
		t.Errorf("g: %s fully=%t %+v", c.Status, c.FullyProven, c.TrustSummary)
	}
}

func TestFullyProvenCannotBeForged(t *testing.T) {
	dir := writeTree(t, map[string]string{"a.ao": "package main\nfunc f(x i64) i64 ensures result == x { return x }\nfunc main() i64 { return 0 }\n"})
	if _, errOut, code := runAionc(t, dir, "check", "--emit-cert", "a.json", "a.ao"); code != 0 {
		t.Fatal(errOut)
	}
	p := filepath.Join(dir, "a.json")
	b, _ := os.ReadFile(p)
	forged := strings.Replace(string(b), `"fully_proven": false`, `"fully_proven": true`, 1)
	if forged == string(b) {
		t.Fatal("no fully_proven in the certificate")
	}
	if err := os.WriteFile(p, []byte(forged), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, errOut, code := runAionc(t, dir, "verify-cert", "a.ao", "a.json"); code == 0 || !strings.Contains(errOut, "E304_CERT_INVALID") {
		t.Errorf("exit %d: %s", code, errOut)
	}
}

// Each part of a loop condition may name a measure; trying them all took minutes on a long one.
func TestLongLoopConditionIsJudgedFast(t *testing.T) {
	long := ""
	for i := 0; i < 300; i++ {
		long += fmt.Sprintf(" && i + %d > 0", i+1)
	}
	start := time.Now()
	ts := certOf(t, "package main\nfunc f(n i64) i64 { var i = 0 for i < n"+long+" { i = i + 1 } return i }\n").TrustSummary
	if d := time.Since(start); d > 60*time.Second {
		t.Errorf("took %v", d)
	}
	if !slices.Contains(ts.AlwaysEnds, "f") {
		t.Error("f is not shown to end")
	}
}

// Random loops: each function that is said to end is run, and must finish.
func TestFunctionsSaidToEndDoEnd(t *testing.T) {
	r := rand.New(rand.NewSource(7))
	pick := func(s ...string) string { return s[r.Intn(len(s))] }
	step := func() string {
		return pick("i = i + 1", "j = j - 1", "j = j + 1", "i = i - 1", "i = i + 2", "i = j", "j = i", "i = n", "i = wrap_add(i, 1)",
			"j = j / 2", "reset(mut i)", "if i > j { continue }", "if j == 3 { continue }", "if i == 4 { break }",
			"if i < j { i = i + 1 } else { j = j - 1 }", "for k < i { k = k + 1 }", "for k > 0 { k = k - 1 i = i + 1 }")
	}
	const count = 900
	const head = "package main\nfunc reset(mut x i64) { x = 0 }\n"
	src := head
	for i := 0; i < count; i++ {
		cond := pick("i < n", "i < j", "j > 0", "i != n", "i <= n", "j >= i", "i < n && j > 0", "i < n || j > 0", "!(i >= n)")
		body := step()
		for more := r.Intn(3); more > 0; more-- {
			body += " " + step()
		}
		dec := pick("", "", " decreases n - i", " decreases j", " decreases j - i")
		rec := pick("", "", fmt.Sprintf("if n > 0 { return f%d(n - 1, m) } ", i), fmt.Sprintf("if n > m { return f%d(n - 1, m + 1) } ", i), fmt.Sprintf("if n != 0 { return f%d(n - 2, m) } ", i))
		fn := fmt.Sprintf("func f%d(n i64, m i64) i64 { var i = 0 var j = m var k = 0 for %s%s { %s } %sreturn i }\n", i, cond, dec, body, rec)
		fn = strings.TrimPrefix(useEverything(head+fn), head)
		if f, d := parseFile("r.ao", head+fn); d == nil && checkFile(f) == nil {
			if _, d := proveFile(f); d == nil {
				src += fn
			}
		}
	}
	ts := certOf(t, src).TrustSummary
	run, n := "func main() i64 {\n", 0
	for _, fn := range ts.AlwaysEnds {
		if strings.HasPrefix(fn, "f") {
			n++
			for _, args := range []string{"0, 0", "5, 3", "3, 8", "-2, 4", "6, -3"} {
				run += fmt.Sprintf("    _ = %s(%s)\n", fn, args)
			}
		}
	}
	t.Logf("%d said to end, %d not", n, len(ts.NotShownToEnd))
	if n < 40 || len(ts.NotShownToEnd) < 40 {
		t.Fatal("too few of one kind to show anything")
	}
	dir := writeTree(t, map[string]string{"r.ao": src + run + "    print_i64(77)\n    return 0\n}\n"})
	if _, errOut, code := runAionc(t, dir, "build", "-o", "r", "r.ao"); code != 0 {
		t.Fatal(errOut)
	}
	cmd := exec.Command(filepath.Join(dir, "r"))
	timer := time.AfterFunc(60*time.Second, func() { _ = cmd.Process.Kill() })
	defer timer.Stop()
	if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), "77") {
		t.Fatalf("a function said to end did not: %v\n%s", err, out)
	}
}

// These were left out of the certificate; now each one is listed, and proven where it holds.
func TestCallPromisesOutsideThePlainNumbers(t *testing.T) {
	for _, c := range []struct{ name, caller, want string }{
		{"nil known from requires", `func g(mut c Ref[C]) i64 requires !is_nil(c) { return f(mut c, 1) }`, "proven"},
		{"nil known from a guard", `func g(mut c Ref[C]) i64 { if is_nil(c) { return 0 } return f(mut c, 1) }`, "proven"},
		{"new object", `func g() i64 { var c = new(C{v: 1}) return f(mut c, 1) }`, "proven"},
		{"nil not known", `func g(mut c Ref[C]) i64 { return f(mut c, 1) }`, "unproven call"},
		{"number not known", `func g(mut c Ref[C], d i64) i64 requires !is_nil(c) { return f(mut c, d) }`, "unproven call"},
		{"changed in a loop", `func g(c0 Ref[C], e Ref[C]) i64 requires !is_nil(c0) { var c = c0 var i = 0 for i < 2 { _ = f(mut c, 1) c = e i = i + 1 } return i }`, "unproven call"},
		{"float", `func g(y f64) f64 { return h(y) }`, "unproven call"},
		{"largest number", `func g(xs []i64) i64 requires len(xs) < 9 { return k(len(xs) - 1) }`, "proven"},
	} {
		f, d := parseFile("n.ao", `package main
type C struct { v i64 }
func f(mut c Ref[C], d i64) i64 requires !is_nil(c) && d >= 0 { return d }
func h(x f64) f64 requires x > 0.5 { return x }
func k(n i64) i64 requires n < 9223372036854775807 { return n }
`+c.caller+"\n")
		if d == nil {
			d = checkFile(f)
		}
		if d != nil {
			t.Fatalf("%s: %+v", c.name, d)
		}
		obs, d := proveFile(f)
		if d != nil {
			t.Fatalf("%s: %+v", c.name, d)
		}
		got := "not listed"
		for _, o := range obs {
			if o.Fn == "g" && o.Kind == "requires" {
				got = o.Status
			}
		}
		if len(f.UnprovenCalls) > 0 {
			got = "unproven call"
		}
		if got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
}
