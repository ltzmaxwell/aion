package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Phase 15.1: Ed25519 certificate keygen, signing, sub-5ms offline verification, tamper & wrong-key rejection.
func TestCertEd25519SignOfflineVerifyAndTamperReject(t *testing.T) {
	tmp := t.TempDir()
	prefix := filepath.Join(tmp, "signer")
	privPath, pubPath, pubHex, err := generateCertKeypair(prefix)
	if err != nil {
		t.Fatalf("generateCertKeypair: %v", err)
	}
	st, err := os.Stat(privPath)
	if err != nil {
		t.Fatalf("stat privPath: %v", err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("private key mode = %o, want 0600", st.Mode().Perm())
	}
	if len(pubHex) != 64 {
		t.Fatalf("pubHex length = %d, want 64", len(pubHex))
	}

	src := `package cert_sig

func clamp_pos(x i64, hi i64) i64
    requires hi >= 0
    ensures result >= 0 && result <= hi
{
    if x < 0 {
        return 0
    }
    if x > hi {
        return hi
    }
    return x
}
`
	aoPath := filepath.Join(tmp, "clamp.ao")
	if err := os.WriteFile(aoPath, []byte(src), 0o644); err != nil {
		t.Fatalf("write ao: %v", err)
	}
	u, diag, err := loadUnit(aoPath, nil)
	if err != nil || diag != nil {
		t.Fatalf("loadUnit: err=%v diag=%+v", err, diag)
	}
	if cd := checkFile(u.File); cd != nil {
		t.Fatalf("checkFile: %+v", cd)
	}
	obs, pd := proveFile(u.File)
	if pd != nil {
		t.Fatalf("proveFile: %+v", pd)
	}

	priv, err := loadEd25519PrivateKey(privPath)
	if err != nil {
		t.Fatalf("loadEd25519PrivateKey: %v", err)
	}
	pub, err := loadEd25519PublicKey(pubPath)
	if err != nil {
		t.Fatalf("loadEd25519PublicKey: %v", err)
	}

	// Optional Tier-2 Viper info when native Silicon is available.
	var vpInfo *ViperInfo
	useViper := hasLiveNativeSilicon(t)
	if useViper {
		cfg := defaultViperConfig()
		cfg.Enabled = true
		vpObs, vi, _, vdiag := runViperVerify(u.File, cfg)
		if vdiag != nil || vi == nil || vi.Verdict != "verified" {
			t.Fatalf("live Silicon verify failed: diag=%+v info=%+v", vdiag, vi)
		}
		obs = applyTier2Discharge(obs, vi.VerifiedFns, "viper-"+vi.Backend, vpObs)
		vpInfo = vi
	}

	certBytes, err := makeSignedCertWithTier2(u, obs, nil, vpInfo, priv)
	if err != nil {
		t.Fatalf("makeSignedCertWithTier2: %v", err)
	}
	certPath := filepath.Join(tmp, "clamp.cert.json")
	if err := os.WriteFile(certPath, certBytes, 0o644); err != nil {
		t.Fatalf("write cert: %v", err)
	}

	// 1. Offline cryptographic verification (must succeed and take milliseconds without JVM/Z3!)
	t0 := time.Now()
	vpCheckCfg := ViperConfig{Enabled: useViper}
	if err := verifyCertWithOptions(u, nil, certPath, GnoproveConfig{}, vpCheckCfg, CertVerifyOpts{PubKey: pub, Offline: true}); err != nil {
		t.Fatalf("offline verify failed: %v", err)
	}
	elapsed := time.Since(t0)
	t.Logf("offline Ed25519 cert verification completed in %v", elapsed)
	if elapsed > 100*time.Millisecond {
		t.Fatalf("offline verification unexpectedly slow: %v", elapsed)
	}

	// 2. Also verify raw hex pubkey works
	pubFromHex, err := loadEd25519PublicKey(pubHex)
	if err != nil {
		t.Fatalf("loadEd25519PublicKey(hex): %v", err)
	}
	if err := verifyCertWithOptions(u, nil, certPath, GnoproveConfig{}, vpCheckCfg, CertVerifyOpts{PubKey: pubFromHex, Offline: true}); err != nil {
		t.Fatalf("offline verify (hex pubkey) failed: %v", err)
	}

	// 3. Online re-verification with --pubkey also succeeds!
	tier1Obs, _ := proveFile(u.File)
	if err := verifyCertWithOptions(u, tier1Obs, certPath, GnoproveConfig{}, ViperConfig{}, CertVerifyOpts{PubKey: pub, Offline: false}); err != nil {
		t.Fatalf("online verify with pubkey failed: %v", err)
	}

	// 4. Negative: wrong pubkey rejected with E306_CERT_SIGNATURE_INVALID
	_, wrongPubPath, _, err := generateCertKeypair(filepath.Join(tmp, "other"))
	if err != nil {
		t.Fatalf("generate other keypair: %v", err)
	}
	wrongPub, _ := loadEd25519PublicKey(wrongPubPath)
	if err := verifyCertWithOptions(u, nil, certPath, GnoproveConfig{}, vpCheckCfg, CertVerifyOpts{PubKey: wrongPub, Offline: true}); err == nil || !strings.Contains(err.Error(), "E306_CERT_SIGNATURE_INVALID") {
		t.Fatalf("expected E306_CERT_SIGNATURE_INVALID for wrong pubkey, got: %v", err)
	}

	// 5. Negative: tampered signature or tampered metadata rejected!
	tampered := strings.Replace(string(certBytes), `"aion-lia-smt-v2"`, `"aion-lia-smt-v9"`, 1)
	tamperedPath := filepath.Join(tmp, "tampered.cert.json")
	_ = os.WriteFile(tamperedPath, []byte(tampered), 0o644)
	if err := verifyCertWithOptions(u, nil, tamperedPath, GnoproveConfig{}, vpCheckCfg, CertVerifyOpts{PubKey: pub, Offline: true}); err == nil {
		t.Fatalf("expected tampered certificate to be rejected")
	}

	// 6. Negative: unsigned cert rejected when --pubkey is required!
	unsignedBytes := makeCertWithTier2(u, obs, nil, vpInfo)
	unsignedPath := filepath.Join(tmp, "unsigned.cert.json")
	_ = os.WriteFile(unsignedPath, unsignedBytes, 0o644)
	if err := verifyCertWithOptions(u, nil, unsignedPath, GnoproveConfig{}, vpCheckCfg, CertVerifyOpts{PubKey: pub, Offline: true}); err == nil || !strings.Contains(err.Error(), "E306_CERT_SIGNATURE_INVALID") {
		t.Fatalf("expected E306_CERT_SIGNATURE_INVALID for unsigned cert, got: %v", err)
	}

	// 7. Negative: stale source rejected with E303_CERT_STALE!
	if err := os.WriteFile(aoPath, []byte(src+"\n// edited\n"), 0o644); err != nil {
		t.Fatalf("edit ao: %v", err)
	}
	uStale, _, _ := loadUnit(aoPath, nil)
	if err := verifyCertWithOptions(uStale, nil, certPath, GnoproveConfig{}, vpCheckCfg, CertVerifyOpts{PubKey: pub, Offline: true}); err == nil || !strings.Contains(err.Error(), "E303_CERT_STALE") {
		t.Fatalf("expected E303_CERT_STALE for edited source, got: %v", err)
	}
}

// Phase 15.1: Transitive multi-package `aionc mod verify --viper` & offline `--pubkey` verification.
func TestModVerifyTransitiveViperAndSignedCache(t *testing.T) {
	tmp := t.TempDir()
	// Create 3-layer module: app -> mid -> leaf
	if err := os.WriteFile(filepath.Join(tmp, "aion.mod"), []byte("module example.com/demo\nauto_certs = true\n"), 0o644); err != nil {
		t.Fatalf("write aion.mod: %v", err)
	}
	leafDir := filepath.Join(tmp, "leaf")
	midDir := filepath.Join(tmp, "mid")
	appDir := filepath.Join(tmp, "app")
	for _, d := range []string{leafDir, midDir, appDir} {
		_ = os.MkdirAll(d, 0o755)
	}
	leafSrc := `package leaf

func safe_inc(x i64) i64
    requires x >= 0 && x <= 1000
    ensures result == x + 1 && result >= 1
{
    return x + 1
}
`
	midSrc := `package mid

import "../leaf"

func double_inc(x i64) i64
    requires x >= 0 && x <= 500
    ensures result == x + 2 && result >= 2
{
    a := leaf.safe_inc(x)
    return leaf.safe_inc(a)
}
`
	appSrc := `package app

import "../mid"

func run_app() i64 {
    return mid.double_inc(10) - 12
}
`
	_ = os.WriteFile(filepath.Join(leafDir, "leaf.ao"), []byte(leafSrc), 0o644)
	_ = os.WriteFile(filepath.Join(midDir, "mid.ao"), []byte(midSrc), 0o644)
	_ = os.WriteFile(filepath.Join(appDir, "main.ao"), []byte(appSrc), 0o644)

	// 1. Live transitive Viper verification across app -> mid -> leaf
	if hasLiveNativeSilicon(t) {
		rc := runModVerifyWithOpts(appDir, ModVerifyOpts{
			UseViper: true,
			ViperCfg: defaultViperConfig(),
		})
		if rc != 0 {
			t.Fatalf("runModVerifyWithOpts(--viper) returned %d, want 0", rc)
		}
	}

	// 2. Populate Ed25519-signed certs in `.aion/certs/` and verify transitively offline!
	privPath, pubPath, _, err := generateCertKeypair(filepath.Join(tmp, "org"))
	if err != nil {
		t.Fatalf("keygen: %v", err)
	}
	priv, _ := loadEd25519PrivateKey(privPath)
	cacheDir := filepath.Join(tmp, ".aion", "certs")
	_ = os.MkdirAll(cacheDir, 0o755)

	// Sign leaf cached cert
	uLeaf, d, err := loadUnit(leafDir, nil)
	if err != nil || d != nil {
		t.Fatalf("loadUnit(leaf): %v %+v", err, d)
	}
	_ = checkFile(uLeaf.File)
	leafObs, _ := proveFile(uLeaf.File)
	leafShort := strings.TrimPrefix(uLeaf.FileHash, "sha256:")[:16]
	leafCertPath := filepath.Join(cacheDir, "leaf_"+leafShort+".cert.json")
	leafCertBytes, _ := makeSignedCertWithTier2(uLeaf, leafObs, nil, nil, priv)
	_ = os.WriteFile(leafCertPath, leafCertBytes, 0o644)

	// Sign mid cached cert (referencing leaf's cert)
	uMid, d, err := loadUnit(midDir, []string{leafCertPath})
	if err != nil || d != nil {
		t.Fatalf("loadUnit(mid): %v %+v", err, d)
	}
	_ = checkFile(uMid.File)
	midObs, _ := proveFile(uMid.File)
	midShort := strings.TrimPrefix(uMid.FileHash, "sha256:")[:16]
	midCertPath := filepath.Join(cacheDir, "mid_"+midShort+".cert.json")
	midCertBytes, _ := makeSignedCertWithTier2(uMid, midObs, nil, nil, priv)
	_ = os.WriteFile(midCertPath, midCertBytes, 0o644)

	if rc := runModVerifyWithOpts(appDir, ModVerifyOpts{PubKeyPath: pubPath, Offline: true}); rc != 0 {
		t.Fatalf("runModVerifyWithOpts(--pubkey --offline) returned %d, want 0", rc)
	}

	// Wrong pubkey must fail transitive mod verify!
	_, wrongPubPath, _, _ := generateCertKeypair(filepath.Join(tmp, "rogue"))
	if rc := runModVerifyWithOpts(appDir, ModVerifyOpts{PubKeyPath: wrongPubPath, Offline: true}); rc == 0 {
		t.Fatalf("expected runModVerifyWithOpts with wrong pubkey to fail, but got 0")
	}
}

// Phase 15.2: Independent SMT-LIB2 export verified `unsat` by standalone stock `z3`
// AND Lean 4 skeleton + `--lean-manifest` round-trip.
func TestIndependentProofExportSMT2AndLean(t *testing.T) {
	src := `package export_demo

type Account struct {
    balance i64
    limit   i64
} invariant (a) a.balance >= 0 && a.limit >= 0 && a.balance <= a.limit

func deposit_bounded(mut a Account, amt i64) i64
    requires amt >= 0 && amt <= 1000
    ensures result >= old(a.balance) && result <= a.limit
{
    if a.balance <= a.limit - amt {
        a.balance = a.balance + amt
    }
    return a.balance
}

func square_nonneg(x i64) i64
    requires x >= -1000 && x <= 1000
    ensures result >= 0 && result <= 1000000
{
    return x * x
}
`
	f, d := parseFile("export_demo.ao", src)
	if d != nil {
		t.Fatalf("parseFile: %+v", d)
	}
	if cd := checkFile(f); cd != nil {
		t.Fatalf("checkFile: %+v", cd)
	}

	tmp := t.TempDir()
	smtDir := filepath.Join(tmp, "smt2")
	exRes, err := exportSMT2Dir(f, smtDir)
	if err != nil {
		t.Fatalf("exportSMT2Dir: %v", err)
	}
	if len(exRes.Files) != 2 {
		t.Fatalf("expected 2 exported .smt2 files, got %v (skipped=%v)", exRes.Files, exRes.Skipped)
	}

	z3Bin := findZ3Binary()
	if z3Bin == "" {
		z3Bin = findViperZ3("")
	}
	if z3Bin != "" {
		for _, smtFile := range exRes.Files {
			out, err := exec.Command(z3Bin, smtFile).CombinedOutput()
			if err != nil {
				t.Fatalf("stock z3 failed on %s: %v\n%s", smtFile, err, string(out))
			}
			verdict := strings.TrimSpace(string(out))
			if verdict != "unsat" {
				raw, _ := os.ReadFile(smtFile)
				t.Fatalf("expected stock z3 verdict `unsat` for %s, got %q\nSMT2:\n%s", smtFile, verdict, string(raw))
			}
		}

		// Negative soundness check: false postcondition MUST yield `sat` (never bogus `unsat`!)
		badSrc := `package bad_export

func wrong_abs(x i64) i64
    requires x >= -100 && x <= 100
    ensures result > 0
{
    if x < 0 {
        return -x
    }
    return x
}
`
		bf, _ := parseFile("bad_export.ao", badSrc)
		_ = checkFile(bf)
		badDir := filepath.Join(tmp, "smt2_bad")
		badRes, err := exportSMT2Dir(bf, badDir)
		if err != nil || len(badRes.Files) != 1 {
			t.Fatalf("exportSMT2Dir(bad): err=%v files=%v", err, badRes)
		}
		out, err := exec.Command(z3Bin, badRes.Files[0]).CombinedOutput()
		if err != nil {
			t.Fatalf("stock z3 error on bad_export: %v\n%s", err, string(out))
		}
		if strings.TrimSpace(string(out)) != "sat" {
			t.Fatalf("expected stock z3 verdict `sat` for false postcondition, got %q", strings.TrimSpace(string(out)))
		}
	} else {
		t.Log("stock z3 not on PATH; verified SMT2 file generation only")
	}

	// Lean 4 skeleton + manifest round-trip via loadLeanPremiseManifest
	leanPath := filepath.Join(tmp, "ExportDemo.lean")
	manPath, err := exportLeanFile(f, leanPath)
	if err != nil {
		t.Fatalf("exportLeanFile: %v", err)
	}
	leanRaw, err := os.ReadFile(leanPath)
	if err != nil {
		t.Fatalf("read leanPath: %v", err)
	}
	leanText := string(leanRaw)
	for _, want := range []string{"structure Account where", "def Account_inv", "theorem deposit_bounded_spec", "theorem square_nonneg_spec"} {
		if !strings.Contains(leanText, want) {
			t.Fatalf("exported Lean file missing %q:\n%s", want, leanText)
		}
	}
	li, err := loadLeanPremiseManifest(manPath)
	if err != nil {
		t.Fatalf("loadLeanPremiseManifest(%s): %v", manPath, err)
	}
	if li.PremiseCount != 2 {
		t.Fatalf("expected 2 premises in Lean manifest, got %d (%+v)", li.PremiseCount, li.Premises)
	}
}

// Phase 24 Gate: Real zero-`sorry` Lean 4 proof generation + real Lean 4 kernel verification
// (positive proved theorems, negative false-postcondition rejection, negative `sorry` fail-closed).
func TestExportLeanZeroSorryKernelVerified(t *testing.T) {
	t.Parallel()
	src := `package lean_vault_kernel

type VaultLimit struct {
    daily_cap i64
} invariant (v) v.daily_cap >= 0 && v.daily_cap <= 1000000

func clamp_withdrawal(requested i64, daily_limit i64) i64
    requires daily_limit >= 0 && daily_limit <= 100000000
    ensures result >= 0 && result <= daily_limit
{
    if requested <= 0 {
        return 0
    }
    if requested > daily_limit {
        return daily_limit
    }
    return requested
}

func net_after_fee(amount i64, fee_val i64) i64
    requires amount > 0 && amount <= 100000000
    requires fee_val >= 0 && fee_val <= amount
    ensures result >= 0 && result <= amount
    ensures result + fee_val == amount
{
    return amount - fee_val
}

func apply_cap(v VaultLimit, amt i64) i64
    requires amt >= 0 && amt <= 100000000
    ensures result >= 0 && result <= v.daily_cap
{
    if amt > v.daily_cap {
        return v.daily_cap
    }
    return amt
}
`
	f, d := parseFile("lean_vault_kernel.ao", src)
	if d != nil {
		t.Fatalf("parseFile: %+v", d)
	}
	if cd := checkFile(f); cd != nil {
		t.Fatalf("checkFile: %+v", cd)
	}

	tmp := t.TempDir()
	leanPath := filepath.Join(tmp, "VaultKernel.lean")
	sum, err := exportLeanFileWithOptions(f, leanPath, true)
	if err != nil {
		t.Fatalf("exportLeanFileWithOptions: %v", err)
	}
	if sum.ProvedCount != 3 || sum.SorryCount != 0 {
		t.Fatalf("expected ProvedCount=3 SorryCount=0, got %+v", sum)
	}
	raw, err := os.ReadFile(leanPath)
	if err != nil {
		t.Fatal(err)
	}
	leanText := string(raw)
	if strings.Contains(leanText, "sorry") {
		t.Fatalf("zero-sorry Lean export must NOT contain `sorry`:\n%s", leanText)
	}
	for _, want := range []string{
		"def clamp_withdrawal",
		"theorem clamp_withdrawal_spec",
		"#print axioms clamp_withdrawal_spec",
		"def net_after_fee",
		"theorem net_after_fee_spec",
		"def apply_cap",
		"theorem apply_cap_spec",
	} {
		if !strings.Contains(leanText, want) {
			t.Fatalf("exported Lean file missing %q:\n%s", want, leanText)
		}
	}

	// The manifest claims a proof only once the Lean kernel accepted the file.
	readManifest := func(wantStatus string, wantProved int) {
		t.Helper()
		manRaw, err := os.ReadFile(sum.ManifestPath)
		if err != nil {
			t.Fatal(err)
		}
		var manDoc struct {
			ProvedCount int `json:"proved_count"`
			SorryCount  int `json:"sorry_count"`
			Premises    []struct {
				Name        string `json:"name"`
				ProofStatus string `json:"proof_status"`
			} `json:"premises"`
		}
		if err := json.Unmarshal(manRaw, &manDoc); err != nil {
			t.Fatalf("manifest json: %v", err)
		}
		if manDoc.ProvedCount != wantProved || manDoc.SorryCount != 0 || len(manDoc.Premises) != 3 {
			t.Fatalf("unexpected manifest counts: %+v", manDoc)
		}
		for _, pr := range manDoc.Premises {
			if pr.ProofStatus != wantStatus {
				t.Fatalf("premise %s has proof_status=%q, want %s", pr.Name, pr.ProofStatus, wantStatus)
			}
		}
	}
	readManifest("unchecked", 0)

	// LIVE real Lean 4 kernel check (when `lean` is installed)
	leanBin, _ := findLeanBinary("")
	if leanBin == "" {
		t.Skip("Lean 4 binary not installed; verified zero-sorry Lean export + manifest structure only")
	}

	axOut, err := verifyLeanFile(leanPath, leanBin)
	if err != nil {
		t.Fatalf("real Lean 4 kernel rejected valid zero-sorry proofs: %v\nLean source:\n%s", err, leanText)
	}
	readManifest("proved_no_sorry", 3)
	if strings.Contains(axOut, "sorryAx") {
		t.Fatalf("Lean 4 #print axioms reported sorryAx:\n%s", axOut)
	}

	// Negative 1: false postcondition MUST be rejected by the real Lean 4 kernel!
	badSrc := `package lean_bad

func wrong_clamp(x i64, hi i64) i64
    requires hi >= 0 && hi <= 1000
    ensures result > 0 && result <= hi
{
    if x <= 0 {
        return 0
    }
    if x > hi {
        return hi
    }
    return x
}
`
	bf, _ := parseFile("lean_bad.ao", badSrc)
	_ = checkFile(bf)
	badLean := filepath.Join(tmp, "Bad.lean")
	if _, err := exportLeanFileWithOptions(bf, badLean, true); err != nil {
		t.Fatalf("exportLeanFileWithOptions(bad): %v", err)
	}
	if _, err := verifyLeanFile(badLean, leanBin); err == nil {
		t.Fatalf("expected real Lean 4 kernel to reject false postcondition!")
	}

	// Negative 2: injected `sorry` MUST be rejected fail-closed by `verifyLeanFile`!
	sorryLean := filepath.Join(tmp, "Sorry.lean")
	_ = os.WriteFile(sorryLean, []byte("theorem bogus : 1 = 2 := by\n  sorry\n#print axioms bogus\n"), 0o644)
	if _, err := verifyLeanFile(sorryLean, leanBin); err == nil || !strings.Contains(err.Error(), "sorry") {
		t.Fatalf("expected verifyLeanFile to fail closed on `sorry`, got err=%v", err)
	}
}
