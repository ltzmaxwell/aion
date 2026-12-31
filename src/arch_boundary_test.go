package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// TestArchitecturePackageBoundaries enforces the strict acyclic package DAG across
// every non-root Go package under src/ (internal/*, proofcheck, go2ao, etc.).
// Non-test `.go` files are checked so production dependency layers stay acyclic and
// stdlib-only outside explicitly allowed in-module edges (`_test.go` files are skipped
// so white-box/integration tests remain free to inspect sibling layers).
func TestArchitecturePackageBoundaries(t *testing.T) {
	// Allowed in-module (aionc/...) imports per package. Anything not listed here is forbidden.
	allowed := map[string]map[string]bool{
		"aionc/internal/names":    {},
		"aionc/internal/toolutil": {},
		"aionc/internal/cert":     {},
		"aionc/internal/cruntime": {},
		"aionc/internal/diag": {
			"aionc/internal/names": true,
		},
		"aionc/internal/ast": {
			"aionc/internal/diag": true,
		},
		"aionc/internal/syntax": {
			"aionc/internal/ast":   true,
			"aionc/internal/diag":  true,
			"aionc/internal/names": true,
		},
		"aionc/internal/docgen": {
			"aionc/internal/ast":    true,
			"aionc/internal/names":  true,
			"aionc/internal/syntax": true,
		},
		"aionc/internal/gpu": {
			"aionc/internal/ast":   true,
			"aionc/internal/diag":  true,
			"aionc/internal/names": true,
		},
		"aionc/internal/sandbox": {
			"aionc/internal/diag":     true,
			"aionc/internal/toolutil": true,
		},
		"aionc/internal/viperrun": {
			"aionc/internal/cert":     true,
			"aionc/internal/diag":     true,
			"aionc/internal/names":    true,
			"aionc/internal/sandbox":  true,
			"aionc/internal/toolutil": true,
		},
		"aionc/internal/lsp": {
			"aionc/internal/ast":    true,
			"aionc/internal/cert":   true,
			"aionc/internal/diag":   true,
			"aionc/internal/names":  true,
			"aionc/internal/syntax": true,
		},
		"aionc/internal/ir": {
			"aionc/internal/ast":      true,
			"aionc/internal/cert":     true,
			"aionc/internal/diag":     true,
			"aionc/internal/names":    true,
			"aionc/internal/sandbox":  true,
			"aionc/internal/syntax":   true,
			"aionc/internal/toolutil": true,
		},
		"aionc/internal/incstore": {
			"aionc/internal/ast":      true,
			"aionc/internal/cert":     true,
			"aionc/internal/ir":       true,
			"aionc/internal/toolutil": true,
		},
		"aionc/internal/checker": {
			"aionc/internal/ast":      true,
			"aionc/internal/cert":     true,
			"aionc/internal/diag":     true,
			"aionc/internal/incstore": true,
			"aionc/internal/ir":       true,
			"aionc/internal/names":    true,
			"aionc/internal/sandbox":  true,
			"aionc/internal/syntax":   true,
		},
		"aionc/internal/prover": {
			"aionc/internal/ast":      true,
			"aionc/internal/cert":     true,
			"aionc/internal/checker":  true,
			"aionc/internal/diag":     true,
			"aionc/internal/incstore": true,
			"aionc/internal/ir":       true,
			"aionc/internal/names":    true,
			"aionc/internal/syntax":   true,
			"aionc/internal/toolutil": true,
			"aionc/internal/viperrun": true,
			"aionc/proofcheck":        true,
		},
		"aionc/internal/codegen/gnogen": {
			"aionc/internal/ast":     true,
			"aionc/internal/checker": true,
			"aionc/internal/diag":    true,
			"aionc/internal/ir":      true,
			"aionc/internal/prover":  true,
		},
		"aionc/internal/codegen/cgen": {
			"aionc/internal/ast":      true,
			"aionc/internal/checker":  true,
			"aionc/internal/cruntime": true,
			"aionc/internal/diag":     true,
			"aionc/internal/gpu":      true,
			"aionc/internal/incstore": true,
			"aionc/internal/ir":       true,
			"aionc/internal/names":    true,
			"aionc/internal/prover":   true,
			"aionc/internal/sandbox":  true,
			"aionc/internal/toolutil": true,
		},
		"aionc/internal/viperemit": {
			"aionc/internal/ast":            true,
			"aionc/internal/cert":           true,
			"aionc/internal/checker":        true,
			"aionc/internal/codegen/gnogen": true,
			"aionc/internal/diag":           true,
			"aionc/internal/ir":             true,
			"aionc/internal/names":          true,
			"aionc/internal/prover":         true,
			"aionc/internal/syntax":         true,
			"aionc/internal/viperrun":       true,
		},
		"aionc/proofcheck": {},
		"aionc/go2ao":      {},
	}

	// Verify the allowed policy DAG itself is strictly acyclic (DFS 3-color cycle check).
	const (
		unvisited = 0
		visiting  = 1
		visited   = 2
	)
	color := map[string]int{}
	var checkAllowedAcyclic func(u string, stack []string)
	checkAllowedAcyclic = func(u string, stack []string) {
		color[u] = visiting
		var next []string
		for v := range allowed[u] {
			next = append(next, v)
		}
		sort.Strings(next)
		for _, v := range next {
			if _, ok := allowed[v]; !ok {
				t.Errorf("allowed DAG for %s references unregistered package %s", u, v)
				continue
			}
			if color[v] == visiting {
				t.Errorf("allowed DAG cycle detected: %v -> %s", stack, v)
				continue
			}
			if color[v] == unvisited {
				checkAllowedAcyclic(v, append(stack, v))
			}
		}
		color[u] = visited
	}
	var regPkgs []string
	for pkg := range allowed {
		regPkgs = append(regPkgs, pkg)
	}
	sort.Strings(regPkgs)
	for _, pkg := range regPkgs {
		if color[pkg] == unvisited {
			checkAllowedAcyclic(pkg, []string{pkg})
		}
	}

	// Walk all of src/ except the root main package, skipping dotdirs, stdlib, and testdata,
	// so any newly added Go sub-package must be explicitly registered in `allowed`.
	discovered := map[string][]string{}
	err := filepath.WalkDir(".", func(p string, d os.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		if d.IsDir() {
			name := d.Name()
			if p != "." && (strings.HasPrefix(name, ".") || name == "testdata" || name == "stdlib") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		pkgDir := filepath.ToSlash(filepath.Dir(p))
		if pkgDir == "." {
			return nil // root package main
		}
		pkgPath := "aionc/" + pkgDir
		discovered[pkgPath] = append(discovered[pkgPath], p)
		return nil
	})
	if err != nil {
		t.Fatalf("walk src: %v", err)
	}

	for pkg := range allowed {
		if len(discovered[pkg]) == 0 {
			t.Errorf("registered package %s has no non-test .go files", pkg)
		}
	}

	fset := token.NewFileSet()
	for pkg, files := range discovered {
		allowSet, registered := allowed[pkg]
		if !registered {
			t.Errorf("unregistered Go sub-package %s (add it to TestArchitecturePackageBoundaries DAG)", pkg)
			continue
		}
		for _, fp := range files {
			f, err := parser.ParseFile(fset, fp, nil, parser.ImportsOnly)
			if err != nil {
				t.Fatalf("parse imports %s: %v", fp, err)
			}
			for _, imp := range f.Imports {
				impPath, err := strconv.Unquote(imp.Path.Value)
				if err != nil {
					t.Fatalf("unquote import %s in %s: %v", imp.Path.Value, fp, err)
				}
				if impPath == "aionc" || strings.HasPrefix(impPath, "aionc/") {
					if !allowSet[impPath] {
						t.Errorf("layering violation: %s (%s) imports forbidden package %s", pkg, fp, impPath)
					}
					continue
				}
				// Reject third-party / non-stdlib imports (first path element contains a dot).
				firstSeg := impPath
				if slash := strings.IndexByte(firstSeg, '/'); slash >= 0 {
					firstSeg = firstSeg[:slash]
				}
				if strings.Contains(firstSeg, ".") {
					t.Errorf("non-stdlib import violation: %s (%s) imports external package %s", pkg, fp, impPath)
				}
			}
		}
	}

	// Soundness guard: only approved prover files may call File.MarkProved(...).
	allowedMarkProved := map[string]bool{
		"internal/ir/file.go":       true, // definition
		"internal/prover/prover.go": true,
	}
	err = filepath.WalkDir(".", func(p string, d os.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		if d.IsDir() {
			name := d.Name()
			if p != "." && (strings.HasPrefix(name, ".") || name == "testdata" || name == "stdlib") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		rel := filepath.ToSlash(p)
		if allowedMarkProved[rel] {
			return nil
		}
		raw, rerr := os.ReadFile(p)
		if rerr != nil {
			return rerr
		}
		if strings.Contains(string(raw), "MarkProved") {
			t.Errorf("soundness violation: unauthorized file %s references MarkProved", rel)
		}
		if strings.HasPrefix(rel, "internal/ir/") {
			pf, perr := parser.ParseFile(fset, p, raw, 0)
			if perr != nil {
				t.Fatalf("parse %s: %v", rel, perr)
			}
			ast.Inspect(pf, func(n ast.Node) bool {
				if id, ok := n.(*ast.Ident); ok && id.Name == "proved" {
					t.Errorf("soundness violation: internal/ir file %s references identifier 'proved' outside file.go", rel)
				}
				return true
			})
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk MarkProved guard: %v", err)
	}
}
