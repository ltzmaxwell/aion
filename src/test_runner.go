package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const defaultTestTimeout = 5 * time.Minute

// testReportC is linked into every test program. Each test writes "B <n>" when it starts and
// "E <n>" when it and its threads are done, so the runner never has to trust the exit code.
const testReportC = `#if defined(__linux__) && !defined(_GNU_SOURCE)
#define _GNU_SOURCE 1
#endif
#include <dlfcn.h>
#include <fcntl.h>
#include <pthread.h>
#include <signal.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>

static int report_fd = -1;
static pid_t report_pid = 0, runner_pid = 0;
static pthread_mutex_t report_mu = PTHREAD_MUTEX_INITIALIZER;
static pthread_cond_t report_cv = PTHREAD_COND_INITIALIZER;
static int64_t live_threads = 0;

typedef struct { void* (*fn)(void*); void* arg; } ThreadStart;
typedef int (*CreateFn)(pthread_t*, const pthread_attr_t*, void* (*)(void*), void*);

#if defined(AION_SANITIZER) || defined(__SANITIZE_ADDRESS__) || defined(__SANITIZE_THREAD__)
#define AION_TEST_NO_PTHREAD_INTERPOSE 1
#elif defined(__has_feature)
#if __has_feature(address_sanitizer) || __has_feature(thread_sanitizer)
#define AION_TEST_NO_PTHREAD_INTERPOSE 1
#endif
#endif

#ifdef AION_TEST_NO_PTHREAD_INTERPOSE
// Under ASan/TSan, never interpose pthread_create (which conflicts with sanitizer interceptors
// on macOS); instead Aion's own thread spawn/exit hooks maintain live_threads cleanly.
static int real_create(pthread_t* t, const pthread_attr_t* a, void* (*fn)(void*), void* arg) {
    return pthread_create(t, a, fn, arg);
}

void aion_test_thread_enter(void) {
    pthread_mutex_lock(&report_mu);
    live_threads++;
    pthread_mutex_unlock(&report_mu);
}

void aion_test_thread_exit(void) {
    pthread_mutex_lock(&report_mu);
    if (live_threads > 0) live_threads--;
    pthread_cond_broadcast(&report_cv);
    pthread_mutex_unlock(&report_mu);
}
#else
void aion_test_thread_enter(void) {}
void aion_test_thread_exit(void) {}

static void* thread_main(void* raw) {
    ThreadStart s = *(ThreadStart*)raw;
    free(raw);
    void* r = s.fn(s.arg);
    pthread_mutex_lock(&report_mu);
    live_threads--;
    pthread_cond_broadcast(&report_cv);
    pthread_mutex_unlock(&report_mu);
    return r;
}

#if defined(__linux__)
// Under a sanitizer its own version must be used, or it fails on a thread it has not seen.
extern int __interceptor_pthread_create(pthread_t*, const pthread_attr_t*, void* (*)(void*), void*) __attribute__((weak));
#endif

static int real_create(pthread_t* t, const pthread_attr_t* a, void* (*fn)(void*), void* arg) {
    CreateFn real = NULL;
#if defined(__linux__)
    real = __interceptor_pthread_create;
#endif
    if (!real) *(void**)&real = dlsym(RTLD_NEXT, "pthread_create");
    if (!real) { fputs("aionc test: pthread_create not found\n", stderr); _exit(70); }
    return real(t, a, fn, arg);
}

// Stands in for the library call, so that the threads of a test can be counted.
int pthread_create(pthread_t* t, const pthread_attr_t* a, void* (*fn)(void*), void* arg) {
    ThreadStart* s = (ThreadStart*)malloc(sizeof *s);
    if (!s) return 12;
    s->fn = fn;
    s->arg = arg;
    pthread_mutex_lock(&report_mu);
    live_threads++;
    pthread_mutex_unlock(&report_mu);
    int rc = real_create(t, a, thread_main, s);
    if (rc != 0) {
        free(s);
        pthread_mutex_lock(&report_mu);
        live_threads--;
        pthread_mutex_unlock(&report_mu);
    }
    return rc;
}
#endif

static void* watch_runner(void* unused) {
    (void)unused;
    for (;;) {
        if (getppid() != runner_pid) { kill(-getpgrp(), SIGKILL); _exit(70); }
        usleep(200000);
    }
    return NULL;
}

static void report(const char* kind, int64_t n, const char* text) {
    char buf[1024];
    size_t len = (size_t)snprintf(buf, sizeof buf - 1, "%s %lld %s", kind, (long long)n, text);
    if (len > sizeof buf - 2) len = sizeof buf - 2;
    for (size_t i = 0; i < len; i++) if (buf[i] == '\n' || buf[i] == '\r') buf[i] = ' ';
    buf[len++] = '\n';
    if (getpid() != report_pid || write(report_fd, buf, len) != (ssize_t)len) {
        fputs("aionc test: cannot write the test report\n", stderr);
        _exit(70);
    }
}

// Same layout as AionStr in the program's own runtime.
typedef struct { const char* data; int64_t len; int32_t owned; } Str;

static char* copy_str(Str s) { return strndup(s.len > 0 ? s.data : "", s.len > 0 ? (size_t)s.len : 0); }

typedef struct FailedCtx { char* name; char* what; struct FailedCtx* next; } FailedCtx;
static FailedCtx* failed_ctxs = NULL;
static _Thread_local int64_t ctx_before[64];
static _Thread_local int ctx_depth = 0;

int64_t aion_test_ctx_enter(int64_t failed) {
    if (ctx_depth < 64) ctx_before[ctx_depth] = failed;
    ctx_depth++;
    return 0;
}

int64_t aion_test_ctx_leave(Str name, Str what, int64_t failed) {
    ctx_depth--;
    if (failed <= (ctx_depth < 64 ? ctx_before[ctx_depth] : 0)) return 0;
    FailedCtx* f = (FailedCtx*)malloc(sizeof *f);
    f->name = copy_str(name);
    f->what = copy_str(what);
    pthread_mutex_lock(&report_mu);
    f->next = failed_ctxs;
    failed_ctxs = f;
    pthread_mutex_unlock(&report_mu);
    return 0;
}

// The test asked whether this context failed, so its failures (and its subtests') are handled.
int64_t aion_test_ctx_seen(Str s) {
    char* name = copy_str(s);
    size_t n = strlen(name);
    pthread_mutex_lock(&report_mu);
    for (FailedCtx** p = &failed_ctxs; *p;) {
        FailedCtx* f = *p;
        if (strncmp(f->name, name, n) == 0 && (f->name[n] == 0 || f->name[n] == '/')) {
            *p = f->next;
            free(f->name); free(f->what); free(f);
        } else p = &f->next;
    }
    pthread_mutex_unlock(&report_mu);
    free(name);
    return 0;
}

int64_t aion_test_begin(int64_t n) {
    if (report_fd < 0) {
        const char* path = getenv("AION_TEST_REPORT");
        const char* parent = getenv("AION_TEST_PARENT");
        report_fd = path ? open(path, O_WRONLY | O_APPEND | O_CLOEXEC) : -1;
        if (report_fd < 0 || !parent) { fputs("aionc test: no test report file\n", stderr); _exit(70); }
        report_pid = getpid();
        runner_pid = (pid_t)atoll(parent);
        unsetenv("AION_TEST_REPORT");
        unsetenv("AION_TEST_PARENT");
        pthread_t w;
        if (real_create(&w, NULL, watch_runner, NULL) == 0) pthread_detach(w);
    }
    report("B", n, "");
    return 0;
}

int64_t aion_test_end(int64_t n) {
    pthread_mutex_lock(&report_mu);
    if (live_threads > 0) {
        pthread_mutex_unlock(&report_mu);
        report("T", n, "");
        pthread_mutex_lock(&report_mu);
    }
    while (live_threads > 0) pthread_cond_wait(&report_cv, &report_mu);
    FailedCtx* f = failed_ctxs;
    failed_ctxs = NULL;
    pthread_mutex_unlock(&report_mu);
    while (f) {
        FailedCtx* next = f->next;
        report("C", n, f->what);
        free(f->name); free(f->what); free(f);
        f = next;
    }
    report("E", n, "");
    return 0;
}
`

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
		matches, _ := packageSources(abs, true)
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
	dispDir     string
	diag        *Diagnostic
	errMsg      string // text form of a failure without a diagnostic
	stdout      string
	stderr      string
	unproven    string // why no other package can import this one, or ""
	failed      bool
	skipped     bool
	numTests    int
	ranTests    int
	cachedTests int
	proveHits   int
	proveMisses int
	passed      []string
	failures    []Diagnostic // failures seen while the tests ran
	cover       *CoverReport // populated when --cover / --cover-json is active
	elapsed     time.Duration
}

// testFn is one discovered test and where it was declared.
type testFn struct {
	name string
	file string
	span Span
}

func isTestName(name string) bool {
	return strings.HasPrefix(name, "test_") || strings.HasPrefix(name, "Test")
}

// checkTestSignature refuses a test the runner could not call, or whose result it would drop.
func checkTestSignature(file string, fn *FnDecl) *Diagnostic {
	why := ""
	switch {
	case fn.ExternABI != "" || fn.Ghost:
		why = "must be an ordinary function"
	case len(fn.TypeParams) > 0:
		why = "must not have type parameters"
	case len(fn.Params) > 0:
		why = "must not have parameters"
	case len(fn.RetTypes) > 0 || (fn.RetType.Name != "" && fn.RetType.Name != "void"):
		why = "must not return a value; use `assert(...)` to fail"
	default:
		return nil
	}
	return diagAt(file, fn.NameSpan, "E313_TEST_FAILED",
		fmt.Sprintf("test function %q %s (rename it if it is only a helper)", fn.Name, why))
}

// isMainProgram tells if the `package main` files of dir form one program. Separate scripts
// that each have a main do not, so a test next to them stands alone.
func isMainProgram(dir string) bool {
	files, _ := packageSources(dir, false)
	mains, n := 0, 0
	for _, p := range files {
		raw, err := os.ReadFile(p)
		if err != nil {
			return false
		}
		f, d := parseFile(p, string(raw))
		if d != nil || f.Package != "main" {
			return false
		}
		n++
		for _, fn := range f.Funcs {
			if fn.Recv == nil && fn.Name == "main" {
				mains++
			}
		}
	}
	return n > 0 && mains <= 1
}

// leaked tells if the runtime's own leak check ended the program; the program may print the word itself.
func leaked(r *testRun) bool {
	var exit *exec.ExitError
	return errors.As(r.err, &exit) && exit.ExitCode() == 99 &&
		strings.Contains("\n"+r.stderr, "\naion leak detected: ")
}

func runSingleTestGroup(testFiles []string, depCerts []string, cSources []string, sharedCertCache string, vpCfg *ViperConfig, pub ed25519.PublicKey, trCfg TestRunConfig) (res testGroupResult) {
	origDir := filepath.Dir(testFiles[0])
	dispDir := origDir
	if cwd, err := os.Getwd(); err == nil {
		if rel, err := filepath.Rel(cwd, origDir); err == nil {
			dispDir = rel
		}
	}
	res = testGroupResult{dispDir: dispDir}
	if testRunStopping() {
		res.failed = true
		res.errMsg = fmt.Sprintf("FAIL\t%s\tthe test run was interrupted\n", dispDir)
		return res
	}

	var tests []testFn
	// Tests see the files next to them, unless a `package main` test imports the package it tests.
	isWhiteBox := isMainProgram(origDir)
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
			if fn.Recv != nil || !isTestName(fn.Name) {
				continue
			}
			if sd := checkTestSignature(tf, fn); sd != nil {
				res.failed = true
				res.diag = sd
				return res
			}
			tests = append(tests, testFn{fn.Name, tf, fn.NameSpan})
		}
	}
	if len(tests) == 0 {
		res.skipped = true
		return res
	}
	sort.SliceStable(tests, func(i, j int) bool { return tests[i].name < tests[j].name })
	for i := 1; i < len(tests); i++ {
		if tests[i].name == tests[i-1].name {
			res.failed = true
			res.diag = diagAt(tests[i].file, tests[i].span, "E313_TEST_FAILED",
				fmt.Sprintf("test function %q is declared twice", tests[i].name))
			return res
		}
	}

	// The staged copy lies outside the module, and staging resolves imports through aion.lock:
	// check that lock here first.
	if d := lockGate(origDir); d != nil {
		res.failed = true
		res.diag = d
		return res
	}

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

	realPath := map[string]string{} // staged copy -> user's file
	if isWhiteBox {
		pkgFiles, err := packageSources(origDir, false)
		if err != nil {
			res.failed = true
			res.errMsg = fmt.Sprintf("FAIL\t%s\t%v\n", dispDir, err)
			return res
		}
		for _, pf := range pkgFiles {
			if err := stageTestSource(pf, filepath.Join(stageDir, filepath.Base(pf)), origDir); err != nil {
				res.failed = true
				res.errMsg = fmt.Sprintf("FAIL\t%s\t%v\n", dispDir, err)
				return res
			}
			realPath[filepath.Join(stageDir, filepath.Base(pf))] = pf
		}
	}
	for _, tf := range testFiles {
		// Avoid suffixing `_test.ao` so loadPackage includes it!
		dst := filepath.Join(stageDir, strings.TrimSuffix(filepath.Base(tf), ".ao")+"s.ao")
		if _, taken := realPath[dst]; taken {
			dst = strings.TrimSuffix(dst, ".ao") + "_.ao"
		}
		if err := stageTestSource(tf, dst, origDir); err != nil {
			res.failed = true
			res.errMsg = fmt.Sprintf("FAIL\t%s\t%v\n", dispDir, err)
			return res
		}
		realPath[dst] = tf
	}

	harnessPath := filepath.Join(stageDir, "zz_test_harness.ao")
	var harness bytes.Buffer
	harness.WriteString("package main\n\nfunc " + harnessMainName + "() {\n")
	for _, t := range tests {
		fmt.Fprintf(&harness, "    %s()\n", t.name)
	}
	harness.WriteString("}\n")
	if err := os.WriteFile(harnessPath, harness.Bytes(), 0o644); err != nil {
		res.failed = true
		res.errMsg = fmt.Sprintf("FAIL\t%s\t%v\n", dispDir, err)
		return res
	}
	// Positions in messages should name the user's files, not the staged copies.
	defer func() {
		if res.diag != nil {
			if real, ok := realPath[res.diag.File]; ok {
				res.diag.File = real
			}
			res.diag.Message = strings.ReplaceAll(res.diag.Message, ownMainName, "main")
		}
		res.errMsg = strings.ReplaceAll(res.errMsg, ownMainName, "main")
	}()

	// Auto-resolve & prove dependencies (reusing aion.mod cache or shared test-run cert cache).
	cacheDir := sharedCertCache
	strict := false
	if mod, ok := findAionMod(origDir); ok {
		cacheDir = filepath.Join(mod.Root, ".aion", "certs")
		strict = mod.StrictCaps
	}
	t0 := time.Now()
	allCerts, cleanCerts, dd, err := autoProveDepsKeyed(withCompilerConfig(context.Background(), trCfg.Compiler), stageDir, depCerts, cacheDir, vpCfg, nil, pub)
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

	u, ld, err := loadUnitTrusted(stageDir, allCerts, nil, DepTrust{PubKey: pub, Viper: vpCfg})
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
	harnessMain := swapMain(u.File)
	for _, fn := range u.File.Funcs {
		if real, ok := realPath[fn.File]; ok {
			fn.File = real
		} else if strings.HasPrefix(fn.File, stageDir) {
			fn.File = origDir + strings.TrimPrefix(fn.File, stageDir)
		}
	}
	grpCfg := trCfg.Compiler
	grpCfg.TestHooks = true
	if grpCfg.TSan {
		grpCfg.ForceAtomicRC = true
	}
	if trCfg.Cover || trCfg.CoverJSON {
		grpCfg.Cover = true
		grpCfg.NoProofOpt = true
		grpCfg.NoCache = true
	}
	if !trCfg.Release {
		grpCfg.DevBuild = true
	}
	if strict {
		grpCfg.StrictCaps = true
	}
	u.File.setCfg(grpCfg)
	if cd := checkAndLowerCaps(u.File, strict); cd != nil {
		res.failed = true
		res.diag = cd
		return res
	}
	incStore := openIncStoreWithCache(origDir, !grpCfg.NoCache)
	obs, pstats, pd := proveFileCtxWithCache(context.Background(), u.File, incStore, trCfg.Release)
	res.proveHits = pstats.Hits
	res.proveMisses = pstats.Misses
	if pd == nil {
		pd = settleNopanic(u.File, obs, vpCfg)
	}
	if pd != nil {
		res.failed = true
		res.diag = pd
		return res
	}

	if !isMainProgram(origDir) && (vpCfg == nil || !vpCfg.Enabled) {
		notInPkg := map[string]bool{filepath.Join(origDir, filepath.Base(harnessPath)): true}
		for _, tf := range testFiles {
			notInPkg[tf] = true
		}
		res.unproven = openPromises(u.File, obs, dispDir, notInPkg)
	}

	// M81: Definition-addressed affected-only test selection.
	// Partition tests into cached (unchanged transitive dependency graph) vs dirty.
	var cachedTests []testFn
	var dirtyTests []testFn
	var dirtyStmts []Stmt
	testKeys := map[string]string{}
	if incStore != nil && !grpCfg.NoCache && harnessMain != nil && len(harnessMain.Body) == len(tests) {
		dg := buildDefGraph(u.File)
		cc := os.Getenv("CC")
		if cc == "" {
			cc = "cc"
		}
		cfgSalt := fmt.Sprintf("%s|rel=%t|leaks=%s|cflags=%s|cc=%s",
			grpCfg.CacheSalt(), trCfg.Release,
			os.Getenv("AION_CHECK_LEAKS"), os.Getenv("CFLAGS"), fileFingerprint(cc))
		for _, cs := range cSources {
			cfgSalt += "|c:" + filepath.Base(cs)
			if raw, rerr := os.ReadFile(cs); rerr == nil {
				cfgSalt += ":" + hashBytes(raw)
			}
		}
		for i, tf := range tests {
			k := dg.TestKey(tf.name, cfgSalt)
			testKeys[tf.name] = k
			if _, hit := incStore.LookupTest(k); hit {
				cachedTests = append(cachedTests, tf)
			} else {
				dirtyTests = append(dirtyTests, tf)
				dirtyStmts = append(dirtyStmts, harnessMain.Body[i])
			}
		}
	} else {
		dirtyTests = tests
		if harnessMain != nil {
			dirtyStmts = harnessMain.Body
		}
	}

	res.numTests = len(tests)
	res.cachedTests = len(cachedTests)
	res.ranTests = len(dirtyTests)

	if len(dirtyTests) == 0 {
		res.elapsed = time.Since(t0)
		for _, ct := range cachedTests {
			res.passed = append(res.passed, ct.name)
		}
		return res
	}

	harnessMain.Body = dirtyStmts
	if err := addTestReports(u.File, harnessMain, len(dirtyTests)); err != nil {
		res.failed = true
		res.errMsg = fmt.Sprintf("FAIL\t%s\t%v\n", dispDir, err)
		return res
	}
	reportC := filepath.Join(tmpParent, "aion_test_report.c")
	if err := os.WriteFile(reportC, []byte(testReportC), 0o644); err != nil {
		res.failed = true
		res.errMsg = fmt.Sprintf("FAIL\t%s\t%v\n", dispDir, err)
		return res
	}

	testBin := filepath.Join(tmpParent, "test_bin")
	if runtime.GOOS == "windows" {
		testBin += ".exe"
	}
	if err := buildNative(u.File, testBin, append([]string{reportC}, cSources...)); err != nil {
		res.failed = true
		res.errMsg = fmt.Sprintf("FAIL\t%s\t%v\n", dispDir, err)
		return res
	}

	coverOut := ""
	if grpCfg.Cover {
		coverOut = filepath.Join(tmpParent, "cover.tsv")
	}
	run := runTestProgram(testBin, tmpParent, len(dirtyTests), trCfg.Timeout, coverOut, grpCfg.ASan)
	res.elapsed = time.Since(t0)
	if coverOut != "" {
		if rep, cerr := parseCoverTSV(coverOut, origDir); cerr == nil {
			res.cover = rep
		}
	}
	run.stderr = strings.ReplaceAll(run.stderr, ownMainName, "main")
	res.stdout, res.stderr = run.stdout, run.stderr
	res.failures = judgeTestRun(run, dirtyTests, dispDir, trCfg.Timeout)
	res.failed = len(res.failures) > 0
	for _, ct := range cachedTests {
		res.passed = append(res.passed, ct.name)
	}
	for i, dt := range dirtyTests {
		if run.finished[i] && len(run.failedChecks[i]) == 0 {
			res.passed = append(res.passed, dt.name)
		}
	}
	if !res.failed && incStore != nil && !grpCfg.NoCache {
		ms := res.elapsed.Milliseconds()
		for _, dt := range dirtyTests {
			if k := testKeys[dt.name]; k != "" {
				incStore.PutTest(k, &CachedTestEntry{
					Fn:        dt.name,
					Pkg:       dispDir,
					Status:    "pass",
					Leaks:     0,
					ElapsedMs: ms,
				})
			}
		}
	}
	return res
}

// openPromises says which promises keep a package from being imported: the ones its own
// functions leave to a run-time test. Test files are not part of the package, and a
// generic copy may be one that only a test asked for.
func openPromises(f *File, obs []Obligation, dispDir string, notInPkg map[string]bool) string {
	inPkg := map[string]string{}
	for _, fn := range f.Funcs {
		if !fn.Imported && fn.Template == nil && !notInPkg[fn.File] {
			inPkg[fn.Name] = fn.File
		}
	}
	var first string
	n := 0
	for _, ob := range obs {
		if file, ok := inPkg[ob.Fn]; ok && ob.Status != "proven" {
			if n++; n == 1 {
				first = fmt.Sprintf("%s:%d: %s of %s", filepath.Join(dispDir, filepath.Base(file)), ob.Line, ob.Kind, ob.Fn)
			}
		}
	}
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("another package cannot import %s without --viper, since the built-in prover leaves %d of its promises open (first: %s)", dispDir, n, first)
}

// The generated entry point has its own name while the program is loaded, since
// the package may have a `main` too. swapMain then makes it the real one.
const (
	harnessMainName = "aion_test_main"
	ownMainName     = "main__prog"
)

// swapMain renames the package's own main, with every use of it, and turns the
// generated entry point into `main`. It returns that entry point.
func swapMain(f *File) *FnDecl {
	var harness, own *FnDecl
	for _, fn := range f.Funcs {
		if fn.Recv == nil && !fn.Imported {
			switch fn.Name {
			case harnessMainName:
				harness = fn
			case "main":
				own = fn
			}
		}
	}
	if own != nil {
		own.Name = ownMainName
		for _, fn := range f.Funcs {
			if !fn.Imported {
				uses := &nameResolver{visit: func(p *string) {
					if *p == "main" { // a variable or a field of that name is not the function
						*p = ownMainName
					}
				}}
				uses.fn(fn)
			}
		}
	}
	if harness != nil {
		harness.Name = "main"
	}
	return harness
}

func stageTestSource(from, to, origDir string) error {
	raw, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	return os.WriteFile(to, []byte(rewriteTestSource(string(raw), origDir)), 0o644)
}

// addTestReports makes the checked program report each test and each failed std/testing context.
// It runs after checking, so the tests may still use --strict-caps, which bans extern calls.
func addTestReports(f *File, harnessMain *FnDecl, n int) error {
	if harnessMain == nil || len(harnessMain.Body) != n {
		return errors.New("internal error: the generated test program lost a test")
	}
	tmpl, d := parseFile("aion_test_report.ao", `package main
extern "C" func aion_test_begin(n i64) i64
extern "C" func aion_test_end(n i64) i64
extern "C" func aion_test_ctx_enter(failed i64) i64
extern "C" func aion_test_ctx_leave(name str, what str, failed i64) i64
extern "C" func aion_test_ctx_seen(name str) i64
func enter(t TestCtx) { _ = aion_test_ctx_enter(t.failed_n) }
func leave(t TestCtx) {
    if len(t.failures) > 0 {
        _ = aion_test_ctx_leave(t.name, t.failures[len(t.failures) - 1], t.failed_n)
    } else {
        _ = aion_test_ctx_leave(t.name, t.name, t.failed_n)
    }
}
func seen(t TestCtx) { _ = aion_test_ctx_seen(t.name) }
`)
	if d != nil {
		return errors.New(d.Error())
	}
	parts := map[string][]Stmt{}
	for _, fn := range tmpl.Funcs {
		if fn.ExternABI != "" {
			f.Funcs = append(f.Funcs, fn)
		} else {
			parts[fn.Name] = fn.Body
		}
	}
	call := func(name string, i int, at Span) Stmt {
		return &ExprStmt{Span: at, Expr: &CallExpr{Callee: name, Span: at,
			Args: []CallArg{{Expr: &IntLitExpr{Val: int64(i), Span: at}}}}}
	}
	var body []Stmt
	for i, st := range harnessMain.Body {
		body = append(body, call("aion_test_begin", i, st.StmtSpan()), st, call("aion_test_end", i, st.StmtSpan()))
	}
	harnessMain.Body = body

	ctxDir, _ := filepath.Abs(resolveImportDir(filepath.Dir(f.Path), "std/testing"))
	for _, fn := range f.Funcs {
		if fn.Recv == nil || plainTypeName(fn.Recv.Type.Name) != "TestCtx" || fn.Recv.Name != "t" || fn.File == "" {
			continue
		}
		if dir, _ := filepath.Abs(filepath.Dir(fn.File)); dir != ctxDir && !(fn.Imported && filepath.Base(dir) == "testing") {
			continue
		}
		name := fn.Name[strings.LastIndex(fn.Name, ".")+1:]
		switch {
		case name == "Failed":
			fn.Body = append(append([]Stmt{}, parts["seen"]...), fn.Body...)
		case fn.Recv.Mode == ModeMut:
			fn.Body = append(append([]Stmt{}, parts["enter"]...), beforeReturns(fn.Body, parts["leave"])...)
		}
	}
	lowerMeaningPreserveProven(f)
	return nil
}

// beforeReturns adds extra where the body can be left: before every return and at its end.
func beforeReturns(body, extra []Stmt) []Stmt {
	out := leaveBeforeReturn(body, extra)
	if len(body) > 0 {
		if _, ok := body[len(body)-1].(*ReturnStmt); ok {
			return out
		}
	}
	return append(out, extra...)
}

func leaveBeforeReturn(body, extra []Stmt) []Stmt {
	var out []Stmt
	for _, st := range body {
		switch s := st.(type) {
		case *ReturnStmt:
			out = append(out, extra...)
		case *IfStmt:
			s.Then, s.Else = leaveBeforeReturn(s.Then, extra), leaveBeforeReturn(s.Else, extra)
		case *WhileStmt:
			s.Body = leaveBeforeReturn(s.Body, extra)
		}
		out = append(out, st)
	}
	return out
}

// testRun is what one test program did.
type testRun struct {
	started, finished []bool
	waiting           []bool     // the test returned, but a thread it started is still running
	failedChecks      [][]string // per test: failures of std/testing contexts nobody looked at
	current           int        // test running when the program ended, or -1
	timedOut, stopped bool
	err               error
	stdout, stderr    string
}

// runTestProgram runs bin in its own process group and follows its report file.
func runTestProgram(bin, dir string, n int, timeout time.Duration, coverOut string, asan bool) *testRun {
	r := &testRun{started: make([]bool, n), finished: make([]bool, n), waiting: make([]bool, n),
		failedChecks: make([][]string, n), current: -1}
	var files [3]*os.File
	for i, name := range []string{"stdout", "stderr", "report"} {
		f, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			r.err = err
			return r
		}
		defer f.Close()
		files[i] = f
	}
	cmd := exec.Command(bin)
	cmd.Stdout, cmd.Stderr = files[0], files[1]
	cmd.Env = append(os.Environ(), "AION_TEST_REPORT="+files[2].Name(), "AION_TEST_PARENT="+strconv.Itoa(os.Getpid()))
	if coverOut != "" {
		cmd.Env = append(cmd.Env, "AION_COVER_OUT="+coverOut)
	}
	if asan {
		// Default detect_leaks=0 on Linux ASan (Aion already enforces exact Perceus RC leak checks),
		// while preserving any caller-supplied ASAN_OPTIONS override.
		if _, has := os.LookupEnv("ASAN_OPTIONS"); !has {
			cmd.Env = append(cmd.Env, "ASAN_OPTIONS=detect_leaks=0")
		}
	}
	ownProcessGroup(cmd)
	if err := testGroupStart(cmd); err != nil {
		r.err = err
		return r
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	seen, inTest := 0, false
	stepStart := time.Now()
	for running := true; running; {
		select {
		case r.err = <-done:
			running = false
		case <-tick.C:
		}
		if text, _ := os.ReadFile(files[2].Name()); len(text) > seen {
			seen = len(text)
			inTest = !bytes.HasPrefix(text[bytes.LastIndexByte(text[:seen-1], '\n')+1:], []byte("E "))
			stepStart = time.Now()
		}
		limit := timeout
		if !inTest {
			limit += time.Minute // a loaded machine can be slow to start a new program
		}
		if running && timeout > 0 && time.Since(stepStart) > limit {
			r.timedOut = true
			killProcessGroup(cmd.Process.Pid)
			r.err = <-done
			running = false
		}
	}
	r.stopped = testGroupEnd(cmd)
	raw, _ := os.ReadFile(files[2].Name())
	r.read(string(raw))
	out, _ := os.ReadFile(files[0].Name())
	errOut, _ := os.ReadFile(files[1].Name())
	r.stdout, r.stderr = string(out), string(errOut)
	return r
}

func (r *testRun) read(report string) {
	for _, line := range strings.Split(report, "\n") {
		parts := strings.SplitN(line, " ", 3)
		if len(parts) < 3 {
			continue
		}
		i, err := strconv.Atoi(parts[1])
		if err != nil || i < 0 || i >= len(r.started) {
			continue
		}
		switch parts[0] {
		case "B":
			r.started[i] = true
			r.current = i
		case "T":
			r.waiting[i] = true
		case "C":
			r.failedChecks[i] = append(r.failedChecks[i], parts[2])
		case "E":
			r.finished[i] = r.started[i]
			r.current = -1
		}
	}
}

// judgeTestRun lists every reason why the run is not a pass; an empty list means all tests finished.
func judgeTestRun(r *testRun, tests []testFn, dispDir string, timeout time.Duration) []Diagnostic {
	var out []Diagnostic
	add := func(t testFn, format string, args ...any) {
		out = append(out, Diagnostic{ErrorCode: "E313_TEST_FAILED", File: t.file, Span: t.span, Message: fmt.Sprintf(format, args...)})
	}
	for i, t := range tests {
		for _, what := range r.failedChecks[i] {
			add(t, "%s: failed check %s", t.name, what)
		}
	}
	var notRun []string
	for i, t := range tests {
		if !r.started[i] {
			notRun = append(notRun, t.name)
		}
	}
	suite := testFn{name: "the test program", file: tests[0].file, span: Span{Line: 1, Col: 1}}
	if r.current >= 0 {
		suite = tests[r.current]
	}
	threads := ""
	if r.current >= 0 && r.waiting[r.current] {
		threads = " while waiting for a thread it started and did not join"
	}
	switch {
	case r.stopped:
		add(suite, "%s: the test run was interrupted", suite.name)
	case r.timedOut:
		add(suite, "%s: stopped after the time limit of %s%s", suite.name, timeout, threads)
	case leaked(r):
		add(suite, "(Perceus RC leak detected)")
	case r.err != nil:
		add(suite, "%s: %v%s", suite.name, r.err, threads)
	case r.current >= 0:
		add(suite, "%s: the program ended before the test finished", suite.name)
	case len(notRun) > 0:
		add(suite, "the program ended before all tests ran")
	}
	if len(out) > 0 && len(notRun) > 0 {
		out[len(out)-1].Message += fmt.Sprintf(" (not run: %s)", strings.Join(notRun, ", "))
	}
	return out
}

// testGroups are the process groups to stop when the runner itself is stopped.
var testGroups = struct {
	sync.Mutex
	pids     map[int]bool
	stopping bool
}{pids: map[int]bool{}}

func testGroupStart(cmd *exec.Cmd) error {
	testGroups.Lock()
	defer testGroups.Unlock()
	if testGroups.stopping {
		return errors.New("the test run was interrupted")
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	testGroups.pids[cmd.Process.Pid] = true
	return nil
}

// testGroupEnd stops whatever the finished test left running, and tells if the run was interrupted.
func testGroupEnd(cmd *exec.Cmd) bool {
	killProcessGroup(cmd.Process.Pid)
	testGroups.Lock()
	defer testGroups.Unlock()
	delete(testGroups.pids, cmd.Process.Pid)
	return testGroups.stopping
}

func testRunStopping() bool {
	testGroups.Lock()
	defer testGroups.Unlock()
	return testGroups.stopping
}

func stopTestGroups() {
	testGroups.Lock()
	defer testGroups.Unlock()
	testGroups.stopping = true
	for pid := range testGroups.pids {
		killProcessGroup(pid)
	}
}

// takeTimeoutFlag removes `--timeout D` from the targets; D is "90s", "2m", or whole seconds.
func takeTimeoutFlag(targets []string, cur time.Duration) ([]string, time.Duration, error) {
	var rest []string
	outTimeout := cur
	for i := 0; i < len(targets); i++ {
		val, ok := strings.CutPrefix(targets[i], "--timeout=")
		if !ok {
			if targets[i] != "--timeout" {
				rest = append(rest, targets[i])
				continue
			}
			if i++; i == len(targets) {
				return nil, cur, errors.New("aionc test: --timeout needs a value such as 30s or 2m (0 means no limit)")
			}
			val = targets[i]
		}
		d, err := time.ParseDuration(val)
		if secs, serr := strconv.Atoi(val); serr == nil {
			d, err = time.Duration(secs)*time.Second, nil
		}
		if err != nil || d < 0 {
			return nil, cur, fmt.Errorf("aionc test: invalid --timeout %q; use for example 30s or 2m (0 means no limit)", val)
		}
		outTimeout = d
	}
	return rest, outTimeout, nil
}

func runTests(targets []string, depCerts []string, cSources []string, verbose bool, asJSON bool) int {
	return runTestsWithConfig(targets, depCerts, cSources, verbose, asJSON, nil, nil, defaultTestRunConfig())
}

// runTestsWith is runTests with a Viper configuration for what the built-in prover cannot settle.
func runTestsWith(targets []string, depCerts []string, cSources []string, verbose bool, asJSON bool, vpCfg *ViperConfig, pub ed25519.PublicKey) int {
	return runTestsWithConfig(targets, depCerts, cSources, verbose, asJSON, vpCfg, pub, defaultTestRunConfig())
}

func runTestsWithConfig(targets []string, depCerts []string, cSources []string, verbose bool, asJSON bool, vpCfg *ViperConfig, pub ed25519.PublicKey, trCfg TestRunConfig) int {
	tAll := time.Now()
	var err error
	targets, trCfg.Timeout, err = takeTimeoutFlag(targets, trCfg.Timeout)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	if len(targets) == 0 {
		targets = []string{"./..."}
	}
	stop := make(chan os.Signal, 1)
	notifyStop(stop)
	defer signal.Stop(stop)
	runDone := make(chan struct{})
	defer close(runDone)
	go func() {
		select {
		case <-stop:
			stopTestGroups()
		case <-runDone:
		}
	}()
	groups, err := discoverTestGroups(targets)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	if len(groups) == 0 {
		fmt.Fprintln(os.Stderr, "aionc test: no *_test.ao files found")
		return 1
	}

	workers := trCfg.Jobs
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
			results[i] = runSingleTestGroup(tf, depCerts, cSources, sharedCertCache, vpCfg, pub, trCfg)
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
					results[idx] = runSingleTestGroup(groups[idx], depCerts, cSources, sharedCertCache, vpCfg, pub, trCfg)
				}
			}()
		}
		wg.Wait()
	}

	failedGroups := 0
	totalTests := 0
	totalRan := 0
	totalCached := 0
	totalProveHits := 0
	totalProveMisses := 0
	for _, r := range results {
		totalProveHits += r.proveHits
		totalProveMisses += r.proveMisses
		if r.skipped {
			fmt.Fprintf(os.Stderr, "?   \t%s\t(no test_* or Test* functions)\n", r.dispDir)
			continue
		}
		if verbose {
			text := os.Stdout
			if asJSON {
				text = os.Stderr // stdout carries only JSON
			}
			fmt.Fprint(text, r.stdout)
			for _, name := range r.passed {
				fmt.Fprintf(text, "--- PASS: %s\n", name)
			}
		}
		if r.failed {
			switch {
			case r.diag != nil:
				printDiagnostic(*r.diag, asJSON)
			case asJSON:
				for _, d := range r.failures {
					if out := strings.TrimSpace(r.stderr); out != "" {
						d.Message += "\n" + out
					}
					printDiagnostic(d, true)
				}
				if r.errMsg != "" {
					msg := strings.TrimSpace(strings.TrimPrefix(r.errMsg, "FAIL\t"+r.dispDir+"\t"))
					printDiagnostic(Diagnostic{ErrorCode: "E313_TEST_FAILED", File: r.dispDir, Span: Span{Line: 1, Col: 1}, Message: msg}, true)
				}
				if (trCfg.CoverJSON || trCfg.Cover) && r.cover != nil {
					b, _ := json.Marshal(map[string]any{"status": "fail", "dir": r.dispDir, "coverage": r.cover})
					fmt.Println(string(b))
				}
			default:
				fmt.Fprint(os.Stderr, r.stderr, r.errMsg)
				for _, d := range r.failures {
					fmt.Fprintf(os.Stderr, "FAIL\t%s\t%s\n", r.dispDir, d.Message)
				}
				if trCfg.CoverJSON && r.cover != nil {
					b, _ := json.Marshal(map[string]any{"status": "fail", "dir": r.dispDir, "coverage": r.cover})
					fmt.Println(string(b))
				} else if trCfg.Cover && r.cover != nil {
					fmt.Fprintf(os.Stderr, "coverage: %.1f%% of statements (%d/%d)\n", r.cover.Percent, r.cover.CoveredLines, r.cover.TotalLines)
				}
			}
			failedGroups++
			continue
		}
		if r.unproven != "" {
			fmt.Fprintf(os.Stderr, "warning: %s\n", r.unproven)
		}
		totalTests += r.numTests
		totalRan += r.ranTests
		totalCached += r.cachedTests
		if asJSON || trCfg.CoverJSON {
			obj := map[string]any{"status": "ok", "dir": r.dispDir, "tests": r.numTests, "cached": r.cachedTests, "seconds": r.elapsed.Seconds()}
			if r.cover != nil {
				obj["coverage"] = r.cover
			}
			b, _ := json.Marshal(obj)
			fmt.Println(string(b))
			continue
		}
		covSuffix := ""
		if r.cover != nil {
			covSuffix = fmt.Sprintf(", coverage: %.1f%% (%d/%d)", r.cover.Percent, r.cover.CoveredLines, r.cover.TotalLines)
		}
		if r.cachedTests == r.numTests && r.numTests > 0 {
			fmt.Printf("ok  \t%s\t%.3fs\t(cached: %d tests, 0 leaks%s)\n", r.dispDir, r.elapsed.Seconds(), r.numTests, covSuffix)
		} else if r.cachedTests > 0 {
			fmt.Printf("ok  \t%s\t%.3fs\t(%d ran, %d cached, 0 leaks%s)\n", r.dispDir, r.elapsed.Seconds(), r.ranTests, r.cachedTests, covSuffix)
		} else {
			fmt.Printf("ok  \t%s\t%.3fs\t(%d tests, 0 leaks%s)\n", r.dispDir, r.elapsed.Seconds(), r.numTests, covSuffix)
		}
		if r.cover != nil {
			for _, fnr := range r.cover.Funcs {
				fmt.Printf("    %s:%s\t%.1f%% (%d/%d)\n", fnr.File, fnr.Func, fnr.Percent, fnr.CoveredLines, fnr.TotalLines)
			}
		}
	}
	if trCfg.Stats {
		fmt.Fprintf(os.Stderr, "stats: pkgs=%d jobs=%d tests_ran=%d tests_cached=%d prove_hits=%d prove_misses=%d elapsed=%.3fs\n",
			len(groups), workers, totalRan, totalCached, totalProveHits, totalProveMisses, time.Since(tAll).Seconds())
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
