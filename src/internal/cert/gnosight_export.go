package cert

import (
	"crypto/ed25519"
	"encoding/hex"
	"fmt"
	"slices"
	"sort"
	"strings"
)

// ExportGnoSight validates an Aion `.cert.json` (fail-closed against tampering or invalid
// Ed25519 signatures) and converts it into GnoSight's `aion/cert/v1` schema while strictly
// enforcing Radical Honesty (auto-downgrading excerpt/unknown/pending/unsafe/dropped certs to PARTIAL).
func ExportGnoSight(c Cert, opts GnoSightExportOpts) (*GnoSightCert, error) {
	// 1. Recompute canonical cert_hash & status (including TrustSummary & ProverInfo) to reject any tampered certificate.
	if err := SelfCheck(c); err != nil {
		return nil, fmt.Errorf("%w (refusing to export)", err)
	}

	// 2. Verify cryptographic Ed25519 signature when signed or when --pubkey is required.
	// Only mark attestation.verified = true when verified against an explicit caller-trusted --pubkey;
	// self-signed signatures are still cryptographically checked (rejecting corruption), but never marked trusted.
	sigVerified := false
	if opts.PubKeyPath != "" {
		pk, err := LoadEd25519PublicKey(opts.PubKeyPath)
		if err != nil {
			return nil, err
		}
		if err := VerifySignature(c, pk); err != nil {
			return nil, err
		}
		sigVerified = true
	} else if c.Signature != "" || c.SignerPubKey != "" {
		rawPub, err := hex.DecodeString(strings.TrimSpace(c.SignerPubKey))
		if err != nil || len(rawPub) != ed25519.PublicKeySize {
			return nil, fmt.Errorf("E306_CERT_SIGNATURE_INVALID: malformed signer_pubkey")
		}
		if err := VerifySignature(c, ed25519.PublicKey(rawPub)); err != nil {
			return nil, err
		}
	}

	unsigned := c.Signature == ""
	if unsigned && !opts.AllowUnsigned {
		return nil, fmt.Errorf("E306_CERT_SIGNATURE_INVALID: certificate is unsigned, so anyone could have written it; sign it with --sign-cert, or pass --allow-unsigned to export it marked unsigned")
	}

	scope := strings.TrimSpace(opts.Scope)
	if scope == "" {
		scope = "package"
	}
	if scope != "package" && scope != "excerpt" {
		return nil, fmt.Errorf("invalid --scope %q (must be \"package\" or \"excerpt\")", scope)
	}

	pkgPath := strings.TrimSpace(opts.PkgPath)
	if pkgPath == "" {
		if c.Package != "" {
			pkgPath = "aion/" + c.Package
		} else {
			pkgPath = "aion/main"
		}
	}

	// 3. Collect honest proved / assumed / notCovered / refused / invariant lists.
	provedSet := map[string]bool{}
	invSet := map[string]bool{}
	notCovSet := map[string]bool{}
	refusedSet := map[string]bool{}
	assumedSet := map[string]bool{}
	premiseSet := map[string]bool{}

	for idx, ob := range c.Obligations {
		label := fmt.Sprintf("%s:%s@L%d:%d", ob.Fn, ob.Kind, ob.Line, ob.Col)
		if provedSet[label] || notCovSet[label] || refusedSet[label] {
			label = fmt.Sprintf("%s#%d", label, idx)
		}
		switch ob.Status {
		case "proven":
			provedSet[label] = true
			if strings.HasPrefix(ob.Kind, "invariant") {
				invSet[label] = true
			}
		case "failed", "refused":
			refusedSet[label] = true
		default:
			// unknown or tier2_pending are honestly recorded as notCovered.
			notCovSet[fmt.Sprintf("%s (%s)", label, ob.Status)] = true
		}
	}

	// The cert's own honesty fields (trust_summary) are listed as they are; none is waived here.
	if ts := c.TrustSummary; ts == nil {
		notCovSet["trust_summary:missing"] = true
	} else {
		for _, fn := range ts.UnsafeFns {
			assumedSet["extern_c:"+fn] = true
		}
		for _, fn := range ts.TrustedNopanic {
			assumedSet["trusted_nopanic:"+fn] = true
		}
		for _, fn := range ts.RuntimeCheckedFns {
			notCovSet["runtime_checked:"+fn] = true
		}
		for _, uc := range ts.UnprovenCalls {
			notCovSet[fmt.Sprintf("unproven_call:%s->%s@L%d", uc.Fn, uc.Callee, uc.Line)] = true
		}
		for _, hp := range ts.HiddenPromises {
			notCovSet[fmt.Sprintf("hidden_promise:%s->%s@L%d (%s)", hp.Fn, hp.Callee, hp.Line, hp.Kind)] = true
		}
		for _, un := range ts.Unconfirmed {
			notCovSet[fmt.Sprintf("unconfirmed:%s:%s@L%d", un.Fn, un.Kind, un.Line)] = true
		}
		for _, ne := range ts.NotShownToEnd {
			notCovSet[fmt.Sprintf("not_shown_to_end:%s@L%d", ne.Fn, ne.Line)] = true
		}
	}

	for _, dep := range c.Deps {
		premiseSet[fmt.Sprintf("dep:%s (%s)", dep.Package, dep.CertHash)] = true
	}

	backends := map[string]GnoSightBackend{}
	z3Label := "unavailable"
	if c.ProverInfo != nil && c.ProverInfo.Z3Available {
		z3Label = "available"
	}
	tier1 := GnoSightBackend{
		Image:   "aionc@" + opts.ProverVersion,
		Z3:      z3Label,
		Timeout: "60s",
	}
	backends["aion-lia-smt"] = tier1
	primaryBackend := tier1

	vac := GnoSightVacuity{
		Contracts: "not-run",
		Bodies:    "not-run",
	}
	proverArgs := []string{"check"} // the cert does not record --strict-caps, so it is not claimed

	viperDropped := 0
	viperFailed := false
	if c.ProverInfo != nil && c.ProverInfo.Viper != nil {
		vi := c.ProverInfo.Viper
		viperDropped = vi.Dropped
		if !vi.Available {
			notCovSet["viper:unavailable"] = true
			if vi.Verdict != "" && vi.Verdict != "verified" {
				viperFailed = true
				refusedSet["viper:"+vi.Verdict] = true
			}
			if vi.Dropped > 0 {
				notCovSet[fmt.Sprintf("viper_dropped:%d", vi.Dropped)] = true
			}
		} else {
			if vi.Verdict != "verified" {
				viperFailed = true
				refusedSet["viper:"+vi.Verdict] = true
			}
			if vi.Dropped > 0 {
				notCovSet[fmt.Sprintf("viper_dropped:%d", vi.Dropped)] = true
			}
			vb := GnoSightBackend{
				Image:   vi.ImageOrJar,
				Z3:      z3Label,
				Timeout: "120s",
			}
			if vb.Image == "" {
				vb.Image = "native-viperserver"
			}
			bName := vi.Backend
			if bName == "" {
				bName = "silicon"
			}
			if bName == "silicon+carbon" || bName == "both" {
				backends["viper-silicon"] = vb
				backends["viper-carbon"] = vb
				proverArgs = append(proverArgs, "--viper", "--viper-backend=both")
			} else {
				backends["viper-"+bName] = vb
				proverArgs = append(proverArgs, "--viper", "--viper-backend="+bName)
			}
			primaryBackend = vb
			if !vi.CheckOverflow {
				proverArgs = append(proverArgs, "--no-overflow")
				notCovSet["viper:no_overflow"] = true
			}
			if vi.Vacuity {
				vac.Contracts = "PASS"
				vac.Bodies = "PASS"
			} else {
				proverArgs = append(proverArgs, "--no-vacuity")
				notCovSet["viper:no_vacuity"] = true
			}
			if !vi.StrictAI {
				proverArgs = append(proverArgs, "--no-strict-ai")
				notCovSet["viper:no_strict_ai"] = true
			}
			for _, fn := range vi.NotChecked {
				notCovSet["viper_not_checked:"+fn] = true
			}
			if vi.Lean != nil {
				for _, p := range vi.Lean.Premises {
					premiseSet["lean:"+p] = true
				}
				if !vi.Lean.CheckedByLean {
					notCovSet[fmt.Sprintf("lean_unchecked:%d premise(s)", vi.Lean.PremiseCount)] = true
				}
			}
			// A function Viper did not verify (e.g. left out by --viper-fn) is not covered by it.
			for _, fn := range TrustListedFns(c.TrustSummary) {
				if !slices.Contains(vi.VerifiedFns, fn) {
					notCovSet["viper_unverified:"+fn] = true
				}
			}
		}
	}
	if c.ProverInfo != nil && c.ProverInfo.Gnoprove != nil {
		gi := c.ProverInfo.Gnoprove
		if !gi.Available {
			notCovSet["gnoprove:unavailable"] = true
		}
		if gi.Verdict != "verified" {
			viperFailed = true
			vLabel := gi.Verdict
			if vLabel == "" {
				vLabel = "missing_verdict"
			}
			refusedSet["gnoprove:"+vLabel] = true
		}
		if gi.Dropped > 0 {
			viperDropped += gi.Dropped
			notCovSet[fmt.Sprintf("gnoprove_dropped:%d", gi.Dropped)] = true
		}
		proverArgs = append(proverArgs, "--gnoprove", "--gnoprove-backend="+Tier2RunBackend(gi.Backend))
		if !gi.CheckOverflow {
			proverArgs = append(proverArgs, "--no-overflow")
			notCovSet["gnoprove:no_overflow"] = true
		}
		if !gi.Vacuity {
			proverArgs = append(proverArgs, "--no-vacuity")
			notCovSet["gnoprove:no_vacuity"] = true
		}
		if !gi.StrictAI {
			proverArgs = append(proverArgs, "--no-strict-ai")
			notCovSet["gnoprove:no_strict_ai"] = true
		}
		listedFns := TrustListedFns(c.TrustSummary)
		suffixCount := map[string]int{}
		for _, fn := range listedFns {
			if dot := strings.LastIndex(fn, "."); dot >= 0 {
				suffixCount[fn[dot+1:]]++
			}
		}
		for _, fn := range listedFns {
			// Gno declares a method `T.m` as `m`; allow bare suffix fallback only when unambiguous.
			matched := slices.Contains(gi.VerifiedFns, fn)
			if !matched {
				if dot := strings.LastIndex(fn, "."); dot >= 0 {
					bare := fn[dot+1:]
					if suffixCount[bare] == 1 && slices.Contains(gi.VerifiedFns, bare) {
						matched = true
					}
				}
			}
			if !matched {
				notCovSet["gnoprove_unverified:"+fn] = true
			}
		}
	}

	toSorted := func(m map[string]bool) []string {
		out := make([]string, 0, len(m))
		for k := range m {
			out = append(out, k)
		}
		sort.Strings(out)
		return out
	}

	proved := toSorted(provedSet)
	assumed := toSorted(assumedSet)
	notCovered := toSorted(notCovSet)
	refused := toSorted(refusedSet)
	premises := toSorted(premiseSet)
	invariants := toSorted(invSet)

	// 4. Radical Honesty Verdict (mirrors GnoSight's on-chain registry rule).
	// Only a certificate verified against an explicit caller-trusted --pubkey may export as PROVED;
	// both unsigned (--allow-unsigned) and self-signed (no --pubkey) certs cap at PARTIAL.
	untrustedSigner := !sigVerified && !unsigned
	verdict := "PROVED"
	if len(refused) > 0 || viperFailed {
		verdict = "REFUSED"
	} else if scope != "package" || c.Status != "proven" || !c.FullyProven || c.TrustSummary == nil ||
		len(notCovered) > 0 || len(assumed) > 0 || len(proved) == 0 || viperDropped > 0 || !sigVerified {
		verdict = "PARTIAL"
	} else if c.ProverInfo != nil && (c.ProverInfo.ObligationsUnknown > 0 || c.ProverInfo.ObligationsTier2Pending > 0) {
		verdict = "PARTIAL"
	}

	cov := fmt.Sprintf("%d proved / %d notCovered / %d refused", len(proved), len(notCovered), len(refused))
	summary := fmt.Sprintf("aionc %s (%s): %s [%s]", opts.ProverVersion, c.Prover, verdict, cov)
	if sigVerified {
		summary += " · Ed25519-signed"
	}
	if untrustedSigner {
		summary += " · UNTRUSTED SIGNER (pass --pubkey to verify)"
	}
	if unsigned {
		summary += " · UNSIGNED (exported with --allow-unsigned)"
	}

	return &GnoSightCert{
		Schema: "aion/cert/v1",
		Package: GnoSightPackage{
			Path:     pkgPath,
			Scope:    scope,
			SrcHash:  c.FileHash,
			Coverage: cov,
		},
		Prover: GnoSightProver{
			Name:    "aionc",
			Version: opts.ProverVersion,
			Commit:  opts.ProverCommit,
			Args:    proverArgs,
		},
		Backend:  primaryBackend,
		Backends: backends,
		Result: GnoSightResult{
			Verdict:        verdict,
			Summary:        summary,
			Proved:         proved,
			Assumed:        assumed,
			NotCovered:     notCovered,
			Premises:       premises,
			PremisesTested: []string{},
			Reads:          []string{},
			Reentrancy:     []string{},
			Measures:       []string{},
			Invariants:     invariants,
			Requires:       []GnoSightRequire{},
			Nopanic:        []string{},
			Callbacks:      []string{},
			Refused:        refused,
			Vacuity:        vac,
		},
		Attestation: &GnoSightAttestation{
			CertHash:     c.CertHash,
			SignerPubKey: c.SignerPubKey,
			Signature:    c.Signature,
			SignedPayload: func() string {
				if sigVerified {
					return string(SignPayload(c))
				}
				return ""
			}(),
			Verified: sigVerified,
			Unsigned: unsigned,
		},
	}, nil
}

// TrustListedFns returns the functions judged by ts (proven or runtime-checked).
func TrustListedFns(ts *TrustSummary) []string {
	if ts == nil {
		return nil
	}
	return append(append([]string{}, ts.ProvenFns...), ts.RuntimeCheckedFns...)
}
