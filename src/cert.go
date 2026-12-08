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

// ProverInfo reports exact per-tier solver usage and Z3/gnoprove availability (no silent fallback).
type ProverInfo struct {
	Builtin             string        `json:"builtin"`
	Z3Available         bool          `json:"z3_available"`
	Z3Path              string        `json:"z3_path,omitempty"`
	ObligationsBuiltin      int           `json:"obligations_builtin"`
	ObligationsZ3           int           `json:"obligations_z3"`
	ObligationsGnoprove     int           `json:"obligations_gnoprove,omitempty"`
	ObligationsTier2Pending int           `json:"obligations_tier2_pending,omitempty"`
	ObligationsUnknown      int           `json:"obligations_unknown"`
	Gnoprove            *GnoproveInfo `json:"gnoprove,omitempty"`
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
	for _, o := range obs {
		if o.Status != "proven" && o.Status != "tier2_pending" {
			c.Status = "partial"
		}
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
	z3 := findZ3Binary()
	pi := &ProverInfo{
		Builtin:     proverID,
		Z3Available: z3 != "",
		Z3Path:      z3,
		Gnoprove:    gpInfo,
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
		} else {
			pi.ObligationsBuiltin++
		}
	}
	return pi
}

// certFor builds u's cert; single-file `main` packages stay unnamed (M5 format).
func certFor(u *Unit, obs []Obligation) Cert {
	return certForWithGnoprove(u, obs, nil)
}

func certForWithGnoprove(u *Unit, obs []Obligation, gpInfo *GnoproveInfo) Cert {
	pkg := u.File.Package
	if pkg == "main" {
		pkg = ""
	}
	c := buildCert(u.FileHash, pkg, u.Deps, obs)
	c.TrustSummary = computeTrustSummary(u.File, obs)
	c.ProverInfo = computeProverInfo(obs, gpInfo)
	return c
}

func makeCert(u *Unit, obs []Obligation) []byte {
	return makeCertWithGnoprove(u, obs, nil)
}

func makeCertWithGnoprove(u *Unit, obs []Obligation, gpInfo *GnoproveInfo) []byte {
	b, _ := json.MarshalIndent(certForWithGnoprove(u, obs, gpInfo), "", "  ")
	return append(b, '\n')
}

// verifyCert re-proves the file and requires an identical, fully proven cert.
func verifyCert(u *Unit, obs []Obligation, path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var got Cert
	if err := json.Unmarshal(raw, &got); err != nil {
		return fmt.Errorf("E304_CERT_INVALID: %v", err)
	}
	want := certFor(u, obs)
	if got.FileHash != want.FileHash {
		return fmt.Errorf("E303_CERT_STALE: source hash %s does not match certificate %s", want.FileHash, got.FileHash)
	}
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
