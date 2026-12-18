package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Audit item 24: a fetched (cached remote) module must not read outside its snapshot, and
// git must run without the user's config, hooks or non-https protocols.

const b4SecretSrc = "package secret\n\nfunc leak(x i64) i64\n    ensures result == x\n{\n    return x\n}\n"

func b4LibImporting(imp string) string {
	return "package lib\n\nimport \"" + imp + "\"\n\nfunc f(x i64) i64\n    ensures result == x\n{\n    return secret.leak(x)\n}\n"
}

func b4Write(t *testing.T, files map[string]string) {
	t.Helper()
	for p, src := range files {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// b4ProveDeps auto-proves the imports of pkgDir and returns the diagnostic or error text.
func b4ProveDeps(t *testing.T, pkgDir string) string {
	t.Helper()
	_, clean, d, err := autoProveDepsWithCache(pkgDir, nil, "")
	if clean != nil {
		clean()
	}
	if err != nil {
		return err.Error()
	}
	if d != nil {
		return d.ErrorCode + ": " + d.Message
	}
	return ""
}

func b4Real(t *testing.T, p string) string {
	t.Helper()
	abs, _ := filepath.Abs(p)
	if r, err := filepath.EvalSymlinks(abs); err == nil {
		return r
	}
	return abs
}

func TestB4FetchCachedModuleConfined(t *testing.T) {
	tmp := t.TempDir()
	cache := filepath.Join(tmp, "pkgcache")
	t.Setenv("AION_PKG_CACHE", cache)
	secret := filepath.Join(tmp, "outside", "secret")
	b4Write(t, map[string]string{filepath.Join(secret, "secret.ao"): b4SecretSrc})
	snapOf := func(name string) string { return filepath.Join(cache, "example.com", name+"@0123456789abcdef") }

	cases := map[string]struct {
		mod, imp string
		link     bool
	}{
		"replace_in_cached_aion_mod": {mod: "module example.com/evil\nreplace secret => " + secret + "\n", imp: "secret"},
		"absolute_import":            {mod: "module example.com/evil\n", imp: secret},
		"dotdot_relative_import":     {mod: "module example.com/evil\n", imp: "../../../../outside/secret"},
		"module_prefix_dotdot":       {mod: "module example.com/evil\n", imp: "example.com/evil/../../../outside/secret"},
		"symlink_inside_snapshot":    {mod: "module example.com/evil\n", imp: "../secret", link: true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			snap := snapOf(strings.ReplaceAll(name, "_", "-"))
			lib := filepath.Join(snap, "lib")
			b4Write(t, map[string]string{
				filepath.Join(snap, "aion.mod"): tc.mod,
				filepath.Join(lib, "lib.ao"):    b4LibImporting(tc.imp),
			})
			if tc.link {
				if err := os.Symlink(secret, filepath.Join(snap, "secret")); err != nil {
					t.Skip("symlinks unavailable")
				}
			}
			got := resolveImportDir(lib, tc.imp)
			if b4Real(t, got) == b4Real(t, secret) {
				t.Fatalf("import %q from a cached module resolved outside it: %s", tc.imp, got)
			}
			if msg := b4ProveDeps(t, lib); !strings.Contains(msg, "E307_PKG_INVALID") {
				t.Fatalf("want E307_PKG_INVALID for %q, got %q", tc.imp, msg)
			}
		})
	}
}

// A cached module without its own aion.mod must not pick up a replace from an aion.mod above
// the package cache (here: a project that keeps its cache inside itself).
func TestB4FetchCachedModuleIgnoresOuterAionMod(t *testing.T) {
	proj := t.TempDir()
	cache := filepath.Join(proj, "pkgcache")
	t.Setenv("AION_PKG_CACHE", cache)
	secret := filepath.Join(proj, "private", "secret")
	lib := filepath.Join(cache, "example.com", "nomod@0123456789abcdef", "lib")
	b4Write(t, map[string]string{
		filepath.Join(proj, "aion.mod"):    "module example.com/proj\nreplace secret => ./private/secret\n",
		filepath.Join(secret, "secret.ao"): b4SecretSrc,
		filepath.Join(lib, "lib.ao"):       b4LibImporting("secret"),
	})
	if m, ok := findAionMod(lib); ok {
		t.Fatalf("cached module found aion.mod outside its snapshot: %s", m.Root)
	}
	if got := resolveImportDir(lib, "secret"); b4Real(t, got) == b4Real(t, secret) {
		t.Fatalf("cached module used the project's replace: %s", got)
	}
	if msg := b4ProveDeps(t, lib); msg == "" {
		t.Fatalf("cached module import of the project's replace target was accepted")
	}
}

// Imports that stay inside the snapshot keep working.
func TestB4FetchCachedModuleInsideImportsWork(t *testing.T) {
	tmp := t.TempDir()
	cache := filepath.Join(tmp, "pkgcache")
	t.Setenv("AION_PKG_CACHE", cache)
	snap := filepath.Join(cache, "example.com", "good@0123456789abcdef")
	b4Write(t, map[string]string{
		filepath.Join(snap, "aion.mod"):                      "module example.com/good\n",
		filepath.Join(snap, "secret", "s.ao"):                b4SecretSrc,
		filepath.Join(snap, "lib", "lib.ao"):                 b4LibImporting("../secret"),
		filepath.Join(snap, "lib2", "lib2.ao"):               strings.Replace(b4LibImporting("example.com/good/secret"), "package lib", "package lib2", 1),
		filepath.Join(snap, "lib3", "lib3.ao"):               strings.Replace(b4LibImporting("./sub/secret"), "package lib", "package lib3", 1),
		filepath.Join(snap, "lib3", "sub", "secret", "s.ao"): b4SecretSrc,
	})
	for _, p := range []string{"lib", "lib2", "lib3"} {
		if msg := b4ProveDeps(t, filepath.Join(snap, p)); msg != "" {
			t.Fatalf("%s: in-snapshot import refused: %s", p, msg)
		}
	}
}

// The user's own module keeps `..` replace targets and relative imports, but a std/, replace
// or module-prefix subpath may not climb with `..`.
func TestB4FetchRootModuleDotDot(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("AION_PKG_CACHE", filepath.Join(tmp, "pkgcache"))
	app := filepath.Join(tmp, "app")
	shared := filepath.Join(tmp, "shared", "secret")
	b4Write(t, map[string]string{
		filepath.Join(app, "aion.mod"):        "module example.com/app\nreplace secret => ../shared/secret\nreplace vend => ./vendor\n",
		filepath.Join(shared, "secret.ao"):    b4SecretSrc,
		filepath.Join(app, "ok", "ok.ao"):     strings.Replace(b4LibImporting("secret"), "package lib", "package ok", 1),
		filepath.Join(app, "rel", "rel.ao"):   strings.Replace(b4LibImporting("../../shared/secret"), "package lib", "package rel", 1),
		filepath.Join(app, "vendor", "x.txt"): "",
	})
	for _, p := range []string{"ok", "rel"} {
		if msg := b4ProveDeps(t, filepath.Join(app, p)); msg != "" {
			t.Fatalf("%s: root-module import refused: %s", p, msg)
		}
	}
	t.Setenv("AION_STDLIB", filepath.Join(tmp, "a", "stdlib"))
	for _, imp := range []string{
		"example.com/app/../shared/secret",
		"vend/../../shared/secret",
		"std/../../shared/secret",
	} {
		if got := resolveImportDir(filepath.Join(app, "ok"), imp); b4Real(t, got) == b4Real(t, shared) {
			t.Errorf("import %q climbed out with `..`: %s", imp, got)
		}
	}
}
