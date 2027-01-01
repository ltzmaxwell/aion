package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Audit batch 3, items 17 (--dep-cert trust boundary) and 18 (signed payload binds every field).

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

func b3FullViper(u *Unit) *ViperInfo {
	var fns []string
	if u != nil && u.File != nil {
		for _, fn := range u.File.Funcs {
			if !fn.Imported && fn.ExternABI == "" && len(fn.TypeParams) == 0 {
				fns = append(fns, fn.Name)
			}
		}
	}
	return &ViperInfo{
		Available:     true,
		Backend:       "silicon",
		Verdict:       "verified",
		CheckOverflow: true,
		Vacuity:       true,
		StrictAI:      true,
		Covered:       len(fns),
		VerifiedFns:   fns,
	}
}

const b3LieLib = `package lib

func Inc(x i64) i64
    requires x >= 0 && x < 100
    ensures result == x + 2
{
    return x + 1
}
`

const b3LieMain = `package main

import "../lib"

func main() i64 {
    return lib.Inc(1)
}
`

// The audit's example: an unsigned, self-consistent --dep-cert claiming a false ensures.
func TestB3Trust_UnsignedForgedDepCertRefused(t *testing.T) {
	dir := t.TempDir()
	libDir, mainPath := filepath.Join(dir, "lib"), filepath.Join(dir, "app", "main.ao")
	b3Write(t, filepath.Join(libDir, "lib.ao"), b3LieLib)
	b3Write(t, mainPath, b3LieMain)
	f, hash, d := loadPackage(libDir)
	if d != nil {
		t.Fatal(d.Message)
	}
	ens := f.Funcs[0].Contracts[1]
	forged := buildCertFull(hash, "lib", nil, []Obligation{{Fn: "Inc", Kind: "ensures", Line: ens.Span.Line, Col: ens.Span.Col,
		Claim: "result == x + 2", Status: "proven", Solver: "builtin"}}, nil, nil)
	forgedPath := b3WriteCert(t, filepath.Join(dir, "forged.cert.json"), forged)

	if _, d, err := loadUnit(mainPath, []string{forgedPath}); err == nil && d == nil {
		t.Fatal("loadUnit took an unsigned dep cert that nothing proved")
	} else if d != nil && d.ErrorCode != "E306_CERT_SIGNATURE_INVALID" {
		t.Fatalf("want E306_CERT_SIGNATURE_INVALID, got %s: %s", d.ErrorCode, d.Message)
	}

	// The --dep-cert path of check/build/run: the dependency is proved again, so the lie fails.
	certs, clean, d, err := autoProveDepsWithCache(mainPath, []string{forgedPath}, "")
	defer clean()
	if err == nil && d == nil {
		if _, d2, err2 := loadUnit(mainPath, certs); err2 == nil && d2 == nil {
			t.Fatal("a forged --dep-cert was trusted instead of the dependency being proved again")
		}
	}

	// Variant: a self-signed forgery is no better; the key it names is the forger's own.
	_, priv := b3Key(t)
	selfSigned := forged
	if err := signCert(&selfSigned, priv); err != nil {
		t.Fatal(err)
	}
	ssPath := b3WriteCert(t, filepath.Join(dir, "selfsigned.cert.json"), selfSigned)
	if _, d, err := loadUnit(mainPath, []string{ssPath}); err == nil && d == nil {
		t.Fatal("loadUnit took a self-signed dep cert")
	}

	// Variant: a pinned cert for other sources is refused as stale, not silently replaced.
	stale := buildCertFull("sha256:"+strings.Repeat("ab", 32), "lib", nil, forged.Obligations, nil, nil)
	stalePath := b3WriteCert(t, filepath.Join(dir, "stale.cert.json"), stale)
	_, clean2, d, err := autoProveDepsWithCache(mainPath, []string{stalePath}, "")
	defer clean2()
	if err != nil || d == nil || d.ErrorCode != "E303_CERT_STALE" {
		t.Fatalf("want E303_CERT_STALE for a --dep-cert of other sources, got %v %+v", err, d)
	}
}

const b3GoodLib = `package good

func Inc(x i64) i64
    requires x >= 0 && x < 100
    ensures result == x + 1
{
    return x + 1
}
`

const b3GoodMain = `package main

import "../good"

func main() i64 {
    return good.Inc(1)
}
`

// With --pubkey, every given --dep-cert must carry that key's signature.
func TestB3Trust_PubkeyGatesDepCerts(t *testing.T) {
	dir := t.TempDir()
	libDir, mainPath := filepath.Join(dir, "good"), filepath.Join(dir, "app", "main.ao")
	b3Write(t, filepath.Join(libDir, "good.ao"), b3GoodLib)
	b3Write(t, mainPath, b3GoodMain)
	u, obs := b3Prove(t, libDir)
	plain := certFor(u, obs)
	plainPath := b3WriteCert(t, filepath.Join(dir, "plain.cert.json"), plain)
	pub, priv := b3Key(t)
	signed := plain
	if err := signCert(&signed, priv); err != nil {
		t.Fatal(err)
	}
	signedPath := b3WriteCert(t, filepath.Join(dir, "signed.cert.json"), signed)
	otherPub, _ := b3Key(t)

	for name, tc := range map[string]struct {
		path string
		key  ed25519.PublicKey
	}{"unsigned": {plainPath, pub}, "other signer": {signedPath, otherPub}} {
		_, clean, d, err := autoProveDepsKeyed(context.Background(), mainPath, []string{tc.path}, "", nil, nil, tc.key)
		clean()
		if err != nil || d == nil || d.ErrorCode != "E306_CERT_SIGNATURE_INVALID" {
			t.Errorf("%s --dep-cert with --pubkey: want E306_CERT_SIGNATURE_INVALID, got %v %+v", name, err, d)
		}
	}

	certs, clean, d, err := autoProveDepsKeyed(context.Background(), mainPath, []string{signedPath}, "", nil, nil, pub)
	defer clean()
	if err != nil || d != nil {
		t.Fatalf("signed --dep-cert with its --pubkey: %v %+v", err, d)
	}
	if _, d, err := loadUnitTrusted(mainPath, certs, nil, DepTrust{PubKey: pub}); err != nil || d != nil {
		t.Fatalf("loadUnitTrusted refused a cert signed with --pubkey: %v %+v", err, d)
	}
	// Variant: an unsigned cert nothing here proved is not taken under --pubkey.
	sp := b3WriteCert(t, filepath.Join(dir, "unproved.cert.json"), b3Forge(u, obs, nil))
	if _, d, err := loadUnitTrusted(mainPath, []string{sp}, nil, DepTrust{PubKey: pub}); err == nil && d == nil {
		t.Fatal("loadUnitTrusted took an unsigned cert under --pubkey")
	}
}

const b3KindsLib = `package kinds

type Span struct {
    lo i64
    hi i64
} invariant (s) s.lo <= s.hi

@pure ghost func twice(x i64) i64 {
    return x + x
}

func keep(mut s Span, d i64)
    preserves s.lo <= s.hi
{
    s.lo = s.lo
}

func all_pos(xs []i64) bool
    ensures forall i: i64 where i >= 0 && i < len(xs): xs[i] == xs[i]
{
    return true
}

func MakeSpan(a i64) Span
    requires a >= 0
{
    return Span{lo: 0, hi: a}
}
`

const b3KindsMain = `package main

import "../kinds"

func main() i64 {
    s := kinds.MakeSpan(1)
    return 0
}
`

// A signed cert may not leave out preserves, spec-only ensures, lemma or struct-invariant obligations.
func TestB3Trust_DepCertCoversEveryContractKind(t *testing.T) {
	dir := t.TempDir()
	libDir, mainPath := filepath.Join(dir, "kinds"), filepath.Join(dir, "app", "main.ao")
	b3Write(t, filepath.Join(libDir, "kinds.ao"), b3KindsLib)
	b3Write(t, mainPath, b3KindsMain)
	u, obs := b3Prove(t, libDir)
	for i := range obs { // as if Viper had proved what the built-in prover left
		if obs[i].Status != "proven" {
			obs[i].Status, obs[i].Solver = "proven", "viper-silicon"
		}
	}
	pub, priv := b3Key(t)
	try := func(name string, keep func(Obligation) bool) (*Diagnostic, error) {
		var kept []Obligation
		for _, o := range obs {
			if keep(o) {
				kept = append(kept, o)
			}
		}
		c := b3Forge(u, kept, b3FullViper(u))
		if err := signCert(&c, priv); err != nil {
			t.Fatal(err)
		}
		p := b3WriteCert(t, filepath.Join(dir, name+".cert.json"), c)
		_, d, err := loadUnitTrusted(mainPath, []string{p}, nil, DepTrust{PubKey: pub})
		return d, err
	}
	if d, err := try("full", func(Obligation) bool { return true }); err != nil || d != nil {
		t.Fatalf("complete signed cert refused: %v %+v", err, d)
	}
	for _, drop := range []struct{ name, fn, kind string }{
		{"lemma", "twice", "lemma"},
		{"preserves", "keep", "preserves"},
		{"spec_ensures", "all_pos", "ensures"},
		{"struct_invariant", "MakeSpan", "struct_invariant"},
	} {
		d, err := try(drop.name, func(o Obligation) bool { return o.Fn != drop.fn || o.Kind != drop.kind })
		if err != nil || d == nil || d.ErrorCode != "E304_CERT_INVALID" {
			t.Errorf("cert without the %s obligation: want E304_CERT_INVALID, got %v %+v", drop.name, err, d)
		}
	}
}

// Tier-2 claims in a dep cert must come from a full-strength verified run.
func TestB3Trust_DepCertTier2Strength(t *testing.T) {
	dir := t.TempDir()
	libDir, mainPath := filepath.Join(dir, "kinds"), filepath.Join(dir, "app", "main.ao")
	b3Write(t, filepath.Join(libDir, "kinds.ao"), b3KindsLib)
	b3Write(t, mainPath, b3KindsMain)
	u, obs := b3Prove(t, libDir)
	for i := range obs {
		if obs[i].Status != "proven" {
			obs[i].Status, obs[i].Solver = "proven", "viper-silicon"
		}
	}
	pub, priv := b3Key(t)
	load := func(name string, vi *ViperInfo, need *ViperConfig) *Diagnostic {
		c := b3Forge(u, obs, vi)
		if err := signCert(&c, priv); err != nil {
			t.Fatal(err)
		}
		p := b3WriteCert(t, filepath.Join(dir, name+".cert.json"), c)
		_, d, err := loadUnitTrusted(mainPath, []string{p}, nil, DepTrust{PubKey: pub, Viper: need})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	noOverflow := b3FullViper(u)
	noOverflow.CheckOverflow = false
	dropped := b3FullViper(u)
	dropped.Dropped = 1
	weakRun := defaultViperConfig()
	weakRun.Enabled, weakRun.CheckOverflow = true, false
	fullRun := defaultViperConfig()
	fullRun.Enabled = true
	for _, tc := range []struct {
		name string
		vi   *ViperInfo
		need *ViperConfig
		ok   bool
	}{
		{"full", b3FullViper(u), &fullRun, true},
		{"no_overflow", noOverflow, nil, false},
		{"no_overflow_viper_run", noOverflow, &fullRun, false},
		{"no_overflow_same_as_run", noOverflow, &weakRun, true},
		{"dropped", dropped, &fullRun, false},
		{"no_viper_record", nil, nil, false},
	} {
		d := load(tc.name, tc.vi, tc.need)
		if tc.ok && d != nil {
			t.Errorf("%s: refused: %s %s", tc.name, d.ErrorCode, d.Message)
		}
		if !tc.ok && (d == nil || d.ErrorCode != "E305_CERT_UNPROVEN") {
			t.Errorf("%s: want E305_CERT_UNPROVEN, got %+v", tc.name, d)
		}
	}
}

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
