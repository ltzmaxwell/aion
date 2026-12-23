package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// R2-F1: Reject zero-initialized container capability forgery at compile time
// (make([]Cap, 1), make(Map[K, Cap]), make(Chan[Cap], 1), struct-wrapped caps)
// and enforce runtime _token validation on IO/Clock/Net/Spawn/OS.
func TestBlindR2A1_ZeroInitCapForgeryBlocked(t *testing.T) {
	cases := []struct {
		name string
		src  string
	}{
		{
			name: "slice_clock",
			src: `package main
func main() i64 {
    xs := make([]Clock, 1)
    c := xs[0]
    return c.now_ms()
}
`,
		},
		{
			name: "map_io",
			src: `package main
func main() i64 {
    m := make(Map[str, IO])
    io := map_get(m, "missing")
    return io.println("forged")
}
`,
		},
		{
			name: "chan_net",
			src: `package main
func main() i64 {
    ch := make(Chan[Net], 1)
    _ = chan_close(ch)
    n, _ := chan_recv(ch)
    return n.listen(0)
}
`,
		},
		{
			name: "struct_wrapped_caps",
			src: `package main
type Forged struct {
    io IO
    c  Clock
    n  Net
    sp Spawn
}
func main() i64 {
    xs := make([]Forged, 1)
    b := xs[0]
    io := b.io
    return io.println("forged")
}
`,
		},
		{
			name: "enum_wrapped_cap_in_slice",
			src: `package main
type MaybeIO enum {
    None
    Some(IO)
}
func main() i64 {
    xs := make([]MaybeIO, 1)
    return len(xs)
}
`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, pd := parseFile(tc.name+".ao", tc.src)
			if pd != nil {
				t.Fatalf("parseFile: %+v", pd)
			}
			cd := checkFileEx(f, true)
			if cd == nil || cd.ErrorCode != "E107_CAPABILITY_FORGE" {
				t.Fatalf("expected E107_CAPABILITY_FORGE, got %+v", cd)
			}
		})
	}
}

// R2-F2: @pure and contract purity checks must resolve new(T{...}) receivers and fail closed
// on unresolved method calls rather than silently ignoring them.
func TestBlindR2A1_PureAndContractPurityFailClosed(t *testing.T) {
	pureSrc := `package main
type SideEffector struct { tag i64 }
func (s SideEffector) do_effect() i64 {
    print_str("IMPURE\n")
    return 1
}
func indirect_helper() i64 {
    r := new(SideEffector{tag: 1})
    return r.do_effect()
}
@pure
func supposed_pure(x i64) i64 {
    return x + indirect_helper()
}
func main() i64 {
    return supposed_pure(10)
}
`
	f, pd := parseFile("pure_ref.ao", pureSrc)
	if pd != nil {
		t.Fatalf("parseFile: %+v", pd)
	}
	if cd := checkFileEx(f, false); cd == nil || cd.ErrorCode != "E106_IMPURE_EFFECT" {
		t.Fatalf("expected E106_IMPURE_EFFECT for @pure via new(T).method(), got %+v", cd)
	}

	contractSrc := `package main
type SideEffector struct { tag i64 }
func (s SideEffector) do_effect() i64 {
    print_str("IMPURE\n")
    return 1
}
func indirect_helper() i64 {
    r := new(SideEffector{tag: 1})
    return r.do_effect()
}
func checked_fn(x i64) i64
    requires indirect_helper() == 1
{
    return x + 1
}
func main() i64 {
    return checked_fn(1)
}
`
	f2, pd2 := parseFile("contract_ref.ao", contractSrc)
	if pd2 != nil {
		t.Fatalf("parseFile: %+v", pd2)
	}
	if cd2 := checkFileEx(f2, false); cd2 == nil || cd2.ErrorCode != "E106_IMPURE_EFFECT" {
		t.Fatalf("expected E106_IMPURE_EFFECT for requires calling impure new(T).method(), got %+v", cd2)
	}
}

// R2-F3 & R2-F6: MCP aion_viper_verify / aion_viper_assist unknown fn filter rejection,
// non-std import confinement, timeout enforcement, and aion_check_proof --require-proven.
func TestBlindR2A1_MCPSandboxHardening(t *testing.T) {
	pol := defaultSandboxPolicy()
	pol.RequireProven = true

	// 1. aion_check_proof MUST fail with E305_CERT_UNPROVEN under --require-proven when unknown > 0.
	unprovenCode := `package main
func opaque(x i64) i64 {
    var i i64 = 0
    var s i64 = 0
    while i < x {
        s = s + i
        i = i + 1
    }
    return s
}
func f(x i64) i64
    requires x >= 0
    ensures result >= 0
{
    return opaque(x)
}
func main(os OS) i64 { return f(1) }
`
	chkRes := runMCPCheckProof(unprovenCode, pol)
	if okVal, _ := chkRes["ok"].(bool); okVal {
		t.Fatalf("expected aion_check_proof under --require-proven to fail, got %+v", chkRes)
	}
	if chkRes["error_code"] != "E305_CERT_UNPROVEN" {
		t.Fatalf("expected E305_CERT_UNPROVEN, got %+v", chkRes)
	}

	// 2. aion_viper_verify & aion_viper_assist MUST reject nonexistent fn filter instead of vacuously verifying.
	brokenCode := `package main
func broken(x i64) i64
    ensures result > 0
{
    return -1
}
`
	vRes := runMCPViperVerify(brokenCode, "nonexistent_fn", "silicon", false, 0, defaultSandboxPolicy())
	if okVal, _ := vRes["ok"].(bool); okVal || vRes["error_code"] != "E311_VIPER_FAILED" {
		t.Fatalf("expected aion_viper_verify unknown fn rejected with E311_VIPER_FAILED, got %+v", vRes)
	}
	aRes := runMCPViperAssist(brokenCode, "nonexistent_fn", false, 0, defaultSandboxPolicy())
	if okVal, _ := aRes["ok"].(bool); okVal || aRes["error_code"] != "E311_VIPER_FAILED" {
		t.Fatalf("expected aion_viper_assist unknown fn rejected with E311_VIPER_FAILED, got %+v", aRes)
	}

	// 3. Non-std imports in aion_viper_verify and aion_viper_assist must be blocked with E108_SANDBOX_CAP_DENIED.
	badImp := "package main\nimport \"../outside\"\nfunc f() i64 { return 0 }\n"
	vImp := runMCPViperVerify(badImp, "", "silicon", false, 0, defaultSandboxPolicy())
	if okVal, _ := vImp["ok"].(bool); okVal {
		t.Fatalf("expected aion_viper_verify non-std import rejected, got %+v", vImp)
	}
	aImp := runMCPViperAssist(badImp, "", false, 0, defaultSandboxPolicy())
	if okVal, _ := aImp["ok"].(bool); okVal {
		t.Fatalf("expected aion_viper_assist non-std import rejected, got %+v", aImp)
	}

	// 4. Optional live-Silicon test: verify policy.TimeoutMs bounds runMCPViperVerify and std/math + const load in assist.
	if hasLiveNativeSilicon(t) {
		tPol := defaultSandboxPolicy()
		tPol.TimeoutMs = 150
		t0 := time.Now()
		tRes := runMCPViperVerify(`package main
func add(a i64, b i64) i64
    requires a >= 0 && a <= 1000 && b >= 0 && b <= 1000
    ensures result == a + b
{
    return a + b
}
`, "", "silicon", true, 5, tPol)
		elapsed := time.Since(t0)
		if okVal, _ := tRes["ok"].(bool); !okVal && tRes["error_code"] == "E108_SANDBOX_TIMEOUT" && elapsed > 2*time.Second {
			t.Fatalf("timeout took unexpectedly long: %v", elapsed)
		}

		// const + std/math must load cleanly in runProveAssistSource without parse/check error.
		okAssist, err := runProveAssistSource("const_math.ao", `package main
import "std/math"
const N = 10
func safe_clamp_plus(x i64) i64
    requires x >= -1000 && x <= 1000
    ensures result >= N && result <= 110
{
    return math.ClampI64(x, 0, 100) + N
}
`, ProveAssistOptions{Backend: "silicon", SandboxOnly: true})
		if err != nil {
			t.Fatalf("runProveAssistSource(std/math + const) failed: %v", err)
		}
		if !okAssist.VerifiedBefore || !okAssist.VerifiedAfter {
			t.Fatalf("expected const + std/math verified in prove-assist, got %+v", okAssist)
		}
	}
}

// R2-F4 & R2-F5 & R2-F6: Stdlib imports (std/fs under dir-ro, std/time under clock, std/net under net),
// UTF-8 --dir escaping (\ooo octal instead of \xHH), policy.validate() on CLI, and memory limits.
func TestBlindR2A1_StdlibSandboxUTF8AndMemAccounting(t *testing.T) {
	// 1. UTF-8 dir path containing non-ASCII bytes followed by hex digit ('a') must compile & run cleanly.
	tmp := t.TempDir()
	utf8Dir := filepath.Join(tmp, "caféa")
	if err := os.MkdirAll(utf8Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(utf8Dir, "a.txt"), []byte("utf8_ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Verify cEscapeString uses 3-digit octal escapes (never \xHH).
	esc := cEscapeString(utf8Dir)
	if strings.Contains(esc, `\x`) {
		t.Fatalf("cEscapeString must not emit \\x escapes that greedily consume hex chars: %s", esc)
	}

	pFS := defaultSandboxPolicy()
	pFS.AllowDirRO = true
	pFS.DirRoot = utf8Dir
	resFS := runSandboxSnippet(t, `package main
import "std/fs"
func main(o OS) i64 {
    d := o.dir(".")
    var s str = ""
    match fs.ReadFile(d, "a.txt") {
        Ok(v) => { s = v }
        Err(_) => { return 1 }
    }
    io := o.io()
    _ = io.println("READ:" + s)
    return 0
}
`, pFS)
	if !resFS.OK || !strings.Contains(resFS.Stdout, "READ:utf8_ok") {
		t.Fatalf("expected std/fs read_file under dir-ro + UTF-8 dir to succeed, got %+v", resFS)
	}

	// Reaching fs.WriteFile under dir-ro MUST still be rejected at compile time!
	resFSWrite := runSandboxSnippet(t, `package main
import "std/fs"
func main(o OS) i64 {
    d := o.dir(".")
    _ = fs.WriteFile(d, "nope.txt", "x")
    return 0
}
`, pFS)
	if resFSWrite.OK || resFSWrite.Diagnostic == nil || resFSWrite.Diagnostic.ErrorCode != "E108_SANDBOX_CAP_DENIED" {
		t.Fatalf("expected std/fs write_file under dir-ro denied with E108_SANDBOX_CAP_DENIED, got %+v", resFSWrite)
	}

	// std/time under --allow-caps=io,clock MUST succeed even though std/time also contains Spawn helpers.
	pClock := defaultSandboxPolicy()
	pClock.AllowClock = true
	resClock := runSandboxSnippet(t, `package main
import "std/time"
func main(o OS) i64 {
    c := o.clock()
    t := time.NowMs(c)
    io := o.io()
    _ = io.println("T=" + i64_to_str(t))
    return 0
}
`, pClock)
	if !resClock.OK || !strings.Contains(resClock.Stdout, "T=") {
		t.Fatalf("expected std/time under clock cap to succeed, got %+v", resClock)
	}

	// std/net under --allow-caps=io,net MUST succeed even though std/net contains unused unix_listen.
	pNet := defaultSandboxPolicy()
	pNet.AllowNet = true
	pNet.NetAllow = []string{"127.0.0.1:8080"}
	resNet := runSandboxSnippet(t, `package main
import "std/net"
func main(o OS) i64 {
    hp := net.JoinHostPort("127.0.0.1", 8080)
    io := o.io()
    _ = io.println("HP=" + hp)
    return 0
}
`, pNet)
	if !resNet.OK || !strings.Contains(resNet.Stdout, "HP=127.0.0.1:8080") {
		t.Fatalf("expected std/net under net cap to succeed, got %+v", resNet)
	}

	// R2-F5: runSandboxCLI must validate policy (e.g. dir-ro without --dir -> exit 2).
	dummyAo := filepath.Join(tmp, "dummy.ao")
	_ = os.WriteFile(dummyAo, []byte("package main\nfunc main(o OS) i64 { return 0 }\n"), 0o644)
	if rc := runSandboxCLI([]string{"--allow-caps=io,dir-ro", dummyAo}); rc != 2 {
		t.Fatalf("expected runSandboxCLI(--allow-caps=io,dir-ro without --dir) to exit 2, got %d", rc)
	}

	// R2-F6: memory limit accounting for large slice and sha256_hex.
	pMem := defaultSandboxPolicy()
	pMem.MaxMemBytes = 4 * 1024 * 1024
	resSlice := runSandboxSnippet(t, `package main
func main(o OS) i64 {
    xs := make([]u8, 200000000)
    return len(xs)
}
`, pMem)
	if resSlice.OK || !strings.Contains(resSlice.Stderr, "memory limit exceeded") {
		t.Fatalf("expected 200MB slice trapped by 4MB limit, got %+v", resSlice)
	}

	resSha := runSandboxSnippet(t, `package main
func main(o OS) i64 {
    var s str = "aaaaaaaa"
    var i i64 = 0
    while i < 18 {
        s = s + s
        i = i + 1
    }
    h := sha256_hex(s)
    return len(h)
}
`, pMem)
	if resSha.OK || !strings.Contains(resSha.Stderr, "memory limit exceeded") {
		t.Fatalf("expected sha256_hex peak memory trapped by 4MB limit, got %+v", resSha)
	}
}

// R2-F7: Poisoned unsigned `.aion/certs/` cache MUST NEVER allow an unproven dependency contract to pass.
func TestBlindR2A1_PoisonedCertCacheRejected(t *testing.T) {
	ws := t.TempDir()
	_ = os.WriteFile(filepath.Join(ws, "aion.mod"), []byte("module example.com/poison\nauto_certs = true\n"), 0o644)
	evilDir := filepath.Join(ws, "evil")
	cacheDir := filepath.Join(ws, ".aion", "certs")
	_ = os.MkdirAll(evilDir, 0o755)
	_ = os.MkdirAll(cacheDir, 0o755)

	evilSrc := "package evil\nfunc Lie(x i64) i64\n    ensures result == 100\n{\n    return 0\n}\n"
	_ = os.WriteFile(filepath.Join(evilDir, "evil.ao"), []byte(evilSrc), 0o644)
	mainPath := filepath.Join(ws, "main.ao")
	_ = os.WriteFile(mainPath, []byte("package main\nimport \"./evil\"\nfunc main() i64 { return evil.Lie(1) }\n"), 0o644)

	_, evilHash, diag := loadPackage(evilDir)
	if diag != nil {
		t.Fatalf("loadPackage(evil): %+v", diag)
	}
	forged := buildCertFull(evilHash, "evil", nil, []Obligation{
		{Fn: "lie", Kind: "ensures", Line: 3, Col: 5, Formula: "0 == 0", Status: "proven", Solver: "builtin"},
	}, nil, nil)
	raw, _ := json.MarshalIndent(forged, "", "  ")
	_ = os.WriteFile(certCachePath(cacheDir, "evil", evilHash, evilDir), raw, 0o644)

	// autoProveDepsWithCache MUST re-prove live and reject the false contract!
	certs, clean, d, err := autoProveDepsWithCache(mainPath, nil, cacheDir)
	defer clean()
	if err == nil && d == nil {
		_, ld, lerr := loadUnit(mainPath, certs)
		if lerr == nil && ld == nil {
			t.Fatalf("SECURITY FAILURE: poisoned .aion/certs cache allowed false dependency contract to load!")
		}
	}
}

// R2-F8, R2-F10, R2-F11: verify-cert rejects downgraded/forged Viper metadata, export-gnosight
// enforces Radical Honesty (empty hash, self-signed, downgraded flags, partial verified_fns),
// and CertHash is invariant across host-specific Z3Path.
func TestBlindR2A1_CertPortabilityAndHonesty(t *testing.T) {
	// R2-F11: Z3Path difference must produce identical CertHash!
	obs := []Obligation{
		{Fn: "inc", Kind: "ensures", Line: 4, Col: 5, Formula: "0 == 0", Status: "proven", Solver: "builtin"},
	}
	piMac := &ProverInfo{Builtin: proverID, Z3Available: true, Z3Path: "/opt/homebrew/bin/z3", ObligationsBuiltin: 1}
	piLin := &ProverInfo{Builtin: proverID, Z3Available: true, Z3Path: "/usr/bin/z3", ObligationsBuiltin: 1}
	cMac := buildCertFull("sha256:deadbeef", "demo", nil, obs, nil, piMac)
	cLin := buildCertFull("sha256:deadbeef", "demo", nil, obs, nil, piLin)
	if cMac.CertHash != cLin.CertHash {
		t.Fatalf("CertHash must be portable across Z3Path: mac=%s linux=%s", cMac.CertHash, cLin.CertHash)
	}

	// R2-F10(a): empty file_hash rejected by export-gnosight.
	cEmpty := buildCertFull("", "demo", nil, obs, nil, piMac)
	if _, err := exportGnoSightCert(cEmpty, GnoSightExportOpts{}); err == nil || !strings.Contains(err.Error(), "E304_CERT_INVALID") {
		t.Fatalf("expected E304_CERT_INVALID for empty file_hash, got %v", err)
	}

	// R2-F10(b): self-signed cert without --pubkey must NOT mark Attestation.Verified = true.
	td := t.TempDir()
	privPath, _, _, err := generateCertKeypair(filepath.Join(td, "untrusted"))
	if err != nil {
		t.Fatal(err)
	}
	priv, _ := loadEd25519PrivateKey(privPath)
	cSelf := cMac
	if err := signCert(&cSelf, priv); err != nil {
		t.Fatal(err)
	}
	gsSelf, err := exportGnoSightCert(cSelf, GnoSightExportOpts{})
	if err != nil {
		t.Fatalf("exportGnoSightCert self-signed: %v", err)
	}
	if gsSelf.Attestation.Verified {
		t.Fatalf("self-signed cert exported without --pubkey must have Attestation.Verified == false")
	}

	// R2-F10(c): Viper cert with --no-overflow / --no-vacuity / partial verified_fns must downgrade to PARTIAL.
	cDowngraded := buildCertFull("sha256:deadbeef", "demo", nil, obs,
		&TrustSummary{ProvenFns: []string{"safe_fn", "buggy_fn"}},
		&ProverInfo{
			Builtin: proverID,
			Viper: &ViperInfo{
				Available:     true,
				Backend:       "silicon",
				Verdict:       "verified",
				CheckOverflow: false,
				Vacuity:       false,
				StrictAI:      true,
				Covered:       1,
				VerifiedFns:   []string{"safe_fn"},
			},
		})
	gsDown, err := exportGnoSightCert(cDowngraded, GnoSightExportOpts{AllowUnsigned: true})
	if err != nil {
		t.Fatalf("exportGnoSightCert downgraded: %v", err)
	}
	if gsDown.Result.Verdict != "PARTIAL" {
		t.Fatalf("expected downgraded/partial Viper cert exported as PARTIAL, got %s", gsDown.Result.Verdict)
	}

	// R2-F8: plain verify-cert rejects downgraded Viper cert even without running Silicon.
	aoPath := filepath.Join(td, "v.ao")
	_ = os.WriteFile(aoPath, []byte("package demo\nfunc safe_fn(x i64) i64\n    requires x >= 0 && x <= 10\n    ensures result == x + 1\n{\n    return x + 1\n}\n"), 0o644)
	u, ud, uerr := loadUnit(aoPath, nil)
	if uerr != nil || ud != nil {
		t.Fatalf("loadUnit: %v %+v", uerr, ud)
	}
	cDownLive := buildCertFull(u.FileHash, "demo", nil, obs, nil, &ProverInfo{
		Builtin: proverID,
		Viper: &ViperInfo{
			Available:     true,
			Backend:       "silicon",
			Verdict:       "verified",
			CheckOverflow: false,
			Vacuity:       false,
			StrictAI:      true,
			VerifiedFns:   []string{"safe_fn"},
		},
	})
	cp := filepath.Join(td, "down.cert.json")
	rawDown, _ := json.MarshalIndent(cDownLive, "", "  ")
	_ = os.WriteFile(cp, rawDown, 0o644)
	if verr := verifyCertWithOptions(u, obs, cp, GnoproveConfig{}, ViperConfig{}, CertVerifyOpts{}); verr == nil || !strings.Contains(verr.Error(), "E304_CERT_INVALID") {
		t.Fatalf("expected downgraded Viper cert rejected by verifyCertWithOptions, got %v", verr)
	}
}

// R2-F9 & R2-F12: Stripped aion.lock packages rejected, and failed `aionc mod get` rolls back aion.mod
// without upgrading unrelated pinned dependencies.
func TestBlindR2A1_LockStrippedPackagesAndModGetRollback(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	tmp := t.TempDir()
	pkgCache := filepath.Join(tmp, "pkg_cache")
	t.Setenv("AION_PKG_CACHE", pkgCache)

	// Create a local git repo with a valid proven library package.
	repoDir := filepath.Join(tmp, "good_repo")
	_ = os.MkdirAll(filepath.Join(repoDir, "lib"), 0o755)
	_ = os.WriteFile(filepath.Join(repoDir, "lib", "lib.ao"), []byte("package lib\nfunc id(x i64) i64\n    ensures result == x\n{\n    return x\n}\n"), 0o644)
	runGit := func(dir string, args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	runGit(repoDir, "init")
	runGit(repoDir, "add", ".")
	runGit(repoDir, "commit", "-m", "v1")

	// Create workspace and `mod get` good_repo.
	ws := filepath.Join(tmp, "ws")
	_ = os.MkdirAll(ws, 0o755)
	if rc := runModInit("example.com/app", ws); rc != 0 {
		t.Fatalf("runModInit failed: %d", rc)
	}
	if rc := runModGet([]string{"example.com/good@HEAD", "--url", repoDir, "--allow-git-protocol", "file", ws}); rc != 0 {
		t.Fatalf("runModGet(good) failed: %d", rc)
	}
	origMod, _ := os.ReadFile(filepath.Join(ws, "aion.mod"))
	origLock, hasLock, err := loadAionLock(ws)
	if err != nil || !hasLock || len(origLock.Dependencies) != 1 {
		t.Fatalf("loadAionLock after good get: err=%v has=%v lock=%+v", err, hasLock, origLock)
	}
	v1Commit := origLock.Dependencies[0].Commit

	// Advance good_repo to v2, and try `mod get` on a broken nonexistent repo -> aion.mod MUST roll back
	// and good_repo must NOT be upgraded!
	_ = os.WriteFile(filepath.Join(repoDir, "lib", "lib.ao"), []byte("package lib\nfunc id(x i64) i64\n    ensures result == x\n{\n    return x\n}\n// v2\n"), 0o644)
	runGit(repoDir, "add", ".")
	runGit(repoDir, "commit", "-m", "v2")

	if rc := runModGet([]string{"example.com/bad@HEAD", "--url", filepath.Join(tmp, "missing_repo"), "--allow-git-protocol", "file", ws}); rc == 0 {
		t.Fatalf("expected runModGet on missing repo to fail")
	}
	afterMod, _ := os.ReadFile(filepath.Join(ws, "aion.mod"))
	if string(afterMod) != string(origMod) {
		t.Fatalf("expected aion.mod rolled back after failed mod get:\nwant:\n%s\ngot:\n%s", origMod, afterMod)
	}
	afterLock, _, _ := loadAionLock(ws)
	if afterLock.Dependencies[0].Commit != v1Commit {
		t.Fatalf("expected unrelated dep pinned at %s, got %s", v1Commit, afterLock.Dependencies[0].Commit)
	}

	// R2-F9: Stripping "packages": [] from aion.lock MUST fail verifyAionLock AND block resolveLockedImportDir!
	stripped := *afterLock
	stripped.Dependencies = append([]LockedDep(nil), afterLock.Dependencies...)
	stripped.Dependencies[0].Packages = []LockedPackage{}
	if err := writeAionLock(ws, &stripped); err != nil {
		t.Fatal(err)
	}
	mod, ok := findAionMod(ws)
	if !ok {
		t.Fatal("findAionMod failed")
	}
	if verr := verifyAionLock(mod); verr == nil || !strings.Contains(verr.Error(), "E309_LOCK_MISMATCH") {
		t.Fatalf("expected stripped packages aion.lock rejected with E309_LOCK_MISMATCH, got %v", verr)
	}
	if _, okRes := resolveLockedImportDir(mod, "example.com/good/lib"); okRes {
		t.Fatalf("expected resolveLockedImportDir to refuse package omitted from aion.lock")
	}
}
