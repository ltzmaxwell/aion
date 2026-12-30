package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const secondSrc = `package main
type P struct { lo i64 hi i64 } invariant (p) p.lo <= p.hi
func inc(x i64) i64
  requires x >= 0 && x < 100
  ensures result == x + 1
{ return x + 1 }
func sum(n i64) i64
  requires n >= 0 && n <= 100
  ensures result >= 0
{
  var i: i64 = 0
  for i < n
    invariant i >= 0 && i <= n
  {
    i = inc(i)
    proof_assert(i >= 1)
  }
  return i
}
func mk(a i64) P
  requires a >= 0 && a < 10
{ return P{lo: a, hi: a + 1} }
func inner(n i64) i64
  requires n >= 0 && n < 10
{
  g := func(x i64) i64 requires x >= 0 && x < 10 { proof_assert(1 + 1 > 0) return inc(x) }
  return g(n)
}
func calm(x i64) i64 nopanic { return x / 2 }
func main() i64 { return inc(3) - 4 }
`

func secondUnit(t *testing.T, src string) (*Unit, []Obligation) {
	t.Helper()
	u, obs, d, stage := proveSource(filepath.Join(t.TempDir(), "p.ao"), src)
	if d != nil {
		t.Fatalf("%s: %+v", stage, d)
	}
	return u, obs
}

// answer stands in for the solver: say gives its output for the program; every `requires` can be met.
func answer(t *testing.T, say func(vpr string) string) {
	t.Helper()
	prev := viperExecFn
	t.Cleanup(func() { viperExecFn = prev })
	viperExecFn = func(path, _ string, _ ViperConfig) (string, string, int, error) {
		raw, err := os.ReadFile(path)
		if err != nil {
			return "", "", 1, err
		}
		if filepath.Base(path) == "vacuity.vpr" {
			var out []string
			for i, l := range strings.Split(string(raw), "\n") {
				if strings.Contains(l, "assert false") {
					out = append(out, "  [0] Assert might fail. Assertion false might not hold. (vacuity.vpr@"+strconv.Itoa(i+1)+".3)")
				}
			}
			return strings.Join(out, "\n"), "", 1, nil
		}
		if out := say(string(raw)); out != "" {
			return out, "", 1, nil
		}
		return "Silicon finished verification successfully (found 0 errors)", "", 0, nil
	}
}

func lineOfVpr(vpr, part string) int {
	for i, l := range strings.Split(vpr, "\n") {
		if strings.Contains(l, part) {
			return i + 1
		}
	}
	return 0
}

func secondRun(t *testing.T, u *Unit, obs []Obligation, set func(*ViperConfig)) (Cert, *ViperInfo) {
	t.Helper()
	cfg := defaultViperConfig()
	cfg.Enabled = true
	if set != nil {
		set(&cfg)
	}
	vobs, info, emitted, d := runViperVerify(u.File, cfg)
	if d != nil {
		t.Fatalf("%+v", d)
	}
	obs = applyTier2Discharge(obs, info.VerifiedFns, "viper-"+info.Backend, vobs)
	dischargeNopanic(u.File, obs, emitted, info)
	return certForWithTier2(u, obs, nil, info), info
}

func confirmedIn(c Cert) map[string]string {
	out := map[string]string{}
	for _, o := range c.Obligations {
		if builtinProved(o) {
			out[fmt.Sprintf("%s %s %d", o.Fn, o.Kind, o.Line)] = o.ConfirmedBy
		}
	}
	return out
}

// Each built-in proof is confirmed by name, or listed with the reason why not.
func TestSecondProverIsNamed(t *testing.T) {
	answer(t, func(string) string { return "" })
	u, obs := secondUnit(t, secondSrc)
	before := certForWithTier2(u, obs, nil, nil)
	for k, by := range confirmedIn(before) {
		if by != "" {
			t.Errorf("without --viper, %s is confirmed by %s", k, by)
		}
	}
	if before.TrustSummary.Unconfirmed != nil {
		t.Error("without --viper the certificate must stay as it was")
	}
	for _, how := range []struct {
		name string
		set  func(*ViperConfig)
	}{{"one run", nil}, {"function by function", func(c *ViperConfig) { c.Isolate = true }}} {
		c, _ := secondRun(t, u, obs, how.set)
		if c.Status != "proven" || c.FullyProven {
			t.Errorf("%s: status %s fully_proven %t", how.name, c.Status, c.FullyProven)
		}
		why := map[string]string{}
		for _, x := range c.TrustSummary.Unconfirmed {
			why[fmt.Sprintf("%s %s %d", x.Fn, x.Kind, x.Line)] = x.Why
		}
		want := map[string]string{"inner assert 26": whyInline, "calm nopanic 29": whyNopanic, "main requires 30": whyLeftOut}
		for k, by := range confirmedIn(c) {
			if reason := want[k]; reason != "" && (by != "" || why[k] != reason) || reason == "" && (by != "viper-silicon" || why[k] != "") {
				t.Errorf("%s: %s: confirmed by %q, why %q", how.name, k, by, why[k])
			}
		}
		if len(why) != len(want) {
			t.Errorf("%s: unconfirmed: %v", how.name, why)
		}
		report := strings.Join(trustLines(c), "\n")
		for _, part := range []string{"confirmed by a second prover: 7 (viper-silicon)", "not confirmed: calm (line 29", whyLeftOut} {
			if !strings.Contains(report, part) {
				t.Errorf("%s: the report lacks %q:\n%s", how.name, part, report)
			}
		}
	}
}

// A run that could not see everything, or a place without a check in Viper's input, confirms nothing.
func TestConfirmNeedsARealLook(t *testing.T) {
	answer(t, func(string) string { return "" })
	u, obs := secondUnit(t, secondSrc)
	_, info := secondRun(t, u, obs, nil)
	count := func(v *ViperInfo) (n int) {
		got, _ := confirm(u.File, obs, v)
		for _, o := range got {
			if o.ConfirmedBy != "" {
				n++
			}
		}
		return n
	}
	if count(info) == 0 {
		t.Fatal("a full run confirms nothing")
	}
	for name, weak := range map[string]func(*ViperInfo){
		"dropped":     func(v *ViperInfo) { v.Dropped = 1 },
		"no overflow": func(v *ViperInfo) { v.CheckOverflow = false },
		"no vacuity":  func(v *ViperInfo) { v.Vacuity = false },
		"assumptions": func(v *ViperInfo) { v.StrictAI = false },
		"failed":      func(v *ViperInfo) { v.Verdict = "failed" },
		"not asked":   func(v *ViperInfo) { v.VerifiedFns = nil },
		"not seen":    func(v *ViperInfo) { v.SetLooked(nil) },
	} {
		v := *info
		weak(&v)
		if n := count(&v); n != 0 {
			t.Errorf("%s: %d confirmed", name, n)
		}
	}
	only := *info
	onlyLooked := map[string][]ViperSourceLoc{}
	for fn, ls := range info.Looked() {
		for _, l := range ls {
			if l.Kind != "ensures" {
				onlyLooked[fn] = append(onlyLooked[fn], l)
			}
		}
	}
	only.SetLooked(onlyLooked)
	got, open := confirm(u.File, obs, &only)
	for _, o := range got {
		if o.Kind == "ensures" && o.ConfirmedBy != "" {
			t.Errorf("confirmed without a look: %+v", o)
		}
	}
	if len(open) == 0 {
		t.Error("nothing is listed as unconfirmed")
	}
}

// A failure in Viper at a place the built-in prover proved says so; other failures do not.
func TestDisputeIsSaid(t *testing.T) {
	u, _ := secondUnit(t, secondSrc)
	for _, tc := range []struct {
		name, at, text string
		disputed       bool
	}{
		{"ensures", "ensures ((res0) == (((x", "Postcondition of fn_inc might not hold. Assertion res0 == x + 1 might not hold.", true},
		{"removed check", "assert inI64(((x) + (1)))", "Assert might fail. Assertion inI64(x + 1) might not hold.", true},
		{"nopanic", "assert (2) != 0", "Assert might fail. Assertion 2 != 0 might not hold.", true},
		{"permission", "ensures ((res0) == (((x", "Postcondition of fn_inc might not hold. There might be insufficient permission to access x.", false},
		{"requires of a call", ":= fn_inc(", "The precondition of method fn_inc might not hold. Assertion i >= 0 might not hold.", true},
		{"range of an argument", ":= fn_inc(", "The precondition of method fn_inc might not hold. Assertion inI64(i) might not hold.", false},
		{"nothing proven", "method fn_calm", "Verification failed here", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			at := 0
			answer(t, func(vpr string) string {
				if at = lineOfVpr(vpr, tc.at); at == 0 {
					t.Logf("%s", vpr)
				}
				return fmt.Sprintf("Silicon found 1 error in 1s:\n  [0] %s (unit.vpr@%d.5)", tc.text, at)
			})
			cfg := defaultViperConfig()
			cfg.Enabled = true
			_, info, _, d := runViperVerify(u.File, cfg)
			if at == 0 || d == nil || d.ErrorCode != "E311_VIPER_FAILED" || len(info.Diagnostics) != 1 {
				t.Fatalf("line %d: %+v", at, d)
			}
			if got := strings.Contains(d.Message, disputeNote); got != tc.disputed || info.Diagnostics[0].Disputed != tc.disputed {
				t.Errorf("disputed=%t: %s", info.Diagnostics[0].Disputed, d.Message)
			}
		})
	}
}

// No certificate can claim more confirmation than a new run gives.
func TestConfirmationIsRechecked(t *testing.T) {
	answer(t, func(string) string { return "" })
	u, obs := secondUnit(t, secondSrc)
	c, info := secondRun(t, u, obs, nil)
	check := func(c Cert) error {
		again := buildCertFull(c.FileHash, c.Package, c.Deps, c.Obligations, c.TrustSummary, c.ProverInfo)
		raw, err := json.Marshal(again)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "c.json")
		if err := os.WriteFile(path, raw, 0o644); err != nil {
			t.Fatal(err)
		}
		return verifyCert(u, obs, path)
	}
	if err := check(c); err != nil {
		t.Fatalf("an honest certificate: %v", err)
	}
	ts := *c.TrustSummary
	ts.Unconfirmed = nil
	forged := c
	forged.TrustSummary = &ts
	if check(forged) == nil {
		t.Error("the list of unconfirmed proofs can be emptied")
	}
	forged = c
	forged.Obligations = append([]Obligation(nil), c.Obligations...)
	for i := range forged.Obligations {
		if builtinProved(forged.Obligations[i]) {
			forged.Obligations[i].ConfirmedBy = "viper-silicon"
		}
	}
	if check(forged) == nil {
		t.Error("`confirmed_by` can be added by hand")
	}
	_ = info
}

// The removed run-time checks are counted apart, and those inside inline functions stay unconfirmed.
func TestRemovedChecksAreCounted(t *testing.T) {
	answer(t, func(string) string { return "" })
	u, obs := secondUnit(t, secondSrc)
	_, info := secondRun(t, u, obs, nil)
	none, all := removedByBuiltin(u.File, obs, nil), removedByBuiltin(u.File, obs, info)
	if none.Removed == 0 || none.Confirmed != 0 || all.Removed != none.Removed {
		t.Fatalf("without Viper %+v, with it %+v", none, all)
	}
	if all.Confirmed == 0 || all.Unconfirmed["inc"] != 0 || all.Unconfirmed["main"] == 0 {
		t.Errorf("%+v", all)
	}
}

const exitRuleSrc = `package main
type P struct { lo i64 hi i64 } invariant (p) p.lo <= p.hi && p.hi < 100
func widen(mut a P, mut b P, up bool)
  requires a.hi < 50 && b.lo > 0
{
  if up {
    a.hi = a.hi + 1
    b.lo = b.lo - 1
    return
  }
  a.hi = a.hi + 2
  b.lo = b.lo - 1
}
func some() i64 {
  ps := make([]P, 2)
  return len(ps)
}
func locked(m Mutex[P]) {
  with mut p := m { p.lo = p.lo - p.lo  p.hi = 5 }
}
`

// The rule of a changed mut parameter is one Viper promise for every way out, not one per return.
func TestExitRulesAreConfirmed(t *testing.T) {
	answer(t, func(string) string { return "" })
	u, obs := secondUnit(t, exitRuleSrc)
	c, info := secondRun(t, u, obs, nil)
	rules := 0
	for _, o := range c.Obligations {
		if o.Kind == "struct_invariant" {
			if rules++; !builtinProved(o) || o.ConfirmedBy == "" {
				t.Errorf("%s line %d: status %s solver %q confirmed by %q", o.Fn, o.Line, o.Status, o.Solver, o.ConfirmedBy)
			}
		}
	}
	if rules != 6 { // two ways out with two values each, the zero value of `make`, and the unlock
		t.Errorf("%d struct rules, want 6", rules)
	}
	if r := removedByBuiltin(u.File, obs, info); r.Removed == 0 || r.Confirmed != r.Removed {
		t.Errorf("removed %d, confirmed %d %v", r.Removed, r.Confirmed, r.Unconfirmed)
	}
	// One of the two Viper promises gone: neither value is known to be covered.
	ls := info.Looked()["widen"]
	for i, l := range ls {
		if l.Kind == "exit_rule" {
			info.Looked()["widen"] = append(ls[:i:i], ls[i+1:]...)
			break
		}
	}
	got, _ := confirm(u.File, obs, info)
	for _, o := range got {
		if o.Fn == "widen" && o.Kind == "struct_invariant" && o.ConfirmedBy != "" {
			t.Errorf("line %d: confirmed although one promise is missing", o.Line)
		}
	}
}

// A failing exit rule is a disagreement, and is reported at the function.
func TestExitRuleDispute(t *testing.T) {
	u, _ := secondUnit(t, exitRuleSrc)
	answer(t, func(vpr string) string {
		return fmt.Sprintf("Silicon found 1 errors:\n  [0] Postcondition of fn_widen might not hold. Assertion __aion_inv_P(a_out) might not hold. (unit.vpr@%d.3)",
			lineOfVpr(vpr, "ensures __aion_inv_P(a_out"))
	})
	cfg := defaultViperConfig()
	cfg.Enabled = true
	_, _, _, d := runViperVerify(u.File, cfg)
	if d == nil || !strings.Contains(d.Message, disputeNote) || d.Span.Line != 3 {
		t.Errorf("want a disagreement at line 3, got %+v", d)
	}
}

// A `with mut` block left by `return` is checked there; Viper's answer must not count for its other end.
func TestWithEndsAreToldApart(t *testing.T) {
	src := `package main
type P struct { lo i64 hi i64 } invariant (p) p.lo <= p.hi
func f(i i64, k i64) i64 {
  var p = P{lo: 1, hi: 2}
  with mut e := p {
    e.hi = k
    if i > 4 { return 6 }
    e.lo = 7
    e.hi = 9
  }
  return p.hi
}
`
	u, _ := secondUnit(t, src)
	for _, tc := range []struct {
		nth, line int
		disputed  bool
	}{{0, 7, false}, {1, 5, true}} {
		answer(t, func(vpr string) string {
			seen := 0
			for i, l := range strings.Split(vpr, "\n") {
				if strings.Contains(l, "assert __aion_inv_P(e") {
					if seen == tc.nth {
						return fmt.Sprintf("Silicon found 1 errors:\n  [0] Assert might fail. Assertion __aion_inv_P(e) might not hold. (unit.vpr@%d.3)", i+1)
					}
					seen++
				}
			}
			t.Fatalf("no check %d in:\n%s", tc.nth, vpr)
			return ""
		})
		cfg := defaultViperConfig()
		cfg.Enabled = true
		_, _, _, d := runViperVerify(u.File, cfg)
		if d == nil || d.Span.Line != tc.line || strings.Contains(d.Message, disputeNote) != tc.disputed {
			t.Errorf("end %d: want line %d, disputed %t; got %+v", tc.nth, tc.line, tc.disputed, d)
		}
	}
}
