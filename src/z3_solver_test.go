package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestZ3SolverPath(t *testing.T) {
	z3 := findZ3Binary()
	if z3 == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("z3 binary not found in CI environment; Task 1.7 requires Z3 in CI")
		}
		t.Skip("z3 not installed locally; skipping Z3 solver path test")
	}

	// End-to-end Aion program: proveFile exercises Z3 on eval/tests/pass_prover_1_7_z3.ao.
	// (Direct smtInt / tryZ3Check unit checks live in internal/prover/prover_test.go.)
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
