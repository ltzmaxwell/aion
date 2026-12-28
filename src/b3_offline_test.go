package main

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Audit batch 3, items 19 (offline / --gnoprove-backend downgrades) and 20 (GnoSight verdicts).

const b3OffSrc = `package b3off

func clamp(x i64, hi i64) i64
    requires hi >= 0
    ensures result >= 0 && result <= hi
{
    if x < 0 {
        return 0
    }
    if x > hi {
        return hi
    }
    return x
}

func twice(x i64) i64
    ensures result >= 0 && result <= 20
{
    return clamp(x, 10) + clamp(x, 10)
}
`

type b3Fixture struct {
	t    *testing.T
	dir  string
	u    *Unit
	obs  []Obligation
	priv ed25519.PrivateKey
	pub  ed25519.PublicKey
}

func newB3Fixture(t *testing.T) *b3Fixture {
	t.Helper()
	dir := t.TempDir()
	ao := filepath.Join(dir, "b3off.ao")
	if err := os.WriteFile(ao, []byte(b3OffSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	u, d, err := loadUnit(ao, nil)
	if err != nil || d != nil {
		t.Fatalf("loadUnit: %v %+v", err, d)
	}
	if cd := checkFile(u.File); cd != nil {
		t.Fatalf("checkFile: %+v", cd)
	}
	obs, pd := proveFile(u.File)
	if pd != nil {
		t.Fatalf("proveFile: %+v", pd)
	}
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &b3Fixture{t: t, dir: dir, u: u, obs: obs, priv: priv, pub: pub}
}

// strongViper is what a genuine full `check --viper` run of b3OffSrc records.
func b3StrongViper() *ViperInfo {
	return &ViperInfo{
		Available: true, Backend: "silicon", ImageOrJar: "native-local:silicon.jar", Verdict: "verified",
		CheckOverflow: true, Vacuity: true, StrictAI: true,
		Covered: 2, VerifiedFns: []string{"clamp", "twice"},
	}
}

func b3StrongGnoprove() *GnoproveInfo {
	return &GnoproveInfo{
		Available: true, Backend: "silicon", Verdict: "verified",
		CheckOverflow: true, Vacuity: true, StrictAI: true,
		Covered: 2, VerifiedFns: []string{"clamp", "twice"},
	}
}

// signed writes a signed cert for the fixture; edit may change the cert before it is hashed and signed.
func (fx *b3Fixture) signed(name string, gp *GnoproveInfo, vp *ViperInfo, edit func(*Cert)) string {
	fx.t.Helper()
	merged := fx.obs
	if gp != nil {
		merged = applyTier2Discharge(merged, gp.VerifiedFns, "gnoprove-"+gp.Backend, nil)
	}
	if vp != nil {
		merged = applyTier2Discharge(merged, vp.VerifiedFns, "viper-"+vp.Backend, buildViperObligations(fx.u.File, vp.VerifiedFns, vp.Backend, ViperConfig{CheckOverflow: vp.CheckOverflow, Vacuity: vp.Vacuity, StrictAI: vp.StrictAI}))
	}
	c := certForWithTier2(fx.u, merged, gp, vp)
	if edit != nil {
		edit(&c)
		c = buildCertFull(c.FileHash, c.Package, c.Deps, c.Obligations, c.TrustSummary, c.ProverInfo)
	}
	if err := signCert(&c, fx.priv); err != nil {
		fx.t.Fatal(err)
	}
	b, _ := json.MarshalIndent(c, "", "  ")
	p := filepath.Join(fx.dir, name+".cert.json")
	if err := os.WriteFile(p, b, 0o644); err != nil {
		fx.t.Fatal(err)
	}
	return p
}

func (fx *b3Fixture) offline(path string, gp GnoproveConfig, vp ViperConfig) error {
	return verifyCertWithOptions(fx.u, fx.obs, path, gp, vp, CertVerifyOpts{PubKey: fx.pub, Offline: true})
}

func b3ViperReq() ViperConfig {
	c := defaultViperConfig()
	c.Enabled = true
	return c
}

func b3GnoproveReq() GnoproveConfig {
	return GnoproveConfig{Enabled: true, Backend: "silicon", CheckOverflow: true, Vacuity: true, StrictAI: true}
}

func TestB3OfflineViperDemandsFullStrength(t *testing.T) {
	fx := newB3Fixture(t)
	good := fx.signed("good", nil, b3StrongViper(), nil)
	if err := fx.offline(good, GnoproveConfig{}, b3ViperReq()); err != nil {
		t.Fatalf("genuine full-strength cert rejected offline: %v", err)
	}
	weaken := map[string]func(*ViperInfo){
		"no_overflow":  func(v *ViperInfo) { v.CheckOverflow = false },
		"no_vacuity":   func(v *ViperInfo) { v.Vacuity = false },
		"no_strict_ai": func(v *ViperInfo) { v.StrictAI = false },
	}
	for name, w := range weaken {
		vi := b3StrongViper()
		w(vi)
		p := fx.signed(name, nil, vi, nil)
		if err := fx.offline(p, GnoproveConfig{}, b3ViperReq()); err == nil {
			t.Errorf("offline --viper accepted a signed cert with %s", name)
		}
		// Not asking for --viper does not excuse a weak Viper block: online re-checks it too.
		if err := fx.offline(p, GnoproveConfig{}, ViperConfig{}); err == nil {
			t.Errorf("offline (no --viper) accepted a signed cert carrying a Viper block with %s", name)
		}
	}
}

func TestB3OfflineViperDemandsFullCoverage(t *testing.T) {
	fx := newB3Fixture(t)
	// What `check --viper --viper-fn clamp` records: one function verified, NotChecked left empty.
	vi := b3StrongViper()
	vi.VerifiedFns, vi.Covered = []string{"clamp"}, 1
	one := fx.signed("one_fn", nil, vi, nil)
	if err := fx.offline(one, GnoproveConfig{}, b3ViperReq()); err == nil || !strings.Contains(err.Error(), "twice") {
		t.Fatalf("offline whole-package --viper accepted a single-function cert: %v", err)
	}
	// Asking for that same single function, as online --viper-fn would, is fine.
	req := b3ViperReq()
	req.OnlyFns = map[string]bool{"clamp": true}
	if err := fx.offline(one, GnoproveConfig{}, req); err != nil {
		t.Fatalf("offline --viper-fn clamp rejected the matching cert: %v", err)
	}
	// A cert that drops a function from VerifiedFns but claims full Covered is still short.
	vi2 := b3StrongViper()
	vi2.VerifiedFns = []string{"twice"}
	if err := fx.offline(fx.signed("covered_lie", nil, vi2, nil), GnoproveConfig{}, ViperConfig{}); err == nil {
		t.Fatalf("offline accepted a Viper block that left out clamp")
	}
}

func TestB3OfflineBackendAndPackage(t *testing.T) {
	fx := newB3Fixture(t)
	sil := fx.signed("sil", nil, b3StrongViper(), nil)
	req := b3ViperReq()
	req.Backend, req.BackendExplicit = "both", true
	if err := fx.offline(sil, GnoproveConfig{}, req); err == nil {
		t.Fatalf("offline --viper-backend both accepted a silicon-only cert")
	}
	req.Backend = "carbon"
	if err := fx.offline(sil, GnoproveConfig{}, req); err == nil {
		t.Fatalf("offline --viper-backend carbon accepted a silicon cert")
	}
	req.Backend = "silicon"
	if err := fx.offline(sil, GnoproveConfig{}, req); err != nil {
		t.Fatalf("offline --viper-backend silicon rejected a silicon cert: %v", err)
	}
	vb := b3StrongViper()
	vb.Backend = "silicon+carbon"
	both := fx.signed("both", nil, vb, nil)
	req.Backend = "both"
	if err := fx.offline(both, GnoproveConfig{}, req); err != nil {
		t.Fatalf("offline --viper-backend both rejected a silicon+carbon cert: %v", err)
	}

	evil := fx.signed("evil_pkg", nil, b3StrongViper(), func(c *Cert) { c.Package = "evil" })
	if err := fx.offline(evil, GnoproveConfig{}, b3ViperReq()); err == nil {
		t.Fatalf("offline --viper accepted a cert naming another package")
	}
	evil1 := fx.signed("evil_pkg_t1", nil, nil, func(c *Cert) { c.Package = "evil" })
	if err := fx.offline(evil1, GnoproveConfig{}, ViperConfig{}); err == nil {
		t.Fatalf("offline accepted a Tier-1 cert naming another package")
	}
}

func TestB3OfflineGnoproveIsChecked(t *testing.T) {
	fx := newB3Fixture(t)
	t1 := fx.signed("tier1", nil, nil, nil)
	if err := fx.offline(t1, b3GnoproveReq(), ViperConfig{}); err == nil {
		t.Fatalf("offline --gnoprove accepted a cert with no gnoprove block")
	}
	viperOnly := fx.signed("viper_only", nil, b3StrongViper(), nil)
	if err := fx.offline(viperOnly, b3GnoproveReq(), ViperConfig{}); err == nil {
		t.Fatalf("offline --gnoprove accepted a Viper-only cert")
	}
	good := fx.signed("gp_good", b3StrongGnoprove(), nil, nil)
	if err := fx.offline(good, b3GnoproveReq(), ViperConfig{}); err != nil {
		t.Fatalf("offline --gnoprove rejected a genuine full gnoprove cert: %v", err)
	}
	cases := map[string]func(*GnoproveInfo){
		"no_overflow":  func(g *GnoproveInfo) { g.CheckOverflow = false },
		"no_vacuity":   func(g *GnoproveInfo) { g.Vacuity = false },
		"no_strict_ai": func(g *GnoproveInfo) { g.StrictAI = false },
		"one_fn":       func(g *GnoproveInfo) { g.VerifiedFns = []string{"clamp"} },
		"failed":       func(g *GnoproveInfo) { g.Verdict = "failed" },
		"dropped":      func(g *GnoproveInfo) { g.Dropped = 1 },
	}
	for name, w := range cases {
		gi := b3StrongGnoprove()
		w(gi)
		p := fx.signed("gp_"+name, gi, nil, nil)
		if err := fx.offline(p, b3GnoproveReq(), ViperConfig{}); err == nil {
			t.Errorf("offline --gnoprove accepted a gnoprove block with %s", name)
		}
		if err := fx.offline(p, GnoproveConfig{}, ViperConfig{}); err == nil {
			t.Errorf("offline (no --gnoprove) accepted a gnoprove block with %s", name)
		}
	}
	req := b3GnoproveReq()
	req.Backend, req.BackendExplicit = "both", true
	if err := fx.offline(good, req, ViperConfig{}); err == nil {
		t.Fatalf("offline --gnoprove-backend both accepted a silicon gnoprove cert")
	}
}

// fakeGnoprove stands in for the gnoprove binary: every run reports "verified".
func fakeGnoprove(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "gnoprove")
	script := "#!/bin/sh\necho '{\"version\":\"fake-1\",\"verdict\":\"verified\",\"covered\":2,\"dropped\":0,\"vpr_lines\":3}'\n"
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestB3OnlineGnoproveBackendNotReplaced(t *testing.T) {
	fx := newB3Fixture(t)
	bin := fakeGnoprove(t)
	t.Setenv("AION_GNOPROVE", bin) // the re-run without --gnoprove finds it here
	run := GnoproveConfig{Enabled: true, BinPath: bin, Backend: "silicon", CheckOverflow: true, Vacuity: true, StrictAI: true}
	gpObs, gi, d := runGnoproveVerify(fx.u.File, run)
	if d != nil {
		t.Fatalf("fake gnoprove: %+v", d)
	}
	merged := applyTier2Discharge(fx.obs, gi.VerifiedFns, "gnoprove-"+gi.Backend, gpObs)
	c := certForWithGnoprove(fx.u, merged, gi)
	b, _ := json.Marshal(c)
	p := filepath.Join(fx.dir, "gp.cert.json")
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := verifyCertWithOptions(fx.u, fx.obs, p, GnoproveConfig{}, ViperConfig{}, CertVerifyOpts{}); err != nil {
		t.Fatalf("online verify of genuine gnoprove cert failed: %v", err)
	}
	if err := verifyCertWithOptions(fx.u, fx.obs, p, run, ViperConfig{}, CertVerifyOpts{}); err != nil {
		t.Fatalf("online --gnoprove of genuine gnoprove cert failed: %v", err)
	}
	for _, want := range []string{"both", "carbon"} {
		req := run
		req.Backend, req.BackendExplicit = want, true
		if err := verifyCertWithOptions(fx.u, fx.obs, p, req, ViperConfig{}, CertVerifyOpts{}); err == nil {
			t.Errorf("online --gnoprove-backend %s accepted a silicon cert", want)
		}
	}
	// --gnoprove-backend alone (without --gnoprove) still binds the cert's gnoprove block.
	req := GnoproveConfig{Backend: "both", BackendExplicit: true}
	if err := verifyCertWithOptions(fx.u, fx.obs, p, req, ViperConfig{}, CertVerifyOpts{}); err == nil {
		t.Errorf("online --gnoprove-backend both (no --gnoprove) accepted a silicon cert")
	}
}

// Online, every Tier-2 block in a cert is re-checked, and --gnoprove is not answered by Viper.
func TestB3OnlineEveryTier2BlockChecked(t *testing.T) {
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
	write := func(name string, gp *GnoproveInfo) string {
		c := certForWithTier2(fx.u, merged, gp, vi)
		b, _ := json.Marshal(c)
		p := filepath.Join(fx.dir, name)
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	vOnly := write("v.cert.json", nil)
	if err := verifyCertWithOptions(fx.u, fx.obs, vOnly, GnoproveConfig{}, cfg, CertVerifyOpts{}); err != nil {
		t.Fatalf("online --viper of genuine cert failed: %v", err)
	}
	if err := verifyCertWithOptions(fx.u, fx.obs, vOnly, b3GnoproveReq(), ViperConfig{}, CertVerifyOpts{}); err == nil {
		t.Errorf("online --gnoprove accepted a Viper-only cert")
	}
	// An unsigned cert carrying a gnoprove claim must not pass on its Viper block alone.
	forged := write("forged.cert.json", b3StrongGnoprove())
	t.Setenv("AION_GNOPROVE", fakeGnoprove(t))
	if err := verifyCertWithOptions(fx.u, fx.obs, forged, GnoproveConfig{}, ViperConfig{}, CertVerifyOpts{}); err == nil {
		t.Errorf("online verify accepted an unchecked gnoprove block riding on a Viper cert")
	}
}

// --- item 20: GnoSight export ---

func b3GSBase() ([]Obligation, *TrustSummary, *ViperInfo) {
	obs := []Obligation{
		{Fn: "settle", Kind: "ensures", Line: 4, Col: 5, Formula: "ok", Status: "proven", Solver: "builtin"},
		{Fn: "settle", Kind: "viper", Line: 3, Col: 1, Formula: "viper=silicon", Status: "proven", Solver: "viper-silicon"},
	}
	ts := &TrustSummary{ProvenFns: []string{"settle"}, RuntimeCheckedFns: []string{}, UnsafeFns: []string{}}
	vi := &ViperInfo{Available: true, Backend: "silicon", Verdict: "verified", CheckOverflow: true, Vacuity: true, StrictAI: true, Covered: 1, VerifiedFns: []string{"settle"}}
	return obs, ts, vi
}

func b3GSSigned(t *testing.T, priv ed25519.PrivateKey, obs []Obligation, ts *TrustSummary, vi *ViperInfo, gi *GnoproveInfo) Cert {
	t.Helper()
	c := buildCertFull("sha256:b3b3", "clearing", nil, obs, ts, computeProverInfoWithTier2(obs, gi, vi))
	if priv != nil {
		if err := signCert(&c, priv); err != nil {
			t.Fatal(err)
		}
	}
	return c
}

func TestB3GnoSightHonestyFieldsDowngrade(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	export := func(c Cert) *GnoSightCert {
		t.Helper()
		gs, err := exportGnoSightCert(c, GnoSightExportOpts{PkgPath: "gno.land/r/x/clearing", PubKeyPath: hex.EncodeToString(pub)})
		if err != nil {
			t.Fatalf("export: %v", err)
		}
		return gs
	}
	obs, ts, vi := b3GSBase()
	if gs := export(b3GSSigned(t, priv, obs, ts, vi, nil)); gs.Result.Verdict != "PROVED" {
		t.Fatalf("genuine fully proven cert not PROVED: %+v", gs.Result)
	}
	if gs := export(b3GSSigned(t, priv, obs, ts, vi, nil)); slices.Contains(gs.Prover.Args, "--strict-caps") {
		t.Errorf("--strict-caps emitted though the cert does not record it: %v", gs.Prover.Args)
	}

	cases := []struct {
		name string
		edit func(ts *TrustSummary, vi *ViperInfo) (*TrustSummary, *GnoproveInfo)
		mark string
	}{
		{"main_runtime_checked", func(ts *TrustSummary, vi *ViperInfo) (*TrustSummary, *GnoproveInfo) {
			ts.RuntimeCheckedFns = []string{"main"}
			vi.NotChecked = []string{"main"}
			return ts, nil
		}, "runtime_checked:main"},
		{"no_trust_summary", func(ts *TrustSummary, vi *ViperInfo) (*TrustSummary, *GnoproveInfo) { return nil, nil }, "trust_summary"},
		{"unproven_call", func(ts *TrustSummary, vi *ViperInfo) (*TrustSummary, *GnoproveInfo) {
			ts.UnprovenCalls = []UnprovenCall{{Fn: "settle", Line: 9, Callee: "pay", Claim: "amt > 0"}}
			return ts, nil
		}, "unproven_call:settle"},
		{"hidden_promise", func(ts *TrustSummary, vi *ViperInfo) (*TrustSummary, *GnoproveInfo) {
			ts.HiddenPromises = []HiddenPromise{{Fn: "settle", Line: 9, Use: "call", Callee: "cb", Kind: "requires", Claim: "x > 0"}}
			return ts, nil
		}, "hidden_promise:settle"},
		{"unconfirmed", func(ts *TrustSummary, vi *ViperInfo) (*TrustSummary, *GnoproveInfo) {
			ts.Unconfirmed = []Unconfirmed{{Fn: "settle", Line: 5, Kind: "struct_invariant", Why: "Viper did not look at this place"}}
			return ts, nil
		}, "unconfirmed:settle"},
		{"trusted_nopanic", func(ts *TrustSummary, vi *ViperInfo) (*TrustSummary, *GnoproveInfo) {
			ts.TrustedNopanic = []string{"c_hash"}
			return ts, nil
		}, "trusted_nopanic:c_hash"},
		{"not_shown_to_end", func(ts *TrustSummary, vi *ViperInfo) (*TrustSummary, *GnoproveInfo) {
			ts.NotShownToEnd = []UnshownEnd{{Fn: "settle", Line: 3, Why: "`f` may run any function"}}
			return ts, nil
		}, "not_shown_to_end:settle"},
		{"viper_not_checked", func(ts *TrustSummary, vi *ViperInfo) (*TrustSummary, *GnoproveInfo) {
			vi.NotChecked = []string{"helper"}
			return ts, nil
		}, "viper_not_checked:helper"},
		{"lean_unchecked", func(ts *TrustSummary, vi *ViperInfo) (*TrustSummary, *GnoproveInfo) {
			vi.Lean = &ViperLeanInfo{ManifestPath: "m.json", PremiseCount: 1, Premises: []string{"p1"}}
			return ts, nil
		}, "lean_unchecked"},
		{"gnoprove_no_overflow", func(ts *TrustSummary, vi *ViperInfo) (*TrustSummary, *GnoproveInfo) {
			return ts, &GnoproveInfo{Available: true, Backend: "silicon", Verdict: "verified", Vacuity: true, StrictAI: true, VerifiedFns: []string{"settle"}}
		}, "gnoprove:no_overflow"},
		{"gnoprove_fn_missing", func(ts *TrustSummary, vi *ViperInfo) (*TrustSummary, *GnoproveInfo) {
			return ts, &GnoproveInfo{Available: true, Backend: "silicon", Verdict: "verified", CheckOverflow: true, Vacuity: true, StrictAI: true}
		}, "gnoprove_unverified:settle"},
	}
	for _, tc := range cases {
		obs, ts, vi := b3GSBase()
		ts2, gi := tc.edit(ts, vi)
		gs := export(b3GSSigned(t, priv, obs, ts2, vi, gi))
		if gs.Result.Verdict != "PARTIAL" {
			t.Errorf("%s: verdict %s, want PARTIAL", tc.name, gs.Result.Verdict)
		}
		all := append(append([]string{}, gs.Result.NotCovered...), gs.Result.Assumed...)
		found := false
		for _, s := range all {
			if strings.HasPrefix(s, tc.mark) {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: no %q entry in notCovered/assumed %v", tc.name, tc.mark, all)
		}
	}
	// A forged fully_proven=false (or one the prover set) is never exported as PROVED.
	c := b3GSSigned(t, priv, obs, ts, vi, nil)
	c.FullyProven = false
	if err := signCert(&c, priv); err != nil {
		t.Fatal(err)
	}
	if gs, err := exportGnoSightCert(c, GnoSightExportOpts{}); err == nil && gs.Result.Verdict == "PROVED" {
		t.Errorf("cert with fully_proven=false exported as PROVED")
	}
}

func TestB3GnoSightUnsignedNeedsOptIn(t *testing.T) {
	obs, ts, vi := b3GSBase()
	c := b3GSSigned(t, nil, obs, ts, vi, nil)
	if _, err := exportGnoSightCert(c, GnoSightExportOpts{}); err == nil || !strings.Contains(err.Error(), "unsigned") {
		t.Fatalf("unsigned cert exported without --allow-unsigned: %v", err)
	}
	gs, err := exportGnoSightCert(c, GnoSightExportOpts{AllowUnsigned: true})
	if err != nil {
		t.Fatalf("export --allow-unsigned: %v", err)
	}
	if !gs.Attestation.Unsigned || gs.Attestation.Verified || !strings.Contains(gs.Result.Summary, "UNSIGNED") {
		t.Fatalf("unsigned export not marked: %+v %q", gs.Attestation, gs.Result.Summary)
	}
	td := t.TempDir()
	in := filepath.Join(td, "u.cert.json")
	b, _ := json.Marshal(c)
	if err := os.WriteFile(in, b, 0o644); err != nil {
		t.Fatal(err)
	}
	if rc := runCertExportGnoSightCLI([]string{"-o", filepath.Join(td, "a.json"), in}); rc == 0 {
		t.Fatalf("CLI exported an unsigned cert without --allow-unsigned")
	}
	out := filepath.Join(td, "b.json")
	if rc := runCertExportGnoSightCLI([]string{"--allow-unsigned", "-o", out, in}); rc != 0 {
		t.Fatalf("CLI --allow-unsigned exited %d", rc)
	}
	raw, _ := os.ReadFile(out)
	if !strings.Contains(string(raw), `"unsigned": true`) {
		t.Fatalf("CLI output not marked unsigned:\n%s", raw)
	}
}
