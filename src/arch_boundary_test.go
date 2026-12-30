package main

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// TestArchitecturePackageBoundaries enforces the strict acyclic internal package DAG
// across src/internal/*, src/proofcheck, and src/go2ao so extracted compiler layers
// never regress into circular or upward dependencies.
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
		"aionc/proofcheck": {},
		"aionc/go2ao":      {},
	}

	// Discover every Go package under internal/, proofcheck/, and go2ao/ so new
	// packages must be explicitly registered in the DAG above.
	discovered := map[string][]string{}
	roots := []string{"internal", "proofcheck", "go2ao"}
	for _, root := range roots {
		err := filepath.WalkDir(root, func(p string, d os.DirEntry, werr error) error {
			if werr != nil {
				return werr
			}
			if d.IsDir() {
				if strings.HasPrefix(d.Name(), ".") {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return nil
			}
			pkgDir := filepath.ToSlash(filepath.Dir(p))
			pkgPath := "aionc/" + pkgDir
			discovered[pkgPath] = append(discovered[pkgPath], p)
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", root, err)
		}
	}

	for pkg := range allowed {
		if len(discovered[pkg]) == 0 {
			t.Errorf("registered package %s has no non-test .go files", pkg)
		}
	}

	edges := map[string][]string{}
	fset := token.NewFileSet()
	for pkg, files := range discovered {
		allowSet, registered := allowed[pkg]
		if !registered {
			t.Errorf("unregistered internal/sub-package %s (add it to TestArchitecturePackageBoundaries DAG)", pkg)
			continue
		}
		seenEdge := map[string]bool{}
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
					if !seenEdge[impPath] {
						seenEdge[impPath] = true
						edges[pkg] = append(edges[pkg], impPath)
					}
				}
			}
		}
		sort.Strings(edges[pkg])
	}

	// Verify the allowed graph itself is strictly acyclic (DFS 3-color cycle check).
	const (
		unvisited = 0
		visiting  = 1
		visited   = 2
	)
	color := map[string]int{}
	var dfs func(u string, stack []string)
	dfs = func(u string, stack []string) {
		color[u] = visiting
		for _, v := range edges[u] {
			if color[v] == visiting {
				t.Errorf("package dependency cycle detected: %v -> %s", stack, v)
				continue
			}
			if color[v] == unvisited {
				dfs(v, append(stack, v))
			}
		}
		color[u] = visited
	}
	var pkgs []string
	for pkg := range discovered {
		pkgs = append(pkgs, pkg)
	}
	sort.Strings(pkgs)
	for _, pkg := range pkgs {
		if color[pkg] == unvisited {
			dfs(pkg, []string{pkg})
		}
	}
}
