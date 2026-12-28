package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
)

// TrustSummary transparently classifies every function in the unit (DESIGN.md Law 5).
type TrustSummary struct {
	ProvenFns         []string `json:"proven_fns"`
	RuntimeCheckedFns []string `json:"runtime_checked_fns"`
	UnsafeFns         []string `json:"unsafe_fns"`
	TrustedNopanic    []string `json:"trusted_nopanic,omitempty"` // extern functions taken at their word

	UnprovenCalls  []UnprovenCall  `json:"unproven_calls,omitempty"`     // not among the obligations, so `status` does not show them
	HiddenPromises []HiddenPromise `json:"hidden_promises,omitempty"`    // of function values and interfaces; not in `status` either
	NothingStated  []string        `json:"nothing_stated_fns,omitempty"` // of the runtime_checked ones: no promise was proven or left open
	AssumedFns     []string        `json:"assumed_fns,omitempty"`        // imported functions used here: their own certificate answers for them
	AlwaysEnds     []string        `json:"always_ends_fns,omitempty"`    // never run forever: each call returns or stops with an error
	NotShownToEnd  []UnshownEnd    `json:"not_shown_to_end,omitempty"`   // the others; what is proven about them holds when they return
	Unconfirmed    []Unconfirmed   `json:"unconfirmed,omitempty"`        // after a Viper run: what only the built-in prover proved
}

// ProverInfo reports exact per-tier solver usage and Z3/gnoprove/viper availability (no silent fallback).
type ProverInfo struct {
	Builtin                 string        `json:"builtin"`
	Z3Available             bool          `json:"z3_available"`
	Z3Path                  string        `json:"z3_path,omitempty"`
	ObligationsBuiltin      int           `json:"obligations_builtin"`
	ObligationsZ3           int           `json:"obligations_z3"`
	ObligationsGnoprove     int           `json:"obligations_gnoprove,omitempty"`
	ObligationsViper        int           `json:"obligations_viper,omitempty"`
	ObligationsTier2Pending int           `json:"obligations_tier2_pending,omitempty"`
	ObligationsUnknown      int           `json:"obligations_unknown"`
	Gnoprove                *GnoproveInfo `json:"gnoprove,omitempty"`
	Viper                   *ViperInfo    `json:"viper,omitempty"`
}

// Cert binds the prover's obligations to the exact source bytes (sha256),
// with optional Ed25519 cryptographic attestation for supply-chain verification.
type Cert struct {
	Prover       string        `json:"prover"`
	Package      string        `json:"package,omitempty"`
	FileHash     string        `json:"file_hash"`
	Deps         []Dep         `json:"deps,omitempty"`
	Status       string        `json:"status"`       // of the promises listed in Obligations, not of every function
	FullyProven  bool          `json:"fully_proven"` // Status is proven and no function is only tested at run time or trusted
	Obligations  []Obligation  `json:"obligations"`
	TrustSummary *TrustSummary `json:"trust_summary,omitempty"`
	ProverInfo   *ProverInfo   `json:"prover_info,omitempty"`
	CertHash     string        `json:"cert_hash"`
	SignerPubKey string        `json:"signer_pubkey,omitempty"`
	Signature    string        `json:"signature,omitempty"`
}

// CertVerifyOpts configures optional cryptographic signature & offline verification.
type CertVerifyOpts struct {
	PubKey  ed25519.PublicKey
	Offline bool
}

// certSigDomain starts every signed payload, so a signature over another kind of message
// (or an older payload layout) never verifies as a certificate signature.
const certSigDomain = "aion-cert-sig-v2\n"

// certSignPayload is what Ed25519 signs: the whole certificate, signer_pubkey included,
// with only the signature left out, so every field present or future is bound.
func certSignPayload(c Cert) []byte {
	c.Signature = ""
	b, _ := json.Marshal(c)
	return append([]byte(certSigDomain), b...)
}

// generateCertKeypair generates an Ed25519 keypair and saves <prefix>.key (0600) and <prefix>.pub (0644).
// It never overwrites or follows an existing file or symlink at either path.
func generateCertKeypair(prefix string) (string, string, string, error) {
	if prefix == "" {
		prefix = "aion-cert"
	}
	privPath := prefix + ".key"
	pubPath := prefix + ".pub"
	for _, p := range []string{privPath, pubPath} {
		if _, err := os.Lstat(p); err == nil {
			return "", "", "", fmt.Errorf("refusing to overwrite existing %s; remove it or pick another -o prefix", p)
		} else if !os.IsNotExist(err) {
			return "", "", "", err
		}
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", "", "", err
	}
	pubHex := hex.EncodeToString(pub)
	if err := writeNewFile(privPath, []byte(hex.EncodeToString(priv)+"\n"), 0o600); err != nil {
		return "", "", "", err
	}
	if err := writeNewFile(pubPath, []byte(pubHex+"\n"), 0o644); err != nil {
		_ = os.Remove(privPath)
		return "", "", "", err
	}
	return privPath, pubPath, pubHex, nil
}

// writeNewFile creates path, failing if anything (a symlink included) is already there.
func writeNewFile(path string, data []byte, perm os.FileMode) error {
	fh, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
	if err != nil {
		return err
	}
	if _, err := fh.Write(data); err != nil {
		_ = fh.Close()
		_ = os.Remove(path)
		return err
	}
	if err := fh.Close(); err != nil {
		_ = os.Remove(path)
		return err
	}
	return nil
}

func loadEd25519PrivateKey(pathOrHex string) (ed25519.PrivateKey, error) {
	s := strings.TrimSpace(pathOrHex)
	if raw, err := os.ReadFile(s); err == nil {
		s = strings.TrimSpace(string(raw))
	}
	b, err := hex.DecodeString(s)
	if err != nil {
		// Never echo the input: it may be a mistyped secret key.
		return nil, fmt.Errorf("invalid Ed25519 private key: not a readable key file nor 32/64 hex bytes")
	}
	switch len(b) {
	case ed25519.SeedSize:
		return ed25519.NewKeyFromSeed(b), nil
	case ed25519.PrivateKeySize:
		// The last 32 bytes are the public key; signing with a wrong one can leak the secret seed.
		if want := ed25519.NewKeyFromSeed(b[:ed25519.SeedSize]); !bytes.Equal(b, want) {
			return nil, fmt.Errorf("invalid Ed25519 private key: public half does not match its seed")
		}
		return ed25519.PrivateKey(b), nil
	default:
		return nil, fmt.Errorf("invalid Ed25519 private key length %d bytes (expected 32 or 64)", len(b))
	}
}

func loadEd25519PublicKey(pathOrHex string) (ed25519.PublicKey, error) {
	s := strings.TrimSpace(pathOrHex)
	// Always prefer a direct 64-hex Ed25519 public key before checking the filesystem,
	// so an untrusted repo file named `<trusted-hex>` can never shadow `--pubkey <hex>`.
	if len(s) == ed25519.PublicKeySize*2 {
		if b, err := hex.DecodeString(s); err == nil && len(b) == ed25519.PublicKeySize {
			return ed25519.PublicKey(b), nil
		}
	}
	if raw, err := os.ReadFile(s); err == nil {
		s = strings.TrimSpace(string(raw))
	}
	b, err := hex.DecodeString(s)
	if err != nil {
		return nil, fmt.Errorf("invalid Ed25519 public key %q: %w", pathOrHex, err)
	}
	if len(b) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("invalid Ed25519 public key length %d bytes (expected 32)", len(b))
	}
	return ed25519.PublicKey(b), nil
}

func signCert(c *Cert, priv ed25519.PrivateKey) error {
	if c == nil || len(priv) != ed25519.PrivateKeySize {
		return fmt.Errorf("invalid certificate or Ed25519 private key")
	}
	pub := priv.Public().(ed25519.PublicKey)
	c.SignerPubKey = hex.EncodeToString(pub)
	sig := ed25519.Sign(priv, certSignPayload(*c))
	c.Signature = hex.EncodeToString(sig)
	return nil
}

func verifyCertSignature(c Cert, pub ed25519.PublicKey) error {
	if c.Signature == "" || c.SignerPubKey == "" {
		return fmt.Errorf("E306_CERT_SIGNATURE_INVALID: certificate is unsigned")
	}
	wantPubHex := hex.EncodeToString(pub)
	if !strings.EqualFold(c.SignerPubKey, wantPubHex) {
		return fmt.Errorf("E306_CERT_SIGNATURE_INVALID: signer_pubkey %s does not match trusted pubkey %s", c.SignerPubKey, wantPubHex)
	}
	sig, err := hex.DecodeString(c.Signature)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return fmt.Errorf("E306_CERT_SIGNATURE_INVALID: malformed Ed25519 signature")
	}
	if !ed25519.Verify(pub, certSignPayload(c), sig) {
		return fmt.Errorf("E306_CERT_SIGNATURE_INVALID: Ed25519 signature verification failed (tampered certificate or wrong key)")
	}
	return nil
}

const proverID = "aion-lia-smt-v2"

func buildCert(fileHash, pkg string, deps []Dep, obs []Obligation) Cert {
	return buildCertFull(fileHash, pkg, deps, obs, nil, nil)
}

func buildCertFull(fileHash, pkg string, deps []Dep, obs []Obligation, trust *TrustSummary, pi *ProverInfo) Cert {
	c := Cert{
		Prover:       proverID,
		Package:      pkg,
		FileHash:     fileHash,
		Deps:         deps,
		Status:       "proven",
		Obligations:  obs,
		TrustSummary: trust,
		ProverInfo:   pi,
	}
	if c.Obligations == nil {
		c.Obligations = []Obligation{}
	}
	hasUnknown := false
	hasTier2Pending := false
	for _, o := range obs {
		if o.Status == "tier2_pending" {
			hasTier2Pending = true
		} else if o.Status != "proven" {
			hasUnknown = true
		}
	}
	if hasUnknown {
		c.Status = "partial"
	} else if hasTier2Pending {
		c.Status = "tier2_pending"
	}
	c.FullyProven = c.Status == "proven" && trust != nil && len(trust.RuntimeCheckedFns)+len(trust.UnsafeFns) == 0
	cCanon := normalizeCertForHash(c)
	body, _ := json.Marshal(cCanon)
	ch := sha256.Sum256(body)
	c.CertHash = "sha256:" + hex.EncodeToString(ch[:])
	return c
}

// certSelfCheck rejects a certificate whose prover, cert_hash, status or fully_proven
// differ from what its own contents give. It says nothing about who made it.
func certSelfCheck(c Cert) error {
	if c.Prover != proverID {
		return fmt.Errorf("E304_CERT_INVALID: unexpected prover %q (expected %q)", c.Prover, proverID)
	}
	if strings.TrimSpace(c.FileHash) == "" {
		return fmt.Errorf("E304_CERT_INVALID: certificate file_hash is empty")
	}
	exp := buildCertFull(c.FileHash, c.Package, c.Deps, c.Obligations, c.TrustSummary, c.ProverInfo)
	if c.CertHash != exp.CertHash || c.Status != exp.Status || c.FullyProven != exp.FullyProven {
		return fmt.Errorf("E304_CERT_INVALID: certificate fails its own cert_hash/status/fully_proven integrity check")
	}
	return nil
}

// normalizeCertForHash strips host-specific filesystem paths (such as Z3Path) and signature
// envelope fields so CertHash is deterministic and portable across macOS and Linux hosts.
func normalizeCertForHash(c Cert) Cert {
	c.CertHash = ""
	c.SignerPubKey = ""
	c.Signature = ""
	if c.ProverInfo != nil {
		pi := *c.ProverInfo
		pi.Z3Path = ""
		if pi.Viper != nil {
			vi := *pi.Viper
			vi.Z3Path = ""
			if vi.Lean != nil {
				li := *vi.Lean
				li.ManifestPath = ""
				vi.Lean = &li
			}
			pi.Viper = &vi
		}
		c.ProverInfo = &pi
	}
	return c
}

func depsEqual(a, b []Dep) bool {
	if len(a) != len(b) {
		return false
	}
	am := make(map[string]string, len(a))
	for _, d := range a {
		am[d.Package] = d.CertHash
	}
	for _, d := range b {
		if am[d.Package] != d.CertHash {
			return false
		}
	}
	return true
}

func jsonEqual(a, b any) bool {
	ab, _ := json.Marshal(a)
	bb, _ := json.Marshal(b)
	return bytes.Equal(ab, bb)
}

func computeTrustSummary(f *File, obs []Obligation) *TrustSummary {
	if f == nil {
		return nil
	}
	provenByFn := map[string]int{}
	nonProvenByFn := map[string]int{}
	for _, o := range obs {
		if o.Status == "proven" {
			provenByFn[o.Fn]++
		} else {
			nonProvenByFn[o.Fn]++
		}
	}
	ts := &TrustSummary{
		ProvenFns:         []string{},
		RuntimeCheckedFns: []string{},
		UnsafeFns:         []string{},
		TrustedNopanic:    trustedNopanic(f),
	}
	ts.AlwaysEnds, ts.NotShownToEnd = endsOf(f)
	ts.AssumedFns = importedUses(f)
	usedImp := map[string]bool{}
	for _, nm := range ts.AssumedFns {
		usedImp[nm] = true
	}
	used := usedTemplates(f)
	for _, fn := range f.Funcs {
		if fn.Imported {
			if fn.ExternABI != "" && usedImp[fn.Name] {
				ts.UnsafeFns = append(ts.UnsafeFns, fn.Name)
			}
			continue
		}
		if used[fn] {
			continue
		}
		if fn.ExternABI == "" && len(fn.TypeParams) == 0 && provenByFn[fn.Name]+nonProvenByFn[fn.Name] == 0 {
			ts.NothingStated = append(ts.NothingStated, fn.Name)
		}
		if fn.ExternABI != "" {
			ts.UnsafeFns = append(ts.UnsafeFns, fn.Name)
		} else if provenByFn[fn.Name] > 0 && nonProvenByFn[fn.Name] == 0 {
			ts.ProvenFns = append(ts.ProvenFns, fn.Name)
		} else {
			ts.RuntimeCheckedFns = append(ts.RuntimeCheckedFns, fn.Name)
		}
	}
	return ts
}

// usedTemplates are the generic functions that a use here gave types to: each such instance is
// judged and listed by itself.
func usedTemplates(f *File) map[*FnDecl]bool {
	used := map[*FnDecl]bool{}
	for _, fn := range f.Funcs {
		if fn.Template != nil {
			used[fn.Template] = true
		}
	}
	return used
}

// importedUses lists the imported functions that f's own code and promises call.
func importedUses(f *File) (out []string) {
	imported := map[string]bool{}
	for _, fn := range f.Funcs {
		imported[fn.Name] = fn.Imported && !fn.Ghost && fn.Pkg != preludeOriginPkg
	}
	use := func(e Expr) {
		if c, ok := e.(*CallExpr); ok && imported[c.Callee] {
			imported[c.Callee] = false
			out = append(out, sourceNames(c.Callee))
		}
	}
	for _, fn := range f.Funcs {
		if fn.Imported || fn.Ghost {
			continue
		}
		for _, ct := range fn.Contracts {
			visitExpr(ct.Expr, use, nil)
		}
		visitStmts(fn.Body, use, nil)
	}
	slices.Sort(out)
	return out
}

func computeProverInfo(obs []Obligation, gpInfo *GnoproveInfo) *ProverInfo {
	return computeProverInfoWithTier2(obs, gpInfo, nil)
}

func computeProverInfoWithTier2(obs []Obligation, gpInfo *GnoproveInfo, vpInfo *ViperInfo) *ProverInfo {
	z3 := findZ3Binary()
	pi := &ProverInfo{
		Builtin:     proverID,
		Z3Available: z3 != "",
		Z3Path:      z3,
		Gnoprove:    gpInfo,
		Viper:       vpInfo,
	}
	for _, o := range obs {
		if o.Status == "tier2_pending" {
			pi.ObligationsTier2Pending++
		} else if o.Status != "proven" {
			pi.ObligationsUnknown++
		} else if o.Solver == "z3" || o.Solver == "z3-smt2" {
			pi.ObligationsZ3++
		} else if strings.HasPrefix(o.Solver, "gnoprove-") {
			pi.ObligationsGnoprove++
		} else if strings.HasPrefix(o.Solver, "viper-") {
			pi.ObligationsViper++
		} else {
			pi.ObligationsBuiltin++
		}
	}
	return pi
}

// certFor builds u's cert; single-file `main` packages stay unnamed (M5 format).
func certFor(u *Unit, obs []Obligation) Cert {
	return certForWithTier2(u, obs, nil, nil)
}

func certForWithGnoprove(u *Unit, obs []Obligation, gpInfo *GnoproveInfo) Cert {
	return certForWithTier2(u, obs, gpInfo, nil)
}

func certForWithTier2(u *Unit, obs []Obligation, gpInfo *GnoproveInfo, vpInfo *ViperInfo) Cert {
	pkg := certPackage(u)
	trust := computeTrustSummary(u.File, obs)
	if trust != nil && vpInfo != nil {
		// A function Viper left out is not proven, whatever the built-in prover found in it.
		trust.ProvenFns = slices.DeleteFunc(trust.ProvenFns, func(fn string) bool {
			out := slices.Contains(vpInfo.NotChecked, fn)
			if out {
				trust.RuntimeCheckedFns = append(trust.RuntimeCheckedFns, fn)
			}
			return out
		})
	}
	trust.leaveOpen(u.File, gpInfo, vpInfo)
	obs, unconfirmed := confirm(u.File, obs, vpInfo)
	if trust != nil {
		trust.Unconfirmed = unconfirmed
	}
	obs, trust, gpInfo, vpInfo = withSourceNames(obs), withSourceNames(trust), withSourceNames(gpInfo), withSourceNames(vpInfo)
	pi := computeProverInfoWithTier2(obs, gpInfo, vpInfo)
	c := buildCertFull(u.FileHash, pkg, u.Deps, obs, trust, pi)
	markProvedHere(c) // every caller passes obligations this process proved
	return c
}

// leaveOpen lists the calls of f that no prover settled; their functions are not proven.
func (t *TrustSummary) leaveOpen(f *File, gp *GnoproveInfo, vp *ViperInfo) {
	if t == nil {
		return
	}
	open := map[string]bool{}
	settled := func(fn string) bool {
		return vp != nil && vp.Verdict == "verified" && slices.Contains(vp.VerifiedFns, fn) ||
			gp != nil && gp.Verdict == "verified" && slices.Contains(gp.VerifiedFns, fn)
	}
	for _, c := range f.UnprovenCalls {
		if !settled(c.Fn) {
			t.UnprovenCalls, open[c.Fn] = append(t.UnprovenCalls, c), true
		}
	}
	for _, h := range f.HiddenPromises {
		if !settled(h.Fn) {
			t.HiddenPromises, open[h.Fn] = append(t.HiddenPromises, h), true
		}
	}
	isOpen := func(fn string) bool { return open[fn] }
	t.NothingStated = slices.DeleteFunc(t.NothingStated, isOpen)
	for _, fn := range t.ProvenFns {
		if open[fn] {
			t.RuntimeCheckedFns = append(t.RuntimeCheckedFns, fn)
		}
	}
	t.ProvenFns = slices.DeleteFunc(t.ProvenFns, isOpen)
}

func makeCert(u *Unit, obs []Obligation) []byte {
	return makeCertWithTier2(u, obs, nil, nil)
}

func makeCertWithGnoprove(u *Unit, obs []Obligation, gpInfo *GnoproveInfo) []byte {
	return makeCertWithTier2(u, obs, gpInfo, nil)
}

func makeCertWithTier2(u *Unit, obs []Obligation, gpInfo *GnoproveInfo, vpInfo *ViperInfo) []byte {
	b, _ := json.MarshalIndent(certForWithTier2(u, obs, gpInfo, vpInfo), "", "  ")
	return append(b, '\n')
}

func makeSignedCertWithTier2(u *Unit, obs []Obligation, gpInfo *GnoproveInfo, vpInfo *ViperInfo, priv ed25519.PrivateKey) ([]byte, error) {
	c := certForWithTier2(u, obs, gpInfo, vpInfo)
	if len(priv) > 0 {
		if err := signCert(&c, priv); err != nil {
			return nil, err
		}
	}
	b, _ := json.MarshalIndent(c, "", "  ")
	return append(b, '\n'), nil
}

// applyTier2Discharge upgrades unresolved Tier-1 obligations on functions proved by Tier-2.
// `nopanic` is left to dischargeNopanic: a verified function may hold operations Viper skipped.
func applyTier2Discharge(obs []Obligation, verifiedFns []string, solverTag string, extraObs []Obligation) []Obligation {
	out := append([]Obligation(nil), obs...)
	if len(verifiedFns) > 0 {
		vset := map[string]bool{}
		for _, fn := range verifiedFns {
			vset[fn] = true
		}
		for i := range out {
			if out[i].Status != "proven" && vset[out[i].Fn] && out[i].Kind != "nopanic" {
				out[i].Status = "proven"
				out[i].Solver = solverTag
			}
		}
	}
	return append(out, extraObs...)
}

// verifyCert re-proves the file and requires an identical, fully proven cert.
func verifyCert(u *Unit, obs []Obligation, path string) error {
	return verifyCertWithTier2(u, obs, path, GnoproveConfig{}, ViperConfig{})
}

// verifyCertWithTier2 re-proves the file (including Tier-2 Viper or gnoprove when present or requested)
// and rejects stale sources, tampered obligations/metadata, or unproven certificates.
func verifyCertWithTier2(u *Unit, obs []Obligation, path string, gpCfg GnoproveConfig, vpCfg ViperConfig) error {
	return verifyCertWithOptions(u, obs, path, gpCfg, vpCfg, CertVerifyOpts{})
}

// verifyCertWithOptions supports optional Ed25519 public-key signature checking (`--pubkey`)
// and sub-5ms offline cryptographic verification (`--offline`, no JVM/Z3 invocation).
func verifyCertWithOptions(u *Unit, obs []Obligation, path string, gpCfg GnoproveConfig, vpCfg ViperConfig, opts CertVerifyOpts) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var got Cert
	if err := decodeStrictJSON(raw, &got); err != nil {
		return fmt.Errorf("E304_CERT_INVALID: %v", err)
	}
	if got.FileHash != u.FileHash {
		return fmt.Errorf("E303_CERT_STALE: source hash %s does not match certificate %s", u.FileHash, got.FileHash)
	}
	if err := certSelfCheck(got); err != nil {
		return err
	}
	if len(opts.PubKey) > 0 {
		if err := verifyCertSignature(got, opts.PubKey); err != nil {
			return err
		}
	} else if got.Signature != "" || got.SignerPubKey != "" {
		rawPub, perr := hex.DecodeString(strings.TrimSpace(got.SignerPubKey))
		if perr != nil || len(rawPub) != ed25519.PublicKeySize {
			return fmt.Errorf("E306_CERT_SIGNATURE_INVALID: malformed signer_pubkey")
		}
		if err := verifyCertSignature(got, ed25519.PublicKey(rawPub)); err != nil {
			return err
		}
	}
	if !depsEqual(got.Deps, u.Deps) {
		return fmt.Errorf("E303_CERT_STALE: certificate dependency hashes do not match current dependencies")
	}
	if opts.Offline {
		if len(opts.PubKey) == 0 {
			return fmt.Errorf("E306_CERT_SIGNATURE_INVALID: --offline verification requires --pubkey <pubfile|hex> to authenticate the certificate")
		}
		if got.Status != "proven" {
			return fmt.Errorf("E305_CERT_UNPROVEN: certificate status is %q", got.Status)
		}
		return checkOfflineTier2(u, got, gpCfg, vpCfg)
	}

	hasViperCert := got.ProverInfo != nil && got.ProverInfo.Viper != nil
	hasGpCert := got.ProverInfo != nil && got.ProverInfo.Gnoprove != nil
	if vpCfg.Enabled && !hasViperCert {
		return fmt.Errorf("E304_CERT_INVALID: --viper verification requested but certificate contains no viper prover_info")
	}
	if gpCfg.Enabled && !hasGpCert {
		return fmt.Errorf("E304_CERT_INVALID: --gnoprove verification requested but certificate contains no gnoprove prover_info")
	}
	if !hasViperCert && !hasGpCert {
		return verifyTier1Cert(u, obs, got)
	}

	// Tier-2: every block the cert carries is re-run, gnoprove first as `check` does.
	merged := obs
	var gpInfo *GnoproveInfo
	if hasGpCert {
		gg := got.ProverInfo.Gnoprove
		if gpCfg.BackendExplicit && !tier2BackendIs(gpCfg.Backend, gg.Backend) {
			return fmt.Errorf("E304_CERT_INVALID: --gnoprove-backend %s requested but certificate records gnoprove backend %q", gpCfg.Backend, gg.Backend)
		}
		runCfg := gpCfg
		if !gpCfg.Enabled {
			if !gg.CheckOverflow || !gg.Vacuity || !gg.StrictAI {
				return fmt.Errorf("E304_CERT_INVALID: gnoprove certificate disables required verification checks (check_overflow=%v vacuity=%v strict_ai=%v)", gg.CheckOverflow, gg.Vacuity, gg.StrictAI)
			}
			runCfg = GnoproveConfig{
				Backend:       "silicon",
				CheckOverflow: gg.CheckOverflow,
				Vacuity:       gg.Vacuity,
				StrictAI:      gg.StrictAI,
				AutoFold:      gg.AutoFold,
				AutoFrame:     gg.AutoFrame,
				Warm:          true,
			}
		}
		if gg.Backend != "" { // equal to an explicit request, checked above
			runCfg.Backend = tier2RunBackend(gg.Backend)
		}
		gpObs, info, gpDiag := runGnoproveVerify(u.File, runCfg)
		if gpDiag != nil {
			return fmt.Errorf("%s: %s", gpDiag.ErrorCode, gpDiag.Message)
		}
		if info == nil || info.Verdict != "verified" || info.Dropped > 0 {
			return fmt.Errorf("E305_CERT_UNPROVEN: gnoprove re-verification did not achieve verified verdict")
		}
		if !jsonEqual(gg, info) {
			return fmt.Errorf("E304_CERT_INVALID: gnoprove certificate metadata does not match re-verification")
		}
		merged = applyTier2Discharge(merged, info.VerifiedFns, "gnoprove-"+info.Backend, gpObs)
		gpInfo = info
	}

	var vpInfo *ViperInfo
	if hasViperCert {
		gv := got.ProverInfo.Viper
		if vpCfg.BackendExplicit && !tier2BackendIs(vpCfg.Backend, gv.Backend) {
			return fmt.Errorf("E304_CERT_INVALID: --viper-backend %s requested but certificate records viper backend %q", vpCfg.Backend, gv.Backend)
		}
		runCfg := vpCfg
		if !vpCfg.Enabled {
			if !gv.CheckOverflow || !gv.Vacuity || !gv.StrictAI {
				return fmt.Errorf("E304_CERT_INVALID: viper certificate disables required verification checks (check_overflow=%v vacuity=%v strict_ai=%v)", gv.CheckOverflow, gv.Vacuity, gv.StrictAI)
			}
			runCfg = defaultViperConfig()
			runCfg.CheckOverflow = gv.CheckOverflow
			runCfg.Vacuity = gv.Vacuity
			runCfg.StrictAI = gv.StrictAI
			runCfg.AutoFold = gv.AutoFold
		}
		if gv.Backend != "" { // equal to an explicit request, checked above
			runCfg.Backend = tier2RunBackend(gv.Backend)
		}
		vpObs, info, emitted, vpDiag := runViperVerify(u.File, runCfg)
		if vpDiag != nil {
			return fmt.Errorf("%s: %s", vpDiag.ErrorCode, vpDiag.Message)
		}
		if info == nil || info.Verdict != "verified" || info.Dropped > 0 {
			return fmt.Errorf("E305_CERT_UNPROVEN: viper re-verification did not achieve verified verdict")
		}
		if gv.Available != info.Available || gv.Backend != info.Backend || gv.Verdict != info.Verdict ||
			gv.CheckOverflow != info.CheckOverflow || gv.Vacuity != info.Vacuity ||
			gv.StrictAI != info.StrictAI || gv.AutoFold != info.AutoFold ||
			gv.Dropped != info.Dropped || gv.Covered != info.Covered ||
			gv.VprLines != info.VprLines || gv.ImageOrJar != info.ImageOrJar ||
			!jsonEqual(gv.Lean, info.Lean) || !jsonEqual(gv.Mutation, info.Mutation) ||
			!slices.Equal(gv.VerifiedFns, info.VerifiedFns) {
			return fmt.Errorf("E304_CERT_INVALID: viper certificate metadata does not match re-verification")
		}
		merged = applyTier2Discharge(merged, info.VerifiedFns, "viper-"+info.Backend, vpObs)
		dischargeNopanic(u.File, merged, emitted, info)
		vpInfo = info
	}

	want := certForWithTier2(u, merged, gpInfo, vpInfo)
	if got.Package != want.Package {
		return fmt.Errorf("E304_CERT_INVALID: certificate package %q does not match source package %q", got.Package, want.Package)
	}
	if !jsonEqual(got.TrustSummary, want.TrustSummary) {
		return fmt.Errorf("E304_CERT_INVALID: certificate trust_summary does not match re-verification")
	}
	gp, wp := got.ProverInfo, want.ProverInfo
	if gp.ObligationsBuiltin != wp.ObligationsBuiltin || gp.ObligationsZ3 != wp.ObligationsZ3 ||
		gp.ObligationsGnoprove != wp.ObligationsGnoprove || gp.ObligationsViper != wp.ObligationsViper ||
		gp.ObligationsUnknown != wp.ObligationsUnknown || gp.ObligationsTier2Pending != wp.ObligationsTier2Pending {
		return fmt.Errorf("E304_CERT_INVALID: certificate obligation counters do not match re-verification")
	}
	if !jsonEqual(got.Obligations, want.Obligations) {
		return fmt.Errorf("E304_CERT_INVALID: certificate obligations do not match re-verified obligations")
	}
	if got.Status != "proven" {
		return fmt.Errorf("E305_CERT_UNPROVEN: certificate status is %q", got.Status)
	}
	return nil
}

// verifyTier1Cert requires the cert to equal a fresh Tier-1 cert, ignoring the signature envelope and Z3Path.
func verifyTier1Cert(u *Unit, obs []Obligation, got Cert) error {
	want := certFor(u, obs)
	gotNorm := normalizeCertForHash(got)
	wantNorm := normalizeCertForHash(want)
	a, _ := json.Marshal(gotNorm)
	b, _ := json.Marshal(wantNorm)
	if !bytes.Equal(a, b) {
		return fmt.Errorf("E304_CERT_INVALID: certificate does not match re-checked obligations")
	}
	if got.Status != "proven" {
		return fmt.Errorf("E305_CERT_UNPROVEN: certificate status is %q", got.Status)
	}
	return nil
}

// tier2RunBackend turns a recorded backend into the config value that produces it.
func tier2RunBackend(recorded string) string {
	if recorded == "silicon+carbon" {
		return "both"
	}
	return recorded
}

// tier2BackendIs reports whether a cert's recorded backend is the one the user asked for.
func tier2BackendIs(requested, recorded string) bool {
	if requested == "" {
		requested = "silicon"
	}
	return recorded != "" && tier2RunBackend(recorded) == requested
}

// certPackage is the package name a cert for u records: single-file `main` stays unnamed.
func certPackage(u *Unit) string {
	if u.File.Package == "main" {
		return ""
	}
	return u.File.Package
}

// checkOfflineTier2 holds a signed cert, without running any prover, to what an online
// re-run would demand: same package, full-strength Tier-2 blocks, requested backend, every function.
func checkOfflineTier2(u *Unit, got Cert, gpCfg GnoproveConfig, vpCfg ViperConfig) error {
	if want := certPackage(u); got.Package != want {
		return fmt.Errorf("E304_CERT_INVALID: certificate package %q does not match source package %q", got.Package, want)
	}
	var gv *ViperInfo
	var gg *GnoproveInfo
	if got.ProverInfo != nil {
		gv, gg = got.ProverInfo.Viper, got.ProverInfo.Gnoprove
	}
	if vpCfg.Enabled || gv != nil {
		if gv == nil {
			return fmt.Errorf("E305_CERT_UNPROVEN: certificate does not contain a verified Tier-2 Viper attestation")
		}
		if err := offlineTier2Strength("viper", gv.Available, gv.Verdict, gv.Dropped, gv.CheckOverflow, gv.Vacuity, gv.StrictAI); err != nil {
			return err
		}
		if vpCfg.BackendExplicit && !tier2BackendIs(vpCfg.Backend, gv.Backend) {
			return fmt.Errorf("E304_CERT_INVALID: --viper-backend %s requested but certificate records viper backend %q", vpCfg.Backend, gv.Backend)
		}
		var only map[string]bool
		if vpCfg.Enabled {
			only = vpCfg.OnlyFns
		}
		emitted, err := emitViperWithSourceMap(u.File, ViperEmitOptions{OnlyFns: only, ForVerify: true, CheckOverflow: true, AutoFold: gv.AutoFold})
		if err != nil {
			return fmt.Errorf("E304_CERT_INVALID: cannot lower source to Viper to check coverage: %v", err)
		}
		if err := offlineTier2Coverage("viper", emitted.EmittedFns, gv.VerifiedFns); err != nil {
			return err
		}
		if gv.Lean != nil && gv.Lean.PremiseCount > 0 && !gv.Lean.CheckedByLean {
			return fmt.Errorf("E305_CERT_UNPROVEN: certificate records %d Lean premises that were not checked by Lean", gv.Lean.PremiseCount)
		}
	}
	if gpCfg.Enabled || gg != nil {
		if gg == nil {
			return fmt.Errorf("E305_CERT_UNPROVEN: certificate does not contain a verified Tier-2 gnoprove attestation")
		}
		if err := offlineTier2Strength("gnoprove", gg.Available, gg.Verdict, gg.Dropped, gg.CheckOverflow, gg.Vacuity, gg.StrictAI); err != nil {
			return err
		}
		if gpCfg.BackendExplicit && !tier2BackendIs(gpCfg.Backend, gg.Backend) {
			return fmt.Errorf("E304_CERT_INVALID: --gnoprove-backend %s requested but certificate records gnoprove backend %q", gpCfg.Backend, gg.Backend)
		}
		var only map[string]bool
		if gpCfg.Enabled {
			only = gpCfg.OnlyFns
		}
		emitted, err := emitGnoWithSourceMap(u.File, GnoEmitOptions{OnlyFns: only, ForVerify: true})
		if err != nil {
			return fmt.Errorf("E304_CERT_INVALID: cannot lower source to Gno to check coverage: %v", err)
		}
		if err := offlineTier2Coverage("gnoprove", gnoDeclaredFns(emitted.Source), gg.VerifiedFns); err != nil {
			return err
		}
	}
	return nil
}

func offlineTier2Strength(tool string, available bool, verdict string, dropped int, overflow, vacuity, strictAI bool) error {
	if !available || verdict != "verified" || dropped > 0 {
		return fmt.Errorf("E305_CERT_UNPROVEN: certificate does not contain a verified Tier-2 %s attestation (available=%v verdict=%q dropped=%d)", tool, available, verdict, dropped)
	}
	if !overflow || !vacuity || !strictAI {
		return fmt.Errorf("E304_CERT_INVALID: %s certificate disables required verification checks (check_overflow=%v vacuity=%v strict_ai=%v)", tool, overflow, vacuity, strictAI)
	}
	return nil
}

// offlineTier2Coverage requires every function a full run targets to be among those the cert verified.
func offlineTier2Coverage(tool string, targets, verified []string) error {
	var missing []string
	for _, fn := range uniqueSorted(targets) {
		if !slices.Contains(verified, fn) {
			missing = append(missing, fn)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("E305_CERT_UNPROVEN: %s certificate does not cover %s (was it made with --%s-fn?)", tool, strings.Join(missing, ", "), tool)
	}
	return nil
}
