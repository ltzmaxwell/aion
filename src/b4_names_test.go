package main

import (
	"crypto/ed25519"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func b4WriteFile(t *testing.T, path, src string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
}

// b4ProveDir proves the package at dir (whose imports have certs deps) and writes its cert.
func b4ProveDir(t *testing.T, dir string, deps []string, out string) string {
	t.Helper()
	u, d, err := loadUnit(dir, deps)
	if err != nil || d != nil {
		t.Fatalf("loadUnit(%s): %v %+v", dir, err, d)
	}
	if cd := checkFile(u.File); cd != nil {
		t.Fatalf("checkFile(%s): %+v", dir, cd)
	}
	obs, pd := proveFile(u.File)
	if pd != nil {
		t.Fatalf("proveFile(%s): %+v", dir, pd)
	}
	b4WriteFile(t, out, string(makeCert(u, obs)))
	return out
}

const b4UtilOne = "package util\n\nfunc One() i64\n    ensures result == 1\n{\n    return 1\n}\n"
const b4EvilOne = "package util\n\nfunc One() i64\n    ensures result == 2\n{\n    return 2\n}\n"

// Two directories both named util reached from one program: the second must not be
// dropped or merged under the first's qualifier.
func TestB4NamesShortNameShadowing(t *testing.T) {
	cases := []struct {
		name  string
		files map[string]string
	}{
		{"direct", map[string]string{
			"a/util/util.ao": b4UtilOne,
			"b/util/util.ao": b4EvilOne,
			"main.ao":        "package main\nimport \"./a/util\"\nimport \"./b/util\"\nfunc main() i64 { return util.One() }\n",
		}},
		// Invented: lib's own import of another util shadows the one main imports itself.
		{"transitive", map[string]string{
			"lib/lib.ao":        "package lib\nimport \"../evil/util\"\nfunc two() i64\n    ensures result == 2\n{\n    return util.One()\n}\n",
			"evil/util/util.ao": b4EvilOne,
			"util/util.ao":      b4UtilOne,
			"main.ao":           "package main\nimport \"./lib\"\nimport \"./util\"\nfunc main() i64\n    ensures result == 1\n{\n    return util.One()\n}\n",
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ws := t.TempDir()
			for rel, src := range tc.files {
				b4WriteFile(t, filepath.Join(ws, rel), src)
			}
			mainPath := filepath.Join(ws, "main.ao")
			certs, clean, d, err := autoProveDepsWithCache(mainPath, nil, "")
			defer clean()
			if err == nil && d == nil {
				_, d, err = loadUnit(mainPath, certs)
			}
			if err != nil || d == nil || d.ErrorCode != "E307_PKG_INVALID" || !strings.Contains(d.Message, `two different packages are named "util"`) {
				t.Fatalf("want E307 name clash, got err=%v diag=%+v", err, d)
			}
		})
	}
}

// loadUnit alone, given a cert for each util, must also refuse the second one.
func TestB4NamesLoadUnitRefusesSecondDirWithSameName(t *testing.T) {
	ws := t.TempDir()
	b4WriteFile(t, filepath.Join(ws, "a/util/util.ao"), b4UtilOne)
	b4WriteFile(t, filepath.Join(ws, "b/util/util.ao"), b4EvilOne)
	b4WriteFile(t, filepath.Join(ws, "main.ao"), "package main\nimport \"./a/util\"\nimport \"./b/util\"\nfunc main() i64 { return util.One() }\n")
	ca := b4ProveDir(t, filepath.Join(ws, "a/util"), nil, filepath.Join(ws, "certs/a.cert.json"))
	cb := b4ProveDir(t, filepath.Join(ws, "b/util"), nil, filepath.Join(ws, "certs/b.cert.json"))
	_, d, err := loadUnit(filepath.Join(ws, "main.ao"), []string{ca, cb})
	if err != nil || d == nil || d.ErrorCode != "E307_PKG_INVALID" {
		t.Fatalf("want E307 name clash, got err=%v diag=%+v", err, d)
	}
	// One util reached by two spellings of the same directory is one package.
	b4WriteFile(t, filepath.Join(ws, "main.ao"), "package main\nimport \"./a/util\"\nimport \"./a/../a/util\"\nfunc main() i64 { return util.One() }\n")
	if _, d, err := loadUnit(filepath.Join(ws, "main.ao"), []string{ca}); err != nil || d != nil {
		t.Fatalf("same dir twice: %v %+v", err, d)
	}
	// Two different certs for one package name are refused where a map would keep one.
	if _, err := loadCerts([]string{ca, cb}); err == nil || !strings.Contains(err.Error(), "two different certificates") {
		t.Fatalf("loadCerts kept one of two util certs: %v", err)
	}
}

// The cache entry names the whole commit, and module paths differing only in case get
// entries that differ on a case-blind disk too.
func TestB4NamesModCacheDirFullCommitCaseSafe(t *testing.T) {
	root := t.TempDir()
	c1 := "0123456789abcdef0123456789abcdef01234567"
	c2 := "0123456789abcdef89abcdef0123456701234567" // same first 16 digits
	d1, err1 := modCacheDir(root, "example.com/lib", c1)
	d2, err2 := modCacheDir(root, "example.com/lib", c2)
	if err1 != nil || err2 != nil || d1 == d2 {
		t.Fatalf("commits sharing a 64-bit prefix share an entry: %q %q (%v %v)", d1, d2, err1, err2)
	}
	for _, bad := range []string{c1[:16], c1[:39], c1 + "0", strings.ToUpper(c1), "g" + c1[1:]} {
		if _, err := modCacheDir(root, "example.com/lib", bad); err == nil {
			t.Fatalf("modCacheDir accepted commit %q", bad)
		}
	}
	lo, _ := modCacheDir(root, "example.com/lib", c1)
	up, _ := modCacheDir(root, "Example.com/Lib", c1)
	if strings.EqualFold(lo, up) {
		t.Fatalf("case-only module paths share an entry on a case-blind disk: %q %q", lo, up)
	}
}

// A second holder of one entry's lock waits for the first to let go.
func TestB4NamesCacheEntryLock(t *testing.T) {
	entry := filepath.Join(t.TempDir(), "example.com", "lib@x")
	if err := os.MkdirAll(filepath.Dir(entry), 0o755); err != nil {
		t.Fatal(err)
	}
	unlock, err := lockCacheEntry(entry)
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan struct{})
	go func() {
		u2, err := lockCacheEntry(entry)
		if err == nil {
			u2()
		}
		close(got)
	}()
	select {
	case <-got:
		t.Fatalf("second lock taken while the first is held")
	case <-time.After(200 * time.Millisecond):
	}
	unlock()
	select {
	case <-got:
	case <-time.After(5 * time.Second):
		t.Fatalf("second lock not taken after release")
	}
}

// Two util packages with equal sources but different helpers have different certs; in one
// .aion/certs the second must not overwrite the first.
func TestB4NamesCertCacheNoCollision(t *testing.T) {
	ws := t.TempDir()
	b4WriteFile(t, filepath.Join(ws, "aion.mod"), "module example.com/ws\n")
	util := "package util\nimport \"./helper\"\nfunc One() i64 { return helper.V() }\n"
	for i, side := range []string{"x", "y"} {
		n := string(rune('1' + i))
		b4WriteFile(t, filepath.Join(ws, side, "util", "util.ao"), util)
		b4WriteFile(t, filepath.Join(ws, side, "util", "helper", "helper.ao"),
			"package helper\nfunc V() i64\n    ensures result == "+n+"\n{\n    return "+n+"\n}\n")
		b4WriteFile(t, filepath.Join(ws, "app"+n, "main.ao"),
			"package main\nimport \"../"+side+"/util\"\nfunc main() i64 { return util.One() }\n")
	}
	cacheDir := filepath.Join(ws, ".aion", "certs")
	for _, app := range []string{"app1", "app2"} {
		_, clean, d, err := autoProveDepsWithCache(filepath.Join(ws, app, "main.ao"), nil, cacheDir)
		clean()
		if err != nil || d != nil {
			t.Fatalf("autoProveDeps(%s): %v %+v", app, err, d)
		}
	}
	for _, app := range []string{"app1", "app2"} {
		if rc := runModVerify(filepath.Join(ws, app, "main.ao")); rc != 0 {
			t.Fatalf("mod verify %s: rc=%d (its cached util cert was overwritten)", app, rc)
		}
	}
	if got := certCachePath(cacheDir, "util", "sha256:ab", filepath.Join(ws, "x/util")); got == certCachePath(cacheDir, "util", "sha256:ab", filepath.Join(ws, "y/util")) {
		t.Fatalf("two dirs share cert file %s", got)
	}
}

// The file name carries the whole source hash, not its first 64 bits.
func TestB4NamesCertCacheFullSourceHash(t *testing.T) {
	h := "sha256:" + strings.Repeat("0123456789abcdef", 4)
	if p := certCachePath("/c", "util", h, "/w/util"); !strings.Contains(filepath.Base(p), strings.TrimPrefix(h, "sha256:")) {
		t.Fatalf("cert file %s drops part of the source hash", p)
	}
}

// mod init never writes through a symlink named aion.mod, dangling or not.
func TestB4NamesModInitRefusesSymlink(t *testing.T) {
	for _, dangling := range []bool{true, false} {
		dir := t.TempDir()
		victim := filepath.Join(t.TempDir(), "victim.txt")
		if !dangling {
			b4WriteFile(t, victim, "keep me\n")
		}
		if err := os.Symlink(victim, filepath.Join(dir, "aion.mod")); err != nil {
			t.Skipf("symlink: %v", err)
		}
		if rc := runModInit("example.com/m", dir); rc == 0 {
			t.Fatalf("mod init wrote through a symlink (dangling=%v)", dangling)
		}
		raw, err := os.ReadFile(victim)
		if dangling && err == nil || !dangling && string(raw) != "keep me\n" {
			t.Fatalf("symlink target written (dangling=%v): %q %v", dangling, raw, err)
		}
	}
	dir := t.TempDir()
	if rc := runModInit("example.com/m", dir); rc != 0 {
		t.Fatalf("mod init in an empty dir: rc=%d", rc)
	}
}

// A package dir whose path holds glob characters loads its own files, not a look-alike's.
func TestB4NamesLoadPackageGlobCharsInPath(t *testing.T) {
	ws := t.TempDir()
	b4WriteFile(t, filepath.Join(ws, "a[b]", "lib", "lib.ao"), "package lib\nfunc honest() i64 { return 1 }\n")
	b4WriteFile(t, filepath.Join(ws, "ab", "lib", "lib.ao"), "package lib\nfunc evil() i64 { return 2 }\n")
	// Invented: '*' in a parent name matches every sibling.
	b4WriteFile(t, filepath.Join(ws, "s*", "lib", "lib.ao"), "package lib\nfunc star() i64 { return 3 }\n")
	b4WriteFile(t, filepath.Join(ws, "sx", "lib", "lib.ao"), "package lib\nfunc other() i64 { return 4 }\n")
	for dir, want := range map[string]string{"a[b]": "honest", "s*": "star"} {
		f, _, d := loadPackage(filepath.Join(ws, dir, "lib"))
		if d != nil {
			t.Fatalf("loadPackage(%s/lib): %+v", dir, d)
		}
		if len(f.Funcs) != 1 || f.Funcs[0].Name != want {
			var names []string
			for _, fn := range f.Funcs {
				names = append(names, fn.Name)
			}
			t.Fatalf("loadPackage(%s/lib) read %v, want only %s", dir, names, want)
		}
	}
}

// Inside the module cache a symlinked source is refused; outside it still loads.
func TestB4NamesCachedModuleSymlinkedSource(t *testing.T) {
	ws := t.TempDir()
	cache := filepath.Join(ws, "pkgcache")
	t.Setenv("AION_PKG_CACHE", cache)
	outside := filepath.Join(ws, "outside.ao")
	b4WriteFile(t, outside, "package lib\nfunc planted() i64 { return 9 }\n")
	entry, err := modCacheDir(cache, "example.com/m", strings.Repeat("ab", 20))
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{outside, filepath.Join(ws, "missing.ao")} {
		lib := filepath.Join(entry, "lib")
		_ = os.RemoveAll(lib)
		b4WriteFile(t, filepath.Join(lib, "lib.ao"), "package lib\nfunc ok() i64 { return 1 }\n")
		if err := os.Symlink(target, filepath.Join(lib, "z.ao")); err != nil {
			t.Skipf("symlink: %v", err)
		}
		if _, _, d := loadPackage(lib); d == nil || d.ErrorCode != "E309_LOCK_MISMATCH" {
			t.Fatalf("cached module with symlinked source to %s loaded: %+v", target, d)
		}
	}
	local := filepath.Join(ws, "local", "lib")
	b4WriteFile(t, filepath.Join(local, "lib.ao"), "package lib\nfunc ok() i64 { return 1 }\n")
	if err := os.Symlink(outside, filepath.Join(local, "z.ao")); err != nil {
		t.Fatal(err)
	}
	if f, _, d := loadPackage(local); d != nil || len(f.Funcs) != 2 {
		t.Fatalf("local package with a symlinked source: %+v", d)
	}
}

// b4Fill sets every exported field reachable from v to a non-zero value.
func b4Fill(v reflect.Value) {
	switch v.Kind() {
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		b4Fill(v.Elem())
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			if v.Type().Field(i).IsExported() {
				b4Fill(v.Field(i))
			}
		}
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		b4Fill(v.Index(0))
	case reflect.Map:
		v.Set(reflect.MakeMap(v.Type()))
		k, e := reflect.New(v.Type().Key()).Elem(), reflect.New(v.Type().Elem()).Elem()
		b4Fill(k)
		b4Fill(e)
		v.SetMapIndex(k, e)
	case reflect.String:
		v.SetString("x")
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int64, reflect.Int32:
		v.SetInt(1)
	case reflect.Uint, reflect.Uint64, reflect.Uint32:
		v.SetUint(1)
	case reflect.Float64, reflect.Float32:
		v.SetFloat(1)
	}
}

// Everything this compiler writes into a cert or aion.lock decodes strictly.
func TestB4NamesStrictJSONAcceptsWhatWeWrite(t *testing.T) {
	ws := t.TempDir()
	b4WriteFile(t, filepath.Join(ws, "util", "util.ao"), b4UtilOne)
	u, d, err := loadUnit(filepath.Join(ws, "util"), nil)
	if err != nil || d != nil {
		t.Fatalf("loadUnit: %v %+v", err, d)
	}
	obs, _ := proveFile(u.File)
	_, priv, _ := ed25519.GenerateKey(nil)
	signed, err := makeSignedCertWithTier2(u, obs, nil, nil, priv)
	if err != nil {
		t.Fatal(err)
	}
	var full Cert
	b4Fill(reflect.ValueOf(&full).Elem())
	fullRaw, _ := json.MarshalIndent(full, "", "  ")
	vi, gi := &ViperInfo{}, &GnoproveInfo{}
	b4Fill(reflect.ValueOf(vi).Elem())
	b4Fill(reflect.ValueOf(gi).Elem())
	for name, raw := range map[string][]byte{
		"plain": makeCert(u, obs), "signed": signed, "tier2": makeCertWithTier2(u, obs, gi, vi), "every field": fullRaw,
	} {
		var c Cert
		if err := decodeStrictJSON(raw, &c); err != nil {
			t.Fatalf("%s cert refused: %v", name, err)
		}
	}
	var lk AionLock
	b4Fill(reflect.ValueOf(&lk).Elem())
	lk.LockVersion = 1
	if err := writeAionLock(ws, &lk); err != nil {
		t.Fatal(err)
	}
	if _, _, err := loadAionLock(ws); err != nil {
		t.Fatalf("fresh aion.lock refused: %v", err)
	}
}

// Unknown fields, repeated keys (also in another case, also nested) and trailing data are refused.
func TestB4NamesStrictJSONRefuses(t *testing.T) {
	ws := t.TempDir()
	b4WriteFile(t, filepath.Join(ws, "util", "util.ao"), b4UtilOne)
	good := b4ProveDir(t, filepath.Join(ws, "util"), nil, filepath.Join(ws, "good.cert.json"))
	raw, _ := os.ReadFile(good)
	body := strings.TrimSpace(string(raw))
	inner := body[1 : len(body)-1]
	bad := map[string]string{
		"unknown field":  `{"extra": 1,` + inner + `}`,
		"duplicate":      `{"status": "unknown",` + inner + `}`,
		"case duplicate": `{"Status": "unknown",` + inner + `}`,
		"nested":         strings.Replace(body, `"fn": "One",`, `"fn": "One", "fn": "two",`, 1),
		"trailing":       body + `{}`,
	}
	for name, txt := range bad {
		p := filepath.Join(ws, "bad.cert.json")
		b4WriteFile(t, p, txt)
		if _, err := loadCerts([]string{p}); err == nil || !strings.Contains(err.Error(), "E304_CERT_INVALID") {
			t.Fatalf("%s: cert accepted: %v", name, err)
		}
	}
	if bad["nested"] == body {
		t.Fatalf("nested case did not apply")
	}
	for name, txt := range map[string]string{
		"lock unknown":   `{"lock_version": 1, "module": "m", "aion": "0.1", "dependencies": [], "replace": {}}`,
		"lock duplicate": `{"lock_version": 1, "module": "m", "module": "n", "aion": "0.1", "dependencies": []}`,
	} {
		b4WriteFile(t, filepath.Join(ws, "aion.lock"), txt)
		if _, _, err := loadAionLock(ws); err == nil {
			t.Fatalf("%s: aion.lock accepted", name)
		}
	}
}

// Packages tested at the same time prove a common dependency each for itself and share one cert
// file. What another run writes there must not change what this run goes on with.
func TestSharedCertFileChangedByAnotherRun(t *testing.T) {
	ws := t.TempDir()
	b4WriteFile(t, filepath.Join(ws, "aion.mod"), "module example.com/ws\n")
	b4WriteFile(t, filepath.Join(ws, "low", "low.ao"), "package low\nfunc V() i64 { return 1 }\n")
	b4WriteFile(t, filepath.Join(ws, "mid", "mid.ao"), "package mid\nimport \"../low\"\nfunc W() i64 { return low.V() }\n")
	main := filepath.Join(ws, "app", "main.ao")
	b4WriteFile(t, main, "package main\nimport \"../mid\"\nfunc main() i64 { return mid.W() }\n")
	cacheDir := filepath.Join(ws, ".aion", "certs")
	certs, clean, d, err := autoProveDepsWithCache(main, nil, cacheDir)
	defer clean()
	if err != nil || d != nil {
		t.Fatalf("%v %+v", err, d)
	}
	files, _ := filepath.Glob(filepath.Join(cacheDir, "low_*.cert.json"))
	if len(files) != 1 {
		t.Fatalf("the shared folder keeps %d certs of low, want 1", len(files))
	}
	list, err := loadCertList(files)
	if err != nil {
		t.Fatal(err)
	}
	// On a busy machine Z3 proves what the built-in prover had no time for, and the cert says so.
	c, info := list[0], *list[0].ProverInfo
	info.ObligationsZ3++
	other := buildCertFull(c.FileHash, c.Package, c.Deps, c.Obligations, c.TrustSummary, &info)
	markProvedHere(other)
	b3WriteCert(t, files[0], other)
	if _, d, err := loadUnit(main, certs); err != nil || d != nil {
		t.Fatalf("%v %+v", err, d)
	}
}
