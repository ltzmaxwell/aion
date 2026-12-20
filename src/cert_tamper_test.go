package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Task 1.6: Certificates — an edited .cert.json or a changed dependency source
// must be rejected by both verifyCert (verify-cert) and loadUnit (--dep-cert).
func TestCertificateTamperAndDepSourceChangeRejected(t *testing.T) {
	td := t.TempDir()
	depDir := filepath.Join(td, "dep")
	midDir := filepath.Join(td, "mid")
	if err := os.MkdirAll(depDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(midDir, 0o755); err != nil {
		t.Fatal(err)
	}

	depSrc := `package dep
func add1(x i64) i64
	requires x >= 0 && x <= 1000
	ensures  result == x + 1
{
	return x + 1
}
`
	midSrc := `package mid
import "../dep"
func add2(x i64) i64
	requires x >= 0 && x <= 999
	ensures  result == x + 2
{
	return dep.add1(dep.add1(x))
}
`
	mainSrc := `package main
import "./mid"
func main() i64 {
	return mid.add2(5)
}
`
	depFile := filepath.Join(depDir, "dep.ao")
	midFile := filepath.Join(midDir, "mid.ao")
	mainFile := filepath.Join(td, "main.ao")
	_ = os.WriteFile(depFile, []byte(depSrc), 0o644)
	_ = os.WriteFile(midFile, []byte(midSrc), 0o644)
	_ = os.WriteFile(mainFile, []byte(mainSrc), 0o644)

	emit := func(target string, deps []string, outPath string) (*Unit, []Obligation, Cert) {
		t.Helper()
		u, d, err := loadUnit(target, deps)
		if err != nil || d != nil {
			t.Fatalf("loadUnit(%s): err=%v diag=%+v", target, err, d)
		}
		if cd := checkFile(u.File); cd != nil {
			t.Fatalf("checkFile(%s): %+v", target, cd)
		}
		obs, pd := proveFile(u.File)
		if pd != nil {
			t.Fatalf("proveFile(%s): %+v", target, pd)
		}
		raw := makeCert(u, obs)
		if err := os.WriteFile(outPath, raw, 0o644); err != nil {
			t.Fatal(err)
		}
		var c Cert
		if err := json.Unmarshal(raw, &c); err != nil {
			t.Fatal(err)
		}
		return u, obs, c
	}

	depCertPath := filepath.Join(td, "dep.cert.json")
	midCertPath := filepath.Join(td, "mid.cert.json")
	uDep, obsDep, origDepCert := emit(depDir, nil, depCertPath)
	uMid, obsMid, origMidCert := emit(midDir, []string{depCertPath}, midCertPath)

	// Baseline: valid certs pass verify-cert and --dep-cert.
	if err := verifyCert(uDep, obsDep, depCertPath); err != nil {
		t.Fatalf("valid dep cert failed verifyCert: %v", err)
	}
	if err := verifyCert(uMid, obsMid, midCertPath); err != nil {
		t.Fatalf("valid mid cert failed verifyCert: %v", err)
	}
	if _, d, err := loadUnit(mainFile, []string{depCertPath, midCertPath}); err != nil || d != nil {
		t.Fatalf("valid --dep-cert consumer failed: err=%v diag=%+v", err, d)
	}

	// 1. Editing .cert.json fields (cert_hash, file_hash, status, obligations, deps, syntax)
	// must be rejected by BOTH verify-cert and --dep-cert.
	writeCert := func(p string, c Cert) {
		b, _ := json.MarshalIndent(c, "", "  ")
		_ = os.WriteFile(p, b, 0o644)
	}

	tamperCases := []struct {
		name   string
		mutate func(c *Cert)
	}{
		{"edited_cert_hash", func(c *Cert) { c.CertHash = "sha256:deadbeef" }},
		{"edited_file_hash", func(c *Cert) { c.FileHash = "sha256:00000000" }},
		{"edited_status", func(c *Cert) { c.Status = "partial" }},
		{"edited_obligation_formula", func(c *Cert) {
			if len(c.Obligations) > 0 {
				c.Obligations[0].Formula = "TAMPERED_FORMULA"
			}
		}},
		{"rehashed_omitted_obligations", func(c *Cert) {
			*c = buildCert(c.FileHash, c.Package, c.Deps, nil)
		}},
	}
	for _, tc := range tamperCases {
		t.Run("tamper_"+tc.name, func(t *testing.T) {
			bad := origDepCert
			bad.Obligations = append([]Obligation(nil), origDepCert.Obligations...)
			tc.mutate(&bad)
			badPath := filepath.Join(td, "bad_"+tc.name+".cert.json")
			writeCert(badPath, bad)

			if err := verifyCert(uDep, obsDep, badPath); err == nil {
				t.Fatalf("verifyCert accepted tampered cert (%s)", tc.name)
			}
			_, d, err := loadUnit(midDir, []string{badPath})
			if err == nil && d == nil {
				t.Fatalf("loadUnit (--dep-cert) accepted tampered cert (%s)", tc.name)
			}
		})
	}

	// Corrupted JSON must be rejected by both.
	t.Run("corrupted_json", func(t *testing.T) {
		corruptPath := filepath.Join(td, "corrupt.cert.json")
		_ = os.WriteFile(corruptPath, []byte("{not valid json"), 0o644)
		if err := verifyCert(uDep, obsDep, corruptPath); err == nil {
			t.Fatalf("verifyCert accepted corrupt JSON")
		}
		if _, d, err := loadUnit(midDir, []string{corruptPath}); err == nil && d == nil {
			t.Fatalf("loadUnit (--dep-cert) accepted corrupt JSON")
		}
	})

	// Tampered deps entry in mid.cert.json must be rejected by both verifyCert and --dep-cert.
	t.Run("tamper_mid_deps", func(t *testing.T) {
		badMid := origMidCert
		badMid.Deps = []Dep{{Package: "dep", CertHash: "sha256:11112222"}}
		badMid = buildCert(badMid.FileHash, badMid.Package, badMid.Deps, badMid.Obligations)
		badMidPath := filepath.Join(td, "bad_mid_deps.cert.json")
		writeCert(badMidPath, badMid)

		if err := verifyCert(uMid, obsMid, badMidPath); err == nil {
			t.Fatalf("verifyCert accepted tampered deps in mid.cert.json")
		}
		_, d, err := loadUnit(mainFile, []string{depCertPath, badMidPath})
		if err == nil && d == nil {
			t.Fatalf("loadUnit (--dep-cert) accepted tampered deps in mid.cert.json")
		}
	})

	// 2. Changing dependency source file must reject old dep cert in BOTH verify-cert and --dep-cert,
	// and re-emitting dep.cert.json must also invalidate stale mid.cert.json via transitive dep hash!
	t.Run("changed_dep_source", func(t *testing.T) {
		modifiedDep := strings.Replace(depSrc, "return x + 1", "return x + 1 // edited", 1)
		_ = os.WriteFile(depFile, []byte(modifiedDep), 0o644)
		defer func() { _ = os.WriteFile(depFile, []byte(depSrc), 0o644) }()

		// verify-cert on changed dep source with old dep.cert.json must fail (E303_CERT_STALE).
		uDepNew, d, err := loadUnit(depDir, nil)
		if err != nil || d != nil {
			t.Fatalf("reload modified dep: err=%v diag=%+v", err, d)
		}
		if cd := checkAndLower(uDepNew.File); cd != nil {
			t.Fatalf("check modified dep: %+v", cd)
		}
		obsDepNew, pd := proveFile(uDepNew.File)
		if pd != nil {
			t.Fatalf("reprove modified dep: %+v", pd)
		}
		if err := verifyCert(uDepNew, obsDepNew, depCertPath); err == nil || !strings.Contains(err.Error(), "E303_CERT_STALE") {
			t.Fatalf("verifyCert should reject changed source with E303_CERT_STALE, got: %v", err)
		}

		// --dep-cert consumer (mid) using old dep.cert.json must fail with E303_CERT_STALE.
		_, dMid, errMid := loadUnit(midDir, []string{depCertPath})
		if errMid == nil && (dMid == nil || dMid.ErrorCode != "E303_CERT_STALE") {
			t.Fatalf("loadUnit(mid) should reject stale dep.cert.json with E303_CERT_STALE, got err=%v diag=%+v", errMid, dMid)
		}

		// Even after re-certifying dep, main using old mid.cert.json must fail with E303_CERT_STALE
		// because mid.cert.json still pins the old dep cert_hash!
		newDepCertPath := filepath.Join(td, "dep_new.cert.json")
		_ = os.WriteFile(newDepCertPath, makeCert(uDepNew, obsDepNew), 0o644)
		_, dMain, errMain := loadUnit(mainFile, []string{newDepCertPath, midCertPath})
		if errMain == nil && (dMain == nil || dMain.ErrorCode != "E303_CERT_STALE") {
			t.Fatalf("loadUnit(main) should reject stale transitive mid.cert.json with E303_CERT_STALE, got err=%v diag=%+v", errMain, dMain)
		}
	})
}
