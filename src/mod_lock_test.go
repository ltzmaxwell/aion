package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func runGitCmd(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Aion Test",
		"GIT_AUTHOR_EMAIL=test@aion.local",
		"GIT_COMMITTER_NAME=Aion Test",
		"GIT_COMMITTER_EMAIL=test@aion.local",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func TestModLockGetTidyVerifyAndTamper(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not found in PATH")
	}
	tmp := t.TempDir()
	pkgCache := filepath.Join(tmp, "pkgcache")
	t.Setenv("AION_PKG_CACHE", pkgCache)

	// 1. Create a real local Git repository for library module `example.com/safemath`.
	libRepo := filepath.Join(tmp, "safemath-repo")
	mathxDir := filepath.Join(libRepo, "mathx")
	if err := os.MkdirAll(mathxDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(libRepo, "aion.mod"), []byte("module example.com/safemath\naion 0.8\ncerts auto\ncaps strict\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	v1Src := `package mathx

func scale_safe(x i64) i64
    requires x >= 0 && x <= 100000
    ensures result == x + 5
{
    return x + 5
}
`
	if err := os.WriteFile(filepath.Join(mathxDir, "mathx.ao"), []byte(v1Src), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, libRepo, "init", "-b", "main")
	runGitCmd(t, libRepo, "add", ".")
	runGitCmd(t, libRepo, "commit", "-m", "v0.1.0")
	commitV1 := runGitCmd(t, libRepo, "rev-parse", "HEAD")
	runGitCmd(t, libRepo, "tag", "v0.1.0")

	// Add v0.2.0 commit and tag.
	v2Src := `package mathx

func scale_safe(x i64) i64
    requires x >= 0 && x <= 100000
    ensures result == x * 3
{
    return x * 3
}
`
	if err := os.WriteFile(filepath.Join(mathxDir, "mathx.ao"), []byte(v2Src), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, libRepo, "add", ".")
	runGitCmd(t, libRepo, "commit", "-m", "v0.2.0")
	commitV2 := runGitCmd(t, libRepo, "rev-parse", "HEAD")
	runGitCmd(t, libRepo, "tag", "v0.2.0")

	// 2. Build aionc binary so we exercise the real CLI end-to-end.
	bin := filepath.Join(tmp, "aionc_test_bin")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	buildCmd := exec.Command("go", "build", "-o", bin, ".")
	if bout, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build aionc: %v\n%s", berr, string(bout))
	}
	runCLI := func(dir string, args ...string) (string, error) {
		c := exec.Command(bin, args...)
		c.Dir = dir
		c.Env = append(os.Environ(), "AION_PKG_CACHE="+pkgCache)
		out, err := c.CombinedOutput()
		return string(out), err
	}

	// 3. Initialize consumer app and run `aionc mod get example.com/safemath@v0.1.0`.
	appDir := filepath.Join(tmp, "app")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := runCLI(appDir, "mod", "init", "example.com/app"); err != nil {
		t.Fatalf("mod init: %v\n%s", err, out)
	}
	repoURL, uerr := resolveGitURL(appDir, "example.com/safemath", libRepo)
	if uerr != nil {
		t.Fatal(uerr)
	}
	if out, err := runCLI(appDir, "mod", "get", "example.com/safemath@v0.1.0", "--url", repoURL); err != nil {
		t.Fatalf("mod get v0.1.0: %v\n%s", err, out)
	}

	// Inspect aion.lock schema and pinned commit.
	lk, exists, err := loadAionLock(appDir)
	if err != nil || !exists || len(lk.Dependencies) != 1 {
		t.Fatalf("expected 1 locked dep in aion.lock, got exists=%v err=%v lk=%+v", exists, err, lk)
	}
	dep := lk.Dependencies[0]
	if dep.Commit != commitV1 {
		t.Fatalf("expected v0.1.0 commit %s, got %s", commitV1, dep.Commit)
	}
	if len(dep.Packages) != 1 || dep.Packages[0].ImportPath != "example.com/safemath/mathx" || dep.Packages[0].Status != "proven" {
		t.Fatalf("unexpected locked packages: %+v", dep.Packages)
	}

	// Write consumer main.ao importing the locked remote package.
	appMain := `package main

import "example.com/safemath/mathx"

func main(o OS) i64 {
    io := o.io()
    v := mathx.scale_safe(10)
    _ = io.println("VAL=" + i64_to_str(v))
    return 0
}
`
	if err := os.WriteFile(filepath.Join(appDir, "main.ao"), []byte(appMain), 0o644); err != nil {
		t.Fatal(err)
	}

	// Check, verify, graph, and run v0.1.0 -> VAL=15.
	if out, err := runCLI(appDir, "mod", "verify", "main.ao"); err != nil {
		t.Fatalf("mod verify v0.1.0 failed: %v\n%s", err, out)
	}
	if out, err := runCLI(appDir, "mod", "graph", "main.ao"); err != nil || !strings.Contains(out, "example.com/safemath/mathx") {
		t.Fatalf("mod graph failed: %v\n%s", err, out)
	}
	outRun, err := runCLI(appDir, "run", "--no-cache", "main.ao")
	if err != nil || !strings.Contains(outRun, "VAL=15") {
		t.Fatalf("run v0.1.0 expected VAL=15, err=%v out=%s", err, outRun)
	}

	// 4. Tamper test A: modify cached source file -> BOTH mod verify and check must fail with E309_LOCK_MISMATCH.
	cachedModDir, err := modCacheDir(pkgCache, dep.Module, dep.Commit)
	if err != nil {
		t.Fatal(err)
	}
	cachedFile := filepath.Join(cachedModDir, "mathx", "mathx.ao")
	origCached, err := os.ReadFile(cachedFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cachedFile, append(origCached, []byte("\n// tampered\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := runCLI(appDir, "mod", "verify", "main.ao"); err == nil || !strings.Contains(out, "E309_LOCK_MISMATCH") {
		t.Fatalf("expected E309_LOCK_MISMATCH on tampered cache in mod verify, err=%v out=%s", err, out)
	}
	if out, err := runCLI(appDir, "check", "main.ao"); err == nil || !strings.Contains(out, "E309_LOCK_MISMATCH") {
		t.Fatalf("expected E309_LOCK_MISMATCH on tampered cache in check, err=%v out=%s", err, out)
	}
	// Restore cache.
	if err := os.WriteFile(cachedFile, origCached, 0o644); err != nil {
		t.Fatal(err)
	}

	// 5. Tamper test B: tamper tree_hash inside aion.lock -> fail closed with E309_LOCK_MISMATCH.
	lockPath := filepath.Join(appDir, "aion.lock")
	origLockBytes, _ := os.ReadFile(lockPath)
	var tamperedLk AionLock
	_ = json.Unmarshal(origLockBytes, &tamperedLk)
	tamperedLk.Dependencies[0].TreeHash = "sha256:0000000000000000000000000000000000000000000000000000000000000000"
	tamperedRaw, _ := json.MarshalIndent(tamperedLk, "", "  ")
	_ = os.WriteFile(lockPath, tamperedRaw, 0o644)
	if out, err := runCLI(appDir, "mod", "verify", "main.ao"); err == nil || !strings.Contains(out, "E309_LOCK_MISMATCH") {
		t.Fatalf("expected E309_LOCK_MISMATCH on tampered aion.lock, err=%v out=%s", err, out)
	}

	// 6. Missing aion.lock fails closed, and `aionc mod tidy` restores it cleanly.
	_ = os.Remove(lockPath)
	if out, err := runCLI(appDir, "mod", "verify", "main.ao"); err == nil || !strings.Contains(out, "E309_LOCK_MISMATCH") {
		t.Fatalf("expected E309_LOCK_MISMATCH when aion.lock is missing, err=%v out=%s", err, out)
	}
	if out, err := runCLI(appDir, "mod", "tidy"); err != nil {
		t.Fatalf("mod tidy failed to restore aion.lock: %v\n%s", err, out)
	}
	if out, err := runCLI(appDir, "mod", "verify", "main.ao"); err != nil {
		t.Fatalf("mod verify after tidy failed: %v\n%s", err, out)
	}

	// 7. Upgrade to v0.2.0 via `aionc mod get` -> commit updates to commitV2 and run prints VAL=30.
	if out, err := runCLI(appDir, "mod", "get", "example.com/safemath@v0.2.0", "--url", repoURL); err != nil {
		t.Fatalf("mod get v0.2.0: %v\n%s", err, out)
	}
	lk2, _, err := loadAionLock(appDir)
	if err != nil || len(lk2.Dependencies) != 1 || lk2.Dependencies[0].Commit != commitV2 {
		t.Fatalf("expected v0.2.0 commit %s in aion.lock, got err=%v lk=%+v", commitV2, err, lk2)
	}
	outRun2, err := runCLI(appDir, "run", "--no-cache", "main.ao")
	if err != nil || !strings.Contains(outRun2, "VAL=30") {
		t.Fatalf("run v0.2.0 expected VAL=30, err=%v out=%s", err, outRun2)
	}

	// 8. Sandbox isolation: locked remote imports MUST still be denied in `aionc sandbox`.
	if out, err := runCLI(appDir, "sandbox", "--allow-caps=io", "--json", "main.ao"); err == nil || !strings.Contains(out, "E108_SANDBOX_CAP_DENIED") {
		t.Fatalf("sandbox must deny locked remote module import, err=%v out=%s", err, out)
	}
}

func TestModLockSecurityValidation(t *testing.T) {
	// Reject git flag injection and path traversal in module paths, refs, and URLs.
	for _, badMod := range []string{"", "-evil", "../escape", "a/../b", "foo/bar baz", "foo/bar;id"} {
		if err := validateModPath(badMod); err == nil {
			t.Fatalf("expected validateModPath(%q) to fail", badMod)
		}
	}
	for _, badRef := range []string{"", "--upload-pack=sh", "a..b", "ref with space"} {
		if err := validateGitRef(badRef); err == nil {
			t.Fatalf("expected validateGitRef(%q) to fail", badRef)
		}
	}
	if _, err := resolveGitURL("/tmp", "example.com/a", "--upload-pack=id"); err == nil {
		t.Fatalf("expected resolveGitURL to reject flag-like URL")
	}

	// Reject symlinks inside a module tree.
	td := t.TempDir()
	_ = os.WriteFile(filepath.Join(td, "ok.ao"), []byte("package p\n"), 0o644)
	if err := os.Symlink("/etc/hosts", filepath.Join(td, "evil.ao")); err == nil {
		if _, herr := hashModuleTree(td); herr == nil || !strings.Contains(herr.Error(), "E309_LOCK_MISMATCH") {
			t.Fatalf("expected hashModuleTree to reject symlink, got %v", herr)
		}
	}
}
