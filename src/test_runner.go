package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	testJobsFlag    int
	testReleaseFlag bool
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

type testGroupResult struct {
	dispDir  string
	diag     *Diagnostic
	errMsg   string
	stdout   string
	stderr   string
	hasLeak  bool
	failed   bool
	skipped  bool
	numTests int
	elapsed  time.Duration
}

func runSingleTestGroup(testFiles []string, depCerts []string, cSources []string, sharedCertCache string, verbose bool) testGroupResult {
	origDir := filepath.Dir(testFiles[0])
	dispDir := origDir
	if cwd, err := os.Getwd(); err == nil {
		if rel, err := filepath.Rel(cwd, origDir); err == nil {
			dispDir = rel
		}
	}
	res := testGroupResult{dispDir: dispDir}

	// Parse test files to discover test functions and package mode (main vs white-box pkg).
	var testFns []string
	isWhiteBox := false
	for _, tf := range testFiles {
		raw, err := os.ReadFile(tf)
		if err != nil {
			res.failed = true
			res.errMsg = fmt.Sprintf("FAIL\t%s\t%v\n", dispDir, err)
			return res
		}
		f, d := parseFile(tf, string(raw))
		if d != nil {
			res.failed = true
			res.diag = d
			return res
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
		res.skipped = true
		return res
	}
	sort.Strings(testFns)

	// Stage a synthetic package `main` directory containing the package (if white-box),
	// the test files, and a generated test harness `main()`.
	tmpParent, err := os.MkdirTemp("", "aion_test_*")
	if err != nil {
		res.failed = true
		res.errMsg = fmt.Sprintf("FAIL\t%s\t%v\n", dispDir, err)
		return res
	}
	defer os.RemoveAll(tmpParent)

	stageDir := filepath.Join(tmpParent, "main")
	if err := os.MkdirAll(stageDir, 0o755); err != nil {
		res.failed = true
		res.errMsg = fmt.Sprintf("FAIL\t%s\t%v\n", dispDir, err)
		return res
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

	// Auto-resolve & prove dependencies (reusing aion.mod cache or shared test-run cert cache).
	cacheDir := sharedCertCache
	if mod, ok := findAionMod(origDir); ok {
		cacheDir = filepath.Join(mod.Root, ".aion", "certs")
	}
	t0 := time.Now()
	allCerts, cleanCerts, dd, err := autoProveDepsWithCache(stageDir, depCerts, cacheDir)
	defer cleanCerts()
	if err != nil {
		res.failed = true
		res.errMsg = fmt.Sprintf("FAIL\t%s\t%v\n", dispDir, err)
		return res
	}
	if dd != nil {
		res.failed = true
		res.diag = dd
		return res
	}

	u, ld, err := loadUnit(stageDir, allCerts)
	if err != nil || ld != nil {
		res.failed = true
		if ld != nil {
			res.diag = ld
		} else {
			res.errMsg = fmt.Sprintf("FAIL\t%s\t%v\n", dispDir, err)
		}
		return res
	}
	// Normalize synthetic staging paths back to origDir so trace lines point to real
	// source directories and generated C is deterministic for content-addressed caching.
	u.File.Path = origDir
	for _, fn := range u.File.Funcs {
		if strings.HasPrefix(fn.File, stageDir) {
			fn.File = origDir + strings.TrimPrefix(fn.File, stageDir)
		}
	}
	if cd := checkFile(u.File); cd != nil {
		res.failed = true
		res.diag = cd
		return res
	}
	if _, pd := proveFile(u.File); pd != nil {
		res.failed = true
		res.diag = pd
		return res
	}

	testBin := filepath.Join(tmpParent, "test_bin")
	if runtime.GOOS == "windows" {
		testBin += ".exe"
	}
	if err := buildNative(u.File, testBin, cSources); err != nil {
		res.failed = true
		res.errMsg = fmt.Sprintf("FAIL\t%s\t%v\n", dispDir, err)
		return res
	}

	cmd := exec.Command(testBin)
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	runErr := cmd.Run()
	res.elapsed = time.Since(t0)
	res.stdout = outBuf.String()
	res.stderr = errBuf.String()
	res.hasLeak = strings.Contains(strings.ToLower(res.stderr), "leak")
	if runErr != nil || res.hasLeak {
		res.failed = true
		if res.hasLeak {
			res.errMsg = fmt.Sprintf("FAIL\t%s\t(Perceus RC leak detected)\n", dispDir)
		} else {
			res.errMsg = fmt.Sprintf("FAIL\t%s\t%v\n", dispDir, runErr)
		}
		return res
	}
	res.numTests = len(testFns)
	return res
}

func runTests(targets []string, depCerts []string, cSources []string, verbose bool, asJSON bool) int {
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

	// Default to fast -O0 compilation in `aionc test` unless `--release` was requested.
	prevDev := devBuildFlag
	if !testReleaseFlag {
		devBuildFlag = true
	}
	defer func() { devBuildFlag = prevDev }()

	workers := testJobsFlag
	if workers <= 0 {
		workers = runtime.NumCPU()
		if workers > 8 {
			workers = 8
		}
		if workers < 1 {
			workers = 1
		}
	}
	if workers > len(groups) {
		workers = len(groups)
	}

	sharedCertCache := ""
	if len(groups) > 1 {
		if sc, serr := os.MkdirTemp("", "aion_test_certs_*"); serr == nil {
			sharedCertCache = sc
			defer os.RemoveAll(sc)
		}
	}

	results := make([]testGroupResult, len(groups))
	if workers == 1 {
		for i, tf := range groups {
			results[i] = runSingleTestGroup(tf, depCerts, cSources, sharedCertCache, verbose)
		}
	} else {
		jobs := make(chan int, len(groups))
		for i := range groups {
			jobs <- i
		}
		close(jobs)
		var wg sync.WaitGroup
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for idx := range jobs {
					results[idx] = runSingleTestGroup(groups[idx], depCerts, cSources, sharedCertCache, verbose)
				}
			}()
		}
		wg.Wait()
	}

	failedGroups := 0
	totalTests := 0
	for _, r := range results {
		if r.skipped {
			continue
		}
		if verbose && len(r.stdout) > 0 {
			fmt.Print(r.stdout)
		}
		if r.failed {
			if r.diag != nil {
				printDiagnostic(*r.diag, asJSON)
			} else {
				if len(r.stderr) > 0 {
					fmt.Fprint(os.Stderr, r.stderr)
				}
				if r.errMsg != "" {
					fmt.Fprint(os.Stderr, r.errMsg)
				}
			}
			failedGroups++
			continue
		}
		totalTests += r.numTests
		fmt.Printf("ok  \t%s\t%.3fs\t(%d tests, 0 leaks)\n", r.dispDir, r.elapsed.Seconds(), r.numTests)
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
