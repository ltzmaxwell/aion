package cert

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

const (
	// ProverID identifies the Aion certificate prover schema version.
	ProverID = "aion-lia-smt-v2"

	// CertSigDomain starts every signed payload, so a signature over another kind of message
	// (or an older payload layout) never verifies as a certificate signature.
	CertSigDomain = "aion-cert-sig-v2\n"
)

// SignPayload is what Ed25519 signs: the whole certificate, signer_pubkey included,
// with only the signature left out, so every field present or future is bound.
func SignPayload(c Cert) []byte {
	c.Signature = ""
	b, _ := json.Marshal(c)
	return append([]byte(CertSigDomain), b...)
}

// GenerateKeypair generates an Ed25519 keypair and saves <prefix>.key (0600) and <prefix>.pub (0644).
// It never overwrites or follows an existing file or symlink at either path.
func GenerateKeypair(prefix string) (string, string, string, error) {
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
	if err := WriteNewFile(privPath, []byte(hex.EncodeToString(priv)+"\n"), 0o600); err != nil {
		return "", "", "", err
	}
	if err := WriteNewFile(pubPath, []byte(pubHex+"\n"), 0o644); err != nil {
		_ = os.Remove(privPath)
		return "", "", "", err
	}
	return privPath, pubPath, pubHex, nil
}

// WriteNewFile creates path, failing if anything (a symlink included) is already there.
func WriteNewFile(path string, data []byte, perm os.FileMode) error {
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

// LoadEd25519PrivateKey reads an Ed25519 seed (32 bytes) or private key (64 bytes) from path or hex.
func LoadEd25519PrivateKey(pathOrHex string) (ed25519.PrivateKey, error) {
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

// LoadEd25519PublicKey reads an Ed25519 public key (32 bytes) from direct 64-hex or file path.
func LoadEd25519PublicKey(pathOrHex string) (ed25519.PublicKey, error) {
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

// Sign attaches an Ed25519 signature over SignPayload(*c) to c.
func Sign(c *Cert, priv ed25519.PrivateKey) error {
	if c == nil || len(priv) != ed25519.PrivateKeySize {
		return fmt.Errorf("invalid certificate or Ed25519 private key")
	}
	pub := priv.Public().(ed25519.PublicKey)
	c.SignerPubKey = hex.EncodeToString(pub)
	sig := ed25519.Sign(priv, SignPayload(*c))
	c.Signature = hex.EncodeToString(sig)
	return nil
}

// VerifySignature checks c's Ed25519 signature against pub.
func VerifySignature(c Cert, pub ed25519.PublicKey) error {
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
	if !ed25519.Verify(pub, SignPayload(c), sig) {
		return fmt.Errorf("E306_CERT_SIGNATURE_INVALID: Ed25519 signature verification failed (tampered certificate or wrong key)")
	}
	return nil
}

// Build constructs a certificate without TrustSummary or ProverInfo.
func Build(fileHash, pkg string, deps []Dep, obs []Obligation) Cert {
	return BuildFull(fileHash, pkg, deps, obs, nil, nil)
}

// BuildFull constructs a canonical certificate and computes its deterministic CertHash.
func BuildFull(fileHash, pkg string, deps []Dep, obs []Obligation, trust *TrustSummary, pi *ProverInfo) Cert {
	c := Cert{
		Prover:       ProverID,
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
	cCanon := NormalizeForHash(c)
	body, _ := json.Marshal(cCanon)
	ch := sha256.Sum256(body)
	c.CertHash = "sha256:" + hex.EncodeToString(ch[:])
	return c
}

// SelfCheck rejects a certificate whose prover, cert_hash, status or fully_proven
// differ from what its own contents give. It says nothing about who made it.
func SelfCheck(c Cert) error {
	if c.Prover != ProverID {
		return fmt.Errorf("E304_CERT_INVALID: unexpected prover %q (expected %q)", c.Prover, ProverID)
	}
	if strings.TrimSpace(c.FileHash) == "" {
		return fmt.Errorf("E304_CERT_INVALID: certificate file_hash is empty")
	}
	exp := BuildFull(c.FileHash, c.Package, c.Deps, c.Obligations, c.TrustSummary, c.ProverInfo)
	if c.CertHash != exp.CertHash || c.Status != exp.Status || c.FullyProven != exp.FullyProven {
		return fmt.Errorf("E304_CERT_INVALID: certificate fails its own cert_hash/status/fully_proven integrity check")
	}
	return nil
}

// NormalizeForHash strips host-specific filesystem paths (such as Z3Path) and signature
// envelope fields so CertHash is deterministic and portable across macOS and Linux hosts.
func NormalizeForHash(c Cert) Cert {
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

// DepsEqual reports whether two dependency lists pin identical packages to identical cert hashes.
func DepsEqual(a, b []Dep) bool {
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

// JSONEqual reports whether two values marshal to identical JSON bytes.
func JSONEqual(a, b any) bool {
	ab, _ := json.Marshal(a)
	bb, _ := json.Marshal(b)
	return bytes.Equal(ab, bb)
}

// Tier2RunBackend turns a recorded backend into the config value that produces it.
func Tier2RunBackend(recorded string) string {
	if recorded == "silicon+carbon" {
		return "both"
	}
	return recorded
}
