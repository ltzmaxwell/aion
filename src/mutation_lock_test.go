package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Lock checks that planted bugs (eval/mutation) showed no test depended on.

func TestModLockMutTransitiveLocalPathRefused(t *testing.T) {
	for _, u := range []string{"../b-repo", "/abs/b-repo", "b-repo"} {
		if _, err := resolveTransitiveGitURL("example.com/b", u); err == nil || !strings.Contains(err.Error(), "local path") {
			t.Errorf("fetched module may require example.com/b by local path %q: %v", u, err)
		}
	}
	for u, want := range map[string]string{"": "https://example.com/b.git", "https://h.example/b.git": "https://h.example/b.git"} {
		if got, err := resolveTransitiveGitURL("example.com/b", u); err != nil || got != want {
			t.Errorf("resolveTransitiveGitURL(%q) = %q, %v; want %q", u, got, err, want)
		}
	}
}

func TestModLockMutPkgDirConfined(t *testing.T) {
	root := t.TempDir()
	cached, outside := filepath.Join(root, "cache"), filepath.Join(root, "outside")
	for _, d := range []string{filepath.Join(cached, "sub"), outside} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if dir, err := resolveLockedPkgDir(cached, "example.com/m", "example.com/m/sub"); err != nil || dir != filepath.Join(cached, "sub") {
		t.Fatalf("package inside its module: %q, %v", dir, err)
	}
	if _, err := resolveLockedPkgDir(cached, "example.com/m", "example.com/other/sub"); err == nil {
		t.Fatalf("package of another module resolved inside example.com/m")
	}
	if err := os.Symlink(outside, filepath.Join(cached, "link")); err != nil {
		t.Skipf("no symlinks: %v", err)
	}
	if _, err := resolveLockedPkgDir(cached, "example.com/m", "example.com/m/link"); err == nil {
		t.Fatalf("package symlinked out of the module snapshot resolved")
	}
}

func TestModLockMutModPathCharset(t *testing.T) {
	if err := validateModPath("az.AZ-09_/m"); err != nil {
		t.Fatalf("every allowed character refused: %v", err)
	}
	for _, bad := range []string{"a/b@c", "a/b~c", "a/b:c", "a/b`c", "a/b{c", "a/b[c", "a/b/c/"} {
		if validateModPath(bad) == nil {
			t.Errorf("validateModPath(%q) accepted", bad)
		}
	}
}

func TestModLockMutShapeAndRequires(t *testing.T) {
	sha := strings.Repeat("a", 40)
	pkg := LockedPackage{ImportPath: "example.com/m/x", Status: "proven"}
	lk := &AionLock{Dependencies: []LockedDep{{Module: "example.com/m", Commit: sha, Packages: []LockedPackage{pkg, pkg}}}}
	if err := checkLockShape(lk); err == nil || !strings.Contains(err.Error(), "twice") {
		t.Errorf("lock listing one package twice: %v", err)
	}
	for _, r := range []ModRequire{{Module: "../m", Ref: "v1"}, {Module: "example.com/m", Ref: "-x"}, {Module: "example.com/m", Ref: "v1", URL: "-u"}} {
		if err := checkModRequires(&AionMod{Requires: []ModRequire{r}}); err == nil {
			t.Errorf("require %+v accepted", r)
		}
	}
	var w lockWants
	r := ModRequire{Module: "example.com/c", Ref: "v1"}
	if w.add(r, "https://c", "a", false) != nil || w.add(r, "https://c", "b", false) != nil {
		t.Fatalf("the same require from two modules refused")
	}
	if w.add(ModRequire{Module: "example.com/c", Ref: "v2"}, "https://c", "b", false) == nil {
		t.Errorf("two refs of one module accepted")
	}
	if w.add(r, "https://evil", "b", false) == nil {
		t.Errorf("two URLs of one module accepted")
	}
	// The same conflict reached through a fetched module's aion.mod.
	dir := t.TempDir()
	b4lockWrite(t, dir, map[string]string{"aion.mod": "module example.com/a\naion 0.8\nrequire example.com/c v2 https://c\n"})
	if err := w.addModuleRequires(dir, "example.com/a"); err == nil {
		t.Errorf("fetched module asking for another ref accepted")
	}
}

func TestModLockMutCacheDirAndModuleRequires(t *testing.T) {
	sha := strings.Repeat("a", 40)
	for _, m := range []string{"../../etc", "example.com/../x", "/abs"} {
		if d, err := modCacheDir("/cache", m, sha); err == nil {
			t.Errorf("modCacheDir(%q) = %q, want an error", m, d)
		}
	}
	// The aion.mod of a fetched module must be well formed, and may not require by local path.
	for name, body := range map[string]string{
		"malformed":  "module example.com/a\naion 0.8\nrequire example.com/b\n",
		"local_path": "module example.com/a\naion 0.8\nrequire example.com/b v1 ../b\n",
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "aion.mod"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		var w lockWants
		if err := w.addModuleRequires(dir, "example.com/a"); err == nil || !strings.Contains(err.Error(), "E309_LOCK_MISMATCH") {
			t.Errorf("%s require in a fetched module: %v", name, err)
		}
	}
}

// Another root's verified lock must not stand in for this root's own check.
func TestModLockMutGateNotBypassedByOtherLock(t *testing.T) {
	tmp := b4lockSetup(t)
	repo := b4lockLibRepo(t, tmp)
	good := b4lockApp(t, tmp, "good", [2]string{"example.com/lib@v1", repo})
	if d := lockGate(good); d != nil {
		t.Fatalf("intact lock refused: %+v", d)
	}
	bad := b4lockApp(t, tmp, "bad", [2]string{"example.com/lib@v2", repo})
	lk := b4lockRead(t, bad)
	lk.Dependencies[0].Packages[0].CertHash = "sha256:" + strings.Repeat("0", 64)
	b4lockWriteLock(t, bad, lk)
	_ = os.RemoveAll(filepath.Join(bad, ".aion"))
	if d := lockGate(bad); d == nil || d.ErrorCode != "E309_LOCK_MISMATCH" {
		t.Fatalf("forged lock passed while another root's lock was active: %+v", d)
	}
}

func TestModLockMutUnreadableLock(t *testing.T) {
	dir := t.TempDir()
	b4lockWrite(t, dir, map[string]string{"aion.mod": "module example.com/app\naion 0.8\n", "aion.lock": "{not json"})
	if err := verifyAionLock(b4lockMod(t, dir)); err == nil {
		t.Fatalf("an aion.lock that does not parse was accepted")
	}
}

func TestModLockMutMissingCacheEntry(t *testing.T) {
	tmp := b4lockSetup(t)
	app := b4lockApp(t, tmp, "app", [2]string{"example.com/lib@v1", b4lockLibRepo(t, tmp)})
	if err := os.RemoveAll(b4lockCacheDir(t, b4lockRead(t, app).Dependencies[0])); err != nil {
		t.Fatal(err)
	}
	b4lockWantErr(t, "module cache entry removed", verifyAionLock(b4lockMod(t, app)), "missing")
}

// Two locked modules asking for one module at two refs: a lock that pins one of them is refused.
func TestModLockMutConflictingTransitiveRequires(t *testing.T) {
	tmp := b4lockSetup(t)
	crepo := filepath.Join(tmp, "c-repo")
	b4lockWrite(t, crepo, map[string]string{"aion.mod": "module example.com/c\naion 0.8\n", "cx/cx.ao": strings.Replace(b4lockMath, "mathx", "cx", 1)})
	b4lockCommit(t, crepo, "v1")
	b4lockWrite(t, crepo, map[string]string{"cx/cx.ao": strings.Replace(b4lockMath, "mathx", "cx", 1) + "// v2\n"})
	b4lockCommit(t, crepo, "v2")
	user := func(name, ref string) string {
		repo := filepath.Join(tmp, name+"-repo")
		b4lockWrite(t, repo, map[string]string{
			"aion.mod":                  "module example.com/" + name + "\naion 0.8\nrequire example.com/c " + ref + " " + b4lockURL(crepo) + "\n",
			name + "x/" + name + "x.ao": "package " + name + "x\n\nimport \"example.com/c/cx\"\n\nfunc f(x i64) i64\n    ensures result == x\n{\n    return cx.id(x)\n}\n",
		})
		b4lockCommit(t, repo, "v1")
		return repo
	}
	arepo, brepo := user("a", "v1"), user("b", "v2")
	app := b4lockApp(t, tmp, "app", [2]string{"example.com/a@v1", arepo})
	other := b4lockApp(t, tmp, "other", [2]string{"example.com/b@v1", brepo})
	lk := b4lockRead(t, app)
	for _, dep := range b4lockRead(t, other).Dependencies {
		if dep.Module == "example.com/b" {
			lk.Dependencies = append(lk.Dependencies, dep)
		}
	}
	b4lockWriteLock(t, app, lk)
	f, err := os.OpenFile(filepath.Join(app, "aion.mod"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("require example.com/b v1 " + b4lockURL(brepo) + "\n")
	_ = f.Close()
	b4lockWantErr(t, "c required at v1 and v2", verifyAionLock(b4lockMod(t, app)), "is required as")
}
