package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

var rePkgDecl = regexp.MustCompile(`(?m)^(\s*package\s+)([A-Za-z_][A-Za-z0-9_]*)`)
var reImportLine = regexp.MustCompile(`(?m)^(\s*import\s+)"([^"]+)"`)

func rewriteTestSource(raw, origDir string) string {
	s := rePkgDecl.ReplaceAllString(raw, "${1}main")
	s = reImportLine.ReplaceAllStringFunc(s, func(m string) string {
		sub := reImportLine.FindStringSubmatch(m)
		if len(sub) != 3 {
			return m
		}
		impPath := sub[2]
		if strings.HasPrefix(impPath, "std/") {
			return m
		}
		resolved := resolveImportDir(origDir, impPath)
		if abs, err := filepath.Abs(resolved); err == nil {
			return fmt.Sprintf("%s%q", sub[1], abs)
		}
		return m
	})
	return s
}

func discoverTestGroups(targets []string) ([][]string, error) {
	seenDirs := map[string]bool{}
	var groups [][]string

	addDir := func(dir string) {
		abs, err := filepath.Abs(dir)
		if err != nil || seenDirs[abs] {
			return
		}
		matches, _ := filepath.Glob(filepath.Join(abs, "*_test.ao"))
		sort.Strings(matches)
		if len(matches) > 0 {
			seenDirs[abs] = true
			groups = append(groups, matches)
		}
	}

	for _, t := range targets {
		if strings.HasSuffix(t, "/...") || t == "..." {
			root := strings.TrimSuffix(t, "/...")
			if root == "..." || root == "" {
				root = "."
			}
			_ = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
				if err != nil {
					return nil
				}
				if info.IsDir() {
					base := filepath.Base(p)
					if base == ".git" || base == ".aion" || base == "bin" {
						return filepath.SkipDir
					}
					addDir(p)
				}
				return nil
			})
			continue
		}
		st, err := os.Stat(t)
		if err != nil {
			return nil, err
		}
		if st.IsDir() {
			addDir(t)
		} else {
			abs, err := filepath.Abs(t)
			if err != nil {
				return nil, err
			}
			groups = append(groups, []string{abs})
		}
	}
	return groups, nil
}

func runTests(targets []string, depCerts []string, cSources []string, blas bool, target string, verbose bool, asJSON bool) int {
	if len(targets) == 0 {
		targets = []string{"./..."}
	}
	groups, err := discoverTestGroups(targets)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	if len(groups) == 0 {
		fmt.Fprintln(os.Stderr, "aionc test: no *_test.ao files found")
		return 1
	}

	failedGroups := 0
	totalTests := 0

	for _, testFiles := range groups {
		origDir := filepath.Dir(testFiles[0])
		dispDir := origDir
		if cwd, err := os.Getwd(); err == nil {
			if rel, err := filepath.Rel(cwd, origDir); err == nil {
				dispDir = rel
			}
		}

		// Parse test files to discover test functions and package mode (main vs white-box pkg).
		var testFns []string
		isWhiteBox := false
		for _, tf := range testFiles {
			raw, err := os.ReadFile(tf)
			if err != nil {
				fmt.Fprintf(os.Stderr, "FAIL\t%s\t%v\n", dispDir, err)
				failedGroups++
				continue
			}
			f, d := parseFile(tf, string(raw))
			if d != nil {
				printDiagnostic(*d, asJSON)
				failedGroups++
				testFns = nil
				break
			}
			if f.Package != "main" {
				isWhiteBox = true
			}
			for _, fn := range f.Funcs {
				if fn.Recv == nil && len(fn.Params) == 0 && (strings.HasPrefix(fn.Name, "test_") || strings.HasPrefix(fn.Name, "Test")) {
					testFns = append(testFns, fn.Name)
				}
			}
		}
		if len(testFns) == 0 {
			continue
		}
		sort.Strings(testFns)

		// Stage a synthetic package `main` directory containing the package (if white-box),
		// the test files, and a generated test harness `main()`.
		tmpParent, err := os.MkdirTemp("", "aion_test_*")
		if err != nil {
			fmt.Fprintf(os.Stderr, "FAIL\t%s\t%v\n", dispDir, err)
			failedGroups++
			continue
		}
		stageDir := filepath.Join(tmpParent, "main")
		if err := os.MkdirAll(stageDir, 0o755); err != nil {
			_ = os.RemoveAll(tmpParent)
			failedGroups++
			continue
		}

		if isWhiteBox {
			pkgFiles, _ := filepath.Glob(filepath.Join(origDir, "*.ao"))
			for _, pf := range pkgFiles {
				if strings.HasSuffix(filepath.Base(pf), "_test.ao") {
					continue
				}
				raw, err := os.ReadFile(pf)
				if err != nil {
					continue
				}
				rewritten := rewriteTestSource(string(raw), origDir)
				_ = os.WriteFile(filepath.Join(stageDir, filepath.Base(pf)), []byte(rewritten), 0o644)
			}
		}
		for _, tf := range testFiles {
			raw, err := os.ReadFile(tf)
			if err != nil {
				continue
			}
			rewritten := rewriteTestSource(string(raw), origDir)
			// Avoid suffixing `_test.ao` so loadPackage includes it!
			dstName := strings.TrimSuffix(filepath.Base(tf), "_test.ao") + "_tests.ao"
			_ = os.WriteFile(filepath.Join(stageDir, dstName), []byte(rewritten), 0o644)
		}

		var harness bytes.Buffer
		harness.WriteString("package main\n\nfunc main() {\n")
		for _, fn := range testFns {
			fmt.Fprintf(&harness, "    %s()\n", fn)
			if verbose {
				fmt.Fprintf(&harness, "    print_str(\"--- PASS: %s\\n\")\n", fn)
			}
		}
		harness.WriteString("}\n")
		_ = os.WriteFile(filepath.Join(stageDir, "zz_test_harness.ao"), harness.Bytes(), 0o644)

		// Auto-resolve & prove dependencies (reusing aion.mod cache if present).
		cacheDir := ""
		if mod, ok := findAionMod(origDir); ok {
			cacheDir = filepath.Join(mod.Root, ".aion", "certs")
		}
		t0 := time.Now()
		allCerts, cleanCerts, dd, err := autoProveDepsWithCache(stageDir, depCerts, cacheDir)
		if err != nil {
			fmt.Fprintf(os.Stderr, "FAIL\t%s\t%v\n", dispDir, err)
			_ = os.RemoveAll(tmpParent)
			failedGroups++
			continue
		}
		if dd != nil {
			printDiagnostic(*dd, asJSON)
			cleanCerts()
			_ = os.RemoveAll(tmpParent)
			failedGroups++
			continue
		}

		u, ld, err := loadUnit(stageDir, allCerts)
		if err != nil || ld != nil {
			if ld != nil {
				printDiagnostic(*ld, asJSON)
			} else {
				fmt.Fprintf(os.Stderr, "FAIL\t%s\t%v\n", dispDir, err)
			}
			cleanCerts()
			_ = os.RemoveAll(tmpParent)
			failedGroups++
			continue
		}
		if cd := checkFile(u.File); cd != nil {
			printDiagnostic(*cd, asJSON)
			cleanCerts()
			_ = os.RemoveAll(tmpParent)
			failedGroups++
			continue
		}
		if _, pd := proveFile(u.File); pd != nil {
			printDiagnostic(*pd, asJSON)
			cleanCerts()
			_ = os.RemoveAll(tmpParent)
			failedGroups++
			continue
		}

		testBin := filepath.Join(tmpParent, "test_bin")
		if err := buildNative(u.File, testBin, cSources, blas, target); err != nil {
			fmt.Fprintf(os.Stderr, "FAIL\t%s\t%v\n", dispDir, err)
			cleanCerts()
			_ = os.RemoveAll(tmpParent)
			failedGroups++
			continue
		}

		cmd := exec.Command(testBin)
		var outBuf, errBuf bytes.Buffer
		cmd.Stdout = &outBuf
		cmd.Stderr = &errBuf
		runErr := cmd.Run()
		elapsed := time.Since(t0)

		cleanCerts()
		_ = os.RemoveAll(tmpParent)

		hasLeak := strings.Contains(strings.ToLower(errBuf.String()), "leak")
		if verbose && outBuf.Len() > 0 {
			fmt.Print(outBuf.String())
		}
		if runErr != nil || hasLeak {
			if errBuf.Len() > 0 {
				fmt.Fprint(os.Stderr, errBuf.String())
			}
			if hasLeak {
				fmt.Fprintf(os.Stderr, "FAIL\t%s\t(Perceus RC leak detected)\n", dispDir)
			} else {
				fmt.Fprintf(os.Stderr, "FAIL\t%s\t%v\n", dispDir, runErr)
			}
			failedGroups++
			continue
		}
		totalTests += len(testFns)
		fmt.Printf("ok  \t%s\t%.3fs\t(%d tests, 0 leaks)\n", dispDir, elapsed.Seconds(), len(testFns))
	}

	if failedGroups > 0 {
		return 1
	}
	if totalTests == 0 {
		fmt.Fprintln(os.Stderr, "aionc test: no test_* or Test* functions found")
		return 1
	}
	return 0
}
