package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestDevBinCacheHitAndInvalidations(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX native build test")
	}
	bin := buildTestAioncBin(t)
	tmp := t.TempDir()
	cacheDir := filepath.Join(tmp, "cache")
	proj := filepath.Join(tmp, "proj")
	libDir := filepath.Join(proj, "lib")
	repDir := filepath.Join(tmp, "rep")
	if err := os.MkdirAll(libDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(repDir, 0o755); err != nil {
		t.Fatal(err)
	}

	writeFile := func(p, s string) {
		t.Helper()
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	writeFile(filepath.Join(proj, "aion.mod"), "module example.com/proj\nreplace example.com/rep => "+filepath.ToSlash(repDir)+"\n")
	writeFile(filepath.Join(libDir, "lib.ao"), "package lib\nfunc Val() i64 { return 10 }\n")
	writeFile(filepath.Join(repDir, "aion.mod"), "module example.com/rep\n")
	writeFile(filepath.Join(repDir, "rep.ao"), "package rep\nfunc Bonus() i64 { return 5 }\n")
	mainPath := filepath.Join(proj, "main.ao")
	writeFile(mainPath, `package main
import "example.com/proj/lib"
import "example.com/rep"
func main(o OS) i64 {
    io := o.io()
    io.println(i64_to_str(lib.Val() + rep.Bonus()))
    return 0
}
`)

	outBin := filepath.Join(tmp, "app")
	runBuild := func(extraEnv []string, extraFlags ...string) (string, error) {
		args := append([]string{"build", "--dev"}, extraFlags...)
		args = append(args, "-o", outBin, mainPath)
		c := exec.Command(bin, args...)
		c.Dir = proj
		env := append(os.Environ(), "AION_CACHE_DIR="+cacheDir)
		env = append(env, extraEnv...)
		c.Env = env
		out, err := c.CombinedOutput()
		return string(out), err
	}
	runApp := func() string {
		t.Helper()
		out, err := exec.Command(outBin).CombinedOutput()
		if err != nil {
			t.Fatalf("run app: %v\n%s", err, string(out))
		}
		return strings.TrimSpace(string(out))
	}

	clearLowerCaches := func() {
		_ = os.RemoveAll(filepath.Join(cacheDir, "obj"))
		_ = os.RemoveAll(filepath.Join(cacheDir, "pch"))
		if bins, _ := filepath.Glob(filepath.Join(cacheDir, "*.bin")); len(bins) > 0 {
			for _, b := range bins {
				_ = os.Remove(b)
			}
		}
	}
	hasLowerCaches := func() bool {
		if _, err := os.Stat(filepath.Join(cacheDir, "obj")); err == nil {
			return true
		}
		if _, err := os.Stat(filepath.Join(cacheDir, "pch")); err == nil {
			return true
		}
		if bins, _ := filepath.Glob(filepath.Join(cacheDir, "*.bin")); len(bins) > 0 {
			return true
		}
		return false
	}

	// 1. Cold build populates devbin/ cache (and lower C/obj caches) and produces "15".
	if out, err := runBuild(nil); err != nil {
		t.Fatalf("cold build failed: %v\n%s", err, out)
	}
	if got := runApp(); got != "15" {
		t.Fatalf("expected 15, got %q", got)
	}
	if !hasLowerCaches() {
		t.Fatalf("expected cold build to populate lower C/obj cache under %s", cacheDir)
	}
	manifests, err := filepath.Glob(filepath.Join(cacheDir, "devbin", "*.json"))
	if err != nil || len(manifests) != 1 {
		t.Fatalf("expected 1 devbin manifest, got %v (err=%v)", manifests, err)
	}

	// 2. Warm unchanged build MUST hit devbin cache directly without invoking C compiler/linker:
	// remove lower C/obj/pch caches first; a true devbin hit restores outBin without recreating any of them.
	_ = os.Remove(outBin)
	clearLowerCaches()
	if out, err := runBuild(nil); err != nil {
		t.Fatalf("warm build failed: %v\n%s", err, out)
	}
	if got := runApp(); got != "15" {
		t.Fatalf("warm hit expected 15, got %q", got)
	}
	if hasLowerCaches() {
		t.Fatalf("expected warm unchanged build to hit devbin cache without rebuilding lower C/obj/pch caches")
	}

	// 3. Corrupting cached binary MUST fail SHA-256 verification and rebuild cleanly.
	cachedBins, _ := filepath.Glob(filepath.Join(cacheDir, "devbin", "*.bin"))
	if len(cachedBins) != 1 {
		t.Fatalf("expected 1 cached .bin, got %v", cachedBins)
	}
	writeFile(cachedBins[0], "corrupted-binary-payload")
	_ = os.Remove(outBin)
	if out, err := runBuild(nil); err != nil {
		t.Fatalf("rebuild after corrupt cache failed: %v\n%s", err, out)
	}
	if got := runApp(); got != "15" {
		t.Fatalf("expected 15 after corrupt rebuild, got %q", got)
	}

	// 4. Adding a new .ao file inside an imported package directory MUST invalidate cache.
	writeFile(filepath.Join(libDir, "extra.ao"), "package lib\nfunc Extra() i64 { return 2 }\n")
	writeFile(filepath.Join(libDir, "lib.ao"), "package lib\nfunc Val() i64 { return 10 + Extra() }\n")
	if out, err := runBuild(nil); err != nil {
		t.Fatalf("build after adding sibling .ao failed: %v\n%s", err, out)
	}
	if got := runApp(); got != "17" {
		t.Fatalf("expected 17 after adding sibling .ao, got %q", got)
	}

	// 5. Adding a nearer aion.mod with `caps strict` MUST invalidate cache (and enforce strict caps).
	subDir := filepath.Join(proj, "sub")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	subMain := filepath.Join(subDir, "main.ao")
	writeFile(subMain, `package main
func main() i64 {
    print_str(env_get("HOME"))
    return 0
}
`)
	subOut := filepath.Join(tmp, "sub_app")
	c1 := exec.Command(bin, "build", "--dev", "-o", subOut, subMain)
	c1.Dir = subDir
	c1.Env = append(os.Environ(), "AION_CACHE_DIR="+cacheDir)
	if out, err := c1.CombinedOutput(); err != nil {
		t.Fatalf("sub cold build failed: %v\n%s", err, string(out))
	}
	// Now place a nearer aion.mod with `caps strict` inside subDir — ambient env_get/print_str must fail!
	writeFile(filepath.Join(subDir, "aion.mod"), "module example.com/sub\ncaps strict\n")
	c2 := exec.Command(bin, "build", "--dev", "-o", subOut, subMain)
	c2.Dir = subDir
	c2.Env = append(os.Environ(), "AION_CACHE_DIR="+cacheDir)
	if out, err := c2.CombinedOutput(); err == nil || !strings.Contains(string(out), "E107_CAPABILITY_MISSING") {
		t.Fatalf("expected nearer aion.mod caps strict to invalidate cache and fail with E107, got err=%v:\n%s", err, string(out))
	}

	// 6. Changing CPATH or AION_STDLIB MUST produce a distinct cache key (miss & rebuild).
	if out, err := runBuild([]string{"CPATH=/nonexistent_cpath_probe"}); err != nil {
		t.Fatalf("build with CPATH failed: %v\n%s", err, out)
	}
	manifests2, _ := filepath.Glob(filepath.Join(cacheDir, "devbin", "*.json"))
	if len(manifests2) <= len(manifests) {
		t.Fatalf("expected distinct devbin manifest for CPATH change, got %d vs %d", len(manifests2), len(manifests))
	}

	// 7. Editing replaced package source AND editing replaced module's aion.mod MUST invalidate cache.
	writeFile(filepath.Join(repDir, "rep.ao"), "package rep\nfunc Bonus() i64 { return 9 }\n")
	if out, err := runBuild(nil); err != nil {
		t.Fatalf("build after editing replaced pkg failed: %v\n%s", err, out)
	}
	if got := runApp(); got != "21" {
		t.Fatalf("expected 21 after replaced pkg edit, got %q", got)
	}
	// Now edit ONLY repDir/aion.mod (e.g. adding caps strict): cache MUST miss and invoke full build.
	writeFile(filepath.Join(repDir, "aion.mod"), "module example.com/rep\ncaps strict\n")
	clearLowerCaches()
	if out, err := runBuild(nil); err != nil {
		t.Fatalf("build after editing replaced aion.mod failed: %v\n%s", err, out)
	}
	if !hasLowerCaches() {
		t.Fatalf("expected editing replaced module's aion.mod to invalidate devbin cache (recreating lower C/obj caches)")
	}
	// Subsequent build with unchanged repDir/aion.mod MUST hit devbin cache without rebuilding lower caches.
	clearLowerCaches()
	if out, err := runBuild(nil); err != nil {
		t.Fatalf("warm build after rep aion.mod edit failed: %v\n%s", err, out)
	}
	if hasLowerCaches() {
		t.Fatalf("expected warm devbin cache hit after rep aion.mod settled (lower caches should not be recreated)")
	}

	// 8. Deleting .aion/certs auto-certs MUST miss and regenerate .aion/certs.
	certFiles, _ := filepath.Glob(filepath.Join(proj, ".aion", "certs", "*.cert.json"))
	if len(certFiles) == 0 {
		t.Fatalf("expected auto-certs under %s", filepath.Join(proj, ".aion", "certs"))
	}
	for _, cf := range certFiles {
		_ = os.Remove(cf)
	}
	if out, err := runBuild(nil); err != nil {
		t.Fatalf("rebuild after deleting auto-certs failed: %v\n%s", err, out)
	}
	regenCerts, _ := filepath.Glob(filepath.Join(proj, ".aion", "certs", "*.cert.json"))
	if len(regenCerts) == 0 {
		t.Fatalf("expected deleted auto-certs to be regenerated on cache miss")
	}

	// 9. Bypass checks: --release and --no-cache and project-local AION_CACHE_DIR must not reuse/corrupt devbin.
	if out, err := runBuild(nil, "--no-cache"); err != nil {
		t.Fatalf("--no-cache build failed: %v\n%s", err, out)
	}
	localCache := filepath.Join(proj, ".local_cache")
	cLocal := exec.Command(bin, "build", "--dev", "-o", outBin, mainPath)
	cLocal.Dir = proj
	cLocal.Env = append(os.Environ(), "AION_CACHE_DIR="+localCache)
	if out, err := cLocal.CombinedOutput(); err != nil {
		t.Fatalf("local cache build failed: %v\n%s", err, string(out))
	}
	if _, err := os.Stat(filepath.Join(localCache, "devbin")); err == nil {
		t.Fatalf("project-local AION_CACHE_DIR must never create devbin cache")
	}

	// 10. Edit-during-build protection: storeDevBinCacheChecked must refuse storing if a traced
	// source file changed on disk between load and store.
	raceDir := filepath.Join(tmp, "race")
	if err := os.MkdirAll(raceDir, 0o755); err != nil {
		t.Fatal(err)
	}
	raceMain := filepath.Join(raceDir, "main.ao")
	writeFile(raceMain, "package main\nfunc main() i64 { return 1 }\n")
	raceBin := filepath.Join(tmp, "race_bin")
	writeFile(raceBin, "fake-binary-bytes")
	bc, ok := prepareDevBinCache(raceMain, CompilerConfig{DevBuild: true}, cacheDir)
	if !ok {
		t.Fatalf("prepareDevBinCache failed for race test")
	}
	trace := newDevLoadTrace()
	raw1, _ := os.ReadFile(raceMain)
	trace.recordFile(raceMain, raw1)
	// Mutate source file AFTER load but BEFORE store.
	writeFile(raceMain, "package main\nfunc main() i64 { return 2 }\n")
	if reason := storeDevBinCacheChecked(bc, trace, newFile(raceMain, "main"), raceBin, "", nil); reason != "verify_manifest" {
		t.Fatalf("expected edit-during-build to be rejected with verify_manifest, got %q", reason)
	}
	if _, err := os.Stat(bc.manifestPath); err == nil {
		t.Fatalf("manifest must not be written when source changed mid-build")
	}
}
