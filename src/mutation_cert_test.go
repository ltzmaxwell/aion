package main

import (
	"crypto/ed25519"
	"strings"
	"testing"
)

// Cert checks that planted bugs (eval/mutation) showed no test depended on.

func TestCertMutOfflineNeedsPubkey(t *testing.T) {
	fx := newB3Fixture(t)
	p := fx.signed("t1", nil, nil, nil)
	err := verifyCertWithOptions(fx.u, fx.obs, p, GnoproveConfig{}, ViperConfig{}, CertVerifyOpts{Offline: true})
	if err == nil || !strings.Contains(err.Error(), "E306_CERT_SIGNATURE_INVALID") {
		t.Fatalf("--offline without --pubkey: want E306, got %v", err)
	}
}

// Without --pubkey a signature is still checked against the key it names.
func TestCertMutEmbeddedSignerChecked(t *testing.T) {
	fx := newB3Fixture(t)
	good := fx.signed("good", nil, nil, nil)
	if err := verifyCertWithOptions(fx.u, fx.obs, good, GnoproveConfig{}, ViperConfig{}, CertVerifyOpts{}); err != nil {
		t.Fatalf("signed cert without --pubkey: %v", err)
	}
	for name, edit := range map[string]func(*Cert){
		"short_signer": func(c *Cert) { c.SignerPubKey = "abcd" },
		"bad_sig":      func(c *Cert) { c.Signature = strings.Repeat("00", ed25519.SignatureSize) },
	} {
		obs, ts, vi := b3GSBase()
		_, priv, _ := ed25519.GenerateKey(nil)
		c := b3GSSigned(t, priv, obs, ts, vi, nil)
		edit(&c)
		if _, err := exportGnoSightCert(c, GnoSightExportOpts{}); err == nil || !strings.Contains(err.Error(), "E306") {
			t.Errorf("gnosight export with %s: want E306, got %v", name, err)
		}
	}
}

func TestCertMutGnoSightVerdict(t *testing.T) {
	_, priv, _ := ed25519.GenerateKey(nil)
	verdict := func(c Cert, scope string) string {
		t.Helper()
		gs, err := exportGnoSightCert(c, GnoSightExportOpts{PkgPath: "gno.land/r/x/clearing", Scope: scope})
		if err != nil {
			t.Fatalf("export: %v", err)
		}
		return gs.Result.Verdict
	}
	obs, ts, vi := b3GSBase()
	if v := verdict(b3GSSigned(t, priv, obs, ts, vi, nil), ""); v != "PROVED" {
		t.Fatalf("genuine cert: %s", v)
	}
	if v := verdict(b3GSSigned(t, priv, obs, ts, vi, nil), "excerpt"); v != "PARTIAL" {
		t.Errorf("excerpt scope: %s, want PARTIAL", v)
	}
	failed := append([]Obligation{}, obs...)
	failed[0].Status = "failed"
	if v := verdict(b3GSSigned(t, priv, failed, ts, vi, nil), ""); v != "REFUSED" {
		t.Errorf("failed obligation: %s, want REFUSED", v)
	}
	if v := verdict(b3GSSigned(t, priv, []Obligation{}, ts, nil, nil), ""); v == "PROVED" {
		t.Errorf("cert that proves nothing exported as PROVED")
	}
}
