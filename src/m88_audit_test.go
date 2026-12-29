package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeAuditFixture(t *testing.T, name, content string) string {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestM88AuditJSONSchemaAndDeterminism(t *testing.T) {
	src := `package main

@derive(Json, Debug)
type Item struct {
	id  i64
	tag str
} invariant (x) x.id > 0

func sum_rev(xs []i64) i64
	requires len(xs) <= 100
	ensures result >= 0
{
	var acc i64 = 0
	var i i64 = len(xs) - 1
	for i >= 0
		invariant acc >= 0
	{
		v := xs[i]
		if v >= 0 && v <= 100 && acc <= 100000 {
			acc = acc + v
		}
		i = i - 1
	}
	return acc
}

func main(o OS) i64 {
	io := o.io()
	var it Item = Item{id: 1, tag: "ok"}
	var xs []i64 = make([]i64, 2)
	xs[0] = 3
	xs[1] = 4
	_ = io.println(it.to_json() + ":" + i64_to_str(sum_rev(xs)))
	return 0
}
`
	p := writeAuditFixture(t, "clean.ao", src)
	opts := AuditOpts{
		JSON:               true,
		StrictCaps:         true,
		RequireProven:      true,
		RequireTerminating: false, // io.println may block externally
		ForbidExtern:       "non-std",
		ForbidCaps:         []string{"Net", "Dir"},
	}
	rep1, code1, err1 := runAudit(p, opts)
	if code1 != 0 || err1 != "" || rep1 == nil || !rep1.Pass {
		t.Fatalf("expected clean audit pass, got code=%d err=%q rep=%+v", code1, err1, rep1)
	}
	rep2, code2, _ := runAudit(p, opts)
	if code2 != 0 || rep2 == nil {
		t.Fatalf("second audit failed: code=%d", code2)
	}
	b1, err := json.Marshal(rep1)
	if err != nil {
		t.Fatal(err)
	}
	b2, _ := json.Marshal(rep2)
	if string(b1) != string(b2) {
		t.Fatalf("audit JSON must be deterministic:\n1: %s\n2: %s", b1, b2)
	}
	// Verify no `null` slices leak into JSON schema.
	if strings.Contains(string(b1), ":null") {
		t.Fatalf("audit JSON must emit [] instead of null: %s", string(b1))
	}
	if rep1.SchemaVersion != 1 {
		t.Fatalf("expected schema_version=1, got %d", rep1.SchemaVersion)
	}
	if rep1.Proof.Status != "proven" || rep1.Proof.ObligationsTotal == 0 {
		t.Fatalf("expected non-vacuous proven status, got %+v", rep1.Proof)
	}
	if len(rep1.Derives) != 1 || rep1.Derives[0].TypeName != "Item" {
		t.Fatalf("expected 1 derive entry for Item, got %+v", rep1.Derives)
	}
	if !rep1.Capabilities.Complete {
		t.Fatalf("expected complete capability graph, got unresolved=%v", rep1.Capabilities.UnresolvedCalls)
	}
	// Declared/reachable must include OS (from main(o OS)) and NOT Net or Dir.
	hasOS := false
	for _, c := range rep1.Capabilities.Reachable {
		if c == "OS" {
			hasOS = true
		}
		if c == "Net" || c == "Dir" {
			t.Fatalf("unexpected forbidden cap %q in reachable=%v", c, rep1.Capabilities.Reachable)
		}
	}
	if !hasOS {
		t.Fatalf("expected OS in reachable caps, got %v", rep1.Capabilities.Reachable)
	}
	if rep1.Elisions.TotalElided() == 0 {
		t.Fatalf("expected non-zero elided checks, got %+v", rep1.Elisions)
	}
}

func TestM88AuditPolicyFailureFixtures(t *testing.T) {
	// 1. Vacuous file (0 obligations) MUST NOT pass --require-proven!
	t.Run("require_proven_rejects_vacuous_no_obligations", func(t *testing.T) {
		p := writeAuditFixture(t, "vacuous.ao", `package main
func id(x i64) i64 { return x }
func main() i64 { return id(0) }
`)
		rep, code, errMsg := runAudit(p, AuditOpts{RequireProven: true})
		if code != 1 || errMsg != "" || rep == nil || rep.Pass {
			t.Fatalf("expected policy violation (code=1) on vacuous file, got code=%d err=%q rep=%+v", code, errMsg, rep)
		}
		if rep.Proof.Status != "no_obligations" {
			t.Fatalf("expected status=no_obligations, got %q", rep.Proof.Status)
		}
	})

	// 2. Non-terminating loop MUST fail --require-terminating!
	t.Run("require_terminating_rejects_unbounded_loop", func(t *testing.T) {
		p := writeAuditFixture(t, "loop.ao", `package main
func spin(x i64) i64
	requires x >= 0
	ensures result >= 0
{
	var i i64 = x
	for i >= 0 {
		if i == 0 {
			break
		}
	}
	return i
}
`)
		rep, code, _ := runAudit(p, AuditOpts{RequireTerminating: true})
		if code != 1 || rep == nil || rep.Pass || len(rep.Proof.NotShownToEnd) == 0 {
			t.Fatalf("expected --require-terminating failure, got code=%d rep=%+v", code, rep)
		}
	})

	// 3. Ambient print_str MUST fail --strict-caps while STILL emitting the full audit report!
	t.Run("strict_caps_reports_violation_without_suppressing_report", func(t *testing.T) {
		p := writeAuditFixture(t, "ambient.ao", `package main
func main() i64 {
	print_str("ambient\n")
	return 0
}
`)
		rep, code, _ := runAudit(p, AuditOpts{StrictCaps: true})
		if code != 1 || rep == nil || rep.Pass {
			t.Fatalf("expected strict-caps policy violation with full report, got code=%d rep=%+v", code, rep)
		}
		if len(rep.Capabilities.AmbientEffects) == 0 {
			t.Fatalf("expected ambient_effects to list print_str, got %+v", rep.Capabilities)
		}
		if len(rep.PolicyViolations) == 0 || !strings.Contains(rep.PolicyViolations[0], "strict-caps") {
			t.Fatalf("expected strict-caps violation, got %v", rep.PolicyViolations)
		}
	})

	// 4. --forbid-caps MUST fail when capability is present AND when a hidden closure makes graph incomplete!
	t.Run("forbid_caps_rejects_direct_and_incomplete_closure", func(t *testing.T) {
		pDirect := writeAuditFixture(t, "direct_net.ao", `package main
func use_net(n Net) i64 {
	_ = n
	return 0
}
func main(o OS) i64 {
	return use_net(o.net())
}
`)
		rep1, code1, _ := runAudit(pDirect, AuditOpts{ForbidCaps: []string{"Net"}})
		if code1 != 1 || rep1 == nil || rep1.Pass {
			t.Fatalf("expected --forbid-caps Net to fail on direct Net usage, got code=%d rep=%+v", code1, rep1)
		}

		// Closure parameter hides dynamic target -> complete=false -> --forbid-caps Net MUST fail!
		pClosure := writeAuditFixture(t, "hidden_closure.ao", `package main
func run_cb(job func() i64) i64 {
	return job()
}
func main() i64 {
	return run_cb(func() i64 { return 1 })
}
`)
		rep2, code2, _ := runAudit(pClosure, AuditOpts{ForbidCaps: []string{"Net"}})
		if code2 != 1 || rep2 == nil || rep2.Pass {
			t.Fatalf("expected --forbid-caps Net to fail when capability graph is incomplete, got code=%d rep=%+v", code2, rep2)
		}
		if rep2.Capabilities.Complete || len(rep2.Capabilities.UnresolvedCalls) == 0 {
			t.Fatalf("expected complete=false and unresolved_calls populated, got %+v", rep2.Capabilities)
		}
	})

	// 5. --forbid-extern rejects user extern "C" declarations!
	t.Run("forbid_extern_rejects_user_extern", func(t *testing.T) {
		p := writeAuditFixture(t, "ffi.ao", `package main
extern "C" func puts(s str) i64
func main() i64 {
	return puts("hi")
}
`)
		rep, code, _ := runAudit(p, AuditOpts{ForbidExtern: "non-std"})
		if code != 1 || rep == nil || rep.Pass {
			t.Fatalf("expected --forbid-extern to reject user extern, got code=%d rep=%+v", code, rep)
		}
		if len(rep.Externs) != 1 || rep.Externs[0].Origin != "user" {
			t.Fatalf("expected 1 user extern, got %+v", rep.Externs)
		}
	})

	// 6. Syntax/parse error MUST exit code 2 (could not audit), NOT 1!
	t.Run("broken_source_exits_2", func(t *testing.T) {
		p := writeAuditFixture(t, "broken.ao", `package main
func broken( { return
`)
		rep, code, errMsg := runAudit(p, AuditOpts{})
		if code != 2 || rep != nil || errMsg == "" {
			t.Fatalf("expected exit code 2 on broken source, got code=%d err=%q rep=%+v", code, errMsg, rep)
		}
	})
}

func TestM88AuditElisionParityWithBuild(t *testing.T) {
	src := `package main

func dot(xs []i64) i64
	requires len(xs) <= 100
{
	var acc i64 = 0
	var i i64 = 0
	for i < len(xs) {
		v := xs[i]
		if v >= 0 && v <= 100 && acc >= 0 && acc <= 100000 {
			acc = acc + v
		}
		i = i + 1
	}
	return acc
}

func main() i64 {
	var xs []i64 = make([]i64, 3)
	xs[0] = 1
	xs[1] = 2
	xs[2] = 3
	return dot(xs)
}
`
	p := writeAuditFixture(t, "elision_parity.ao", src)
	rep, code, errMsg := runAudit(p, AuditOpts{})
	if code != 0 || errMsg != "" || rep == nil {
		t.Fatalf("audit failed: code=%d err=%q", code, errMsg)
	}
	_, _, exitCode, buildStats := compileAndRunAion(t, src, false)
	if exitCode != 6 {
		t.Fatalf("expected exit code 6, got %d", exitCode)
	}
	if rep.Elisions != buildStats {
		t.Fatalf("audit elision stats diverged from buildNative:\naudit: %+v\nbuild: %+v", rep.Elisions, buildStats)
	}
}

func TestM88AuditSecretInventoryAndEndToEndPipeline(t *testing.T) {
	// Verify @secret + declassify inventory.
	secretSrc := `package main
func reveal(@secret tok i64) i64 {
	return declassify(tok)
}
func main() i64 { return reveal(42) }
`
	p := writeAuditFixture(t, "sec.ao", secretSrc)
	rep, code, errMsg := runAudit(p, AuditOpts{})
	if code != 0 || errMsg != "" || rep == nil {
		t.Fatalf("secret audit failed: code=%d err=%q", code, errMsg)
	}
	hasParam, hasDeclass := false, false
	for _, s := range rep.Secrets {
		if s.Kind == "param" {
			hasParam = true
		}
		if s.Kind == "declassify" {
			hasDeclass = true
		}
	}
	if !hasParam || !hasDeclass {
		t.Fatalf("expected param and declassify in secrets inventory, got %+v", rep.Secrets)
	}

	// Verify end-to-end M88 integration gate passes strict-caps audit + compiles & runs cleanly!
	gatePath := filepath.Join("..", "eval", "tests", "pass_93_m88_audit_and_pipeline.ao")
	gateRep, gateCode, gateErr := runAudit(gatePath, AuditOpts{
		StrictCaps:    true,
		RequireProven: true,
		ForbidExtern:  "non-std",
	})
	if gateCode != 0 || gateErr != "" || gateRep == nil || !gateRep.Pass {
		t.Fatalf("pass_93 audit failed: code=%d err=%q rep=%+v", gateCode, gateErr, gateRep)
	}
	if len(gateRep.Derives) != 1 || gateRep.Derives[0].TypeName != "JobSpec" {
		t.Fatalf("expected JobSpec derive in pass_93 audit, got %+v", gateRep.Derives)
	}
}

func TestM88AuditSecurityHardeningRegressions(t *testing.T) {
	// 1. Local closure shadowing a harmless global function MUST mark unresolved_calls and fail --forbid-caps.
	t.Run("local_closure_shadows_global_fails_forbid_caps", func(t *testing.T) {
		p := writeAuditFixture(t, "shadow.ao", `package main
func helper() i64 { return 0 }
func run(helper func() i64) i64 {
	return helper()
}
func main() i64 {
	return run(func() i64 { return 1 })
}
`)
		rep, code, errMsg := runAudit(p, AuditOpts{ForbidCaps: []string{"Net"}})
		if code != 1 || errMsg != "" || rep == nil || rep.Pass {
			t.Fatalf("expected --forbid-caps Net failure on local shadowing closure, got code=%d err=%q rep=%+v", code, errMsg, rep)
		}
		if rep.Capabilities.Complete || len(rep.Capabilities.UnresolvedCalls) == 0 {
			t.Fatalf("expected complete=false and unresolved_calls populated, got %+v", rep.Capabilities)
		}
	})

	// 2. Ambient impure builtin MUST fail --forbid-caps even without --strict-caps.
	t.Run("ambient_builtin_fails_forbid_caps", func(t *testing.T) {
		p := writeAuditFixture(t, "ambient_forbid.ao", `package main
func main() i64 {
	print_str("hi\n")
	return 0
}
`)
		rep, code, errMsg := runAudit(p, AuditOpts{ForbidCaps: []string{"Net"}})
		if code != 1 || errMsg != "" || rep == nil || rep.Pass {
			t.Fatalf("expected --forbid-caps Net failure on ambient print_str, got code=%d err=%q rep=%+v", code, errMsg, rep)
		}
		if len(rep.Capabilities.AmbientEffects) == 0 {
			t.Fatalf("expected print_str in ambient_effects, got %+v", rep.Capabilities)
		}
	})

	// 3. Function value passed as an argument MUST propagate its capabilities into caller reachability.
	t.Run("fn_value_arg_propagates_caps", func(t *testing.T) {
		p := writeAuditFixture(t, "fn_arg.ao", `package main
func use_net(n Net) i64 {
	_ = n
	return 0
}
func apply(f func(Net) i64, n Net) i64 {
	return f(n)
}
func main(o OS) i64 {
	return apply(use_net, o.net())
}
`)
		rep, code, errMsg := runAudit(p, AuditOpts{ForbidCaps: []string{"Net"}})
		if code != 1 || errMsg != "" || rep == nil || rep.Pass {
			t.Fatalf("expected --forbid-caps Net failure on fn value arg, got code=%d err=%q rep=%+v", code, errMsg, rep)
		}
		hasNet := false
		for _, c := range rep.Capabilities.Reachable {
			if c == "Net" {
				hasNet = true
			}
		}
		if !hasNet {
			t.Fatalf("expected Net in reachable caps, got %+v", rep.Capabilities)
		}
	})

	// 4. Exported function in a package with main() MUST be treated as an entrypoint root.
	t.Run("exported_root_alongside_main_checked_by_forbid_caps", func(t *testing.T) {
		p := writeAuditFixture(t, "exported_root.ao", `package main
func ExposedNet(n Net) i64 {
	_ = n
	return 0
}
func main() i64 {
	return 0
}
`)
		rep, code, errMsg := runAudit(p, AuditOpts{ForbidCaps: []string{"Net"}})
		if code != 1 || errMsg != "" || rep == nil || rep.Pass {
			t.Fatalf("expected --forbid-caps Net failure on exported root, got code=%d err=%q rep=%+v", code, errMsg, rep)
		}
		hasNet := false
		for _, c := range rep.Capabilities.Reachable {
			if c == "Net" {
				hasNet = true
			}
		}
		if !hasNet {
			t.Fatalf("expected Net in reachable caps from ExposedNet, got %+v", rep.Capabilities)
		}
	})

	// 5. Reachable extern "C" call MUST mark unresolved_calls (incomplete graph) and fail --forbid-caps.
	t.Run("reachable_extern_call_fails_forbid_caps", func(t *testing.T) {
		p := writeAuditFixture(t, "extern_caps.ao", `package main
extern "C" func puts(s str) i64
func main() i64 {
	return puts("hi")
}
`)
		rep, code, errMsg := runAudit(p, AuditOpts{ForbidCaps: []string{"Net"}})
		if code != 1 || errMsg != "" || rep == nil || rep.Pass {
			t.Fatalf("expected --forbid-caps Net failure on reachable extern call, got code=%d err=%q rep=%+v", code, errMsg, rep)
		}
		if rep.Capabilities.Complete || len(rep.Capabilities.UnresolvedCalls) == 0 {
			t.Fatalf("expected complete=false on extern call, got %+v", rep.Capabilities)
		}
	})
}

func TestM88AuditViperDischargesGhostSeqSum(t *testing.T) {
	if why := noLiveSilicon(); why != "" {
		t.Skip(why)
	}
	src := `package main

@pure ghost func seq_sum(xs []i64, hi i64) i64
	requires hi >= 0 && hi <= len(xs)
	decreases hi
{
	if hi == 0 {
		return 0
	}
	return seq_sum(xs, hi - 1) + xs[hi - 1]
}

lemma lemma_sum_update(a []i64, b []i64, idx i64, hi i64)
	requires len(a) == len(b)
	requires idx >= 0 && idx < len(a)
	requires hi >= 0 && hi <= len(a)
	requires forall k: i64 where k >= 0 && k < len(a) && k != idx: b[k] == a[k]
	ensures hi <= idx ==> seq_sum(b, hi) == seq_sum(a, hi)
	ensures hi > idx ==> seq_sum(b, hi) == seq_sum(a, hi) + b[idx] - a[idx]
	decreases hi
{
	if hi > 0 {
		lemma_sum_update(a, b, idx, hi - 1)
	}
}

func transfer(mut bals []i64, s i64, d i64, amt i64) i64
	requires len(bals) >= 2
	requires s >= 0 && s < len(bals) && d >= 0 && d < len(bals) && s != d
	requires amt > 0 && amt <= 1000
	requires bals[s] >= amt && bals[s] <= 1000000 && bals[d] >= 0 && bals[d] <= 1000000 - amt
	ensures len(bals) == len(old(bals))
	ensures seq_sum(bals, len(bals)) == seq_sum(old(bals), len(old(bals)))
{
	ghost var before []i64 = bals
	bals[s] = bals[s] - amt
	ghost var mid []i64 = bals
	ghost {
		lemma_sum_update(before, mid, s, len(bals))
	}
	bals[d] = bals[d] + amt
	ghost {
		lemma_sum_update(mid, bals, d, len(bals))
		proof_assert(seq_sum(bals, len(bals)) == seq_sum(before, len(before)))
	}
	return amt
}

func main() i64 {
	return 0
}
`
	p := writeAuditFixture(t, "ghost_sum.ao", src)
	rep, code, errMsg := runAudit(p, AuditOpts{
		StrictCaps:         true,
		Viper:              true,
		NoViperDaemon:      true,
		RequireProven:      true,
		RequireTerminating: true,
		ForbidExtern:       "all",
		ForbidCaps:         []string{"OS", "Dir", "Net", "Clock", "Rand", "Spawn", "IO", "GPU", "Exec"},
	})
	if code != 0 || errMsg != "" || rep == nil || !rep.Pass {
		t.Fatalf("expected audit --viper --require-proven PASS on ghost seq_sum, got code=%d err=%q rep=%+v", code, errMsg, rep)
	}
	if rep.Proof.Status != "proven" || rep.Proof.Unknown != 0 || rep.Proof.Viper == 0 {
		t.Fatalf("expected status=proven unknown=0 viper>0, got %+v", rep.Proof)
	}
}
