package main

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"
)

func TestZ3SolverPath(t *testing.T) {
	if smtInt(math.MinInt64) != "(- 9223372036854775808)" {
		t.Fatalf("smtInt(MinInt64) = %q, want (- 9223372036854775808)", smtInt(math.MinInt64))
	}

	z3 := findZ3Binary()
	if z3 == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("z3 binary not found in CI environment; Task 1.7 requires Z3 in CI")
		}
		t.Skip("z3 not installed locally; skipping Z3 solver path test")
	}

	// 1. Direct Z3 check: proven (unsat) on 3-variable LIA system.
	// a + b >= 10, b + c >= 10, a + c >= 10 |= a + b + c >= 15
	facts := []cons{
		{L: lin{c: map[string]int64{"a": 1, "b": 1}, k: -10}, op: ">="},
		{L: lin{c: map[string]int64{"b": 1, "c": 1}, k: -10}, op: ">="},
		{L: lin{c: map[string]int64{"a": 1, "c": 1}, k: -10}, op: ">="},
	}
	targetTrue := cons{L: lin{c: map[string]int64{"a": 1, "b": 1, "c": 1}, k: -15}, op: ">="}
	proven, refuted, cex, used := tryZ3Check(box{}, facts, targetTrue)
	if !used || !proven || refuted {
		t.Fatalf("expected Z3 to prove 3-var LIA obligation, got proven=%v refuted=%v used=%v cex=%v", proven, refuted, used, cex)
	}

	// 2. Direct Z3 check: refuted (sat + counterexample) on false strengthening (>= 16).
	targetFalse := cons{L: lin{c: map[string]int64{"a": 1, "b": 1, "c": 1}, k: -16}, op: ">="}
	proven, refuted, cex, used = tryZ3Check(box{}, facts, targetFalse)
	if !used || proven || !refuted || len(cex) == 0 {
		t.Fatalf("expected Z3 to refute a+b+c>=16 with counterexample, got proven=%v refuted=%v used=%v cex=%v", proven, refuted, used, cex)
	}

	// 3. End-to-end Aion program: proveFile exercises Z3 on eval/tests/pass_prover_1_7_z3.ao.
	srcPath := filepath.Join("..", "eval", "tests", "pass_prover_1_7_z3.ao")
	u, diag, err := loadUnit(srcPath, nil)
	if err != nil || diag != nil {
		t.Fatalf("loadUnit failed: err=%v diag=%+v", err, diag)
	}
	if cd := checkFile(u.File); cd != nil {
		t.Fatalf("check failed: %+v", cd)
	}
	obs, proveDiag := proveFile(u.File)
	if proveDiag != nil {
		t.Fatalf("prove failed: %+v", proveDiag)
	}
	rawCert := makeCert(u, obs)
	var cert Cert
	if err := json.Unmarshal(rawCert, &cert); err != nil {
		t.Fatalf("unmarshal cert: %v", err)
	}
	pi := computeProverInfo(obs, nil)
	if !pi.Z3Available {
		t.Fatalf("expected ProverInfo.Z3Available=true")
	}
	if cert.Status != "proven" {
		t.Fatalf("expected cert status proven, got %q (obs=%+v)", cert.Status, obs)
	}
	if pi.ObligationsZ3 == 0 {
		t.Fatalf("expected at least 1 obligation solved by Z3, got 0 (prover=%+v, obs=%+v)", pi, obs)
	}
	t.Logf("Z3 solver verified: path=%s status=%s builtin=%d z3=%d", pi.Z3Path, cert.Status, pi.ObligationsBuiltin, pi.ObligationsZ3)
}
