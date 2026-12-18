package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// verifyCertSnapshot reads the cert at path once, verifies a private copy of those bytes, and
// returns the Cert decoded from them, so later checks see exactly what was verified.
func verifyCertSnapshot(u *Unit, obs []Obligation, path string, gpCfg GnoproveConfig, vpCfg ViperConfig, opts CertVerifyOpts) (*Cert, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "aion-cert-verify-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	snap := filepath.Join(dir, "cert.json")
	if err := os.WriteFile(snap, raw, 0o600); err != nil {
		return nil, err
	}
	if err := verifyCertWithOptions(u, obs, snap, gpCfg, vpCfg, opts); err != nil {
		return nil, err
	}
	var c Cert
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, fmt.Errorf("E304_CERT_INVALID: %v", err)
	}
	return &c, nil
}
