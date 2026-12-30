package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// mangleIdent writes a dotted name as one C identifier. A name that already holds "__" is
// escaped, so a function `A__m` and a method `A.m` stay apart.
func mangleIdent(name string) string {
	if strings.Contains(name, "__") {
		return "u_" + strings.NewReplacer("_", "_1", ".", "_2").Replace(name)
	}
	return strings.ReplaceAll(name, ".", "__")
}

type rcTemp struct {
	name string
	ty   string
}

type cscope struct {
	vars         map[string]*cvar
	ownedRC      []rcTemp // managed RC locals (str, slice:*, map:*, enum:*, ref:*, iface:*, fn:*, chan:*, mutex:*) released at exit
	cleanupLines []string // LIFO cleanup statements (e.g. mutex unlocks) run on scope exit, break, continue, return
}

type ctrlTarget struct {
	scopeIdx int
	label    string
	used     bool
}

// cgen lowers checked Aion to C11.
type cgen struct {
	mainPath, root string            // main source file; folder its traces are relative to
	traceFiles     map[string]string // absolute source path -> name in traces
	sandbox        *SandboxPolicy    // the unit's sandbox policy, nil outside sandbox mode
	cfg            CompilerConfig    // per-invocation compiler/codegen flags
	structs        map[string]*StructDecl
	keyCmps        map[string]bool // structs with a written key order, see keyCmp
	eqs            map[string]bool // structs with a written `==`, see structEq
	eqFns          bytes.Buffer    // the C functions for it
	enums          map[string]*EnumDecl
	ifaces         map[string]*InterfaceDecl
	ifaceList      []*InterfaceDecl
	funcs          map[string]*FnDecl
	buf            *bytes.Buffer
	fn             *FnDecl
	scopes         []*cscope
	usePre         bool
	inEnsures      bool
	traceActive    bool
	curStmtSpan    Span
	err            error
	stmtPre        bytes.Buffer
	stmtTemps      []rcTemp
	tempSeq        int
	breakTargets   []*ctrlTarget
	contTargets    []*ctrlTarget
	defers         []deferSite
	deferList      bool // some defer is in a loop: registrations go on a run-time list
	deferOpen      int  // defers before this index may be registered at the current point
	inDefer        bool
	closID         map[*FnLitExpr]int
	cnames         map[string]int   // times each name was declared in the C function being emitted
	paramVars      map[string]*cvar // parameters of the function being emitted
	alwaysGhost    map[string]bool
	refCaptured     map[string]bool // variables a closure of this function holds by reference
	localNames      map[string]bool // every parameter and local of the function
	pins            map[Expr]cval   // operands already evaluated in source order
	usesConcurrency bool            // true if unit uses Spawn/Chan/Mutex/threads
	cowKnownUnique  map[string]bool // slice vars provably unique (rc==1, non-null, non-mmap) at current point
	pureRefReaders  map[string]bool // free functions provably read-only over Ref[T] (Phase 4b)
	fxMemo         map[Expr]cfx    // per function
	ioFns          map[string]bool // functions that do I/O, locking or an unknown call
	wrFns          map[string]bool // functions that may change memory reached through a Ref
	preSnapshotRCs []rcTemp
	elisions       *ProofElisions
	meaning        *Meaning
	rules          *rulePlan
	fnRules        *fnRules        // plan of the function being emitted; nil where no rule is checked
	cover          *coverCollector // Track 8a statement-line coverage instrumentation
	multiTU        bool            // Track 4A-lite: external linkage for Aion functions across .o TUs
	deepRule       map[string]bool // memo of holdsRule
	lent           []string        // checks to run after the C call being emitted
	arounds        *[]around       // when set, collects the structs a `mut` place goes through
	inRequires     bool
	cabiSafePre    bool // true when emitting non-aborting C ABI ingress `requires` checks
}

func (g *cgen) exprUsesGhost(e Expr) bool {
	return exprHasGhostRef(e, g.funcs, g.ghostNames())
}

func isProofStmtCall(callee string) bool {
	return callee == "proof_assert" || callee == "unfold" || callee == "fold"
}

func (g *cgen) isErasedGhostStmt(st Stmt) bool {
	switch s := st.(type) {
	case *GhostBlockStmt:
		return true
	case *VarDeclStmt:
		return s.Ghost
	case *AssignStmt:
		return g.isGhostVar(s.Name)
	case *FieldAssignStmt:
		return g.isGhostVar(s.Base)
	case *IndexAssignStmt:
		return g.isGhostVar(s.Base)
	case *ExprStmt:
		if ce, ok := s.Expr.(*CallExpr); ok {
			if fn := g.funcs[ce.Callee]; fn != nil {
				return fn.Ghost
			}
			return isProofStmtCall(ce.Callee)
		}
	}
	return false
}

func buildNative(f *File, outBin string, cSources []string) error {
	return buildNativeCtx(context.Background(), f, outBin, cSources)
}

func findCCompiler() (string, error) {
	if envCC := strings.TrimSpace(os.Getenv("CC")); envCC != "" {
		if p, err := exec.LookPath(envCC); err == nil {
			return p, nil
		}
		return envCC, nil
	}
	for _, cand := range []string{"clang", "/usr/bin/clang", "cc", "gcc"} {
		if p, err := exec.LookPath(cand); err == nil {
			return p, nil
		}
	}
	return "", fmt.Errorf("no C compiler found (tried $CC, clang, cc, gcc)")
}

func buildNativeCtx(ctx context.Context, f *File, outBin string, cSources []string) error {
	// The commands refuse this with a better message; no other route may build it either.
	if d := refuseNopanic(f); d != nil {
		return *d
	}
	if name := unjudgedNopanic(f); name != "" {
		return fmt.Errorf("%q is `nopanic`, but the prover has not looked at it", name)
	}
	cc, err := findCCompiler()
	if err != nil {
		return err
	}
	cfg := f.cfg()
	if cfg.ASan && cfg.TSan {
		return fmt.Errorf("--asan and --tsan cannot be enabled simultaneously")
	}
	flags := []string{"-O2", "-std=c11", "-ffp-contract=off"}
	var linkFlags []string
	if cfg.ASan {
		flags = []string{"-g", "-O1", "-std=c11", "-ffp-contract=off", "-fsanitize=address,undefined", "-fno-sanitize-recover=undefined", "-fno-omit-frame-pointer", "-DAION_SANITIZER=1"}
		linkFlags = append(linkFlags, "-fsanitize=address,undefined")
	} else if cfg.TSan {
		flags = []string{"-g", "-O1", "-std=c11", "-ffp-contract=off", "-fsanitize=thread", "-fno-omit-frame-pointer", "-DAION_SANITIZER=1"}
		linkFlags = append(linkFlags, "-fsanitize=thread")
	} else if cfg.DebugInfo {
		flags = []string{"-g", "-O0", "-std=c11", "-ffp-contract=off"}
	} else if devBuildFor(f) {
		flags = []string{"-O0", "-std=c11", "-ffp-contract=off"}
	}
	if cfg.TestHooks {
		flags = append(flags, "-DAION_TEST_HOOKS=1")
	}
	if strings.Contains(filepath.Base(cc), "clang") {
		flags = append(flags, "-Wno-parentheses-equality")
	}
	if runtime.GOOS != "darwin" {
		linkFlags = append(linkFlags, "-lm", "-lpthread")
	}

	// Resolve persistent cache root (used for build cache, runtime PCH, and dev separate .o cache).
	hintPath := ""
	if f != nil {
		hintPath = f.Path
	}
	storeRoot := ""
	if !cfg.NoCache && !cfg.DebugInfo && !cfg.RCStats && (f == nil || f.Sandbox == nil) {
		storeRoot = resolveCacheRoot(hintPath)
	}

	// Track 4A-lite: Dev separate .o compilation (runtime_<profile>.o + cached per-std .o + user .o).
	// Release builds (--release), --viper-opt, --sim, sandboxed builds, Metal, and -g remain single-file.
	if canSeparateBuild(f, cc, storeRoot) {
		used, _, sepErr := buildNativeSeparate(ctx, f, outBin, cSources, cc, flags, linkFlags, storeRoot)
		if sepErr != nil {
			return sepErr
		}
		if used {
			return nil
		}
	}

	prelude, body, err := genCSplit(f)
	if err != nil {
		return err
	}
	src := prelude + body
	useMetal := runtime.GOOS == "darwin" && cfg.TargetMetal
	if runtime.GOOS == "darwin" && (strings.Contains(body, "aion_cap_gpu_") || useMetal) {
		flags = append(flags, "-DAION_USE_ACCELERATE=1")
		linkFlags = append(linkFlags, "-framework", "Accelerate")
	}
	if useMetal {
		flags = append(flags, "-DAION_USE_METAL=1")
		linkFlags = append(linkFlags, "-framework", "Metal", "-framework", "Foundation")
	}
	if fileUsesSqlite(f) {
		if cfg.SimMode {
			return fmt.Errorf("std/sqlite is not supported in --sim mode")
		}
		linkFlags = append(linkFlags, "-lsqlite3")
	}
	if strings.Contains(body, "aion_tls_sys_") {
		if cfg.SimMode {
			return fmt.Errorf("std/tls/sys (OpenSSL) is not supported in deterministic --sim mode")
		}
		sslCfg, sslErr := resolveOpenSSLConfig()
		if sslErr != nil {
			return sslErr
		}
		flags = append(flags, sslCfg.CFlags...)
		linkFlags = append(linkFlags, sslCfg.LDFlags...)
	}

	// Content-addressed native build cache under `AION_CACHE_DIR` or `<UserCacheDir>/aion/build`,
	// never in the project (resolveCacheRoot). Always bypassed in sandbox mode or debug (-g) builds,
	// and for --c-src.
	cachePath := ""
	if storeRoot != "" && len(cSources) == 0 {
		cacheRoot := strings.TrimSpace(os.Getenv("AION_CACHE_DIR"))
		if cacheRoot == "" {
			cacheRoot = filepath.Join(storeRoot, "build")
		}
		h := sha256.New()
		h.Write([]byte("aion-build-v2\x00"))
		ccResolved, _ := exec.LookPath(cc)
		if ccResolved == "" {
			ccResolved = cc
		}
		h.Write([]byte(ccResolved + "\x00"))
		if st, serr := os.Stat(ccResolved); serr == nil {
			fmt.Fprintf(h, "%d:%d\x00", st.Size(), st.ModTime().UnixNano())
			// Hash small CC wrapper scripts (e.g. scripts/cc_san.sh) so sanitizer wrappers never collide.
			if st.Size() > 0 && st.Size() < 65536 {
				if scriptBytes, rerr := os.ReadFile(ccResolved); rerr == nil {
					h.Write(scriptBytes)
					h.Write([]byte{0})
				}
			}
		}
		h.Write([]byte(strings.Join(flags, " ") + "\x00"))
		h.Write([]byte(strings.Join(linkFlags, " ") + "\x00"))
		h.Write([]byte(cfg.CacheSalt() + "\x00"))
		h.Write([]byte(src))
		key := hex.EncodeToString(h.Sum(nil))[:24]
		cachePath = filepath.Join(cacheRoot, key+".bin")
		if raw, rerr := os.ReadFile(cachePath); rerr == nil && len(raw) > 0 {
			if werr := writeFileAtomic(outBin, raw, 0o755); werr == nil {
				return nil
			}
		}
	}

	// Content-addressed Clang Precompiled Header (PCH) for the C11 runtime prelude so
	// clang parses only the small generated user body instead of ~160 KB of runtime headers.
	pchPath := ""
	cInput := src
	if storeRoot != "" {
		if p, perr := ensureRuntimePCH(ctx, cc, flags, prelude, storeRoot); perr == nil && p != "" {
			pchPath = p
			cInput = body
		}
	}

	ccTmpDir, err := os.MkdirTemp("", "aion_cc_*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(ccTmpDir)

	tmpC := filepath.Join(ccTmpDir, "prog.c")
	if err := os.WriteFile(tmpC, []byte(cInput), 0o600); err != nil {
		return err
	}

	var extraObjs []string
	if useMetal {
		tmpM := filepath.Join(ccTmpDir, "metal.m")
		tmpO := filepath.Join(ccTmpDir, "metal.o")
		if err := os.WriteFile(tmpM, []byte(aionMetalObjCRuntime), 0o600); err != nil {
			return err
		}
		mout, merr := exec.CommandContext(ctx, cc, "-O2", "-fobjc-arc", "-c", tmpM, "-o", tmpO).CombinedOutput()
		if merr != nil {
			return fmt.Errorf("metal runtime compile failed: %v\n%s", merr, string(mout))
		}
		extraObjs = append(extraObjs, tmpO)
	}

	if cfg.DebugInfo && runtime.GOOS == "darwin" {
		// On macOS, DWARF lives in .o files until dsymutil collects them into <outBin>.dSYM.
		// Compile to an explicit .o inside ccTmpDir, link, and run dsymutil before cleanup.
		tmpO := filepath.Join(ccTmpDir, "prog.o")
		cArgs := append(append([]string{}, flags...), "-c", tmpC, "-o", tmpO)
		if cout, cerr := exec.CommandContext(ctx, cc, cArgs...).CombinedOutput(); cerr != nil {
			return fmt.Errorf("%s failed: %v\n%s", filepath.Base(cc), cerr, string(cout))
		}
		lArgs := append([]string{}, flags...)
		lArgs = append(lArgs, tmpO)
		lArgs = append(lArgs, cSources...)
		lArgs = append(lArgs, extraObjs...)
		lArgs = append(lArgs, linkFlags...)
		lArgs = append(lArgs, "-o", outBin)
		if lout, lerr := exec.CommandContext(ctx, cc, lArgs...).CombinedOutput(); lerr != nil {
			return fmt.Errorf("%s link failed: %v\n%s", filepath.Base(cc), lerr, string(lout))
		}
		if dsym, derr := exec.LookPath("dsymutil"); derr == nil {
			_ = exec.CommandContext(ctx, dsym, outBin).Run()
		}
	} else {
		args := append([]string{}, flags...)
		if pchPath != "" {
			args = append(args, "-include-pch", pchPath)
		}
		args = append(args, tmpC)
		args = append(args, cSources...)
		args = append(args, extraObjs...)
		args = append(args, linkFlags...)
		args = append(args, "-o", outBin)

		out, err := exec.CommandContext(ctx, cc, args...).CombinedOutput()
		if err != nil {
			return fmt.Errorf("%s failed: %v\n%s", filepath.Base(cc), err, string(out))
		}
	}
	if cachePath != "" {
		if raw, rerr := os.ReadFile(outBin); rerr == nil && len(raw) > 0 {
			_ = writeFileAtomic(cachePath, raw, 0o755)
		}
	}
	return nil
}

// devBuildFor says whether f is built with -O0: its sandbox policy decides, else --dev.
func devBuildFor(f *File) bool {
	if f != nil && f.Sandbox != nil {
		return f.Sandbox.DevBuild
	}
	return f.cfg().DevBuild
}

func usesConcurrency(f *File, reach map[string]bool) bool {
	found := false
	for _, fn := range f.Funcs {
		if !reach[fn.Name] {
			continue
		}
		for _, p := range fn.Params {
			if p.Type.Name == "Spawn" || p.Type.Name == "Chan" || p.Type.Name == "Mutex" {
				return true
			}
		}
		walkCalls(fn.Body, func(c *CallExpr) {
			switch c.Callee {
			case "thread_spawn", "chan_new", "mutex_new", "waitgroup_new",
				"chan_send", "chan_try_send", "chan_recv", "chan_try_recv", "chan_recv_timeout",
				"chan_select", "chan_len", "mutex_get", "mutex_set":
				found = true
			}
			if strings.HasPrefix(c.Callee, "make_chan:") || strings.HasPrefix(c.Callee, "make_mutex:") || strings.HasSuffix(c.Callee, ".spawn") || strings.HasSuffix(c.Callee, ".timer_schedule") || strings.HasSuffix(c.Callee, ".timer_cancel") {
				found = true
			}
		})
		if found {
			return true
		}
	}
	return false
}

func genC(f *File) (string, error) {
	prelude, body, err := genCSplit(f)
	if err != nil {
		return "", err
	}
	return prelude + body, nil
}

func genCSplit(f *File) (string, string, error) {
	prelude, body, _, err := genCSplitInternal(f, "", false, false)
	return prelude, body, err
}

func genCLibSplit(f *File, libPrefix string, isShared bool) (string, string, string, error) {
	return genCSplitInternal(f, libPrefix, true, isShared)
}

func genCSplitInternal(f *File, libPrefix string, isCLib bool, isShared bool) (string, string, string, error) {
	m, err := requireMeaning(f, "genC")
	if err != nil {
		return "", "", "", err
	}
	if f.Elisions != nil {
		f.Elisions.Stats = ProofElisionStats{NotConfirmed: m.notConfirmed()}
	}
	cfg := f.cfg()
	if cfg.TSan || isCLib {
		cfg.ForceAtomicRC = true
	}
	g := &cgen{
		structs:  make(map[string]*StructDecl),
		enums:    make(map[string]*EnumDecl),
		ifaces:    make(map[string]*InterfaceDecl),
		ifaceList: f.Interfaces,
		funcs:    make(map[string]*FnDecl),
		elisions: f.Elisions,
		meaning:  m,
		mainPath:        f.Path,
		rules:           rulesOf(f),
		sandbox:         f.Sandbox,
		cfg:             cfg,
		usesConcurrency: unitUsesConcurrency(f),
		pureRefReaders:  computePureRefReaders(f),
	}
	if cfg.Cover {
		g.cover = newCoverCollector(f)
	}
	var concreteStructs []*StructDecl
	for _, sd := range f.Structs {
		if len(sd.TypeParams) > 0 {
			continue
		}
		concreteStructs = append(concreteStructs, sd)
		g.structs[sd.Name] = sd
	}
	var concreteEnums []*EnumDecl
	for _, ed := range f.Enums {
		if len(ed.TypeParams) > 0 {
			continue
		}
		concreteEnums = append(concreteEnums, ed)
		g.enums[ed.Name] = ed
	}
	for _, id := range f.Interfaces {
		g.ifaces[id.Name] = id
	}
	for _, fn := range f.Funcs {
		if len(fn.TypeParams) > 0 {
			continue
		}
		g.funcs[fn.Name] = fn
	}
	reach := g.reachable()
	customMaps, customChans, customMutexes, customSlices, customArrays, fnSigs, closures, fnWraps := g.collectMapsAndClosures(f, reach)

	var head bytes.Buffer
	if cfg.SimMode {
		head.WriteString("#define AION_SIM_MODE 1\n")
	} else if !cfg.ForceAtomicRC && !usesConcurrency(f, reach) && len(customChans) == 0 && len(customMutexes) == 0 {
		head.WriteString("#define AION_SINGLE_THREADED 1\n")
	}
	if cfg.RCStats {
		head.WriteString("#define AION_RC_STATS 1\n")
	}
	if g.sandbox != nil {
		head.WriteString(g.sandbox.cDefines())
	}
	hasStructInvs := false
	for _, sd := range f.Structs {
		if len(sd.Invariants) > 0 {
			hasStructInvs = true
			break
		}
	}
	emitCheckKindMacrosC(&head, hasStructInvs || isCLib, false)
	head.WriteString(aionCRuntimeHeader)
	head.WriteString(aionCSysRuntime)
	head.WriteString(aionCNetRuntime)
	head.WriteString(aionCThreadsRuntime)
	head.WriteString(aionCCapsRuntime)
	head.WriteString(aionCNetUnixRuntime)
	if hasStructInvs || isCLib {
		head.WriteString(wideRuntimeC)
	}
	if g.sandbox != nil {
		head.WriteString(aionCSandboxOSRuntime)
	}
	if cfg.SimMode {
		head.WriteString(aionCSimRuntime)
	}

	var out bytes.Buffer
	if g.cover != nil {
		g.cover.emitC(&out)
	}
	for _, mt := range customMaps {
		cname := mapCType(mt)
		fmt.Fprintf(&out, "typedef struct %sBody* %s;\n", cname, cname)
		fmt.Fprintf(&out, "static inline void %s_inc(%s m);\n", cname, cname)
		fmt.Fprintf(&out, "static inline void %s_dec(%s m);\n", cname, cname)
	}
	for _, st := range customSlices {
		cname := cType(st)
		fmt.Fprintf(&out, "typedef struct %sBody* %s;\n", cname, cname)
		fmt.Fprintf(&out, "static inline void %s_inc(%s s);\n", cname, cname)
		fmt.Fprintf(&out, "static inline void %s_dec(%s s);\n", cname, cname)
	}
	for _, cht := range customChans {
		cname := chanCType(cht)
		fmt.Fprintf(&out, "typedef struct %sBody* %s;\n", cname, cname)
		fmt.Fprintf(&out, "static inline void %s_inc(%s c);\n", cname, cname)
		fmt.Fprintf(&out, "static void %s_dec(%s c);\n", cname, cname)
		fmt.Fprintf(&out, "typedef struct AionSlice_%sBody* AionSlice_%s;\n", cname, cname)
		fmt.Fprintf(&out, "static inline void AionSlice_%s_inc(AionSlice_%s s);\n", cname, cname)
		fmt.Fprintf(&out, "static inline void AionSlice_%s_dec(AionSlice_%s s);\n", cname, cname)
	}
	for _, mut := range customMutexes {
		cname := mutexCType(mut)
		fmt.Fprintf(&out, "typedef struct %sBody* %s;\n", cname, cname)
		fmt.Fprintf(&out, "static inline void %s_inc(%s m);\n", cname, cname)
		fmt.Fprintf(&out, "static void %s_dec(%s m);\n", cname, cname)
		fmt.Fprintf(&out, "typedef struct AionSlice_%sBody* AionSlice_%s;\n", cname, cname)
		fmt.Fprintf(&out, "static inline void AionSlice_%s_inc(AionSlice_%s s);\n", cname, cname)
		fmt.Fprintf(&out, "static inline void AionSlice_%s_dec(AionSlice_%s s);\n", cname, cname)
	}
	// Emit interface fat-pointer typedefs early (with forward-declared vtables) so structs/slices can hold interfaces,
	// while full vtable definitions come after structs/enums so interface methods can take/return structs by value.
	for _, id := range f.Interfaces {
		g.emitIfaceFwd(&out, id)
	}
	// Forward declare all structs, enums, slices, Ref[S] RC helpers, and _inc/_dec prototypes first
	// so mutually referencing structs/enums and recursive Ref[Node] compile cleanly in C11.
	for _, sd := range concreteStructs {
		fmt.Fprintf(&out, "typedef struct AionStruct_%s AionStruct_%s;\n", sd.Name, sd.Name)
		fmt.Fprintf(&out, "typedef struct AionSlice_%sBody* AionSlice_%s;\n", sd.Name, sd.Name)
		fmt.Fprintf(&out, "static inline void aion_struct_%s_inc(AionStruct_%s x);\n", sd.Name, sd.Name)
		fmt.Fprintf(&out, "static inline void aion_struct_%s_dec(AionStruct_%s x);\n", sd.Name, sd.Name)
		fmt.Fprintf(&out, "static inline void AionSlice_%s_inc(AionSlice_%s s);\n", sd.Name, sd.Name)
		fmt.Fprintf(&out, "static inline void AionSlice_%s_dec(AionSlice_%s s);\n", sd.Name, sd.Name)
		fmt.Fprintf(&out, "static inline void aion_ref_%s_inc(AionStruct_%s* p);\n", sd.Name, sd.Name)
		fmt.Fprintf(&out, "static inline void aion_ref_%s_dec(AionStruct_%s* p);\n", sd.Name, sd.Name)
		fmt.Fprintf(&out, "AION_DEFINE_SLICE(AionSlice_Ref_%s, AionStruct_%s*, NULL, aion_ref_%s_inc(_e), aion_ref_%s_dec(_e))\n", sd.Name, sd.Name, sd.Name, sd.Name)
	}
	for _, ed := range concreteEnums {
		fmt.Fprintf(&out, "typedef struct AionEnum_%s AionEnum_%s;\n", ed.Name, ed.Name)
		fmt.Fprintf(&out, "typedef struct AionSlice_%sBody* AionSlice_%s;\n", ed.Name, ed.Name)
		fmt.Fprintf(&out, "static inline void aion_enum_%s_inc(AionEnum_%s x);\n", ed.Name, ed.Name)
		fmt.Fprintf(&out, "static inline void aion_enum_%s_dec(AionEnum_%s x);\n", ed.Name, ed.Name)
		fmt.Fprintf(&out, "static inline void AionSlice_%s_inc(AionSlice_%s s);\n", ed.Name, ed.Name)
		fmt.Fprintf(&out, "static inline void AionSlice_%s_dec(AionSlice_%s s);\n", ed.Name, ed.Name)
	}
	for _, st := range fnSigs {
		g.emitFnSigType(&out, st)
	}
	for _, at := range customArrays {
		cname := arrCType(at)
		fmt.Fprintf(&out, "typedef struct %s %s;\n", cname, cname)
		fmt.Fprintf(&out, "static inline void %s_inc(%s a);\n", cname, cname)
		fmt.Fprintf(&out, "static inline void %s_dec(%s a);\n", cname, cname)
		fmt.Fprintf(&out, "static inline %s %s_zero(void);\n", cname, cname)
	}
	// Emit struct, enum, and fixed-size array value-type definitions in combined topological dependency order so
	// structs embedding enums/arrays, enums carrying structs/arrays, and nested arrays all compile in C11.
	orderedStructs, orderedEnums, orderedDecls := topoSortValueTypes(concreteStructs, concreteEnums, customArrays, g)
	for _, item := range orderedDecls {
		if item.sd != nil {
			sd := item.sd
			fmt.Fprintf(&out, "struct AionStruct_%s {\n", sd.Name)
			if len(sd.Fields) == 0 {
				fmt.Fprintf(&out, "    uint8_t _empty;\n")
			}
			for _, fld := range sd.Fields {
				fmt.Fprintf(&out, "    %s %s;\n", cType(g.valTy(fld.Type)), cIdent(fld.Name))
			}
			fmt.Fprintf(&out, "};\n")
			for _, fld := range sd.Fields {
				if typeRefContainsArray(fld.Type) {
					fmt.Fprintf(&out, "_Static_assert(sizeof(AionStruct_%s) <= %d, \"Aion struct embedding stack arrays exceeds 64 KiB limit\");\n", sd.Name, maxArrayBytes)
					break
				}
			}
			fmt.Fprintf(&out, "\n")
		} else if item.ed != nil {
			g.emitEnumStructDef(&out, item.ed)
		} else if item.arrTy != "" {
			g.emitArrayStructDef(&out, item.arrTy)
		}
	}
	for _, sd := range orderedStructs {
		g.emitStructHelpers(&out, sd)
	}
	for _, ed := range orderedEnums {
		g.emitEnumHelpers(&out, ed)
	}
	eqAt := out.Len()
	for _, id := range f.Interfaces {
		g.emitIfaceVTable(&out, id)
	}
	for _, st := range customSlices {
		g.emitCustomSliceDef(&out, st)
	}
	for _, mt := range customMaps {
		g.emitCustomMap(&out, mt)
	}
	for _, cht := range customChans {
		g.emitChanDef(&out, cht)
	}
	for _, mut := range customMutexes {
		g.emitMutexDef(&out, mut)
	}
	for _, at := range customArrays {
		g.emitArrayHelpers(&out, at)
	}
	for _, id := range f.Interfaces {
		for _, m := range id.Methods {
			if len(m.RetTypes) > 1 {
				fmt.Fprintf(&out, "struct %s {\n", g.ifaceRetC(id.Name, m))
				g.emitRetFields(&out, m.RetTypes)
				fmt.Fprintf(&out, "};\n")
			}
		}
	}
	for _, fn := range f.Funcs {
		if (reach[fn.Name] || fn.ExternABI == "C") && len(fn.RetTypes) > 1 {
			fmt.Fprintf(&out, "typedef struct {\n")
			g.emitRetFields(&out, fn.RetTypes)
			fmt.Fprintf(&out, "} AionRet_%s;\n", mangleIdent(fn.Name))
		}
	}
	if slices.ContainsFunc(f.Funcs, func(fn *FnDecl) bool { return fn.ExternABI == "C" }) {
		out.WriteString("#define AION_STR_(x) #x\n#define AION_STR(x) AION_STR_(x)\n")
	}
	for _, fn := range f.Funcs {
		if fn.Ghost {
			continue
		}
		if fn.ExternABI == "C" {
			// A name of its own in C, so that it cannot clash with a header or another package.
			cn := fn.Name[strings.LastIndexByte(fn.Name, '.')+1:]
			fmt.Fprintf(&out, "extern %s __asm__(AION_STR(__USER_LABEL_PREFIX__) %q);\n", g.sig(fn, cFuncName(fn.Name)), cn)
		} else if reach[fn.Name] {
			fmt.Fprintf(&out, "static %s;\n", g.sig(fn, cFuncName(fn.Name)))
		}
	}
	out.WriteString("\n")
	g.emitRuleFns(&out, orderedStructs, orderedEnums, customArrays, true)
	g.emitEnumValidFns(&out, orderedStructs, orderedEnums, customArrays, true)
	// Forward-declare all concrete vtables before definitions so interface-to-interface
	// static vtable projection pointers (`as_<Sup>`) work regardless of declaration order.
	for _, id := range f.Interfaces {
		for _, sd := range concreteStructs {
			if g.willEmitIfaceImpl(id, sd, reach) {
				fmt.Fprintf(&out, "static const AionVTable_%s aion_vt_%s_%s;\n", id.Name, id.Name, sd.Name)
			}
		}
	}
	// Emit concrete-type vtable trampolines & boxing helpers for every (interface, struct) pair.
	for _, id := range f.Interfaces {
		for _, sd := range concreteStructs {
			g.emitIfaceImpl(&out, id, sd, reach)
		}
	}
	for _, wn := range fnWraps {
		g.emitFnWrap(&out, wn)
	}
	for cid := len(closures) - 1; cid >= 0; cid-- {
		g.emitClosure(&out, closures[cid], cid)
	}

	g.emitRuleFns(&out, orderedStructs, orderedEnums, customArrays, false)
	g.emitEnumValidFns(&out, orderedStructs, orderedEnums, customArrays, false)
	for _, fn := range f.Funcs {
		if fn.Ghost {
			continue
		}
		if fn.ExternABI == "" && reach[fn.Name] {
			g.emitFn(&out, fn)
		}
	}
	if g.err != nil {
		return "", "", "", g.err
	}
	headerText := ""
	if isCLib {
		headerText = g.emitCExports(&out, f, libPrefix, isShared)
		if g.err != nil {
			return "", "", "", g.err
		}
	} else {
		if g.funcs["main"] == nil {
			return "", "", "", fmt.Errorf("missing entry point: func main is not defined")
		}

		mainCall := "aion_main()"
		if mainFn := g.funcs["main"]; mainFn != nil && len(mainFn.Params) == 1 && mainFn.Params[0].Type.Name == "OS" {
			mainCall = "aion_main((AionCapOS){1})"
		}
		simInitCall := ""
		simShutdownCall := ""
		if cfg.SimMode {
			simInitCall = "    sim_init();\n"
			simShutdownCall = "    sim_shutdown();\n"
		} else {
			if g.sandbox != nil {
				simInitCall = "    aion_sandbox_os_init();\n"
			}
			simShutdownCall = "    aion_timer_shutdown();\n"
		}
		coverInitCall := ""
		coverFlushCall := ""
		if g.cover != nil {
			coverInitCall = "    aion_cover_flush_hook = aion_cover_flush;\n    atexit(aion_cover_flush);\n"
			coverFlushCall = "    aion_cover_flush();\n"
		}
		fmt.Fprintf(&out, `int main(int argc, char** argv) {
    aion_argc = argc;
    aion_argv = argv;
%s%s    int64_t code = %s;
%s    // A thread that still runs owns memory legitimately, so there is no leak verdict then.
    if (__atomic_load_n(&aion_threads_running, __ATOMIC_ACQUIRE) == 0 && __atomic_load_n(&aion_live_allocs, __ATOMIC_ACQUIRE) != 0) {
        fprintf(stderr, "aion leak detected: %%lld live allocs\n", (long long)__atomic_load_n(&aion_live_allocs, __ATOMIC_RELAXED));
%s        return 99;
    }
#ifdef AION_RC_STATS
    fprintf(stderr, "[aion rc-stats] allocs=%%lld frees=%%lld incs=%%lld decs=%%lld live=%%lld\n",
        (long long)aion_stat_rc_allocs, (long long)aion_stat_rc_frees,
        (long long)aion_stat_rc_incs, (long long)aion_stat_rc_decs,
        (long long)__atomic_load_n(&aion_live_allocs, __ATOMIC_RELAXED));
#endif
%s    return (int)code;
}
`, coverInitCall, simInitCall, mainCall, simShutdownCall, coverFlushCall, coverFlushCall)
	}
	tailBytes := slices.Insert(out.Bytes(), eqAt, g.eqFns.Bytes()...)
	needCrypto := bytes.Contains(tailBytes, []byte("aion_ed25519_")) || bytes.Contains(tailBytes, []byte("aion_csprng_bytes"))
	needSqlite := fileUsesSqlite(f)
	needTLS := bytes.Contains(tailBytes, []byte("aion_tls_sys_"))
	needGPU := cfg.TargetMetal || bytes.Contains(tailBytes, []byte("aion_cap_gpu_")) || bytes.Contains(tailBytes, []byte("aion_cap_os_gpu("))
	needSimd := bytes.Contains(tailBytes, []byte("aion_simd_")) || bytes.Contains(tailBytes, []byte("AionU8x")) || bytes.Contains(tailBytes, []byte("AionF32x4")) || bytes.Contains(tailBytes, []byte("AionI32x4"))
	if needSqlite && cfg.SimMode {
		return "", "", "", fmt.Errorf("std/sqlite is not supported in --sim mode")
	}
	if needTLS && cfg.SimMode {
		return "", "", "", fmt.Errorf("std/tls/sys (OpenSSL) is not supported in deterministic --sim mode")
	}
	if needCrypto {
		head.WriteString(aionCCryptoRuntime)
	}
	if needSqlite {
		head.WriteString(aionCSqliteRuntime)
	}
	if needTLS {
		head.WriteString(aionCTlsOpenSSLRuntime)
	}
	if needGPU {
		head.WriteString(aionCGPURuntime)
	}
	if needSimd {
		for _, info := range checkKindTable {
			if strings.HasPrefix(info.CMacro, "AION_MSG_SIMD_") {
				fmt.Fprintf(&head, "#define %s %s\n", info.CMacro, cStrLit(info.Message))
			}
		}
		head.WriteString(aionCSimdRuntime)
	}
	return head.String(), string(tailBytes), headerText, nil
}

// reachable returns the functions called transitively from main; unreachable fns are not emitted.
func (g *cgen) reachable() map[string]bool {
	reach := map[string]bool{}
	var visit func(name string)
	visit = func(name string) {
		fn, ok := g.funcs[name]
		if !ok || reach[name] || fn.ExternABI != "" || fn.Ghost {
			return
		}
		reach[name] = true
		onCall := func(c *CallExpr) {
			if callee, ok := g.funcs[c.Callee]; ok {
				if !callee.Ghost {
					visit(c.Callee)
				}
			} else if dot := strings.IndexByte(c.Callee, '.'); dot > 0 {
				// Imported functions skip checker desugaring, so `recv.meth(...)`
				// may still appear un-rewritten; mark matching methods reachable.
				suffix := c.Callee[dot:]
				for fname, cand := range g.funcs {
					if cand.Recv != nil && strings.HasSuffix(fname, suffix) {
						visit(fname)
					}
				}
			}
		}
		walkRuntimeCalls(fn.Body, g.funcs, onCall)
		for _, ct := range fn.Contracts { // checked at run time when not proven
			walkExprCalls(ct.Expr, onCall)
		}
		// Mark any top-level function referenced as a first-class value anywhere
		// (variable init, assignment, struct/enum literal, call arg, return, closure).
		walkIdentRefs(fn.Body, func(idName string) {
			if _, isFn := g.funcs[idName]; isFn {
				visit(idName)
			}
		})
	}
	visit("main")
	for _, fn := range g.funcs {
		if fn.ExportABI == "C" && !fn.Imported {
			visit(fn.Name)
		}
	}
	for _, sd := range g.structs {
		for _, pt := range g.rules.partsOf(sd).run {
			visitExpr(pt.expr, func(e Expr) {
				if ce, ok := e.(*CallExpr); ok {
					visit(ce.Callee)
				} else {
					visit(exprBaseName(e))
				}
			}, nil)
		}
	}
	// Mark all methods of concrete structs that structurally implement any interface as reachable.
	for _, id := range g.ifaces {
		for _, sd := range g.structs {
			if g.implementsIface(sd.Name, id) {
				for _, m := range id.Methods {
					if mfn := g.findIfaceMethod(sd.Name, m.Name); mfn != nil {
						visit(mfn.Name)
					}
				}
			}
		}
	}
	return reach
}

func walkExprCalls(e Expr, f func(*CallExpr)) {
	if e == nil {
		return
	}
	switch ex := e.(type) {
	case *CallExpr:
		f(ex)
		for _, a := range ex.Args {
			walkExprCalls(a.Expr, f)
		}
	case *BinaryExpr:
		walkExprCalls(ex.Left, f)
		walkExprCalls(ex.Right, f)
	case *UnaryExpr:
		walkExprCalls(ex.X, f)
	case *IndexExpr:
		if ex.BaseExpr != nil {
			walkExprCalls(ex.BaseExpr, f)
		}
		walkExprCalls(ex.Index, f)
		for _, r := range ex.Rest {
			walkExprCalls(r, f)
		}
	case *FieldExpr:
		walkExprCalls(ex.X, f)
	case *SliceExpr:
		if ex.Lo != nil {
			walkExprCalls(ex.Lo, f)
		}
		if ex.Hi != nil {
			walkExprCalls(ex.Hi, f)
		}
	case *StructLitExpr:
		for _, fld := range ex.Fields {
			walkExprCalls(fld.Value, f)
		}
	case *FnLitExpr:
		walkCalls(ex.Body, f)
	case *QuantExpr:
		walkExprCalls(ex.Collection, f)
		walkExprCalls(ex.Where, f)
		walkExprCalls(ex.Body, f)
	}
}

func walkCalls(stmts []Stmt, f func(*CallExpr)) {
	expr := func(e Expr) { walkExprCalls(e, f) }
	for _, st := range stmts {
		switch s := st.(type) {
		case *VarDeclStmt:
			expr(s.Init)
		case *MultiVarDeclStmt:
			expr(s.Init)
		case *MultiAssignStmt:
			expr(s.Init)
		case *AssignStmt:
			expr(s.Value)
		case *FieldAssignStmt:
			expr(s.Value)
		case *IndexAssignStmt:
			expr(s.Index)
			for _, r := range s.Rest {
				expr(r)
			}
			expr(s.Value)
		case *ReturnStmt:
			if len(s.Values) > 0 {
				for _, v := range s.Values {
					expr(v)
				}
			} else if s.Value != nil {
				expr(s.Value)
			}
		case *ExprStmt:
			expr(s.Expr)
		case *IfStmt:
			expr(s.Cond)
			walkCalls(s.Then, f)
			walkCalls(s.Else, f)
		case *MatchStmt:
			expr(s.Expr)
			for _, arm := range s.Arms {
				walkCalls(arm.Body, f)
			}
		case *SwitchStmt:
			if s.Expr != nil {
				expr(s.Expr)
			}
			for _, sc := range s.Cases {
				for _, v := range sc.Values {
					expr(v)
				}
				walkCalls(sc.Body, f)
			}
		case *WhileStmt:
			expr(s.Cond)
			for _, inv := range s.Invariants {
				expr(inv.Expr)
			}
			walkCalls(s.Body, f)
		case *RegionStmt:
			walkCalls(s.Body, f)
		case *GhostBlockStmt:
			walkCalls(s.Body, f)
		case *DeferStmt:
			walkCalls([]Stmt{s.Stmt}, f)
		case *WithStmt:
			expr(s.Target)
			walkCalls(s.Body, f)
		}
	}
}

func walkIdentRefs(stmts []Stmt, f func(string)) {
	var expr func(e Expr)
	expr = func(e Expr) {
		if e == nil {
			return
		}
		switch ex := e.(type) {
		case *IdentExpr:
			f(ex.Name)
		case *CallExpr:
			for _, a := range ex.Args {
				expr(a.Expr)
			}
		case *BinaryExpr:
			expr(ex.Left)
			expr(ex.Right)
		case *UnaryExpr:
			expr(ex.X)
		case *IndexExpr:
			expr(ex.BaseExpr)
			expr(ex.Index)
			for _, r := range ex.Rest {
				expr(r)
			}
		case *FieldExpr:
			expr(ex.X)
		case *SliceExpr:
			expr(ex.Lo)
			expr(ex.Hi)
		case *StructLitExpr:
			for _, fld := range ex.Fields {
				expr(fld.Value)
			}
		case *FnLitExpr:
			walkIdentRefs(ex.Body, f)
		}
	}
	for _, st := range stmts {
		switch s := st.(type) {
		case *VarDeclStmt:
			expr(s.Init)
		case *MultiVarDeclStmt:
			expr(s.Init)
		case *AssignStmt:
			expr(s.Value)
		case *MultiAssignStmt:
			expr(s.Init)
		case *FieldAssignStmt:
			expr(s.Value)
		case *IndexAssignStmt:
			expr(s.Index)
			for _, r := range s.Rest {
				expr(r)
			}
			expr(s.Value)
		case *ReturnStmt:
			expr(s.Value)
			for _, v := range s.Values {
				expr(v)
			}
		case *ExprStmt:
			expr(s.Expr)
		case *IfStmt:
			expr(s.Cond)
			walkIdentRefs(s.Then, f)
			walkIdentRefs(s.Else, f)
		case *WhileStmt:
			expr(s.Cond)
			walkIdentRefs(s.Body, f)
		case *SwitchStmt:
			expr(s.Expr)
			for _, sc := range s.Cases {
				for _, v := range sc.Values {
					expr(v)
				}
				walkIdentRefs(sc.Body, f)
			}
		case *MatchStmt:
			expr(s.Expr)
			for _, arm := range s.Arms {
				walkIdentRefs(arm.Body, f)
			}
		case *RegionStmt:
			walkIdentRefs(s.Body, f)
		case *DeferStmt:
			walkIdentRefs([]Stmt{s.Stmt}, f)
		case *WithStmt:
			expr(s.Target)
			walkIdentRefs(s.Body, f)
		}
	}
}

func cFuncName(name string) string {
	if name == "main" {
		return "aion_main"
	}
	return "aion_fn_" + mangleIdent(name)
}

func valTy(t TypeRef) string {
	if t.Name == "" {
		return "i64"
	}
	return t.Name
}

func (g *cgen) sliceValTyFromDType(dt string) string {
	switch {
	case strings.HasPrefix(dt, "Slice:"):
		return "slice:" + g.sliceValTyFromDType(strings.TrimPrefix(dt, "Slice:"))
	case strings.HasPrefix(dt, "Array:"):
		return "slice:" + g.elemValTyFromKey(dt)
	case strings.HasPrefix(dt, "Ref:"):
		return "slice:ref:" + strings.TrimPrefix(dt, "Ref:")
	case strings.HasPrefix(dt, "Chan:"):
		return "slice:chan:" + strings.TrimPrefix(dt, "Chan:")
	case strings.HasPrefix(dt, "Mutex:"):
		return "slice:mutex:" + strings.TrimPrefix(dt, "Mutex:")
	case strings.HasPrefix(dt, "Map:"):
		return "slice:map:" + strings.TrimPrefix(dt, "Map:")
	default:
		return "slice:" + dt
	}
}

func (g *cgen) sliceValTyOfElem(elemValTy string) string {
	switch {
	case strings.HasPrefix(elemValTy, "struct:"):
		return "slice:" + strings.TrimPrefix(elemValTy, "struct:")
	case strings.HasPrefix(elemValTy, "enum:"):
		return "slice:" + strings.TrimPrefix(elemValTy, "enum:")
	case strings.HasPrefix(elemValTy, "iface:"):
		return "slice:" + strings.TrimPrefix(elemValTy, "iface:")
	default:
		return "slice:" + elemValTy
	}
}

func (g *cgen) valTy(t TypeRef) string {
	if isCapType(t.Name) {
		return "cap:" + t.Name
	}
	if t.Name == "Func" {
		return g.fnValTyOf(t)
	}
	if t.Name == "Ref" {
		return "ref:" + t.DType
	}
	if t.Name == "Array" {
		var elemTy string
		if len(t.Inner) == 1 && t.Inner[0] != nil {
			elemTy = g.valTy(*t.Inner[0])
		} else if _, ek, ok := arrayDTypeParts(t.DType); ok {
			elemTy = g.elemValTyFromKey(ek)
		} else {
			elemTy = "i64"
		}
		return fmt.Sprintf("arr:%d:%s", t.ArrayLen, elemTy)
	}
	if t.Name == "Slice" {
		if len(t.Inner) == 1 && t.Inner[0] != nil {
			in := *t.Inner[0]
			if in.Name == "Func" {
				return "slice:" + g.fnValTyOf(in)
			}
			if in.Name == "Slice" || in.Name == "Array" {
				return "slice:" + g.valTy(in)
			}
		}
		return g.sliceValTyFromDType(g.containerKey(t))
	}
	if t.Name == "Map" {
		return "map:" + g.containerKey(t)
	}
	if t.Name == "IdMap" {
		return "idmap"
	}
	if t.Name == weakCell {
		return "weak"
	}
	if t.Name == "Chan" {
		return "chan:" + g.containerKey(t)
	}
	if t.Name == "Mutex" {
		return "mutex:" + g.containerKey(t)
	}
	if t.Name != "" {
		if _, ok := g.structs[t.Name]; ok {
			return "struct:" + t.Name
		}
		if _, ok := g.enums[t.Name]; ok {
			return "enum:" + t.Name
		}
		if _, ok := g.ifaces[t.Name]; ok {
			return "iface:" + t.Name
		}
	}
	return valTy(t)
}

func (g *cgen) structHasRCSeen(name string, seen map[string]bool) bool {
	if seen[name] {
		return false
	}
	seen[name] = true
	sd, ok := g.structs[name]
	if !ok {
		return false
	}
	for _, fld := range sd.Fields {
		ft := g.valTy(fld.Type)
		if ft == "str" || ft == "idmap" || ft == "weak" || isCapManagedRC(ft) || strings.HasPrefix(ft, "slice:") || strings.HasPrefix(ft, "map:") || strings.HasPrefix(ft, "chan:") || strings.HasPrefix(ft, "mutex:") || strings.HasPrefix(ft, "enum:") || strings.HasPrefix(ft, "ref:") || strings.HasPrefix(ft, "iface:") || strings.HasPrefix(ft, "fn:") {
			return true
		}
		if strings.HasPrefix(ft, "struct:") {
			if g.structHasRCSeen(strings.TrimPrefix(ft, "struct:"), seen) {
				return true
			}
		}
		if strings.HasPrefix(ft, "arr:") {
			if g.arrHasRCSeen(ft, seen) {
				return true
			}
		}
	}
	return false
}

func (g *cgen) arrHasRCSeen(ty string, seen map[string]bool) bool {
	n, et, ok := arrayValTyParts(ty)
	if !ok || n == 0 {
		return false
	}
	if strings.HasPrefix(et, "struct:") {
		return g.structHasRCSeen(strings.TrimPrefix(et, "struct:"), seen)
	}
	if strings.HasPrefix(et, "arr:") {
		return g.arrHasRCSeen(et, seen)
	}
	return g.isManagedRC(et)
}

func (g *cgen) structHasRC(name string) bool {
	return g.structHasRCSeen(name, map[string]bool{})
}

func (g *cgen) isManagedRC(ty string) bool {
	if ty == "str" || ty == "idmap" || ty == "weak" || isCapManagedRC(ty) || strings.HasPrefix(ty, "slice:") || strings.HasPrefix(ty, "map:") || strings.HasPrefix(ty, "chan:") || strings.HasPrefix(ty, "mutex:") || strings.HasPrefix(ty, "enum:") || strings.HasPrefix(ty, "ref:") || strings.HasPrefix(ty, "iface:") || strings.HasPrefix(ty, "fn:") {
		return true
	}
	if strings.HasPrefix(ty, "struct:") {
		return g.structHasRC(strings.TrimPrefix(ty, "struct:"))
	}
	if strings.HasPrefix(ty, "arr:") {
		return g.arrHasRCSeen(ty, map[string]bool{})
	}
	return false
}

func (g *cgen) sliceElemValTy(sliceTy string) string {
	dt := strings.TrimPrefix(sliceTy, "slice:")
	if strings.HasPrefix(dt, "slice:") || strings.HasPrefix(dt, "arr:") || strings.HasPrefix(dt, "map:") || strings.HasPrefix(dt, "fn:") || strings.HasPrefix(dt, "ref:") || strings.HasPrefix(dt, "chan:") || strings.HasPrefix(dt, "mutex:") {
		return dt
	}
	switch dt {
	case "u8", "i8", "i16", "i32", "i64", "u16", "u32", "u64", "f32", "f64", "bool", "str", "u8x16", "u8x32", "f32x4", "i32x4":
		return dt
	}
	if _, ok := g.structs[dt]; ok {
		return "struct:" + dt
	}
	if _, ok := g.enums[dt]; ok {
		return "enum:" + dt
	}
	if _, ok := g.ifaces[dt]; ok {
		return "iface:" + dt
	}
	return dt
}

func (g *cgen) rcInc(expr, ty string) string {
	switch {
	case ty == "str":
		return fmt.Sprintf("aion_str_inc(%s)", expr)
	case ty == "idmap":
		return fmt.Sprintf("AionIdMap_inc(%s)", expr)
	case ty == "weak":
		return fmt.Sprintf("aion_weak_inc(%s)", expr)
	case ty == "cap:Dir":
		return fmt.Sprintf("aion_cap_dir_inc(%s)", expr)
	case ty == "cap:Rand":
		return fmt.Sprintf("aion_cap_rand_inc(%s)", expr)
	case strings.HasPrefix(ty, "slice:"), strings.HasPrefix(ty, "map:"), strings.HasPrefix(ty, "chan:"), strings.HasPrefix(ty, "mutex:"):
		return fmt.Sprintf("%s_inc(%s)", cType(ty), expr)
	case strings.HasPrefix(ty, "enum:"):
		return fmt.Sprintf("aion_enum_%s_inc(%s)", strings.TrimPrefix(ty, "enum:"), expr)
	case strings.HasPrefix(ty, "ref:"):
		return fmt.Sprintf("aion_ref_%s_inc(%s)", strings.TrimPrefix(ty, "ref:"), expr)
	case strings.HasPrefix(ty, "iface:"):
		return fmt.Sprintf("aion_iface_%s_inc(%s)", strings.TrimPrefix(ty, "iface:"), expr)
	case strings.HasPrefix(ty, "fn:"):
		return fmt.Sprintf("%s_inc(%s)", fnCType(ty), expr)
	case strings.HasPrefix(ty, "struct:"):
		return fmt.Sprintf("aion_struct_%s_inc(%s)", strings.TrimPrefix(ty, "struct:"), expr)
	case strings.HasPrefix(ty, "arr:"):
		return fmt.Sprintf("%s_inc(%s)", arrCType(ty), expr)
	}
	return "(void)0"
}

func (g *cgen) rcDec(expr, ty string) string {
	switch {
	case ty == "str":
		return fmt.Sprintf("aion_str_dec(%s)", expr)
	case ty == "idmap":
		return fmt.Sprintf("AionIdMap_dec(%s)", expr)
	case ty == "weak":
		return fmt.Sprintf("aion_weak_dec(%s)", expr)
	case ty == "cap:Dir":
		return fmt.Sprintf("aion_cap_dir_dec(%s)", expr)
	case ty == "cap:Rand":
		return fmt.Sprintf("aion_cap_rand_dec(%s)", expr)
	case strings.HasPrefix(ty, "slice:"), strings.HasPrefix(ty, "map:"), strings.HasPrefix(ty, "chan:"), strings.HasPrefix(ty, "mutex:"):
		return fmt.Sprintf("%s_dec(%s)", cType(ty), expr)
	case strings.HasPrefix(ty, "enum:"):
		return fmt.Sprintf("aion_enum_%s_dec(%s)", strings.TrimPrefix(ty, "enum:"), expr)
	case strings.HasPrefix(ty, "ref:"):
		return fmt.Sprintf("aion_ref_%s_dec(%s)", strings.TrimPrefix(ty, "ref:"), expr)
	case strings.HasPrefix(ty, "iface:"):
		return fmt.Sprintf("aion_iface_%s_dec(%s)", strings.TrimPrefix(ty, "iface:"), expr)
	case strings.HasPrefix(ty, "fn:"):
		return fmt.Sprintf("%s_dec(%s)", fnCType(ty), expr)
	case strings.HasPrefix(ty, "struct:"):
		return fmt.Sprintf("aion_struct_%s_dec(%s)", strings.TrimPrefix(ty, "struct:"), expr)
	case strings.HasPrefix(ty, "arr:"):
		return fmt.Sprintf("%s_dec(%s)", arrCType(ty), expr)
	}
	return "(void)0"
}

func (g *cgen) hoistTemp(expr, ty string) string {
	g.tempSeq++
	name := fmt.Sprintf("_t_%d", g.tempSeq)
	fmt.Fprintf(&g.stmtPre, "%s %s = %s;\n", cType(ty), name, expr)
	g.stmtTemps = append(g.stmtTemps, rcTemp{name: name, ty: ty})
	return name
}

func (g *cgen) zeroInitFieldExpr(ft string) string {
	return g.zeroInitFieldExprSeen(ft, nil)
}

func (g *cgen) zeroInitFieldExprSeen(ft string, seen map[string]bool) string {
	switch {
	case ft == "str":
		return `aion_str_lit("")`
	case strings.HasPrefix(ft, "slice:"):
		return g.hoistTemp(fmt.Sprintf("%s_new(0)", cType(ft)), ft)
	case strings.HasPrefix(ft, "map:"):
		return g.hoistTemp(fmt.Sprintf("%s_new()", cType(ft)), ft)
	case ft == "idmap":
		return g.hoistTemp("AionIdMap_new()", ft)
	case strings.HasPrefix(ft, "arr:"):
		if g.isManagedRC(ft) {
			return g.hoistTemp(fmt.Sprintf("%s_zero()", arrCType(ft)), ft)
		}
		return fmt.Sprintf("%s_zero()", arrCType(ft))
	case strings.HasPrefix(ft, "struct:"):
		sn := strings.TrimPrefix(ft, "struct:")
		sd, ok := g.structs[sn]
		if !ok {
			return ""
		}
		if seen == nil {
			seen = map[string]bool{}
		}
		if seen[sn] {
			return ""
		}
		seen[sn] = true
		defer delete(seen, sn)
		var subInits []string
		for _, sf := range sd.Fields {
			if z := g.zeroInitFieldExprSeen(g.valTy(sf.Type), seen); z != "" {
				subInits = append(subInits, fmt.Sprintf(".%s = %s", cIdent(sf.Name), z))
			}
		}
		if len(subInits) == 0 {
			return ""
		}
		return fmt.Sprintf("(AionStruct_%s){%s}", sn, strings.Join(subInits, ", "))
	case strings.HasPrefix(ft, "enum:"):
		en := strings.TrimPrefix(ft, "enum:")
		ed, ok := g.enums[en]
		if !ok || len(ed.Variants) == 0 || !ed.Variants[0].HasType {
			return ""
		}
		if seen == nil {
			seen = map[string]bool{}
		}
		if seen["E:"+en] {
			return ""
		}
		seen["E:"+en] = true
		defer delete(seen, "E:"+en)
		v0 := ed.Variants[0]
		if z := g.zeroInitFieldExprSeen(g.valTy(v0.Type), seen); z != "" {
			return fmt.Sprintf("(AionEnum_%s){.tag = 0, .u = {.v_%s = %s}}", en, v0.Name, z)
		}
		return ""
	}
	return ""
}

func (g *cgen) flushPre(indent string) {
	if g.stmtPre.Len() == 0 {
		return
	}
	for _, ln := range strings.Split(strings.TrimSuffix(g.stmtPre.String(), "\n"), "\n") {
		fmt.Fprintf(g.buf, "%s%s\n", indent, ln)
	}
	g.stmtPre.Reset()
}

func (g *cgen) flushTemps(indent string) {
	for i := len(g.stmtTemps) - 1; i >= 0; i-- {
		t := g.stmtTemps[i]
		fmt.Fprintf(g.buf, "%s%s;\n", indent, g.rcDec(t.name, t.ty))
	}
	g.stmtTemps = nil
}

func (g *cgen) resolveCall(ce *CallExpr) (*FnDecl, []CallArg, bool) {
	if g.localFn(ce.Callee) != nil {
		return nil, nil, false
	}
	if fn, ok := g.funcs[ce.Callee]; ok {
		return fn, ce.Args, true
	}
	if idx := strings.IndexByte(ce.Callee, '.'); idx > 0 {
		recvName := ce.Callee[:idx]
		methName := ce.Callee[idx+1:]
		if ty, ok := g.lookupOpt(recvName); ok && (strings.HasPrefix(ty, "struct:") || isStructPtr(ty) || strings.HasPrefix(ty, "ref:") || strings.HasPrefix(ty, "enum:")) {
			sn := strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(ty, "structptr:"), "struct:"), "ref:"), "enum:")
			if mfn := g.findIfaceMethod(sn, methName); mfn != nil {
				recvExpr := &IdentExpr{Name: recvName, Span: ce.Span}
				if cm := g.meaning.Calls[ce]; cm != nil && cm.MethodRecv != nil {
					recvExpr = cm.MethodRecv
				}
				args := append([]CallArg{{
					Mode: mfn.Params[0].Mode,
					Expr: recvExpr,
					Span: ce.Span,
				}}, ce.Args...)
				return mfn, args, true
			}
		}
	}
	return nil, nil, false
}

func (g *cgen) findIfaceMethod(structName, methName string) *FnDecl {
	if fn, ok := g.funcs[structName+"."+methName]; ok {
		return fn
	}
	if fn, ok := g.funcs["Ref_"+structName+"."+methName]; ok {
		return fn
	}
	return nil
}

func (g *cgen) implementsIface(structName string, id *InterfaceDecl) bool {
	for _, m := range id.Methods {
		mfn := g.findIfaceMethod(structName, m.Name)
		if mfn == nil || len(mfn.Params)-1 != len(m.Params) || ghostParam(mfn) != nil {
			return false
		}
		if len(mfn.RetTypes) != len(m.RetTypes) || cType(g.valTy(mfn.RetType)) != cType(g.valTy(m.RetType)) {
			return false
		}
		for i := range m.RetTypes {
			if cType(g.valTy(mfn.RetTypes[i])) != cType(g.valTy(m.RetTypes[i])) {
				return false
			}
		}
		for i, p := range m.Params {
			mp := mfn.Params[i+1]
			if g.cParamType(mp) != g.cParamType(p) || (mp.Mode == ModeMut) != (p.Mode == ModeMut) {
				return false
			}
		}
	}
	return true
}

func (g *cgen) ifaceUpcastsTo(sub, sup *InterfaceDecl) bool {
	if sub == nil || sup == nil || sub.Name == sup.Name {
		return false
	}
	if sup.IsSend && !sub.IsSend {
		return false
	}
	for _, m := range sup.Methods {
		if !isPublic(m.Name) && sub.Pkg != sup.Pkg {
			return false
		}
		sm := sub.method(m.Name)
		if sm == nil || len(sm.Params) != len(m.Params) {
			return false
		}
		if len(sm.RetTypes) != len(m.RetTypes) || !typeRefExactEqual(sm.RetType, m.RetType) {
			return false
		}
		for i := range m.RetTypes {
			if !typeRefExactEqual(sm.RetTypes[i], m.RetTypes[i]) {
				return false
			}
		}
		for i, p := range m.Params {
			sp := sm.Params[i]
			if sp.Mode != p.Mode || !typeRefExactEqual(sp.Type, p.Type) {
				return false
			}
		}
	}
	return true
}

func (g *cgen) typeIsNonSend(ty TypeRef, seen map[string]bool) bool {
	if ty.Scoped || ty.NonSend {
		return true
	}
	switch ty.Name {
	case "Rand", "Ref", "IdMap":
		return true
	case "Slice", "Array":
		if len(ty.Inner) > 0 && ty.Inner[0] != nil {
			return g.typeIsNonSend(*ty.Inner[0], seen)
		}
		if ty.DType != "" {
			return g.typeIsNonSend(TypeRef{Name: ty.DType}, seen)
		}
		return false
	case "Map":
		if len(ty.Inner) > 1 && ty.Inner[1] != nil {
			return g.typeIsNonSend(*ty.Inner[1], seen)
		}
		if ty.DType != "" {
			if idx := strings.LastIndex(ty.DType, ":"); idx >= 0 {
				return g.typeIsNonSend(TypeRef{Name: ty.DType[idx+1:]}, seen)
			}
			return g.typeIsNonSend(TypeRef{Name: ty.DType}, seen)
		}
		return false
	}
	if id, ok := g.ifaces[ty.Name]; ok {
		return !id.IsSend
	}
	if sd, ok := g.structs[ty.Name]; ok {
		if seen == nil {
			seen = map[string]bool{}
		}
		if seen["S:"+sd.Name] {
			return false
		}
		seen["S:"+sd.Name] = true
		if sd.WeakOf != nil {
			return true
		}
		for _, fld := range sd.Fields {
			if g.typeIsNonSend(fld.Type, seen) {
				return true
			}
		}
	}
	if ed, ok := g.enums[ty.Name]; ok {
		if seen == nil {
			seen = map[string]bool{}
		}
		if seen["E:"+ed.Name] {
			return false
		}
		seen["E:"+ed.Name] = true
		for _, v := range ed.Variants {
			if v.HasType && g.typeIsNonSend(v.Type, seen) {
				return true
			}
		}
	}
	return false
}

func (g *cgen) willEmitIfaceImpl(id *InterfaceDecl, sd *StructDecl, reach map[string]bool) bool {
	if !g.implementsIface(sd.Name, id) {
		return false
	}
	if id.IsSend && g.typeIsNonSend(TypeRef{Name: sd.Name}, nil) {
		return false
	}
	for _, m := range id.Methods {
		mfn := g.findIfaceMethod(sd.Name, m.Name)
		if mfn == nil || !reach[mfn.Name] {
			return false
		}
		if id.IsSend && len(mfn.Params) > 0 && (mfn.Params[0].Mode == ModeMut || mfn.Params[0].Type.Name == "Ref") {
			return false
		}
	}
	return true
}

func (g *cgen) emitIfaceFwd(out *bytes.Buffer, id *InterfaceDecl) {
	fmt.Fprintf(out, "typedef struct AionVTable_%s AionVTable_%s;\n", id.Name, id.Name)
	fmt.Fprintf(out, "typedef struct {\n    void* self;\n    const AionVTable_%s* vt;\n} AionIface_%s;\n", id.Name, id.Name)
	fmt.Fprintf(out, "static inline void aion_iface_%s_inc(AionIface_%s x);\n", id.Name, id.Name)
	fmt.Fprintf(out, "static inline void aion_iface_%s_dec(AionIface_%s x);\n", id.Name, id.Name)
	fmt.Fprintf(out, "AION_DEFINE_SLICE(AionSlice_%s, AionIface_%s, ((AionIface_%s){0}), aion_iface_%s_inc(_e), aion_iface_%s_dec(_e))\n\n", id.Name, id.Name, id.Name, id.Name, id.Name)
}

// ifaceRetC is the C type an interface method returns; several results share a struct r0, r1, ...
func (g *cgen) ifaceRetC(iface string, m IfaceMethod) string {
	if len(m.RetTypes) > 1 {
		return "AionIfaceRet_" + iface + "_" + m.Name
	}
	return cType(g.valTy(m.RetType))
}

func (g *cgen) emitRetFields(out *bytes.Buffer, rets []TypeRef) {
	for i, rt := range rets {
		fmt.Fprintf(out, "    %s r%d;\n", cType(g.valTy(rt)), i)
	}
}

func (g *cgen) emitIfaceVTable(out *bytes.Buffer, id *InterfaceDecl) {
	for _, m := range id.Methods {
		if len(m.RetTypes) > 1 {
			rc := g.ifaceRetC(id.Name, m)
			fmt.Fprintf(out, "typedef struct %s %s;\n", rc, rc) // its fields come once every type is defined
		}
	}
	fmt.Fprintf(out, "struct AionVTable_%s {\n    void (*inc)(void*);\n    void (*dec)(void*);\n", id.Name)
	for _, m := range id.Methods {
		ps := []string{"void*"}
		for _, p := range m.Params {
			ps = append(ps, g.cParamType(p))
		}
		fmt.Fprintf(out, "    %s (*m_%s)(%s);\n", g.ifaceRetC(id.Name, m), m.Name, strings.Join(ps, ", "))
	}
	for _, sup := range g.ifaceList {
		if g.ifaceUpcastsTo(id, sup) {
			fmt.Fprintf(out, "    const AionVTable_%s* as_%s;\n", sup.Name, sup.Name)
		}
	}
	fmt.Fprintf(out, "};\n")
	fmt.Fprintf(out, "static inline void aion_iface_%s_inc(AionIface_%s x) {\n    if (x.self != NULL && x.vt != NULL) x.vt->inc(x.self);\n}\n", id.Name, id.Name)
	fmt.Fprintf(out, "static inline void aion_iface_%s_dec(AionIface_%s x) {\n    if (x.self != NULL && x.vt != NULL) x.vt->dec(x.self);\n}\n", id.Name, id.Name)
	for _, sup := range g.ifaceList {
		if g.ifaceUpcastsTo(id, sup) {
			fmt.Fprintf(out, "static inline AionIface_%s aion_iface_%s_from_iface_%s(AionIface_%s x) {\n    if (x.vt == NULL) return (AionIface_%s){0};\n    if (x.self != NULL) x.vt->inc(x.self);\n    return (AionIface_%s){ x.self, x.vt->as_%s };\n}\n",
				sup.Name, sup.Name, id.Name, id.Name, sup.Name, sup.Name, sup.Name)
		}
	}
	out.WriteString("\n")
}

func (g *cgen) emitIfaceImpl(out *bytes.Buffer, id *InterfaceDecl, sd *StructDecl, reach map[string]bool) {
	if !g.willEmitIfaceImpl(id, sd, reach) {
		return
	}
	fmt.Fprintf(out, "static void aion_tramp_%s_%s_inc(void* _p) { aion_ref_%s_inc((AionStruct_%s*)_p); }\n", id.Name, sd.Name, sd.Name, sd.Name)
	fmt.Fprintf(out, "static void aion_tramp_%s_%s_dec(void* _p) { aion_ref_%s_dec((AionStruct_%s*)_p); }\n", id.Name, sd.Name, sd.Name, sd.Name)
	var entries []string
	entries = append(entries, fmt.Sprintf("aion_tramp_%s_%s_inc", id.Name, sd.Name), fmt.Sprintf("aion_tramp_%s_%s_dec", id.Name, sd.Name))
	for _, m := range id.Methods {
		mfn := g.findIfaceMethod(sd.Name, m.Name)
		ps := []string{"void* _p"}
		var callArgs []string
		recvTy := g.paramValTy(mfn.Params[0])
		if strings.HasPrefix(recvTy, "structptr:") || strings.HasPrefix(recvTy, "ref:") {
			callArgs = append(callArgs, fmt.Sprintf("(AionStruct_%s*)_p", sd.Name))
		} else {
			callArgs = append(callArgs, fmt.Sprintf("(*(AionStruct_%s*)_p)", sd.Name))
		}
		for i, p := range m.Params {
			pn := fmt.Sprintf("_a%d", i)
			ps = append(ps, g.cParamType(p)+" "+pn)
			callArgs = append(callArgs, pn)
		}
		tname := fmt.Sprintf("aion_trampm_%s_%s_%s", id.Name, sd.Name, m.Name)
		retCT, gotCT, result := g.ifaceRetC(id.Name, m), "", "_r"
		if gotCT = retCT; len(m.RetTypes) > 1 {
			gotCT = "AionRet_" + mangleIdent(mfn.Name)
			var parts []string
			for i := range m.RetTypes {
				parts = append(parts, fmt.Sprintf("_r.r%d", i))
			}
			result = fmt.Sprintf("(%s){ %s }", retCT, strings.Join(parts, ", "))
		}
		// The lock covers the whole call: the body may read the receiver after running the caller's code.
		lock := "read"
		if mfn.Params[0].Mode == ModeMut {
			lock = "mut"
		}
		nilStop := "if (_p == NULL) aion_fail(AION_MSG_NIL_REF); "
		if strings.HasPrefix(recvTy, "ref:") { // the method takes the Ref itself, which may be nil
			nilStop = ""
		}
		fmt.Fprintf(out, "static %s %s(%s) { %saion_ref_borrow_%s(_p); %s _r = %s(%s); aion_ref_release_%s(_p); return %s; }\n",
			retCT, tname, strings.Join(ps, ", "), nilStop, lock, gotCT, cFuncName(mfn.Name), strings.Join(callArgs, ", "), lock, result)
		entries = append(entries, tname)
	}
	for _, sup := range g.ifaceList {
		if g.ifaceUpcastsTo(id, sup) {
			if g.willEmitIfaceImpl(sup, sd, reach) {
				entries = append(entries, fmt.Sprintf("&aion_vt_%s_%s", sup.Name, sd.Name))
			} else {
				entries = append(entries, "NULL")
			}
		}
	}
	fmt.Fprintf(out, "static const AionVTable_%s aion_vt_%s_%s = { %s };\n", id.Name, id.Name, sd.Name, strings.Join(entries, ", "))
	if mfn, _ := ifaceNeedsRef(g.funcs, sd.Name, id); mfn == nil {
		fmt.Fprintf(out, "static inline AionIface_%s aion_iface_%s_from_%s(AionStruct_%s v) { return (AionIface_%s){ (void*)aion_ref_%s_new(v), &aion_vt_%s_%s }; }\n", id.Name, id.Name, sd.Name, sd.Name, id.Name, sd.Name, id.Name, sd.Name)
	}
	fmt.Fprintf(out, "static inline AionIface_%s aion_iface_%s_from_Ref_%s(AionStruct_%s* p) { aion_ref_%s_inc(p); return (AionIface_%s){ (void*)p, &aion_vt_%s_%s }; }\n\n", id.Name, id.Name, sd.Name, sd.Name, sd.Name, id.Name, id.Name, sd.Name)
}

func topoSortStructs(structs []*StructDecl) []*StructDecl {
	byName := make(map[string]*StructDecl, len(structs))
	for _, sd := range structs {
		byName[sd.Name] = sd
	}
	visited := make(map[string]int, len(structs))
	out := make([]*StructDecl, 0, len(structs))
	var visit func(sd *StructDecl)
	visit = func(sd *StructDecl) {
		if visited[sd.Name] != 0 {
			return
		}
		visited[sd.Name] = 1
		for _, fld := range sd.Fields {
			if dep, ok := byName[fld.Type.Name]; ok {
				visit(dep)
			}
		}
		visited[sd.Name] = 2
		out = append(out, sd)
	}
	for _, sd := range structs {
		visit(sd)
	}
	return out
}

func (g *cgen) emitStructHelpers(out *bytes.Buffer, sd *StructDecl) {
	fmt.Fprintf(out, "static inline void aion_struct_%s_inc(AionStruct_%s x) {\n    (void)x;\n", sd.Name, sd.Name)
	for _, fld := range sd.Fields {
		ft := g.valTy(fld.Type)
		if g.isManagedRC(ft) {
			fmt.Fprintf(out, "    %s;\n", g.rcInc("x."+cIdent(fld.Name), ft))
		}
	}
	fmt.Fprintf(out, "}\n")
	fmt.Fprintf(out, "static inline void aion_struct_%s_dec(AionStruct_%s x) {\n    (void)x;\n", sd.Name, sd.Name)
	for _, fld := range sd.Fields {
		ft := g.valTy(fld.Type)
		if g.isManagedRC(ft) {
			fmt.Fprintf(out, "    %s;\n", g.rcDec("x."+cIdent(fld.Name), ft))
		}
	}
	fmt.Fprintf(out, "}\n")
	fmt.Fprintf(out, "static inline AionStruct_%s* aion_ref_%s_new(AionStruct_%s init) {\n", sd.Name, sd.Name, sd.Name)
	fmt.Fprintf(out, "    AionStruct_%s* p = (AionStruct_%s*)aion_rc_alloc((int64_t)sizeof(AionStruct_%s));\n", sd.Name, sd.Name, sd.Name)
	fmt.Fprintf(out, "    aion_struct_%s_inc(init);\n    *p = init;\n    return p;\n}\n", sd.Name)
	fmt.Fprintf(out, "static inline void aion_ref_%s_inc(AionStruct_%s* p) {\n    if (p != NULL) aion_rc_inc(p);\n}\n", sd.Name, sd.Name)
	fmt.Fprintf(out, "static void aion_ref_%s_destroy(void* _raw) {\n    AionStruct_%s* p = (AionStruct_%s*)_raw;\n    aion_struct_%s_dec(*p);\n    aion_ref_free_header(p);\n}\n", sd.Name, sd.Name, sd.Name, sd.Name)
	fmt.Fprintf(out, "static inline void aion_ref_%s_dec(AionStruct_%s* p) {\n", sd.Name, sd.Name)
	fmt.Fprintf(out, "    if (p != NULL && aion_rc_dec_check(p)) {\n        aion_drop_run((void*)p, aion_ref_%s_destroy);\n    }\n}\n", sd.Name)
	fmt.Fprintf(out, "static inline void aion_ref_%s_dec_void(void* p) { aion_ref_%s_dec((AionStruct_%s*)p); }\n", sd.Name, sd.Name, sd.Name)
	fmt.Fprintf(out, "%s(AionSlice_%s, AionStruct_%s, ((AionStruct_%s){0}), aion_struct_%s_inc(_e), aion_struct_%s_dec(_e))\n\n", g.sliceMacro("slice:"+sd.Name), sd.Name, sd.Name, sd.Name, sd.Name, sd.Name)
}

type valueTypeDecl struct {
	sd    *StructDecl
	ed    *EnumDecl
	arrTy string
}

func topoSortValueTypes(structs []*StructDecl, enums []*EnumDecl, arrays []string, g *cgen) ([]*StructDecl, []*EnumDecl, []valueTypeDecl) {
	sByName := make(map[string]*StructDecl, len(structs))
	for _, sd := range structs {
		sByName[sd.Name] = sd
	}
	eByName := make(map[string]*EnumDecl, len(enums))
	for _, ed := range enums {
		eByName[ed.Name] = ed
	}
	aSet := make(map[string]bool, len(arrays))
	for _, at := range arrays {
		aSet[at] = true
	}
	visited := make(map[string]int, len(structs)+len(enums)+len(arrays))
	outS := make([]*StructDecl, 0, len(structs))
	outE := make([]*EnumDecl, 0, len(enums))
	outAll := make([]valueTypeDecl, 0, len(structs)+len(enums)+len(arrays))
	var visitS func(sd *StructDecl)
	var visitE func(ed *EnumDecl)
	var visitA func(at string)
	visitTypeName := func(nm string) {
		if depS, ok := sByName[nm]; ok {
			visitS(depS)
		} else if depE, ok := eByName[nm]; ok {
			visitE(depE)
		}
	}
	visitTypeRef := func(t TypeRef) {
		if t.Name == "Array" && g != nil {
			visitA(g.valTy(t))
			return
		}
		visitTypeName(t.Name)
	}
	visitA = func(at string) {
		if !aSet[at] {
			return
		}
		k := "A:" + at
		if visited[k] != 0 {
			return
		}
		visited[k] = 1
		if _, et, ok := arrayValTyParts(at); ok {
			switch {
			case strings.HasPrefix(et, "struct:"):
				visitTypeName(strings.TrimPrefix(et, "struct:"))
			case strings.HasPrefix(et, "enum:"):
				visitTypeName(strings.TrimPrefix(et, "enum:"))
			case strings.HasPrefix(et, "arr:"):
				visitA(et)
			}
		}
		visited[k] = 2
		outAll = append(outAll, valueTypeDecl{arrTy: at})
	}
	visitS = func(sd *StructDecl) {
		k := "S:" + sd.Name
		if visited[k] != 0 {
			return
		}
		visited[k] = 1
		for _, fld := range sd.Fields {
			visitTypeRef(fld.Type)
		}
		visited[k] = 2
		outS = append(outS, sd)
		outAll = append(outAll, valueTypeDecl{sd: sd})
	}
	visitE = func(ed *EnumDecl) {
		k := "E:" + ed.Name
		if visited[k] != 0 {
			return
		}
		visited[k] = 1
		for _, v := range ed.Variants {
			if v.HasType {
				visitTypeRef(v.Type)
			}
		}
		visited[k] = 2
		outE = append(outE, ed)
		outAll = append(outAll, valueTypeDecl{ed: ed})
	}
	for _, sd := range structs {
		visitS(sd)
	}
	for _, ed := range enums {
		visitE(ed)
	}
	for _, at := range arrays {
		visitA(at)
	}
	return outS, outE, outAll
}

func (g *cgen) emitEnumStructDef(out *bytes.Buffer, ed *EnumDecl) {
	fmt.Fprintf(out, "struct AionEnum_%s {\n    int32_t tag;\n    union {\n        int64_t _dummy;\n", ed.Name)
	for _, v := range ed.Variants {
		if v.HasType {
			fmt.Fprintf(out, "        %s v_%s;\n", cType(g.valTy(v.Type)), v.Name)
		}
	}
	fmt.Fprintf(out, "    } u;\n};\n\n")
}

func (g *cgen) emitEnumHelpers(out *bytes.Buffer, ed *EnumDecl) {
	fmt.Fprintf(out, "static inline void aion_enum_%s_inc(AionEnum_%s x) {\n    switch (x.tag) {\n", ed.Name, ed.Name)
	for i, v := range ed.Variants {
		if v.HasType {
			vt := g.valTy(v.Type)
			if g.isManagedRC(vt) {
				fmt.Fprintf(out, "    case %d: %s; break;\n", i, g.rcInc("x.u.v_"+v.Name, vt))
			}
		}
	}
	fmt.Fprintf(out, "    default: break;\n    }\n}\n")

	fmt.Fprintf(out, "static inline void aion_enum_%s_dec(AionEnum_%s x) {\n    switch (x.tag) {\n", ed.Name, ed.Name)
	for i, v := range ed.Variants {
		if v.HasType {
			vt := g.valTy(v.Type)
			if g.isManagedRC(vt) {
				fmt.Fprintf(out, "    case %d: %s; break;\n", i, g.rcDec("x.u.v_"+v.Name, vt))
			}
		}
	}
	fmt.Fprintf(out, "    default: break;\n    }\n}\n")

	for i, v := range ed.Variants {
		if v.HasType {
			vt := g.valTy(v.Type)
			fmt.Fprintf(out, "static inline AionEnum_%s aion_enum_%s_make_%s(%s val) {\n", ed.Name, ed.Name, v.Name, cType(vt))
			if g.isManagedRC(vt) {
				fmt.Fprintf(out, "    %s;\n", g.rcInc("val", vt))
			}
			fmt.Fprintf(out, "    AionEnum_%s r = {0}; r.tag = %d; r.u.v_%s = val; return r;\n}\n", ed.Name, i, v.Name)
			if g.isManagedRC(vt) {
				fmt.Fprintf(out, "static inline AionEnum_%s aion_enum_%s_make_move_%s(%s val) {\n", ed.Name, ed.Name, v.Name, cType(vt))
				fmt.Fprintf(out, "    AionEnum_%s r = {0}; r.tag = %d; r.u.v_%s = val; return r;\n}\n", ed.Name, i, v.Name)
			}
		}
	}
	fmt.Fprintf(out, "%s(AionSlice_%s, AionEnum_%s, ((AionEnum_%s){0}), aion_enum_%s_inc(_e), aion_enum_%s_dec(_e))\n\n", g.sliceMacro("slice:"+ed.Name), ed.Name, ed.Name, ed.Name, ed.Name, ed.Name)
}

func (g *cgen) paramValTy(p Param) string {
	ty := g.valTy(p.Type)
	if p.Mode == ModeMut && strings.HasPrefix(ty, "struct:") {
		return "structptr:" + strings.TrimPrefix(ty, "struct:")
	}
	return ty
}

func (g *cgen) fieldValTy(structName, field string) string {
	if sd, ok := g.structs[structName]; ok {
		for _, fld := range sd.Fields {
			if fld.Name == field {
				return g.valTy(fld.Type)
			}
		}
	}
	return "i64"
}

func cType(ty string) string {
	if strings.HasPrefix(ty, "cap:") {
		return capCType(ty)
	}
	if strings.HasPrefix(ty, "structptr:") {
		return "AionStruct_" + strings.TrimPrefix(ty, "structptr:") + "*"
	}
	if strings.HasPrefix(ty, "ref:") {
		return "AionStruct_" + strings.TrimPrefix(ty, "ref:") + "*"
	}
	if strings.HasPrefix(ty, "struct:") {
		return "AionStruct_" + strings.TrimPrefix(ty, "struct:")
	}
	if strings.HasPrefix(ty, "enum:") {
		return "AionEnum_" + strings.TrimPrefix(ty, "enum:")
	}
	if strings.HasPrefix(ty, "iface:") {
		return "AionIface_" + strings.TrimPrefix(ty, "iface:")
	}
	if strings.HasPrefix(ty, "fn:") {
		return fnCType(ty)
	}
	if strings.HasPrefix(ty, "map:") {
		return mapCType(ty)
	}
	if strings.HasPrefix(ty, "chan:") {
		return chanCType(ty)
	}
	if strings.HasPrefix(ty, "mutex:") {
		return mutexCType(ty)
	}
	if strings.HasPrefix(ty, "arr:") {
		return arrCType(ty)
	}
	if strings.HasPrefix(ty, "slice:ref:") {
		return "AionSlice_Ref_" + strings.TrimPrefix(ty, "slice:ref:")
	}
	if strings.HasPrefix(ty, "slice:chan:") {
		return "AionSlice_" + chanCType(strings.TrimPrefix(ty, "slice:"))
	}
	if strings.HasPrefix(ty, "slice:mutex:") {
		return "AionSlice_" + mutexCType(strings.TrimPrefix(ty, "slice:"))
	}
	switch ty {
	case "wide":
		return "__int128"
	case "i8":
		return "int8_t"
	case "i16":
		return "int16_t"
	case "i32":
		return "int32_t"
	case "i64":
		return "int64_t"
	case "u8":
		return "uint8_t"
	case "u16":
		return "uint16_t"
	case "u32":
		return "uint32_t"
	case "u64":
		return "uint64_t"
	case "f32":
		return "float"
	case "f64":
		return "double"
	case "u8x16":
		return "AionU8x16"
	case "u8x32":
		return "AionU8x32"
	case "f32x4":
		return "AionF32x4"
	case "i32x4":
		return "AionI32x4"
	case "bool":
		return "int"
	case "str":
		return "AionStr"
	case "idmap":
		return "AionIdMap"
	case "weak":
		return "AionWeak"
	case "slice:u8":
		return "AionSliceU8"
	case "slice:i64":
		return "AionSliceI64"
	case "slice:f32":
		return "AionSliceF32"
	case "slice:str":
		return "AionSliceStr"
	case "map:str:i64":
		return "AionMapStrI64"
	case "map:str:str":
		return "AionMapStrStr"
	}
	if strings.HasPrefix(ty, "slice:") {
		return "AionSlice_" + sanitizeCIdent(strings.TrimPrefix(ty, "slice:"))
	}
	return "int64_t"
}

func (g *cgen) fail(sp Span, format string, a ...any) {
	if g.err == nil {
		if sp.Line == 0 && g.curStmtSpan.Line > 0 {
			sp = g.curStmtSpan
		}
		msg := fmt.Sprintf(format, a...)
		if g.fn != nil && g.fn.File != "" && g.fn.File != g.mainPath {
			msg = fmt.Sprintf("%s: %s", g.fn.File, msg)
		}
		g.err = fmt.Errorf("%d:%d: codegen: %s", sp.Line, sp.Col, msg)
	}
}

func isMutHandleParam(p Param, ty string) bool {
	if p.Mode != ModeMut {
		return false
	}
	if strings.HasPrefix(ty, "structptr:") || strings.HasPrefix(ty, "ref:") || strings.HasPrefix(ty, "cap:") {
		return false
	}
	return true
}

func (g *cgen) cParamType(p Param) string {
	pt := g.paramValTy(p)
	if isMutHandleParam(p, pt) {
		return cType(pt) + "*"
	}
	return cType(pt)
}

func (g *cgen) sig(fn *FnDecl, cname string) string {
	var params []string
	for _, p := range fn.Params {
		if p.Ghost {
			continue
		}
		pt := g.cParamType(p)
		if fn.ExternABI == "" && p.Mode == ModeMut && !strings.HasPrefix(g.paramValTy(p), "ref:") && strings.HasSuffix(pt, "*") {
			pt += " restrict"
		}
		params = append(params, pt+" "+cIdent(p.Name))
	}
	if len(params) == 0 {
		params = append(params, "void")
	}
	ret := cType(g.valTy(fn.RetType))
	if len(fn.RetTypes) > 1 {
		ret = "AionRet_" + mangleIdent(fn.Name)
	}
	return fmt.Sprintf("%s %s(%s)", ret, cname, strings.Join(params, ", "))
}

func isStructPtr(ty string) bool { return strings.HasPrefix(ty, "structptr:") }

// prologue binds parameters and emits runtime precondition checks.
func (g *cgen) prologue(buf *bytes.Buffer, fn *FnDecl, needsCallGuard bool) {
	if needsCallGuard {
		buf.WriteString("    int _aion_cg __attribute__((cleanup(aion_call_guard_exit))) = aion_call_guard_enter(); (void)_aion_cg;\n")
	}
	g.push()
	for _, p := range fn.Params {
		ty := g.paramValTy(p)
		v := g.declare(p.Name, ty)
		v.ghost = p.Ghost
		v.mutRef = p.Mode == ModeMut && strings.HasPrefix(ty, "ref:")
		v.ptr = isMutHandleParam(p, ty)
	}
	g.paramVars = map[string]*cvar{}
	for n, v := range g.scopes[0].vars {
		g.paramVars[n] = v
	}
	fm := g.meaning.Fns[fn]
	if fm == nil {
		g.fail(fn.Span, "internal: missing lowered FnMeaning for %q", fn.Name)
		return
	}
	for _, chk := range fm.Requires {
		g.inRequires = true
		c, t := g.expr(chk.CondExpr)
		g.inRequires = false
		g.flushPre("    ")
		fmt.Fprintf(buf, "    if (AION_UNLIKELY(!(%s))) %s;\n", g.val(c, t, t), formatCheckFailC(chk.Kind, fn.Name, chk.Span.Line))
		g.flushTemps("    ")
	}
}

func (g *cgen) emitScopeCleanup(buf *bytes.Buffer, indent string, sc *cscope) {
	g.emitScopeCleanupSkip(buf, indent, sc, "")
}

func (g *cgen) emitScopeCleanupSkip(buf *bytes.Buffer, indent string, sc *cscope, skipName string) {
	for j := len(sc.cleanupLines) - 1; j >= 0; j-- {
		fmt.Fprintf(buf, "%s%s\n", indent, sc.cleanupLines[j])
	}
	for j := len(sc.ownedRC) - 1; j >= 0; j-- {
		rc := sc.ownedRC[j]
		if skipName != "" && rc.name == skipName {
			continue
		}
		fmt.Fprintf(buf, "%s%s;\n", indent, g.rcDec(rc.name, rc.ty))
	}
}

// cStrLit writes s as a C string literal with exactly its bytes. Octal escapes stop after
// three digits, so a following character never joins them; "?" is escaped against trigraphs.
func cStrLit(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '\n':
			b.WriteString(`\n`)
		case c == '\t':
			b.WriteString(`\t`)
		case c == '\r':
			b.WriteString(`\r`)
		case c == '"' || c == '\\' || c == '?' && i > 0 && s[i-1] == '?':
			b.WriteByte('\\')
			b.WriteByte(c)
		case c < 0x20 || c >= 0x7f:
			fmt.Fprintf(&b, `\%03o`, c)
		default:
			b.WriteByte(c)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// traceFile is the name of a source file in run-time traces. An absolute path depends on
// where the project lives, so it is cut to the part below its module or the main file's folder.
func (g *cgen) traceFile(file string) string {
	if !filepath.IsAbs(file) {
		return filepath.ToSlash(file)
	}
	if n, ok := g.traceFiles[file]; ok {
		return n
	}
	name := filepath.Base(file)
	if mod, ok := findAionMod(file); ok {
		if rel, err := filepath.Rel(mod.Root, file); err == nil {
			name = filepath.ToSlash(rel)
			if mod.Module != "" && mod.Root != g.mainRoot() {
				name = mod.Module + "/" + name
			}
		}
	} else if rel, err := filepath.Rel(g.mainRoot(), file); err == nil && !strings.HasPrefix(rel, "..") {
		name = filepath.ToSlash(rel)
	} else {
		name = filepath.Base(filepath.Dir(file)) + "/" + name
	}
	if g.traceFiles == nil {
		g.traceFiles = map[string]string{}
	}
	g.traceFiles[file] = name
	return name
}

// mainRoot is the module folder of the main file, or the main file's own folder.
func (g *cgen) mainRoot() string {
	if g.root == "" {
		if mod, ok := findAionMod(g.mainPath); ok {
			g.root = mod.Root
		} else if abs, err := filepath.Abs(g.mainPath); err == nil {
			g.root = filepath.Dir(abs)
		}
	}
	return g.root
}

func (g *cgen) emitLineDirective(buf *bytes.Buffer, file string, line int) {
	if g.cfg.DebugInfo && file != "" && line > 0 {
		fmt.Fprintf(buf, "#line %d %s\n", line, cStrLit(file))
	}
}

// collectFnGhostVars records all ghost parameter and `ghost var` names in fn.
func collectFnGhostVars(fn *FnDecl) map[string]bool {
	out := map[string]bool{}
	if fn == nil {
		return out
	}
	for _, p := range fn.Params {
		if p.Ghost || fn.Ghost {
			out[p.Name] = true
		}
	}
	var walk func([]Stmt)
	walk = func(ss []Stmt) {
		for _, st := range ss {
			switch s := st.(type) {
			case *VarDeclStmt:
				if s.Ghost {
					out[s.Name] = true
				}
			case *IfStmt:
				walk(s.Then)
				walk(s.Else)
			case *WhileStmt:
				walk(s.Body)
			case *RegionStmt:
				walk(s.Body)
			case *WithStmt:
				walk(s.Body)
			case *MatchStmt:
				for _, arm := range s.Arms {
					walk(arm.Body)
				}
			case *SwitchStmt:
				for _, sc := range s.Cases {
					walk(sc.Body)
				}
			}
		}
	}
	walk(fn.Body)
	return out
}

// walkRuntimeCalls walks only non-erased runtime statements (skipping GhostBlockStmt, ghost vars, and ghost/lemma calls).
func walkRuntimeCalls(stmts []Stmt, funcs map[string]*FnDecl, f func(*CallExpr)) {
	for _, st := range stmts {
		switch s := st.(type) {
		case *GhostBlockStmt:
			continue
		case *VarDeclStmt:
			if s.Ghost {
				continue
			}
			walkCalls([]Stmt{s}, f)
		case *ExprStmt:
			if ce, ok := s.Expr.(*CallExpr); ok {
				if fn := funcs[ce.Callee]; (fn != nil && fn.Ghost) || (fn == nil && isProofStmtCall(ce.Callee)) {
					continue
				}
			}
			walkCalls([]Stmt{s}, f)
		case *IfStmt:
			walkCalls([]Stmt{&ExprStmt{Expr: s.Cond}}, f)
			walkRuntimeCalls(s.Then, funcs, f)
			walkRuntimeCalls(s.Else, funcs, f)
		case *WhileStmt:
			walkCalls([]Stmt{&ExprStmt{Expr: s.Cond}}, f)
			walkRuntimeCalls(s.Body, funcs, f)
		case *RegionStmt:
			walkRuntimeCalls(s.Body, funcs, f)
		case *WithStmt:
			walkCalls([]Stmt{&ExprStmt{Expr: s.Target}}, f)
			walkRuntimeCalls(s.Body, funcs, f)
		case *MatchStmt:
			walkCalls([]Stmt{&ExprStmt{Expr: s.Expr}}, f)
			for _, arm := range s.Arms {
				walkRuntimeCalls(arm.Body, funcs, f)
			}
		case *SwitchStmt:
			if s.Expr != nil {
				walkCalls([]Stmt{&ExprStmt{Expr: s.Expr}}, f)
			}
			for _, sc := range s.Cases {
				for _, v := range sc.Values {
					walkCalls([]Stmt{&ExprStmt{Expr: v}}, f)
				}
				walkRuntimeCalls(sc.Body, funcs, f)
			}
		case *DeferStmt:
			walkRuntimeCalls([]Stmt{s.Stmt}, funcs, f)
		default:
			walkCalls([]Stmt{st}, f)
		}
	}
}

// stopAtEnd ends a body that promises a result but can run past its last statement.
// The checker refuses such bodies; this keeps a miss from returning an invented zero.
func (g *cgen) stopAtEnd(buf *bytes.Buffer, body []Stmt, name string) {
	if n := len(body); n > 0 {
		if _, ok := body[n-1].(*ReturnStmt); ok {
			return
		}
	}
	fmt.Fprintf(buf, "    %s;\n", formatCheckFailC(CheckFallthroughReturn, name))
}

func (g *cgen) allEnsuresProven(fn *FnDecl) bool {
	fm := g.meaning.Fns[fn]
	if fm == nil || len(fm.Ensures) == 0 {
		return false
	}
	for _, chk := range fm.Ensures {
		if !chk.IsProven() {
			return false
		}
	}
	return true
}
