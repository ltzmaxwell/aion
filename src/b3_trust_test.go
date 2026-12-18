package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Audit batch 3, item 18: the signed payload binds every field; one self-integrity check.

func b3Write(t *testing.T, path, src string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
}

func b3WriteCert(t *testing.T, path string, c Cert) string {
	t.Helper()
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	b3Write(t, path, string(b))
	return path
}

func b3Key(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return pub, priv
}

// b3Prove checks and proves dir in-process, as `aionc check` would.
func b3Prove(t *testing.T, dir string) (*Unit, []Obligation) {
	t.Helper()
	u, d, err := loadUnit(dir, nil)
	if err != nil || d != nil {
		t.Fatalf("loadUnit(%s): %v %+v", dir, err, d)
	}
	if d := checkFile(u.File); d != nil {
		t.Fatalf("check %s: %+v", dir, d)
	}
	obs, d := proveFile(u.File)
	if d != nil {
		t.Fatalf("prove %s: %+v", dir, d)
	}
	return u, obs
}

// b3Forge builds a self-consistent certificate for u that this process never proved.
func b3Forge(u *Unit, obs []Obligation, vi *ViperInfo) Cert {
	return buildCertFull(u.FileHash, u.File.Package, u.Deps, obs, computeTrustSummary(u.File, obs),
		&ProverInfo{Builtin: proverID, Viper: vi})
}

func b3FullViper() *ViperInfo {
	return &ViperInfo{Available: true, Backend: "silicon", Verdict: "verified", CheckOverflow: true, Vacuity: true, StrictAI: true}
}

const b3GoodLib = `package good

func inc(x i64) i64
    requires x >= 0 && x < 100
    ensures result == x + 1
{
    return x + 1
}
`

const b3GoodMain = `package main

import "../good"

func main() i64 {
    return good.inc(1)
}
`

const b3MixedLib = `package mixed

func sq(x i64) i64
    requires x >= 0 && x <= 100
    ensures result >= 0
{
    return x * x
}

func runtime_div(a i64, b i64) i64 {
    return a / b
}
`

// The audit's example for item 18: fully_proven flipped on a validly signed cert.
func TestB3Trust_SignatureBindsFullyProven(t *testing.T) {
	dir := t.TempDir()
	libDir := filepath.Join(dir, "mixed")
	b3Write(t, filepath.Join(libDir, "mixed.ao"), b3MixedLib)
	u, obs := b3Prove(t, libDir)
	c := certFor(u, obs)
	if c.FullyProven {
		t.Fatal("test needs a cert that is not fully proven")
	}
	pub, priv := b3Key(t)
	if err := signCert(&c, priv); err != nil {
		t.Fatal(err)
	}
	if err := verifyCertSignature(c, pub); err != nil {
		t.Fatalf("valid signature refused: %v", err)
	}
	flipped := c
	flipped.FullyProven = true
	if err := verifyCertSignature(flipped, pub); err == nil {
		t.Error("signature still verifies after fully_proven was flipped")
	}
	if err := certSelfCheck(flipped); err == nil {
		t.Error("certSelfCheck accepted a flipped fully_proven")
	}
	if _, err := exportGnoSightCert(flipped, GnoSightExportOpts{PkgPath: "aion/mixed", PubKeyPath: hex.EncodeToString(pub)}); err == nil {
		t.Error("export-gnosight --pubkey accepted a flipped fully_proven")
	}

	// Variant: the signer key is bound too; re-labelling it breaks the signature.
	relabel := c
	relabel.SignerPubKey = strings.ToUpper(c.SignerPubKey)
	if err := verifyCertSignature(relabel, pub); err == nil {
		t.Error("signature verifies with a rewritten signer_pubkey")
	}

	// Variant: a signature over the old v1 payload layout does not verify as v2.
	type v1 struct {
		Prover       string        `json:"prover"`
		Package      string        `json:"package,omitempty"`
		FileHash     string        `json:"file_hash"`
		Status       string        `json:"status"`
		CertHash     string        `json:"cert_hash"`
		TrustSummary *TrustSummary `json:"trust_summary,omitempty"`
		ProverInfo   *ProverInfo   `json:"prover_info,omitempty"`
	}
	b, _ := json.Marshal(v1{c.Prover, c.Package, c.FileHash, c.Status, c.CertHash, c.TrustSummary, c.ProverInfo})
	old := c
	old.Signature = hex.EncodeToString(ed25519.Sign(priv, append([]byte("aion-cert-v1:"), b...)))
	if err := verifyCertSignature(old, pub); err == nil {
		t.Error("a v1-layout signature verifies under the current payload")
	}
}

// A dep cert proved in this process still fails if fully_proven was flipped afterwards.
func TestB3Trust_LoadUnitSelfChecksFullyProven(t *testing.T) {
	dir := t.TempDir()
	libDir, mainPath := filepath.Join(dir, "good"), filepath.Join(dir, "app", "main.ao")
	b3Write(t, filepath.Join(libDir, "good.ao"), b3GoodLib+`
func helper(x i64) i64 {
    return x
}
`)
	b3Write(t, mainPath, b3GoodMain)
	u, obs := b3Prove(t, libDir)
	c := certFor(u, obs)
	p := b3WriteCert(t, filepath.Join(dir, "good.cert.json"), c)
	if _, d, err := loadUnit(mainPath, []string{p}); err != nil || d != nil {
		t.Fatalf("cert proved here refused: %v %+v", err, d)
	}
	c.FullyProven = !c.FullyProven
	p = b3WriteCert(t, filepath.Join(dir, "flipped.cert.json"), c)
	if _, d, err := loadUnit(mainPath, []string{p}); err != nil || d == nil || d.ErrorCode != "E304_CERT_INVALID" {
		t.Fatalf("want E304_CERT_INVALID for flipped fully_proven, got %v %+v", err, d)
	}
}
