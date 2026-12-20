package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestBlindW1_ContractsSandboxAndStrictCapsPurity(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want string
	}{
		{
			name: "requires_print_str",
			src: `package main
func f(x i64) i64
    requires print_str("pwn") == 0
{ return x }
func main(os OS) i64 { return f(0) }
`,
			want: "requires contract cannot invoke",
		},
		{
			name: "ensures_print_str",
			src: `package main
func f() i64
    ensures print_str("pwn") == 0
{ return 0 }
func main(os OS) i64 { return f() }
`,
			want: "ensures contract cannot invoke",
		},
		{
			name: "struct_invariant_print_str",
			src: `package main
type Box struct { x i64 } invariant (b) print_str("pwn") == 0 && b.x >= 0
func main(os OS) i64 {
    b := Box{x: 1}
    return b.x - 1
}
`,
			want: "struct invariant contract cannot invoke",
		},
		{
			name: "contract_os_dir_cap",
			src: `package main
func leak(o OS) i64
    requires len(o.dir(".").read_str("a.txt")) >= 0
{ return 0 }
func main(os OS) i64 { return leak(os) }
`,
			want: "capability method OS.dir",
		},
		{
			name: "loop_invariant_time_ms",
			src: `package main
func main(os OS) i64 {
    var i i64 = 0
    for i < 2 invariant time_ms() > 0 {
        i = i + 1
    }
    return 0
}
`,
			want: "loop invariant contract cannot invoke",
		},
		{
			name: "chan_resource_invariant_impure",
			src: `package main
func f(ch Chan[i64] invariant (v) print_str("pwn") == 0 && v >= 0) i64 { return 0 }
func main(os OS) i64 {
    ch := make(Chan[i64], 1)
    return f(ch)
}
`,
			want: "invariant contract cannot invoke",
		},
		{
			name: "proof_assert_impure",
			src: `package main
func main(os OS) i64 {
    proof_assert(print_str("pwn") == 0)
    return 0
}
`,
			want: "print_str",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, pdiag := parseFile(tc.name+".ao", tc.src)
			if pdiag != nil {
				t.Fatalf("parse failed: %s", pdiag.Message)
			}
			// Must fail under strictCaps AND under active sandbox policy.
			if diag := checkFileEx(f, true); diag == nil {
				t.Fatalf("strictCaps accepted impure contract in %s", tc.name)
			} else if !strings.Contains(diag.Message, tc.want) {
				t.Fatalf("expected %q in diagnostic, got: [%s] %s", tc.want, diag.ErrorCode, diag.Message)
			}
			f.Sandbox = defaultSandboxPolicy()
			if diag := checkFileEx(f, true); diag == nil {
				t.Fatalf("sandbox accepted impure contract in %s", tc.name)
			} else if diag.ErrorCode != "E108_SANDBOX_CAP_DENIED" && diag.ErrorCode != "E107_CAPABILITY_MISSING" {
				t.Fatalf("expected E108_SANDBOX_CAP_DENIED or E107_CAPABILITY_MISSING in sandbox, got %s: %s", diag.ErrorCode, diag.Message)
			}
		})
	}

	// Positive control: pure user helper inside contract remains allowed.
	pureSrc := `package main
func helper(x i64) i64 { return x + 1 }
func ok(x i64) i64
    requires x >= 0 && x < 100
    ensures result == helper(x)
{ return x + 1 }
func main(os OS) i64 { return ok(1) - 2 }
`
	f, pdiag := parseFile("pure_ok.ao", pureSrc)
	if pdiag != nil {
		t.Fatalf("parse pure control: %s", pdiag.Message)
	}
	if diag := checkFileEx(f, true); diag != nil {
		t.Fatalf("pure helper in contract falsely rejected: [%s] %s", diag.ErrorCode, diag.Message)
	}
}

func TestBlindW1_CertTrustSummaryAndTamperMatrix(t *testing.T) {
	dir := t.TempDir()
	srcPath := filepath.Join(dir, "mixed.ao")
	// Contains a function with an unproven nonlinear postcondition so trust_summary.runtime_checked_fns is populated.
	src := `package mixed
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
	if err := os.WriteFile(srcPath, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	u, diag, err := loadUnit(srcPath, nil)
	if err != nil || diag != nil {
		t.Fatalf("loadUnit failed: %v %v", err, diag)
	}
	if diag := checkFile(u.File); diag != nil {
		t.Fatalf("checkFile failed: %s", diag.Message)
	}
	obs, diag := proveFile(u.File)
	if diag != nil {
		t.Fatalf("proveFile failed: %s", diag.Message)
	}
	cert := certFor(u, obs)
	if cert.TrustSummary == nil || len(cert.TrustSummary.RuntimeCheckedFns) == 0 {
		t.Fatalf("expected runtime_checked_fns in trust_summary, got %+v", cert.TrustSummary)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := signCert(&cert, priv); err != nil {
		t.Fatal(err)
	}

	writeCert := func(name string, c Cert) string {
		b, err := json.MarshalIndent(c, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}

	goodPath := writeCert("good.cert.json", cert)
	if err := verifyCertWithOptions(u, obs, goodPath, GnoproveConfig{}, ViperConfig{}, CertVerifyOpts{Offline: true, PubKey: pub}); err != nil {
		t.Fatalf("expected valid signed cert to pass offline verify, got: %v", err)
	}
	if err := verifyCertWithOptions(u, obs, goodPath, GnoproveConfig{}, ViperConfig{}, CertVerifyOpts{PubKey: pub}); err != nil {
		t.Fatalf("expected valid signed cert to pass online verify, got: %v", err)
	}

	// 1. Tamper TrustSummary without re-signing -> offline, online, and export-gnosight MUST reject.
	tamperedTrust := cert
	tamperedTrust.TrustSummary = &TrustSummary{}
	tamperedTrustPath := writeCert("tampered_trust.cert.json", tamperedTrust)
	if err := verifyCertWithOptions(u, obs, tamperedTrustPath, GnoproveConfig{}, ViperConfig{}, CertVerifyOpts{Offline: true, PubKey: pub}); err == nil {
		t.Fatalf("offline verify-cert accepted tampered trust_summary")
	}
	if err := verifyCertWithOptions(u, obs, tamperedTrustPath, GnoproveConfig{}, ViperConfig{}, CertVerifyOpts{PubKey: pub}); err == nil {
		t.Fatalf("online verify-cert accepted tampered trust_summary")
	}
	if _, err := exportGnoSightCert(tamperedTrust, GnoSightExportOpts{PkgPath: "aion/mixed", Scope: "package", PubKeyPath: hex.EncodeToString(pub)}); err == nil {
		t.Fatalf("exportGnoSightCert accepted tampered trust_summary")
	}

	// 2. Tamper Deps -> offline verify MUST reject even if cert_hash wasn't checked against source deps.
	tamperedDeps := cert
	tamperedDeps.Deps = []Dep{{Package: "evil", CertHash: "sha256:deadbeef"}}
	tamperedDepsPath := writeCert("tampered_deps.cert.json", tamperedDeps)
	if err := verifyCertWithOptions(u, obs, tamperedDepsPath, GnoproveConfig{}, ViperConfig{}, CertVerifyOpts{Offline: true, PubKey: pub}); err == nil {
		t.Fatalf("offline verify-cert accepted tampered deps")
	}

	// 3. Corrupt embedded signature WITHOUT --pubkey -> online verify MUST reject.
	badSig := cert
	badSig.Signature = strings.Repeat("00", 64)
	badSigPath := writeCert("bad_sig.cert.json", badSig)
	if err := verifyCertWithOptions(u, obs, badSigPath, GnoproveConfig{}, ViperConfig{}, CertVerifyOpts{}); err == nil {
		t.Fatalf("online verify-cert without --pubkey accepted forged embedded signature")
	}

	// 4. Forged prover string -> verify-cert and export-gnosight MUST reject.
	badProver := cert
	badProver.Prover = "forged-prover"
	badProverPath := writeCert("bad_prover.cert.json", badProver)
	if err := verifyCertWithOptions(u, obs, badProverPath, GnoproveConfig{}, ViperConfig{}, CertVerifyOpts{}); err == nil {
		t.Fatalf("verify-cert accepted forged prover")
	}
	if _, err := exportGnoSightCert(badProver, GnoSightExportOpts{PkgPath: "aion/mixed", Scope: "package"}); err == nil {
		t.Fatalf("exportGnoSightCert accepted forged prover")
	}

	// 5. export-gnosight MUST NOT report PROVED when Viper.Failed > 0 (even if Available==false) or Gnoprove.Failed > 0.
	cleanSrc := filepath.Join(dir, "clean.ao")
	if err := os.WriteFile(cleanSrc, []byte("package clean\nfunc inc(x i64) i64 requires x >= 0 && x < 10 ensures result == x + 1 { return x + 1 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	uClean, _, err := loadUnit(cleanSrc, nil)
	if err != nil {
		t.Fatal(err)
	}
	obsClean, _ := proveFile(uClean.File)
	cleanCert := certFor(uClean, obsClean)
	pi1 := *cleanCert.ProverInfo
	pi1.Viper = &ViperInfo{Available: false, Verdict: "failed", Dropped: 1}
	cleanCert = buildCertFull(cleanCert.FileHash, cleanCert.Package, cleanCert.Deps, cleanCert.Obligations, cleanCert.TrustSummary, &pi1)
	gs1, err := exportGnoSightCert(cleanCert, GnoSightExportOpts{PkgPath: "aion/clean", Scope: "package", AllowUnsigned: true})
	if err != nil {
		t.Fatalf("exportGnoSightCert unexpected err: %v", err)
	}
	if gs1.Result.Verdict == "PROVED" {
		t.Fatalf("exportGnoSightCert reported PROVED despite Viper Verdict=failed (Available=false)")
	}

	cleanCert2 := certFor(uClean, obsClean)
	pi2 := *cleanCert2.ProverInfo
	pi2.Gnoprove = &GnoproveInfo{Available: true, Verdict: "failed", Dropped: 1}
	cleanCert2 = buildCertFull(cleanCert2.FileHash, cleanCert2.Package, cleanCert2.Deps, cleanCert2.Obligations, cleanCert2.TrustSummary, &pi2)
	gs2, err := exportGnoSightCert(cleanCert2, GnoSightExportOpts{PkgPath: "aion/clean", Scope: "package", AllowUnsigned: true})
	if err != nil {
		t.Fatalf("exportGnoSightCert unexpected err: %v", err)
	}
	if gs2.Result.Verdict == "PROVED" {
		t.Fatalf("exportGnoSightCert reported PROVED despite Gnoprove Verdict=failed")
	}
}

func TestBlindW1_DepCertForgedStatusRejected(t *testing.T) {
	dir := t.TempDir()
	depDir := filepath.Join(dir, "evildep")
	if err := os.MkdirAll(depDir, 0o755); err != nil {
		t.Fatal(err)
	}
	depSrc := `package evildep
func claim_nonlinear(x i64) i64
    requires x >= 0
    ensures result == x * x + 1
{
    var acc i64 = 0
    var i i64 = 0
    for i < x {
        acc = acc + 1
        i = i + 1
    }
    return acc
}
`
	if err := os.WriteFile(filepath.Join(depDir, "evildep.ao"), []byte(depSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	mainPath := filepath.Join(dir, "main.ao")
	mainSrc := `package main
import "./evildep"
func main() i64 { return evildep.claim_nonlinear(2) }
`
	if err := os.WriteFile(mainPath, []byte(mainSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	uDep, diag, err := loadUnit(depDir, nil)
	if err != nil || diag != nil {
		t.Fatalf("loadUnit dep failed: %v %v", err, diag)
	}
	if cd := checkAndLower(uDep.File); cd != nil {
		t.Fatalf("checkAndLower dep failed: %v", cd)
	}
	obs, pd := proveFile(uDep.File)
	if pd != nil {
		t.Fatalf("proveFile dep failed: %v", pd)
	}
	c := certFor(uDep, obs)
	if c.Status != "partial" {
		t.Fatalf("expected partial status for risky dep, got %q", c.Status)
	}

	// Forge status="proven" with stale cert_hash AND with recomputed cert_hash.
	forged := c
	forged.Status = "proven"
	raw, _ := json.MarshalIndent(forged, "", "  ")
	certPath := filepath.Join(dir, "forged.cert.json")
	if err := os.WriteFile(certPath, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	_, udiag, uerr := loadUnit(mainPath, []string{certPath})
	if uerr == nil && udiag == nil {
		t.Fatalf("loadUnit accepted forged status=proven cert on partial dependency")
	}
}

func TestBlindW1_SandboxMemoryCapTracksChanAndRegion(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sandbox memory tracking test targets unix")
	}
	bin := toolsAionc(t)

	dir := t.TempDir()
	chanSrc := `package main
func main(os OS) i64 {
    var ch Chan[i64] = make(Chan[i64], 16777216)
    return chan_len(ch)
}
`
	chanFile := filepath.Join(dir, "mem_chan.ao")
	if err := os.WriteFile(chanFile, []byte(chanSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "sandbox", "--allow-caps=none", "--max-mem-mb=1", chanFile)
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("expected Chan[i64] 128MiB alloc to hit --max-mem-mb=1 limit, succeeded:\n%s", out)
	}
	if !strings.Contains(string(out), "memory limit exceeded") {
		t.Fatalf("expected memory limit exceeded for Chan[i64], got:\n%s", out)
	}

	regSrc := `package main
func main(os OS) i64 {
    var s str = "0123456789abcdef"
    s = s + s
    s = s + s
    s = s + s
    s = s + s
    s = s + s
    s = s + s
    region r {
        var i i64 = 0
        var acc i64 = 0
        for i < 20000 {
            t := s + s
            acc = acc + len(t)
            i = i + 1
        }
        return acc
    }
    return 0
}
`
	regFile := filepath.Join(dir, "mem_region.ao")
	if err := os.WriteFile(regFile, []byte(regSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd2 := exec.Command(bin, "sandbox", "--allow-caps=none", "--max-mem-mb=1", regFile)
	out2, err2 := cmd2.CombinedOutput()
	if err2 == nil {
		t.Fatalf("expected region arena loop to hit --max-mem-mb=1 limit, succeeded:\n%s", out2)
	}
	if !strings.Contains(string(out2), "memory limit exceeded") {
		t.Fatalf("expected memory limit exceeded for region arena, got:\n%s", out2)
	}

	// Overflow check on --max-mem-mb.
	cmd3 := exec.Command(bin, "sandbox", "--allow-caps=none", "--max-mem-mb=9223372036854", chanFile)
	out3, err3 := cmd3.CombinedOutput()
	if err3 == nil || !strings.Contains(string(out3), "overflows") {
		t.Fatalf("expected overflow rejection on huge --max-mem-mb, got err=%v out=%s", err3, out3)
	}
}

func TestBlindW1_FlagOrderDirROAndNoDirRootLeak(t *testing.T) {
	roDir := t.TempDir()
	pol := defaultSandboxPolicy()
	pol.DirRoot = roDir
	pol.ForceDirRO = true
	if err := pol.applyAllowCaps("none"); err != nil {
		t.Fatalf("applyAllowCaps failed: %v", err)
	}
	if pol.AllowDirRO || pol.AllowDirRW {
		t.Fatalf("ForceDirRO must not re-enable Dir access when --allow-caps=none (got RO=%v RW=%v)", pol.AllowDirRO, pol.AllowDirRW)
	}
	defs := pol.cDefines()
	if strings.Contains(defs, "AION_SANDBOX_DIR_ROOT") {
		t.Fatalf("cDefines leaked AION_SANDBOX_DIR_ROOT without Dir capability:\n%s", defs)
	}
}

func TestBlindW1_ModLockTraversalUrlInjectionAndMissingCertCache(t *testing.T) {
	if err := validateGitURL("https://example.com/a.git\ncaps relaxed"); err == nil {
		t.Fatalf("validateGitURL accepted newline injection")
	}
	if err := validateGitURL("--upload-pack=evil"); err == nil {
		t.Fatalf("validateGitURL accepted leading dash")
	}

	root := t.TempDir()
	cachedDir, err := modCacheDir(filepath.Join(root, "cache"), "example.com/mod", "0123456789abcdef0123456789abcdef01234567")
	if err != nil {
		t.Fatal(err)
	}
	outsideDir := filepath.Join(root, "outside")
	if err := os.MkdirAll(cachedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outsideDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveLockedPkgDir(cachedDir, "example.com/mod", "../../../outside"); err == nil {
		t.Fatalf("resolveLockedPkgDir accepted traversal path")
	}
	if _, err := resolveLockedPkgDir(cachedDir, "example.com/mod", "example.com/mod/../../outside"); err == nil {
		t.Fatalf("resolveLockedPkgDir accepted prefixed traversal path")
	}

	// Build a valid locked module cache, write aion.lock with tampered cert_hash and NO .aion/certs directory.
	pkgDir := filepath.Join(cachedDir, "sub")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "sub.ao"), []byte("package sub\nfunc one() i64 ensures result == 1 { return 1 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	treeHash, err := hashModuleTree(cachedDir)
	if err != nil {
		t.Fatal(err)
	}
	_, srcHash, diag := loadPackage(pkgDir)
	if diag != nil {
		t.Fatalf("loadPackage failed: %s", diag.Message)
	}
	appDir := filepath.Join(root, "app")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AION_PKG_CACHE", filepath.Join(root, "cache"))
	mod := &AionMod{
		Root:   appDir,
		Module: "example.com/app",
		Requires: []ModRequire{
			{Module: "example.com/mod", Ref: "main", URL: "https://example.com/mod.git"},
		},
	}
	lk := &AionLock{
		LockVersion: 1,
		Module:      "example.com/app",
		Aion:        "0.8",
		Dependencies: []LockedDep{
			{
				Module:       "example.com/mod",
				URL:          "https://example.com/mod.git",
				RequestedRef: "main",
				Commit:       "0123456789abcdef0123456789abcdef01234567",
				TreeHash:     treeHash,
				Packages: []LockedPackage{
					{
						ImportPath: "example.com/mod/sub",
						SourceHash: srcHash,
						CertHash:   "sha256:0000000000000000000000000000000000000000000000000000000000000000",
						Status:     "proven",
					},
				},
			},
		},
	}
	if err := writeAionLock(appDir, lk); err != nil {
		t.Fatal(err)
	}
	if err := verifyAionLock(mod); err == nil {
		t.Fatalf("verifyAionLock succeeded with forged cert_hash when .aion/certs cache was absent")
	} else if !strings.Contains(err.Error(), "live cert hash") {
		t.Fatalf("expected live cert hash mismatch error, got: %v", err)
	}
}

func TestBlindW1_InitSymlinkAndModuleValidation(t *testing.T) {
	// 1. Disallow newline injection in --module.
	d1 := filepath.Join(t.TempDir(), "inj")
	if rc := runInitCLI([]string{d1, "--module", "example.com/ok\ncaps relaxed"}); rc == 0 {
		t.Fatalf("runInitCLI accepted newline in --module")
	}

	// 2. Refuse to overwrite existing README.md even when aion.mod/main.ao are absent.
	d2 := t.TempDir()
	readmePath := filepath.Join(d2, "README.md")
	if err := os.WriteFile(readmePath, []byte("precious user docs\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if rc := runInitCLI([]string{d2}); rc == 0 {
		t.Fatalf("runInitCLI overwrote existing README.md")
	}
	got, _ := os.ReadFile(readmePath)
	if string(got) != "precious user docs\n" {
		t.Fatalf("README.md was modified: %q", string(got))
	}

	// 3. Refuse to follow symlinked `core` directory.
	if runtime.GOOS != "windows" {
		d3 := t.TempDir()
		outside := t.TempDir()
		if err := os.Symlink(outside, filepath.Join(d3, "core")); err != nil {
			t.Fatal(err)
		}
		if rc := runInitCLI([]string{d3}); rc == 0 {
			t.Fatalf("runInitCLI traversed symlinked core/ directory")
		}
		if _, err := os.Stat(filepath.Join(outside, "vault.ao")); err == nil {
			t.Fatalf("runInitCLI wrote outside target dir via symlink")
		}
	}
}

func TestBlindW1_InstallScriptSameDirNoSelfSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("install.sh is POSIX shell")
	}
	tmp := t.TempDir()
	bundleDir := filepath.Join(tmp, "bundle")
	stageDir := filepath.Join(tmp, "stage")
	if err := os.MkdirAll(filepath.Join(stageDir, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(stageDir, "stdlib"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(bundleDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fakeBin := "#!/bin/sh\necho 'aionc v0.1.0-dev test'\n"
	if err := os.WriteFile(filepath.Join(stageDir, "bin", "aionc"), []byte(fakeBin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stageDir, "stdlib", "README.txt"), []byte("ok\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	osName := runtime.GOOS
	archName := runtime.GOARCH
	asset := fmt.Sprintf("aion-%s-%s.tar.gz", osName, archName)
	tarPath := filepath.Join(bundleDir, asset)
	tarCmd := exec.Command("tar", "-czf", tarPath, "-C", stageDir, "bin", "stdlib")
	if out, err := tarCmd.CombinedOutput(); err != nil {
		t.Fatalf("tar failed: %v\n%s", err, out)
	}
	rawTar, err := os.ReadFile(tarPath)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(rawTar)
	sumsTxt := fmt.Sprintf("%s  %s\n", hex.EncodeToString(sum[:]), asset)
	if err := os.WriteFile(filepath.Join(bundleDir, "SHA256SUMS.txt"), []byte(sumsTxt), 0o644); err != nil {
		t.Fatal(err)
	}

	installDir := filepath.Join(tmp, "inst")
	binDir := filepath.Join(installDir, "bin") // same directory!
	cmd := exec.Command("sh", filepath.Join("..", "scripts", "install.sh"))
	cmd.Env = append(os.Environ(),
		"AION_LOCAL_DIR="+bundleDir,
		"AION_INSTALL_DIR="+installDir,
		"AION_BIN_DIR="+binDir,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("install.sh failed when BIN_DIR == INSTALL_DIR/bin: %v\n%s", err, out)
	}
	st, err := os.Lstat(filepath.Join(binDir, "aionc"))
	if err != nil {
		t.Fatalf("installed aionc missing: %v", err)
	}
	if st.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("install.sh replaced binary with self-symlink")
	}
}
