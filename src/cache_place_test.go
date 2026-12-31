package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A project may come from somebody else. What it brings in .aion/ must not count as proven,
// nor run in place of its source.
func TestProjectCannotBringItsOwnResults(t *testing.T) {
	const right = "func f(x i64) i64\n    requires x >= 0 && x <= 10\n    ensures result == x + 1\n{\n    return x + 1\n}\nfunc main() {\n    print_i64(f(1))\n}\n"
	wrong := strings.Replace(right, "return x + 1", "return x + 2", 1)
	mine, theirs := t.TempDir(), t.TempDir()
	t.Setenv("AION_CACHE_DIR", mine)
	if err := os.WriteFile(filepath.Join(theirs, "aion.mod"), []byte("module example.com/p\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	prove := func(name, src string) (*Unit, *Diagnostic) {
		path := filepath.Join(theirs, name)
		if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		u, d, err := loadUnit(path, nil)
		if err != nil || d != nil {
			t.Fatal(err, d)
		}
		if d := checkAndLower(u.File); d != nil {
			t.Fatal(d)
		}
		_, _, d = proveFileCtxWithCache(context.Background(), u.File, openIncStore(path), false)
		return u, d
	}
	good, d := prove("good.ao", right)
	if d != nil {
		t.Fatal(d)
	}
	// Their aionc said "proven" about the right f; they file it under the wrong one.
	raw, err := os.ReadFile((&IncStore{Root: mine}).ProvePath(buildDefGraph(good.File).ProveKey("f")))
	if err != nil {
		t.Fatalf("no saved result to copy: %v", err)
	}
	var e CachedProveEntry
	if err := json.Unmarshal(raw, &e); err != nil {
		t.Fatal(err)
	}
	bad, d := prove("bad.ao", wrong)
	if d == nil {
		t.Fatal("the wrong program is proven without any help")
	}
	(&IncStore{Root: filepath.Join(theirs, ".aion")}).PutProve(buildDefGraph(bad.File).ProveKey("f"), &e)

	t.Setenv("HOME", mine)
	t.Setenv("XDG_CACHE_HOME", mine)
	t.Setenv("LocalAppData", mine)
	for _, dir := range []string{"", ".aion", filepath.Join(theirs, ".aion")} {
		t.Setenv("AION_CACHE_DIR", dir)
		if _, d := prove("bad.ao", wrong); d == nil {
			t.Errorf("AION_CACHE_DIR=%q: a false promise counts as proven, because the project says so", dir)
		}
	}
}

func TestCacheIsNeverInTheProject(t *testing.T) {
	home, project := t.TempDir(), t.TempDir()
	for _, name := range []string{"HOME", "XDG_CACHE_HOME", "LocalAppData"} {
		t.Setenv(name, home)
	}
	if err := os.WriteFile(filepath.Join(project, "aion.mod"), []byte("module example.com/p\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	for env, want := range map[string]string{"": "home", "rel": "", filepath.Join(project, "c"): "", other: other} {
		t.Setenv("AION_CACHE_DIR", env)
		got := resolveCacheRoot(filepath.Join(project, "main.ao"))
		if want == "home" && pathInside(got, home) || got == want {
			continue
		}
		t.Errorf("AION_CACHE_DIR=%q: the cache is %q, want %q", env, got, want)
	}
}
