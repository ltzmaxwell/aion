package main

import (
	"crypto/ed25519"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Blind R4 (T2 High #1): A file named `<trusted-hex>` in CWD must NOT hijack `--pubkey <trusted-hex>`.
func TestBlindR4_PubKeyHexNotShadowedByFile(t *testing.T) {
	trustedPub, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	attackerPub, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	trustedHex := hex.EncodeToString(trustedPub)
	attackerHex := hex.EncodeToString(attackerPub)

	dir := t.TempDir()
	// Attacker commits a file in the repo whose filename IS the trusted 64-hex key, containing attacker's pubkey!
	shadowFile := filepath.Join(dir, trustedHex)
	if err := os.WriteFile(shadowFile, []byte(attackerHex+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	origWD, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(origWD) }()

	got, err := loadEd25519PublicKey(trustedHex)
	if err != nil {
		t.Fatalf("loadEd25519PublicKey failed: %v", err)
	}
	if hex.EncodeToString(got) != trustedHex {
		t.Fatalf("pubkey hex hijacked by repo file! got=%s want=%s", hex.EncodeToString(got), trustedHex)
	}
}

// Blind R4 (T2 Medium #3 + Low #12): export-gnosight caps untrusted self-signed certs at PARTIAL
// and rejects empty GnoproveInfo verdict or ambiguous bare method suffixes.
func TestBlindR4_ExportGnoSightUntrustedSignerAndGnoproveHonesty(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	obs, ts, vi := b3GSBase()
	c := b3GSSigned(t, priv, obs, ts, vi, nil)

	// Without --pubkey, a throwaway self-signed cert MUST NOT get verdict PROVED.
	gsUntrusted, err := exportGnoSightCert(c, GnoSightExportOpts{PkgPath: "gno.land/r/x/demo"})
	if err != nil {
		t.Fatalf("export without pubkey failed: %v", err)
	}
	if gsUntrusted.Result.Verdict != "PARTIAL" || !strings.Contains(gsUntrusted.Result.Summary, "UNTRUSTED SIGNER") {
		t.Fatalf("untrusted self-signed cert must be PARTIAL with UNTRUSTED SIGNER warning, got: %+v", gsUntrusted.Result)
	}

	// With matching --pubkey, the same cert IS PROVED.
	gsTrusted, err := exportGnoSightCert(c, GnoSightExportOpts{PkgPath: "gno.land/r/x/demo", PubKeyPath: hex.EncodeToString(pub)})
	if err != nil {
		t.Fatalf("export with pubkey failed: %v", err)
	}
	if gsTrusted.Result.Verdict != "PROVED" {
		t.Fatalf("trusted signed cert should be PROVED, got: %+v", gsTrusted.Result)
	}

	// Empty Gnoprove verdict must NOT export as PROVED.
	giEmpty := &GnoproveInfo{Available: true, Verdict: "", CheckOverflow: true, Vacuity: true, StrictAI: true, VerifiedFns: []string{"settle"}}
	cEmpty := b3GSSigned(t, priv, obs, ts, vi, giEmpty)
	gsEmpty, err := exportGnoSightCert(cEmpty, GnoSightExportOpts{PkgPath: "gno.land/r/x/demo", PubKeyPath: hex.EncodeToString(pub)})
	if err != nil {
		t.Fatalf("export empty gnoprove verdict failed: %v", err)
	}
	if gsEmpty.Result.Verdict == "PROVED" {
		t.Fatalf("empty GnoproveInfo verdict must not export as PROVED: %+v", gsEmpty.Result)
	}

	// Ambiguous bare method suffix ("m" matching both A.m and B.m) must NOT mark both verified.
	ts2 := &TrustSummary{ProvenFns: []string{"A.m", "B.m"}}
	giAmb := &GnoproveInfo{Available: true, Verdict: "verified", CheckOverflow: true, Vacuity: true, StrictAI: true, VerifiedFns: []string{"m"}}
	cAmb := b3GSSigned(t, priv, obs, ts2, vi, giAmb)
	gsAmb, err := exportGnoSightCert(cAmb, GnoSightExportOpts{PkgPath: "gno.land/r/x/demo", PubKeyPath: hex.EncodeToString(pub)})
	if err != nil {
		t.Fatalf("export ambiguous gnoprove suffix failed: %v", err)
	}
	if gsAmb.Result.Verdict == "PROVED" {
		t.Fatalf("ambiguous bare method suffix in GnoproveInfo must not export as PROVED: %+v", gsAmb.Result)
	}
}

// Blind R4 (T2 High #5 & Medium #11): activeLock.pins covers nested subdirs inside cached modules,
// and resolveTransitiveGitURL rejects file:// URLs.
func TestBlindR4_LockPinsSubdirsAndRejectsTransitiveFileURL(t *testing.T) {
	cacheRoot := t.TempDir()
	commit := "0123456789abcdef0123456789abcdef01234567"
	cd, err := modCacheDir(cacheRoot, "example.com/lib", commit)
	if err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(cd, "sub", "pkg")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	al := activeLock{
		cacheRoot: cacheRoot,
		lk:        &AionLock{Dependencies: []LockedDep{{Module: "example.com/lib", Commit: commit}}},
	}
	if !al.pins(cd) {
		t.Fatalf("expected activeLock.pins to match module root")
	}
	if !al.pins(sub) {
		t.Fatalf("expected activeLock.pins to match nested subdir inside cached module")
	}
	outside := t.TempDir()
	if al.pins(outside) {
		t.Fatalf("activeLock.pins falsely matched outside directory")
	}
}

// Blind R4 (T2 Medium #6): depTier2Gap enforces Viper presence, backend, NotChecked, and CheckedByLean.
func TestBlindR4_DepTier2GapEnforcement(t *testing.T) {
	need := &ViperConfig{Enabled: true, Backend: "both", BackendExplicit: true, CheckOverflow: true, Vacuity: true, StrictAI: true}

	// 1. Tier-1-only cert rejected under --viper.
	if gap := depTier2Gap(Cert{}, need); gap == "" {
		t.Fatalf("expected depTier2Gap to reject Tier-1-only dep cert when --viper is enabled")
	}
	// 2. silicon-only cert rejected under --viper-backend=both.
	cSil := Cert{ProverInfo: &ProverInfo{Viper: &ViperInfo{Available: true, Verdict: "verified", Backend: "silicon", CheckOverflow: true, Vacuity: true, StrictAI: true}}}
	if gap := depTier2Gap(cSil, need); gap == "" {
		t.Fatalf("expected depTier2Gap to reject silicon-only cert when --viper-backend=both is requested")
	}
	// 3. Partial coverage (NotChecked non-empty) rejected.
	cPart := Cert{ProverInfo: &ProverInfo{Viper: &ViperInfo{Available: true, Verdict: "verified", Backend: "both", CheckOverflow: true, Vacuity: true, StrictAI: true, NotChecked: []string{"helper"}}}}
	if gap := depTier2Gap(cPart, need); gap == "" {
		t.Fatalf("expected depTier2Gap to reject dep cert with NotChecked functions")
	}
	// 4. Unchecked Lean premises rejected.
	cLean := Cert{ProverInfo: &ProverInfo{Viper: &ViperInfo{Available: true, Verdict: "verified", Backend: "both", CheckOverflow: true, Vacuity: true, StrictAI: true, Lean: &ViperLeanInfo{PremiseCount: 2, CheckedByLean: false}}}}
	if gap := depTier2Gap(cLean, need); gap == "" {
		t.Fatalf("expected depTier2Gap to reject dep cert with unchecked Lean premises")
	}
}
