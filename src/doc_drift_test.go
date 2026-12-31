package main

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func repoRootFromSrc(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	// go test -C src runs with cwd == <repo>/src
	if filepath.Base(wd) == "src" {
		return filepath.Dir(wd)
	}
	if _, err := os.Stat(filepath.Join(wd, "src", "stdlib")); err == nil {
		return wd
	}
	t.Fatalf("could not locate repo root from %s", wd)
	return ""
}

func countStdlibPackages(t *testing.T, root string) map[string]bool {
	t.Helper()
	stdlibRoot := filepath.Join(root, "src", "stdlib")
	pkgs := make(map[string]bool)
	err := filepath.WalkDir(stdlibRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		name := d.Name()
		if strings.HasSuffix(name, ".ao") && !strings.HasSuffix(name, "_test.ao") {
			rel, rerr := filepath.Rel(stdlibRoot, filepath.Dir(path))
			if rerr != nil {
				return rerr
			}
			rel = filepath.ToSlash(rel)
			if rel != "." {
				pkgs[rel] = true
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk stdlib: %v", err)
	}
	return pkgs
}

func parseViperVerifiedStdlibPkgs(t *testing.T, scriptContent string) []string {
	t.Helper()
	inPkgs := false
	var out []string
	quotedRe := regexp.MustCompile(`"([^"]+)"`)
	for _, line := range strings.Split(scriptContent, "\n") {
		trimmed := strings.TrimSpace(line)
		if !inPkgs {
			if trimmed == "PKGS=(" {
				inPkgs = true
			}
			continue
		}
		if trimmed == ")" {
			break
		}
		if strings.HasPrefix(trimmed, "#") || trimmed == "" {
			continue
		}
		// Strip trailing inline comment if any.
		if idx := strings.Index(trimmed, "#"); idx >= 0 {
			trimmed = strings.TrimSpace(trimmed[:idx])
		}
		if m := quotedRe.FindStringSubmatch(trimmed); m != nil {
			out = append(out, m[1])
		}
	}
	if len(out) == 0 {
		t.Fatalf("failed to parse PKGS=(...) from scripts/verify_stdlib_viper.sh")
	}
	return out
}

func TestDocDriftStdlibAndViperCounts(t *testing.T) {
	root := repoRootFromSrc(t)

	allPkgs := countStdlibPackages(t, root)
	nTotal := len(allPkgs)

	scriptBytes, err := os.ReadFile(filepath.Join(root, "scripts", "verify_stdlib_viper.sh"))
	if err != nil {
		t.Fatalf("read verify_stdlib_viper.sh: %v", err)
	}
	scriptText := string(scriptBytes)
	viperPkgs := parseViperVerifiedStdlibPkgs(t, scriptText)
	nViper := len(viperPkgs)

	seen := make(map[string]bool)
	for _, pkg := range viperPkgs {
		if !allPkgs[pkg] {
			t.Errorf("scripts/verify_stdlib_viper.sh lists non-existent stdlib package %q", pkg)
		}
		if seen[pkg] {
			t.Errorf("scripts/verify_stdlib_viper.sh lists duplicate package %q", pkg)
		}
		seen[pkg] = true
	}

	wantScriptHdr := fmt.Sprintf("across %d core stdlib packages", nViper)
	if !strings.Contains(scriptText, wantScriptHdr) {
		t.Errorf("scripts/verify_stdlib_viper.sh header drifted: expected %q", wantScriptHdr)
	}

	readmeBytes, err := os.ReadFile(filepath.Join(root, "README.md"))
	if err != nil {
		t.Fatalf("read README.md: %v", err)
	}
	readme := string(readmeBytes)

	wantReadmeTokens := []string{
		fmt.Sprintf("all %d stdlib test suites", nTotal),
		fmt.Sprintf("across %d of %d stdlib packages", nViper, nTotal),
		fmt.Sprintf("%d stdlib packages (all %d with", nTotal, nTotal),
		fmt.Sprintf("%d of %d whole-package Viper Silicon verified", nViper, nTotal),
	}
	for _, tok := range wantReadmeTokens {
		if !strings.Contains(readme, tok) {
			t.Errorf("README.md drifted: expected to contain %q (actual counts: viper=%d total=%d)", tok, nViper, nTotal)
		}
	}

	ciBytes, err := os.ReadFile(filepath.Join(root, ".github", "workflows", "ci.yml"))
	if err != nil {
		t.Fatalf("read ci.yml: %v", err)
	}
	ciText := string(ciBytes)
	wantCI := fmt.Sprintf("%d-pkg stdlib proofs", nViper)
	if !strings.Contains(ciText, wantCI) {
		t.Errorf(".github/workflows/ci.yml drifted: expected %q", wantCI)
	}

	nightlyBytes, err := os.ReadFile(filepath.Join(root, ".github", "workflows", "release-nightly.yml"))
	if err != nil {
		t.Fatalf("read release-nightly.yml: %v", err)
	}
	wantNightly := fmt.Sprintf("full %d-package", nTotal)
	if !strings.Contains(string(nightlyBytes), wantNightly) {
		t.Errorf(".github/workflows/release-nightly.yml drifted: expected %q", wantNightly)
	}

	designBytes, err := os.ReadFile(filepath.Join(root, "DESIGN.md"))
	if err != nil {
		t.Fatalf("read DESIGN.md: %v", err)
	}
	designText := string(designBytes)
	for _, tok := range []string{
		fmt.Sprintf("%d stdlib packages (all %d with", nTotal, nTotal),
		fmt.Sprintf("%d of %d whole-package Viper Silicon verified", nViper, nTotal),
	} {
		if !strings.Contains(designText, tok) {
			t.Errorf("DESIGN.md drifted: expected to contain %q (actual counts: viper=%d total=%d)", tok, nViper, nTotal)
		}
	}
}

func TestDocDriftExampleCount(t *testing.T) {
	root := repoRootFromSrc(t)

	scriptBytes, err := os.ReadFile(filepath.Join(root, "scripts", "build_by_example.py"))
	if err != nil {
		t.Fatalf("read build_by_example.py: %v", err)
	}
	entryRe := regexp.MustCompile(`\(\s*"([0-9]+_[a-z0-9_]+\.ao)"\s*,`)
	var exampleFiles []string
	for _, line := range strings.Split(string(scriptBytes), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#") {
			continue
		}
		if m := entryRe.FindStringSubmatch(trimmed); m != nil {
			exampleFiles = append(exampleFiles, m[1])
		}
	}
	if len(exampleFiles) == 0 {
		t.Fatalf("failed to parse example entries from scripts/build_by_example.py")
	}
	for _, exFile := range exampleFiles {
		exPath := filepath.Join(root, "examples", exFile)
		if _, err := os.Stat(exPath); err != nil {
			t.Errorf("scripts/build_by_example.py references missing example %q", exFile)
		}
	}
	nExamples := len(exampleFiles)

	readmeBytes, err := os.ReadFile(filepath.Join(root, "README.md"))
	if err != nil {
		t.Fatalf("read README.md: %v", err)
	}
	readme := string(readmeBytes)
	for _, tok := range []string{
		fmt.Sprintf("Verify all %d Aion-by-Example lessons", nExamples),
		fmt.Sprintf("%d live-verified `.ao` lessons", nExamples),
	} {
		if !strings.Contains(readme, tok) {
			t.Errorf("README.md drifted: expected %q (build_by_example.py has %d examples)", tok, nExamples)
		}
	}
}

func TestDocDriftStopsAdrReferences(t *testing.T) {
	root := repoRootFromSrc(t)
	stopsBytes, err := os.ReadFile(filepath.Join(root, "docs", "adr", "stops.md"))
	if err != nil {
		t.Fatalf("read docs/adr/stops.md: %v", err)
	}
	stops := string(stopsBytes)

	// Match backtick-quoted Go file references with optional :line or :start-end suffix.
	refRe := regexp.MustCompile("`((?:src/)?[a-zA-Z0-9_./-]+\\.go)(?::([0-9,\\s-]+))?`")
	lineNumRe := regexp.MustCompile(`[0-9]+`)
	lineCountCache := make(map[string]int)

	matches := refRe.FindAllStringSubmatch(stops, -1)
	if len(matches) == 0 {
		t.Fatalf("expected .go references in docs/adr/stops.md")
	}
	for _, m := range matches {
		rel := m[1]
		lineSpec := m[2]
		var diskPath string
		if strings.HasPrefix(rel, "src/") {
			diskPath = filepath.Join(root, filepath.FromSlash(rel))
		} else {
			diskPath = filepath.Join(root, "src", filepath.FromSlash(rel))
		}
		nLines, ok := lineCountCache[diskPath]
		if !ok {
			raw, rerr := os.ReadFile(diskPath)
			if rerr != nil {
				t.Errorf("docs/adr/stops.md references missing Go file %q (checked %s)", rel, diskPath)
				continue
			}
			nLines = strings.Count(string(raw), "\n") + 1
			lineCountCache[diskPath] = nLines
		}
		if lineSpec != "" {
			for _, ns := range lineNumRe.FindAllString(lineSpec, -1) {
				ln, perr := strconv.Atoi(ns)
				if perr != nil || ln < 1 || ln > nLines {
					t.Errorf("docs/adr/stops.md line ref %s:%s is out of bounds (file has %d lines)", rel, ns, nLines)
				}
			}
		}
	}
}
