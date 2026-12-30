package cert

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestBuildSignVerifyAndExportGnoSight(t *testing.T) {
	dir := t.TempDir()
	privPath, pubPath, pubHex, err := GenerateKeypair(filepath.Join(dir, "k"))
	if err != nil {
		t.Fatalf("GenerateKeypair: %v", err)
	}
	if len(pubHex) != 64 {
		t.Fatalf("unexpected pubHex len %d", len(pubHex))
	}
	priv, err := LoadEd25519PrivateKey(privPath)
	if err != nil {
		t.Fatalf("LoadEd25519PrivateKey: %v", err)
	}
	pub, err := LoadEd25519PublicKey(pubPath)
	if err != nil {
		t.Fatalf("LoadEd25519PublicKey: %v", err)
	}

	c := BuildFull("sha256:abc", "demo", nil, []Obligation{
		{Fn: "add", Kind: "ensures", Line: 3, Col: 5, Formula: "result == a + b", Status: "proven", Solver: "builtin"},
	}, &TrustSummary{
		ProvenFns:         []string{"add"},
		RuntimeCheckedFns: []string{},
		UnsafeFns:         []string{},
	}, &ProverInfo{Builtin: "aion-lia", ObligationsBuiltin: 1})
	if err := SelfCheck(c); err != nil {
		t.Fatalf("SelfCheck failed: %v", err)
	}

	// Unsigned export must refuse without AllowUnsigned.
	if _, err := ExportGnoSight(c, GnoSightExportOpts{ProverVersion: "test"}); err == nil {
		t.Fatalf("expected unsigned ExportGnoSight to fail")
	}
	gsUnsigned, err := ExportGnoSight(c, GnoSightExportOpts{AllowUnsigned: true, ProverVersion: "test"})
	if err != nil || gsUnsigned.Result.Verdict != "PARTIAL" || !gsUnsigned.Attestation.Unsigned {
		t.Fatalf("unexpected unsigned export: err=%v gs=%+v", err, gsUnsigned)
	}

	// Sign and verify.
	if err := Sign(&c, priv); err != nil {
		t.Fatalf("Sign: %v", err)
	}
	if err := VerifySignature(c, pub); err != nil {
		t.Fatalf("VerifySignature: %v", err)
	}
	gsSigned, err := ExportGnoSight(c, GnoSightExportOpts{PubKeyPath: pubPath, ProverVersion: "test", ProverCommit: "deadbeef"})
	if err != nil {
		t.Fatalf("ExportGnoSight signed: %v", err)
	}
	if gsSigned.Result.Verdict != "PROVED" || !gsSigned.Attestation.Verified || gsSigned.Attestation.Unsigned {
		t.Fatalf("unexpected signed export: %+v", gsSigned)
	}

	// Tampering must fail both SelfCheck and VerifySignature.
	tampered := c
	tampered.Package = "evil"
	if err := SelfCheck(tampered); err == nil || !strings.Contains(err.Error(), "E304_CERT_INVALID") {
		t.Fatalf("expected E304_CERT_INVALID on tampered cert, got %v", err)
	}
	if err := VerifySignature(tampered, pub); err == nil || !strings.Contains(err.Error(), "E306_CERT_SIGNATURE_INVALID") {
		t.Fatalf("expected E306_CERT_SIGNATURE_INVALID on tampered cert, got %v", err)
	}
}
