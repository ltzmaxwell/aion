package main

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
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
	pub, priv, _ := ed25519.GenerateKey(nil)
	verdict := func(c Cert, scope string) string {
		t.Helper()
		gs, err := exportGnoSightCert(c, GnoSightExportOpts{PkgPath: "gno.land/r/x/clearing", Scope: scope, PubKeyPath: hex.EncodeToString(pub)})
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

func TestCertMutMissingAndWeakTier2(t *testing.T) {
	fx := newB3Fixture(t)
	if err := verifyCertWithOptions(fx.u, fx.obs, filepath.Join(fx.dir, "none.cert.json"), GnoproveConfig{}, ViperConfig{}, CertVerifyOpts{}); err == nil {
		t.Fatalf("a certificate file that does not exist verified")
	}
	t1 := fx.signed("t1", nil, nil, nil)
	if err := fx.offline(t1, GnoproveConfig{}, b3ViperReq()); err == nil || !strings.Contains(err.Error(), "E305") {
		t.Errorf("offline --viper of a cert with no Viper block: want E305, got %v", err)
	}
	// Refused online before any Viper run, so this needs no Viper.
	for i, name := range []string{"overflow", "vacuity", "strict_ai"} {
		weak := b3StrongViper()
		*[]*bool{&weak.CheckOverflow, &weak.Vacuity, &weak.StrictAI}[i] = false
		p := fx.signed("weak_"+name, nil, weak, nil)
		if err := verifyCertWithOptions(fx.u, fx.obs, p, GnoproveConfig{}, ViperConfig{}, CertVerifyOpts{}); err == nil || !strings.Contains(err.Error(), "disables required verification checks") {
			t.Errorf("online verify of a Viper block without %s: %v", name, err)
		}
	}
}

// Online --viper binds every field of the cert's Viper block to the re-run.
func TestCertMutOnlineViperMetadataBound(t *testing.T) {
	needLiveSilicon(t)
	fx := newB3Fixture(t)
	cfg := defaultViperConfig()
	cfg.Enabled = true
	vpObs, vi, emitted, d := runViperVerify(fx.u.File, cfg)
	if d != nil || vi == nil || vi.Verdict != "verified" {
		t.Fatalf("live Silicon: %+v %+v", d, vi)
	}
	merged := applyTier2Discharge(fx.obs, vi.VerifiedFns, "viper-"+vi.Backend, vpObs)
	dischargeNopanic(fx.u.File, merged, emitted, vi)
	verify := func(name string, edit func(*ViperInfo)) error {
		v := *vi
		edit(&v)
		b, _ := json.Marshal(certForWithTier2(fx.u, merged, nil, &v))
		p := filepath.Join(fx.dir, name+".cert.json")
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
		return verifyCertWithOptions(fx.u, fx.obs, p, GnoproveConfig{}, cfg, CertVerifyOpts{})
	}
	if err := verify("genuine", func(*ViperInfo) {}); err != nil {
		t.Fatalf("genuine cert: %v", err)
	}
	for name, edit := range map[string]func(*ViperInfo){
		"no_overflow":  func(v *ViperInfo) { v.CheckOverflow = false },
		"no_vacuity":   func(v *ViperInfo) { v.Vacuity = false },
		"no_strict_ai": func(v *ViperInfo) { v.StrictAI = false },
		"dropped":      func(v *ViperInfo) { v.Dropped++ },
		"covered":      func(v *ViperInfo) { v.Covered++ },
		"vpr_lines":    func(v *ViperInfo) { v.VprLines++ },
	} {
		if err := verify(name, edit); err == nil || !strings.Contains(err.Error(), "metadata does not match") {
			t.Errorf("%s: want a metadata mismatch, got %v", name, err)
		}
	}
}
