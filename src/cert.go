package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// TrustSummary transparently classifies every function in the unit (DESIGN.md Law 5).
type TrustSummary struct {
	ProvenFns         []string `json:"proven_fns"`
	RuntimeCheckedFns []string `json:"runtime_checked_fns"`
	UnsafeFns         []string `json:"unsafe_fns"`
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

// Cert binds the prover's obligations to the exact source bytes (sha256).
type Cert struct {
	Prover       string        `json:"prover"`
	Package      string        `json:"package,omitempty"`
	FileHash     string        `json:"file_hash"`
	Deps         []Dep         `json:"deps,omitempty"`
	Status       string        `json:"status"`
	Obligations  []Obligation  `json:"obligations"`
	TrustSummary *TrustSummary `json:"trust_summary,omitempty"`
	ProverInfo   *ProverInfo   `json:"prover_info,omitempty"`
	CertHash     string        `json:"cert_hash"`
}

const proverID = "aion-lia-smt-v2"

func buildCert(fileHash, pkg string, deps []Dep, obs []Obligation) Cert {
	c := Cert{Prover: proverID, Package: pkg, FileHash: fileHash, Deps: deps, Status: "proven", Obligations: obs}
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
	body, _ := json.Marshal(c)
	ch := sha256.Sum256(body)
	c.CertHash = "sha256:" + hex.EncodeToString(ch[:])
	return c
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
	}
	for _, fn := range f.Funcs {
		if fn.Imported {
			continue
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
	pkg := u.File.Package
	if pkg == "main" {
		pkg = ""
	}
	c := buildCert(u.FileHash, pkg, u.Deps, obs)
	c.TrustSummary = computeTrustSummary(u.File, obs)
	c.ProverInfo = computeProverInfoWithTier2(obs, gpInfo, vpInfo)
	return c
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

// applyTier2Discharge upgrades unresolved Tier-1 obligations on functions proved by Tier-2.
func applyTier2Discharge(obs []Obligation, verifiedFns []string, solverTag string, extraObs []Obligation) []Obligation {
	out := append([]Obligation(nil), obs...)
	if len(verifiedFns) > 0 {
		vset := map[string]bool{}
		for _, fn := range verifiedFns {
			vset[fn] = true
		}
		for i := range out {
			if out[i].Status != "proven" && vset[out[i].Fn] {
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
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var got Cert
	if err := json.Unmarshal(raw, &got); err != nil {
		return fmt.Errorf("E304_CERT_INVALID: %v", err)
	}
	if got.FileHash != u.FileHash {
		return fmt.Errorf("E303_CERT_STALE: source hash %s does not match certificate %s", u.FileHash, got.FileHash)
	}
	if buildCert(got.FileHash, got.Package, got.Deps, got.Obligations).CertHash != got.CertHash {
		return fmt.Errorf("E304_CERT_INVALID: certificate fails its own cert_hash integrity check")
	}

	// Tier-2 native Viper re-verification path
	hasViperCert := got.ProverInfo != nil && got.ProverInfo.Viper != nil
	if vpCfg.Enabled || hasViperCert {
		if !hasViperCert {
			return fmt.Errorf("E304_CERT_INVALID: --viper verification requested but certificate contains no viper prover_info")
		}
		gv := got.ProverInfo.Viper
		runCfg := vpCfg
		if !vpCfg.Enabled {
			runCfg = defaultViperConfig()
			runCfg.CheckOverflow = gv.CheckOverflow
			runCfg.Vacuity = gv.Vacuity
			runCfg.StrictAI = gv.StrictAI
			runCfg.AutoFold = gv.AutoFold
			if gv.Backend != "" {
				if gv.Backend == "silicon+carbon" {
					runCfg.Backend = "both"
				} else {
					runCfg.Backend = gv.Backend
				}
			}
		} else if (!vpCfg.BackendExplicit || runCfg.Backend == "") && gv.Backend != "" {
			if gv.Backend == "silicon+carbon" {
				runCfg.Backend = "both"
			} else {
				runCfg.Backend = gv.Backend
			}
		}
		if len(runCfg.OnlyFns) == 0 && len(gv.VerifiedFns) > 0 {
			runCfg.OnlyFns = map[string]bool{}
			for _, fn := range gv.VerifiedFns {
				runCfg.OnlyFns[fn] = true
			}
		}
		vpObs, vpInfo, _, vpDiag := runViperVerify(u.File, runCfg)
		if vpDiag != nil {
			return fmt.Errorf("%s: %s", vpDiag.ErrorCode, vpDiag.Message)
		}
		if vpInfo == nil || vpInfo.Verdict != "verified" || vpInfo.Dropped > 0 {
			return fmt.Errorf("E305_CERT_UNPROVEN: viper re-verification did not achieve verified verdict")
		}
		merged := applyTier2Discharge(obs, vpInfo.VerifiedFns, "viper-"+vpInfo.Backend, vpObs)
		want := certForWithTier2(u, merged, nil, vpInfo)
		if got.CertHash != want.CertHash {
			return fmt.Errorf("E304_CERT_INVALID: viper certificate obligations/hash do not match re-verified obligations")
		}
		if gv.Backend != vpInfo.Backend || gv.Verdict != vpInfo.Verdict ||
			gv.CheckOverflow != vpInfo.CheckOverflow || gv.Vacuity != vpInfo.Vacuity ||
			gv.StrictAI != vpInfo.StrictAI || gv.Dropped != vpInfo.Dropped ||
			len(gv.VerifiedFns) != len(vpInfo.VerifiedFns) {
			return fmt.Errorf("E304_CERT_INVALID: viper certificate metadata does not match re-verification")
		}
		for i := range gv.VerifiedFns {
			if gv.VerifiedFns[i] != vpInfo.VerifiedFns[i] {
				return fmt.Errorf("E304_CERT_INVALID: viper verified_fns mismatch")
			}
		}
		if got.Status != "proven" {
			return fmt.Errorf("E305_CERT_UNPROVEN: certificate status is %q", got.Status)
		}
		return nil
	}

	// Tier-2 gnoprove re-verification path
	hasGpCert := got.ProverInfo != nil && got.ProverInfo.Gnoprove != nil
	if gpCfg.Enabled || hasGpCert {
		if !hasGpCert {
			return fmt.Errorf("E304_CERT_INVALID: --gnoprove verification requested but certificate contains no gnoprove prover_info")
		}
		gg := got.ProverInfo.Gnoprove
		runCfg := gpCfg
		if !gpCfg.Enabled {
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
		if gg.Backend == "silicon+carbon" {
			runCfg.Backend = "both"
		} else if gg.Backend != "" {
			runCfg.Backend = gg.Backend
		}
		if len(runCfg.OnlyFns) == 0 && len(gg.VerifiedFns) > 0 {
			runCfg.OnlyFns = map[string]bool{}
			for _, fn := range gg.VerifiedFns {
				runCfg.OnlyFns[fn] = true
			}
		}
		gpObs, gpInfo, gpDiag := runGnoproveVerify(u.File, runCfg)
		if gpDiag != nil {
			return fmt.Errorf("%s: %s", gpDiag.ErrorCode, gpDiag.Message)
		}
		if gpInfo == nil || gpInfo.Verdict != "verified" || gpInfo.Dropped > 0 {
			return fmt.Errorf("E305_CERT_UNPROVEN: gnoprove re-verification did not achieve verified verdict")
		}
		merged := applyTier2Discharge(obs, gpInfo.VerifiedFns, "gnoprove-"+gpInfo.Backend, gpObs)
		want := certForWithGnoprove(u, merged, gpInfo)
		if got.CertHash != want.CertHash {
			return fmt.Errorf("E304_CERT_INVALID: gnoprove certificate obligations/hash do not match re-verified obligations")
		}
		if got.Status != "proven" {
			return fmt.Errorf("E305_CERT_UNPROVEN: certificate status is %q", got.Status)
		}
		return nil
	}

	// Pure Tier-1 certificate exact verification
	want := certFor(u, obs)
	a, _ := json.Marshal(got)
	b, _ := json.Marshal(want)
	if !bytes.Equal(a, b) {
		return fmt.Errorf("E304_CERT_INVALID: certificate does not match re-checked obligations")
	}
	if got.Status != "proven" {
		return fmt.Errorf("E305_CERT_UNPROVEN: certificate status is %q", got.Status)
	}
	return nil
}
