package main

import (
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// Every standard package must be importable, and all of them together: one unproven
// promise makes a package unusable, and type names share one space across packages.
func TestR3Stdlib_ImportAllPackages(t *testing.T) {
	root, err := filepath.Abs("stdlib")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("AION_STDLIB", root)
	pkgs := map[string]bool{}
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".ao") || strings.HasSuffix(p, "_test.ao") {
			return err
		}
		rel, err := filepath.Rel(root, filepath.Dir(p))
		pkgs["std/"+filepath.ToSlash(rel)] = true
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(pkgs) < 50 {
		t.Fatalf("found only %d packages under %s", len(pkgs), root)
	}
	var lines []string
	for p := range pkgs {
		lines = append(lines, "import \""+p+"\"\n")
	}
	sort.Strings(lines)
	src := "package main\n" + strings.Join(lines, "") +
		"func main(os OS) i64 {\n    io := os.io()\n    _ = io.println(\"imported\")\n    return 0\n}\n"
	out, err := runAioncProg(t, buildTestAionc(t), nil, src)
	if err != nil || !strings.Contains(out, "imported") {
		t.Fatalf("a program that imports every standard package failed: %v\n%s", err, out)
	}
}
