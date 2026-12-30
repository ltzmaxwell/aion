package cert

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"strings"
	"testing"
)

func TestCertHashAndSignPayloadGolden(t *testing.T) {
	c := BuildFull("sha256:0000", "demo", []Dep{{Package: "std/math", CertHash: "sha256:1111"}}, []Obligation{
		{Fn: "add", Kind: "ensures", Line: 3, Col: 5, Claim: "result == a + b", Formula: "result == a + b", Status: "proven", Solver: "builtin"},
	}, &TrustSummary{
		ProvenFns:         []string{"add"},
		RuntimeCheckedFns: []string{},
		UnsafeFns:         []string{},
	}, &ProverInfo{
		Builtin:            "aion-lia",
		Z3Path:             "/host/specific/z3",
		ObligationsBuiltin: 1,
	})
	const wantCanon = `{"prover":"aion-lia-smt-v2","package":"demo","file_hash":"sha256:0000","deps":[{"package":"std/math","cert_hash":"sha256:1111"}],"status":"proven","fully_proven":true,"obligations":[{"fn":"add","kind":"ensures","line":3,"col":5,"claim":"result == a + b","formula":"result == a + b","status":"proven","solver":"builtin"}],"trust_summary":{"proven_fns":["add"],"runtime_checked_fns":[],"unsafe_fns":[]},"prover_info":{"builtin":"aion-lia","z3_available":false,"obligations_builtin":1,"obligations_z3":0,"obligations_unknown":0},"cert_hash":""}`
	sum := sha256.Sum256([]byte(wantCanon))
	wantHash := "sha256:" + hex.EncodeToString(sum[:])
	if c.CertHash != wantHash {
		t.Fatalf("CertHash = %s, want %s (wire format or field order drifted)", c.CertHash, wantHash)
	}
	c.SignerPubKey = strings.Repeat("a", 64)
	wantPayload := "aion-cert-sig-v2\n" +
		`{"prover":"aion-lia-smt-v2","package":"demo","file_hash":"sha256:0000","deps":[{"package":"std/math","cert_hash":"sha256:1111"}],"status":"proven","fully_proven":true,"obligations":[{"fn":"add","kind":"ensures","line":3,"col":5,"claim":"result == a + b","formula":"result == a + b","status":"proven","solver":"builtin"}],"trust_summary":{"proven_fns":["add"],"runtime_checked_fns":[],"unsafe_fns":[]},"prover_info":{"builtin":"aion-lia","z3_available":false,"z3_path":"/host/specific/z3","obligations_builtin":1,"obligations_z3":0,"obligations_unknown":0},"cert_hash":"` + wantHash + `","signer_pubkey":"` + strings.Repeat("a", 64) + `"}`
	if got := string(SignPayload(c)); got != wantPayload {
		t.Fatalf("SignPayload mismatch:\n got: %s\nwant: %s", got, wantPayload)
	}
}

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
