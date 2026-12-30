package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"aionc/internal/docgen"
)

// Track 8b: `aionc doc [--format=md|text] [--all] <pkg|file.ao|std/...>`
// Generates deterministic Markdown or plain-text API documentation from AST declarations,
// leading doc comments, `Send` / `@pure` / `nopanic` markers, and `requires` / `ensures` / `invariant` contracts.

func runDocCLI(args []string) int {
	format := "text"
	showAll := false
	var target string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--all":
			showAll = true
		case a == "--format":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "aionc doc: --format requires md or text")
				return 2
			}
			i++
			format = args[i]
		case strings.HasPrefix(a, "--format="):
			format = strings.TrimPrefix(a, "--format=")
		case strings.HasPrefix(a, "-"):
			fmt.Fprintf(os.Stderr, "aionc doc: unknown option %q\n", a)
			return 2
		default:
			if target != "" {
				fmt.Fprintf(os.Stderr, "aionc doc: unexpected extra target %q\n", a)
				return 2
			}
			target = a
		}
	}
	if format != "md" && format != "text" {
		fmt.Fprintf(os.Stderr, "aionc doc: unsupported format %q (expected md or text)\n", format)
		return 2
	}
	if target == "" {
		target = "."
	}
	out, err := generateDocs(target, format, showAll)
	if err != nil {
		fmt.Fprintf(os.Stderr, "aionc doc: %v\n", err)
		return 1
	}
	fmt.Print(out)
	return 0
}

func resolveDocTarget(target string) (files []string, importLabel string, err error) {
	if strings.HasPrefix(target, "std/") {
		wd, _ := os.Getwd()
		dir := resolveImportDir(wd, target)
		if dir == "" {
			return nil, "", fmt.Errorf("cannot resolve standard library package %q", target)
		}
		target = dir
		importLabel = target
		if rel, ok := canonicalStdlibRel(dir); ok {
			importLabel = "std/" + rel
		}
	}
	st, serr := os.Stat(target)
	if serr != nil {
		return nil, "", serr
	}
	if !st.IsDir() {
		if importLabel == "" {
			if rel, ok := canonicalStdlibRel(target); ok {
				dir := filepath.ToSlash(filepath.Dir(rel))
				if dir != "." && dir != "" {
					importLabel = "std/" + dir
				}
			}
		}
		return []string{target}, importLabel, nil
	}
	entries, rerr := os.ReadDir(target)
	if rerr != nil {
		return nil, "", rerr
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasSuffix(name, ".ao") || strings.HasSuffix(name, "_test.ao") {
			continue
		}
		files = append(files, filepath.Join(target, name))
	}
	sort.Strings(files)
	if len(files) == 0 {
		return nil, "", fmt.Errorf("no non-test .ao files found in %q", target)
	}
	if importLabel == "" {
		if rel, ok := canonicalStdlibRel(target); ok {
			importLabel = "std/" + rel
		}
	}
	return files, importLabel, nil
}

func generateDocs(target, format string, showAll bool) (string, error) {
	files, importLabel, err := resolveDocTarget(target)
	if err != nil {
		return "", err
	}
	return docgen.Generate(files, importLabel, format, showAll)
}
