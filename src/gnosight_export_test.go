package main

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGnoSightCertExportHonestyAndTamperRejection(t *testing.T) {
	td := t.TempDir()
	privPath, pubPath, _, err := generateCertKeypair(filepath.Join(td, "signer"))
	if err != nil {
		t.Fatalf("generateCertKeypair: %v", err)
	}
	priv, err := loadEd25519PrivateKey(privPath)
	if err != nil {
		t.Fatalf("loadEd25519PrivateKey: %v", err)
	}

	// Build a clean fully-proven cert with Tier-2 Viper + Ed25519 signature
	// (including two obligations on the same line to ensure labels don't collide).
	obs := []Obligation{
		{Fn: "settle_pair", Kind: "ensures", Line: 42, Col: 5, Formula: "conserved", Status: "proven", Solver: "builtin"},
		{Fn: "settle_pair", Kind: "ensures", Line: 42, Col: 20, Formula: "nonneg", Status: "proven", Solver: "builtin"},
		{Fn: "settle_pair", Kind: "viper", Line: 40, Col: 1, Formula: "viper=silicon, overflow=checked, vacuity=ok", Status: "proven", Solver: "viper-silicon"},
	}
	trust := &TrustSummary{
		ProvenFns:         []string{"settle_pair"},
		RuntimeCheckedFns: []string{},
		UnsafeFns:         []string{},
	}
	pi := computeProverInfoWithTier2(obs, nil, &ViperInfo{
		Available:     true,
		Backend:       "silicon",
		ImageOrJar:    "native-viperserver:viperserver.jar",
		Verdict:       "verified",
		CheckOverflow: true,
		Vacuity:       true,
		StrictAI:      true,
		Covered:       1,
		Dropped:       0,
		VerifiedFns:   []string{"settle_pair"},
	})
	c := buildCertFull("sha256:abc123", "clearing", nil, obs, trust, pi)
	if err := signCert(&c, priv); err != nil {
		t.Fatalf("signCert: %v", err)
	}

	// 1. Valid package-scope signed cert -> PROVED
	gs, err := exportGnoSightCert(c, GnoSightExportOpts{
		PkgPath:    "gno.land/r/ltzmaxwell/clearing",
		Scope:      "package",
		PubKeyPath: pubPath,
	})
	if err != nil {
		t.Fatalf("exportGnoSightCert valid: %v", err)
	}
	if gs.Schema != "aion/cert/v1" || gs.Result.Verdict != "PROVED" || !gs.Attestation.Verified {
		t.Fatalf("unexpected GnoSight cert: %+v", gs)
	}
	// Third-party independent Ed25519 verification using exported SignedPayload:
	pubBytes, _ := hex.DecodeString(gs.Attestation.SignerPubKey)
	sigBytes, _ := hex.DecodeString(gs.Attestation.Signature)
	if !strings.HasPrefix(gs.Attestation.SignedPayload, "aion-cert-v1:") || !ed25519.Verify(ed25519.PublicKey(pubBytes), []byte(gs.Attestation.SignedPayload), sigBytes) {
		t.Fatalf("independent Ed25519 verification of SignedPayload failed: %+v", gs.Attestation)
	}
	if gs.Result.Vacuity.Contracts != "PASS" || gs.Result.Vacuity.Bodies != "PASS" || gs.Backends["viper-silicon"].Image == "" {
		t.Fatalf("expected Viper vacuity PASS & backend metadata, got %+v", gs)
	}
	if len(gs.Result.Proved) != 3 {
		t.Fatalf("expected 3 distinct proved obligations without same-line collision, got %v", gs.Result.Proved)
	}

	// 2. Radical Honesty: scope="excerpt" MUST downgrade to PARTIAL
	gsEx, err := exportGnoSightCert(c, GnoSightExportOpts{
		PkgPath:    "gno.land/r/ltzmaxwell/clearing",
		Scope:      "excerpt",
		PubKeyPath: pubPath,
	})
	if err != nil {
		t.Fatalf("exportGnoSightCert excerpt: %v", err)
	}
	if gsEx.Result.Verdict != "PARTIAL" {
		t.Fatalf("expected scope=excerpt downgraded to PARTIAL, got %s", gsEx.Result.Verdict)
	}

	// 3. Radical Honesty: tier2_pending obligation MUST downgrade to PARTIAL and appear in notCovered
	pendingObs := []Obligation{
		{Fn: "f", Kind: "ensures", Line: 10, Col: 1, Formula: "x >= 0", Status: "proven", Solver: "builtin"},
		{Fn: "lem", Kind: "lemma", Line: 20, Col: 1, Formula: "ghost/lemma", Status: "tier2_pending", Solver: "tier2-pending"},
	}
	cPend := buildCertFull("sha256:def456", "vault", nil, pendingObs, nil, computeProverInfoWithTier2(pendingObs, nil, nil))
	gsPend, err := exportGnoSightCert(cPend, GnoSightExportOpts{PkgPath: "aion/vault", AllowUnsigned: true})
	if err != nil {
		t.Fatalf("exportGnoSightCert pending: %v", err)
	}
	if gsPend.Result.Verdict != "PARTIAL" || len(gsPend.Result.NotCovered) == 0 {
		t.Fatalf("expected tier2_pending downgraded to PARTIAL with notCovered, got %+v", gsPend.Result)
	}

	// 4. Radical Honesty: unsafe extern "C" function MUST downgrade to PARTIAL
	cUnsafe := buildCertFull("sha256:aaa111", "ffi", nil, obs[:1], &TrustSummary{ProvenFns: []string{"settle_pair"}, UnsafeFns: []string{"raw_c_call"}}, nil)
	gsUnsafe, err := exportGnoSightCert(cUnsafe, GnoSightExportOpts{AllowUnsigned: true})
	if err != nil {
		t.Fatalf("exportGnoSightCert unsafe: %v", err)
	}
	if gsUnsafe.Result.Verdict != "PARTIAL" || len(gsUnsafe.Result.Assumed) != 1 {
		t.Fatalf("expected unsafe fn downgraded to PARTIAL with assumed, got %+v", gsUnsafe.Result)
	}

	// 5. Fail-closed tamper rejection: mutated obligation must fail E304_CERT_INVALID
	cTampered := c
	cTampered.Obligations = append([]Obligation(nil), c.Obligations...)
	cTampered.Obligations[0].Status = "unknown"
	if _, err := exportGnoSightCert(cTampered, GnoSightExportOpts{}); err == nil || !strings.Contains(err.Error(), "E304_CERT_INVALID") {
		t.Fatalf("expected E304_CERT_INVALID on tampered cert, got %v", err)
	}

	// 6. Fail-closed signature rejection: wrong pubkey must fail E306_CERT_SIGNATURE_INVALID
	_, otherPubPath, _, err := generateCertKeypair(filepath.Join(td, "other"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := exportGnoSightCert(c, GnoSightExportOpts{PubKeyPath: otherPubPath}); err == nil || !strings.Contains(err.Error(), "E306_CERT_SIGNATURE_INVALID") {
		t.Fatalf("expected E306_CERT_SIGNATURE_INVALID on wrong pubkey, got %v", err)
	}

	// 7. CLI round-trip test via runCertExportGnoSightCLI
	inPath := filepath.Join(td, "in.cert.json")
	outPath := filepath.Join(td, "out.gnosight.json")
	rawIn, _ := json.MarshalIndent(c, "", "  ")
	if err := os.WriteFile(inPath, rawIn, 0o644); err != nil {
		t.Fatal(err)
	}
	if rc := runCertExportGnoSightCLI([]string{"--pkg-path", "gno.land/r/ltzmaxwell/clearing", "--pubkey", pubPath, "-o", outPath, inPath}); rc != 0 {
		t.Fatalf("runCertExportGnoSightCLI exited %d", rc)
	}
	rawOut, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	var parsed GnoSightCert
	if err := json.Unmarshal(rawOut, &parsed); err != nil || parsed.Schema != "aion/cert/v1" || parsed.Result.Verdict != "PROVED" {
		t.Fatalf("exported file invalid: err=%v parsed=%+v", err, parsed)
	}
}
