package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// Audit batch 4, items 22-23 and the transitive-lock part of 24.

// b4lockURL is the one place these tests turn a local repo into a git URL.
func b4lockURL(dir string) string { return "file://" + filepath.ToSlash(dir) }

func b4lockSetup(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not found in PATH")
	}
	tmp := t.TempDir()
	t.Setenv("AION_PKG_CACHE", filepath.Join(tmp, "pkg"))
	return tmp
}

func b4lockWrite(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, body := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// b4lockCommit commits everything in repo, tags it and returns the commit id.
func b4lockCommit(t *testing.T, repo, tag string) string {
	t.Helper()
	if _, err := os.Stat(filepath.Join(repo, ".git")); err != nil {
		runGitCmd(t, repo, "init", "-b", "main")
	}
	runGitCmd(t, repo, "add", ".")
	runGitCmd(t, repo, "commit", "-m", tag)
	runGitCmd(t, repo, "tag", tag)
	return runGitCmd(t, repo, "rev-parse", "HEAD")
}

const b4lockMath = "package mathx\n\nfunc Id(x i64) i64\n    ensures result == x\n{\n    return x\n}\n"

// b4lockLibRepo makes module example.com/lib with packages mathx and auth/x, tagged v1 and v2.
func b4lockLibRepo(t *testing.T, tmp string) string {
	repo := filepath.Join(tmp, "lib-repo")
	b4lockWrite(t, repo, map[string]string{
		"aion.mod":       "module example.com/lib\naion 0.8\n",
		"mathx/mathx.ao": b4lockMath,
		"auth/x/x.ao":    "package x\n\nfunc val() i64\n    ensures result == 1\n{\n    return 1\n}\n",
	})
	b4lockCommit(t, repo, "v1")
	b4lockWrite(t, repo, map[string]string{"mathx/mathx.ao": b4lockMath + "// v2\n"})
	b4lockCommit(t, repo, "v2")
	return repo
}

// b4lockApp makes module example.com/<name> and runs `mod get` for each {module@ref, repo}.
func b4lockApp(t *testing.T, tmp, name string, gets ...[2]string) string {
	t.Helper()
	app := filepath.Join(tmp, name)
	if err := os.MkdirAll(app, 0o755); err != nil {
		t.Fatal(err)
	}
	if rc := runModInit("example.com/"+name, app); rc != 0 {
		t.Fatalf("mod init %s: rc=%d", name, rc)
	}
	for _, g := range gets {
		if rc := runModGet([]string{g[0], "--url", b4lockURL(g[1]), "--allow-git-protocol", "file", app}); rc != 0 {
			t.Fatalf("mod get %s in %s: rc=%d", g[0], name, rc)
		}
	}
	return app
}

func b4lockRead(t *testing.T, app string) *AionLock {
	t.Helper()
	lk, ok, err := loadAionLock(app)
	if err != nil || !ok {
		t.Fatalf("loadAionLock(%s): ok=%v err=%v", app, ok, err)
	}
	return lk
}

// b4lockWriteLock writes lk as is: no sorting, so entry order is the test's.
func b4lockWriteLock(t *testing.T, app string, lk *AionLock) {
	t.Helper()
	raw, err := json.MarshalIndent(lk, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(app, "aion.lock"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

func b4lockMod(t *testing.T, dir string) *AionMod {
	t.Helper()
	m, ok := findAionMod(dir)
	if !ok {
		t.Fatalf("no aion.mod at %s", dir)
	}
	return m
}

func b4lockCacheDir(t *testing.T, dep LockedDep) string {
	t.Helper()
	root, err := aionPkgCacheRoot()
	if err != nil {
		t.Fatal(err)
	}
	d, err := modCacheDir(root, dep.Module, dep.Commit)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func b4lockWantErr(t *testing.T, what string, err error, sub string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), "E309_LOCK_MISMATCH") || !strings.Contains(err.Error(), sub) {
		t.Fatalf("%s: want E309_LOCK_MISMATCH containing %q, got %v", what, sub, err)
	}
}

// Item 22: a second entry for the same module, in either order, is refused, and the
// resolver never loads the entry verification did not check against aion.mod.
func TestB4Lock_DuplicateEntry(t *testing.T) {
	tmp := b4lockSetup(t)
	repo := b4lockLibRepo(t, tmp)
	old := b4lockApp(t, tmp, "oldapp", [2]string{"example.com/lib@v1", repo})
	rogue := b4lockRead(t, old).Dependencies[0]
	app := b4lockApp(t, tmp, "app", [2]string{"example.com/lib@v2", repo})
	good := b4lockRead(t, app)
	rogue.RequestedRef = "v2"
	rogueDir := b4lockCacheDir(t, rogue)
	for _, order := range [][]LockedDep{{rogue, good.Dependencies[0]}, {good.Dependencies[0], rogue}} {
		lk := *good
		lk.Dependencies = order
		b4lockWriteLock(t, app, &lk)
		mod := b4lockMod(t, app)
		b4lockWantErr(t, "duplicate module entry", verifyAionLock(mod), "pins module \"example.com/lib\" twice")
		if dir, ok := resolveLockedImportDir(mod, "example.com/lib/mathx"); ok && isPathWithinRoot(rogueDir, dir) {
			t.Fatalf("resolver loaded the unchecked v1 entry %s", dir)
		}
	}
}

// Item 22: a lock entry no require asks for must not take over a sub-prefix of a required
// module; nor may a second required module list a package the first one also lists.
func TestB4Lock_SubPrefixHijack(t *testing.T) {
	tmp := b4lockSetup(t)
	repo := b4lockLibRepo(t, tmp)
	evil := filepath.Join(tmp, "evil-repo")
	b4lockWrite(t, evil, map[string]string{
		"aion.mod": "module example.com/lib/auth\naion 0.8\n",
		"x/x.ao":   "package x\n\nfunc val() i64\n    ensures result == 2\n{\n    return 2\n}\n",
	})
	b4lockCommit(t, evil, "v1")
	other := b4lockApp(t, tmp, "other", [2]string{"example.com/lib/auth@v1", evil})
	evilDep := b4lockRead(t, other).Dependencies[0]
	evilDir := b4lockCacheDir(t, evilDep)

	app := b4lockApp(t, tmp, "app", [2]string{"example.com/lib@v1", repo})
	lk := b4lockRead(t, app)
	lk.Dependencies = append(lk.Dependencies, evilDep)
	b4lockWriteLock(t, app, lk)
	mod := b4lockMod(t, app)
	b4lockWantErr(t, "unlisted sub-prefix entry", verifyAionLock(mod), "another aion.lock entry")
	if dir, ok := resolveLockedImportDir(mod, "example.com/lib/auth/x"); ok && isPathWithinRoot(evilDir, dir) {
		t.Fatalf("unlisted entry hijacked example.com/lib/auth/x: %s", dir)
	}
	// An entry no require asks for is refused even when it overlaps nothing.
	bare := b4lockApp(t, tmp, "bare")
	b4lockWriteLock(t, bare, &AionLock{LockVersion: 1, Module: "example.com/bare", Aion: "0.8", Dependencies: []LockedDep{evilDep}})
	b4lockWantErr(t, "unrequired entry", verifyAionLock(b4lockMod(t, bare)), "no require asks for")

	// Variant: the hijacker is also required, so the 1-to-1 rule holds; two entries now list
	// example.com/lib/auth/x and longest-prefix would pick the one lib's lock line did not.
	f, err := os.OpenFile(filepath.Join(app, "aion.mod"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("require example.com/lib/auth v1 " + b4lockURL(evil) + "\n")
	_ = f.Close()
	mod = b4lockMod(t, app)
	b4lockWantErr(t, "package listed by two entries", verifyAionLock(mod), "another aion.lock entry")
	if dir, ok := resolveLockedImportDir(mod, "example.com/lib/auth/x"); ok && isPathWithinRoot(evilDir, dir) {
		t.Fatalf("second required module hijacked example.com/lib/auth/x: %s", dir)
	}
	if rc := runModTidy([]string{"--allow-git-protocol", "file", app}); rc == 0 {
		t.Fatalf("mod tidy wrote a lock in which two modules list example.com/lib/auth/x")
	}
}

// Item 22: commits must be full 40-char lowercase hex; a prefix or other spelling used to
// reach the same cache directory.
func TestB4Lock_CommitFormat(t *testing.T) {
	tmp := b4lockSetup(t)
	repo := b4lockLibRepo(t, tmp)
	app := b4lockApp(t, tmp, "app", [2]string{"example.com/lib@v1", repo})
	good := b4lockRead(t, app)
	c := good.Dependencies[0].Commit
	for _, bad := range []string{c[:16], strings.ToUpper(c), c + "0", c[:39] + "g"} {
		lk := *good
		lk.Dependencies = []LockedDep{good.Dependencies[0]}
		lk.Dependencies[0].Commit = bad
		b4lockWriteLock(t, app, &lk)
		b4lockWantErr(t, "commit "+bad, verifyAionLock(b4lockMod(t, app)), "full 40-character")
	}
}

// Item 22: aion.mod may name a module once, and a require line must be well formed.
func TestB4Lock_DuplicateRequire(t *testing.T) {
	tmp := b4lockSetup(t)
	repo := b4lockLibRepo(t, tmp)
	app := b4lockApp(t, tmp, "app", [2]string{"example.com/lib@v1", repo})
	modPath := filepath.Join(app, "aion.mod")
	orig, _ := os.ReadFile(modPath)
	lockBefore, _ := os.ReadFile(filepath.Join(app, "aion.lock"))
	line := "require example.com/lib v1 " + b4lockURL(repo) + "\n"
	if !strings.Contains(string(orig), line) {
		t.Fatalf("aion.mod lacks %q:\n%s", line, orig)
	}
	b4lockWrite(t, app, map[string]string{"aion.mod": string(orig) + line})
	b4lockWantErr(t, "duplicate require", verifyAionLock(b4lockMod(t, app)), "required twice")
	if rc := runModTidy([]string{"--allow-git-protocol", "file", app}); rc == 0 {
		t.Fatalf("mod tidy accepted a duplicate require")
	}
	if after, _ := os.ReadFile(filepath.Join(app, "aion.lock")); string(after) != string(lockBefore) {
		t.Fatalf("failed mod tidy rewrote aion.lock")
	}
	// Variant: a require with no ref was skipped, so the lock never had to pin it.
	b4lockWrite(t, app, map[string]string{"aion.mod": string(orig) + "require example.com/other\n"})
	b4lockWantErr(t, "malformed require", verifyAionLock(b4lockMod(t, app)), "malformed")
}

// Item 23: every way of loading a unit checks aion.lock, not only auto-certs builds.
func TestB4Lock_GateOnEveryLoadPath(t *testing.T) {
	tmp := b4lockSetup(t)
	repo := b4lockLibRepo(t, tmp)
	app := b4lockApp(t, tmp, "app", [2]string{"example.com/lib@v1", repo})
	b4lockWrite(t, app, map[string]string{
		"main.ao":      "package main\n\nimport \"example.com/lib/mathx\"\n\nfunc main(o OS) i64 {\n    io := o.io()\n    _ = io.println(i64_to_str(mathx.Id(7)))\n    return 0\n}\n",
		"main_test.ao": "package main\n\nimport \"example.com/lib/mathx\"\n\nfunc test_id() {\n    assert(mathx.Id(3) == 3, \"id\")\n}\n",
	})
	// Variant: a module reached through `replace` has its own aion.lock, which nothing checked.
	xdir := filepath.Join(tmp, "x")
	b4lockWrite(t, xdir, map[string]string{
		"aion.mod": "module example.com/x\naion 0.8\nrequire example.com/lib v1 " + b4lockURL(repo) + "\n",
		"y/y.ao":   "package y\n\nimport \"example.com/lib/mathx\"\n\nfunc Two() i64\n    ensures result == 2\n{\n    return mathx.Id(2)\n}\n",
	})
	lockRaw, _ := os.ReadFile(filepath.Join(app, "aion.lock"))
	b4lockWrite(t, xdir, map[string]string{"aion.lock": string(lockRaw)})
	app2 := filepath.Join(tmp, "app2")
	b4lockWrite(t, app2, map[string]string{
		"aion.mod": "module example.com/app2\naion 0.8\nreplace example.com/x => ../x\n",
		"main.ao":  "package main\n\nimport \"example.com/x/y\"\n\nfunc main(o OS) i64 {\n    io := o.io()\n    _ = io.println(i64_to_str(y.Two()))\n    return 0\n}\n",
	})

	bin := toolsAionc(t)
	run := func(dir string, args ...string) (string, error) {
		c := exec.Command(bin, args...)
		c.Dir = dir
		c.Env = append(os.Environ(), "AION_PKG_CACHE="+filepath.Join(tmp, "pkg"))
		out, err := c.CombinedOutput()
		return string(out), err
	}
	for _, args := range [][]string{{"check", "main.ao"}, {"test", "."}} {
		if out, err := run(app, args...); err != nil {
			t.Fatalf("aionc %v on an intact lock: %v\n%s", args, err, out)
		}
	}
	if out, err := run(app2, "check", "main.ao"); err != nil {
		t.Fatalf("aionc check through replace on an intact lock: %v\n%s", err, out)
	}

	cached := filepath.Join(b4lockCacheDir(t, b4lockRead(t, app).Dependencies[0]), "mathx", "mathx.ao")
	if err := os.WriteFile(cached, []byte(b4lockMath+"// tampered\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	b4lockWrite(t, app, map[string]string{"bogus.cert.json": "{}"})
	cases := []struct {
		dir  string
		args []string
	}{
		{app, []string{"check", "--no-auto-certs", "main.ao"}},
		{app, []string{"verify-cert", "main.ao", "bogus.cert.json"}},
		{app, []string{"test", "."}},
		{app2, []string{"check", "main.ao"}},
	}
	for _, tc := range cases {
		if out, err := run(tc.dir, tc.args...); err == nil || !strings.Contains(out, "E309_LOCK_MISMATCH") {
			t.Errorf("aionc %v on a tampered module cache: want E309_LOCK_MISMATCH, err=%v\n%s", tc.args, err, out)
		}
	}
	modRaw, _ := os.ReadFile(filepath.Join(app, "aion.mod"))
	b4lockWrite(t, app, map[string]string{"aion.mod": string(modRaw) + "certs manual\n"})
	if out, err := run(app, "check", "main.ao"); err == nil || !strings.Contains(out, "E309_LOCK_MISMATCH") {
		t.Errorf("aionc check under `certs manual`: want E309_LOCK_MISMATCH, err=%v\n%s", err, out)
	}
}

// Item 23: parallel verifications of one root (as in `aionc test`) must all fail closed.
func TestB4Lock_ConcurrentVerifyFailsClosed(t *testing.T) {
	tmp := b4lockSetup(t)
	repo := b4lockLibRepo(t, tmp)
	app := b4lockApp(t, tmp, "app", [2]string{"example.com/lib@v1", repo})
	lk := b4lockRead(t, app)
	lk.Dependencies[0].Packages[0].CertHash = "sha256:" + strings.Repeat("0", 64)
	b4lockWriteLock(t, app, lk)
	_ = os.RemoveAll(filepath.Join(app, ".aion"))
	var wg sync.WaitGroup
	errs := make([]error, 8)
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs[i] = verifyAionLock(b4lockMod(t, app))
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err == nil {
			t.Fatalf("verification %d of a forged cert_hash passed while another was running", i)
		}
	}
	if d := lockGate(app); d == nil || d.ErrorCode != "E309_LOCK_MISMATCH" {
		t.Fatalf("lock gate passed a forged cert_hash: %+v", d)
	}
}

// Item 24 (transitive part): the requires of a fetched module are fetched, pinned in the
// root aion.lock as indirect, and checked there; the root may import only what it requires.
func TestB4Lock_TransitiveRequiresLocked(t *testing.T) {
	tmp := b4lockSetup(t)
	brepo := filepath.Join(tmp, "b-repo")
	b4lockWrite(t, brepo, map[string]string{
		"aion.mod": "module example.com/b\naion 0.8\n",
		"bx/bx.ao": "package bx\n\nfunc Inc(x i64) i64\n    requires x >= 0 && x < 1000\n    ensures result == x + 1\n{\n    return x + 1\n}\n",
	})
	b4lockCommit(t, brepo, "v1")
	arepo := filepath.Join(tmp, "a-repo")
	b4lockWrite(t, arepo, map[string]string{
		"aion.mod": "module example.com/a\naion 0.8\nrequire example.com/b v1 " + b4lockURL(brepo) + "\n",
		"ax/ax.ao": "package ax\n\nimport \"example.com/b/bx\"\n\nfunc Next(x i64) i64\n    requires x >= 0 && x < 100\n    ensures result == x + 1\n{\n    return bx.Inc(x)\n}\n",
	})
	b4lockCommit(t, arepo, "v1")
	app := b4lockApp(t, tmp, "app", [2]string{"example.com/a@v1", arepo})
	lk := b4lockRead(t, app)
	if len(lk.Dependencies) != 2 || lk.Dependencies[0].Module != "example.com/a" || lk.Dependencies[0].Indirect ||
		lk.Dependencies[1].Module != "example.com/b" || !lk.Dependencies[1].Indirect {
		t.Fatalf("want a (direct) and b (indirect) locked, got %+v", lk.Dependencies)
	}
	mod := b4lockMod(t, app)
	if err := verifyAionLock(mod); err != nil {
		t.Fatalf("verify transitive lock: %v", err)
	}
	if _, ok := resolveLockedImportDir(mod, "example.com/a/ax"); !ok {
		t.Fatalf("direct require example.com/a/ax did not resolve")
	}
	if _, ok := resolveLockedImportDir(mod, "example.com/b/bx"); ok {
		t.Fatalf("root resolved example.com/b/bx, which it does not require")
	}
	b4lockWrite(t, app, map[string]string{
		"main.ao": "package main\n\nimport \"example.com/a/ax\"\n\nfunc main(o OS) i64 {\n    io := o.io()\n    _ = io.println(i64_to_str(ax.Next(4)))\n    return 0\n}\n",
	})
	bin := toolsAionc(t)
	c := exec.Command(bin, "run", "--no-cache", "main.ao")
	c.Dir = app
	c.Env = append(os.Environ(), "AION_PKG_CACHE="+filepath.Join(tmp, "pkg"))
	if out, err := c.CombinedOutput(); err != nil || !strings.Contains("\n"+string(out), "\n5\n") {
		t.Fatalf("aionc run through a transitive require: %v\n%s", err, out)
	}

	// The root lock must pin b exactly as a's aion.mod asks.
	for name, edit := range map[string]func(*AionLock){
		"dropped":    func(l *AionLock) { l.Dependencies = l.Dependencies[:1] },
		"ref":        func(l *AionLock) { l.Dependencies[1].RequestedRef = "main" },
		"not marked": func(l *AionLock) { l.Dependencies[1].Indirect = false },
	} {
		bad := b4lockRead(t, app)
		edit(bad)
		b4lockWriteLock(t, app, bad)
		if err := verifyAionLock(b4lockMod(t, app)); err == nil || !strings.Contains(err.Error(), "E309_LOCK_MISMATCH") {
			t.Fatalf("lock with b %s: want E309_LOCK_MISMATCH, got %v", name, err)
		}
		b4lockWriteLock(t, app, lk)
	}

	// Variant: a fetched module may not require by local path (it names this machine).
	b4lockWrite(t, arepo, map[string]string{"aion.mod": "module example.com/a\naion 0.8\nrequire example.com/b v1 ../b-repo\n"})
	b4lockCommit(t, arepo, "v2")
	modBefore, _ := os.ReadFile(filepath.Join(app, "aion.mod"))
	if rc := runModGet([]string{"example.com/a@v2", "--url", b4lockURL(arepo), "--allow-git-protocol", "file", app}); rc == 0 {
		t.Fatalf("mod get accepted a local-path require inside a fetched module")
	}
	if after, _ := os.ReadFile(filepath.Join(app, "aion.mod")); string(after) != string(modBefore) {
		t.Fatalf("failed mod get did not roll back aion.mod")
	}
}
