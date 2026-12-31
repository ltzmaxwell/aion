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
	"sort"
	"strings"
	"sync"
)

// Track 4A-lite: Dev Separate `.o` Compilation (`runtime_<profile>.o` + per-`std` `.o` + user `.o`).
//
// Scope & Soundness:
// - Active for development builds (`--dev` / default dev `aionc test`) when persistent cache is enabled.
// - Release builds (`--release`), `--viper-opt`, `--sim`, sandboxed builds, Metal, and `-g` remain single-file
//   so cross-package inlining, interprocedural proof elision, and DWARF dsymutil remain untouched.
// - Every `.o` embeds a link-time reference to `aion_profile_<hash>` defined ONLY in `runtime_<profile>.o`,
//   making accidental linking across ABI profiles (e.g. single-threaded vs atomic-RC, ASan vs normal) a hard link error.
// - All mutable runtime globals live exclusively in `runtime_<profile>.o` (`-DAION_RUNTIME_IMPL`); every other TU
//   sees pure `extern` declarations (`-DAION_RUNTIME_DECL_ONLY`).

// SeparateBuildStats records cache hits and emitted object paths for diagnostics & verification tests.
type SeparateBuildStats struct {
	ProfileHash     string
	RuntimeObj      string
	RuntimeCacheHit bool
	StdObjs         []string
	StdCacheHits    int
	StdCacheMisses  int
	UserObj         string
}

var (
	sdkPathOnce sync.Once
	sdkPathVal  string
)

func hostSDKPath() string {
	sdkPathOnce.Do(func() {
		if runtime.GOOS == "darwin" {
			if out, err := exec.Command("xcrun", "--show-sdk-path").Output(); err == nil {
				sdkPathVal = strings.TrimSpace(string(out))
			}
		}
	})
	return sdkPathVal
}

// stdPkgKey returns a sanitized cache key (e.g. "std_http", "std_encoding_json") if filePath
// lies under the Aion stdlib directory, or "" otherwise.
func stdPkgKey(filePath string) string {
	rel, ok := canonicalStdlibRel(filePath)
	if !ok {
		return ""
	}
	dir := filepath.ToSlash(filepath.Dir(rel))
	if dir == "." || dir == "" {
		return ""
	}
	var b strings.Builder
	b.WriteString("std_")
	for _, r := range dir {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

func canSeparateBuild(f *File, cc string, storeRoot string) bool {
	if f == nil || storeRoot == "" || os.Getenv("AION_NO_SEPARATE_BUILD") == "1" {
		return false
	}
	cfg := f.cfg()
	if !devBuildFor(f) || cfg.ViperOpt || cfg.ReportElided || cfg.SimMode || cfg.TargetMetal || cfg.DebugInfo || f.Sandbox != nil {
		return false
	}
	baseCC := filepath.Base(cc)
	if !strings.Contains(baseCC, "clang") && !strings.Contains(baseCC, "gcc") && baseCC != "cc" {
		return false
	}
	return true
}

// reachableFrom computes the transitive set of reachable functions starting from seeds,
// scoped to the functions, structs, and interfaces present on g.
func (g *cgen) reachableFrom(seeds []string, includeStructRules bool, stdAllowed func(*FnDecl) bool) map[string]bool {
	reach := map[string]bool{}
	var visit func(name string)
	visit = func(name string) {
		fn, ok := g.funcs[name]
		if !ok || reach[name] || fn.Ghost {
			return
		}
		reach[name] = true
		if fn.ExternABI != "" {
			return
		}
		onCall := func(c *CallExpr) {
			if callee, ok := g.funcs[c.Callee]; ok {
				if !callee.Ghost {
					visit(c.Callee)
				}
			} else if dot := strings.IndexByte(c.Callee, '.'); dot > 0 {
				suffix := c.Callee[dot:]
				for fname, cand := range g.funcs {
					if cand.Recv == nil || !strings.HasSuffix(fname, suffix) {
						continue
					}
					if stdAllowed != nil && !stdAllowed(cand) {
						continue
					}
					visit(fname)
				}
			}
		}
		walkRuntimeCalls(fn.Body, g.funcs, onCall)
		for _, ct := range fn.Contracts {
			walkExprCalls(ct.Expr, onCall)
		}
		walkIdentRefs(fn.Body, func(idName string) {
			if _, isFn := g.funcs[idName]; isFn {
				visit(idName)
			}
		})
	}
	for _, s := range seeds {
		visit(s)
	}
	if includeStructRules {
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
	}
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

// computeStdOnlyTypes computes the closed set of concrete structs, enums, and interfaces
// that belong strictly to stdlib (or built-in prelude) and never reference any user type.
func computeStdOnlyTypes(f *File) (map[string]bool, map[string]bool, map[string]bool, func(TypeRef) bool) {
	isStdDecl := func(file string) bool {
		return file == "" || stdPkgKey(file) != ""
	}
	stdS := map[string]bool{}
	stdE := map[string]bool{}
	stdI := map[string]bool{}
	allS := map[string]*StructDecl{}
	allE := map[string]*EnumDecl{}
	allI := map[string]*InterfaceDecl{}
	for _, sd := range f.Structs {
		if len(sd.TypeParams) > 0 {
			continue
		}
		allS[sd.Name] = sd
		if isStdDecl(sd.File) {
			stdS[sd.Name] = true
		}
	}
	for _, ed := range f.Enums {
		if len(ed.TypeParams) > 0 {
			continue
		}
		allE[ed.Name] = ed
		if isStdDecl(ed.File) {
			stdE[ed.Name] = true
		}
	}
	for _, id := range f.Interfaces {
		allI[id.Name] = id
		if isStdDecl(id.File) {
			stdI[id.Name] = true
		}
	}

	var typeIsStd func(tr TypeRef) bool
	typeIsStd = func(tr TypeRef) bool {
		if tr.Name == "" || isIntType(tr.Name) || tr.Name == "f32" || tr.Name == "f64" || tr.Name == "bool" || tr.Name == "str" || tr.Name == "void" || tr.Name == "Unit" || tr.Name == "IdMap" {
			return true
		}
		if tr.Name == "OS" || tr.Name == "IO" || tr.Name == "Dir" || tr.Name == "Net" || tr.Name == "Clock" || tr.Name == "Rand" || tr.Name == "Spawn" || tr.Name == "Exec" || tr.Name == "GPU" {
			return true
		}
		if tr.Name == "Slice" || tr.Name == "Ref" || tr.Name == "Weak" || tr.Name == "Chan" || tr.Name == "Mutex" || tr.Name == "Array" || tr.Name == "Map" || tr.Name == "Func" {
			for _, in := range tr.Inner {
				if in != nil && !typeIsStd(*in) {
					return false
				}
			}
			for _, ta := range tr.TypeArgs {
				if !typeIsStd(ta) {
					return false
				}
			}
			for _, fp := range tr.FnParams {
				if !typeIsStd(fp) {
					return false
				}
			}
			if tr.FnRet != nil && !typeIsStd(*tr.FnRet) {
				return false
			}
			if tr.DType != "" {
				for _, part := range strings.Split(tr.DType, ":") {
					if part != "" {
						if _, ok := allS[part]; ok && !stdS[part] {
							return false
						}
						if _, ok := allE[part]; ok && !stdE[part] {
							return false
						}
						if _, ok := allI[part]; ok && !stdI[part] {
							return false
						}
					}
				}
			}
			return true
		}
		if _, ok := allS[tr.Name]; ok {
			return stdS[tr.Name]
		}
		if _, ok := allE[tr.Name]; ok {
			return stdE[tr.Name]
		}
		if _, ok := allI[tr.Name]; ok {
			return stdI[tr.Name]
		}
		return true
	}

	changed := true
	for changed {
		changed = false
		for name := range stdS {
			sd := allS[name]
			for _, fld := range sd.Fields {
				if !typeIsStd(fld.Type) {
					delete(stdS, name)
					changed = true
					break
				}
			}
		}
		for name := range stdE {
			ed := allE[name]
			for _, v := range ed.Variants {
				if v.HasType && !typeIsStd(v.Type) {
					delete(stdE, name)
					changed = true
					break
				}
			}
		}
		for name := range stdI {
			id := allI[name]
			bad := false
			for _, m := range id.Methods {
				for _, p := range m.Params {
					if !typeIsStd(p.Type) {
						bad = true
						break
					}
				}
				if !bad && !typeIsStd(m.RetType) {
					bad = true
				}
				for _, rt := range m.RetTypes {
					if !typeIsStd(rt) {
						bad = true
						break
					}
				}
				if bad {
					break
				}
			}
			if bad {
				delete(stdI, name)
				changed = true
			}
		}
	}
	return stdS, stdE, stdI, typeIsStd
}

func fnUsesOnlyStdTypes(fn *FnDecl, typeIsStd func(TypeRef) bool) bool {
	if fn == nil {
		return false
	}
	if fn.Recv != nil && !typeIsStd(fn.Recv.Type) {
		return false
	}
	for _, p := range fn.Params {
		if !typeIsStd(p.Type) {
			return false
		}
	}
	if fn.RetType.Name != "" && !typeIsStd(fn.RetType) {
		return false
	}
	for _, rt := range fn.RetTypes {
		if !typeIsStd(rt) {
			return false
		}
	}
	return true
}

func emitRuntimePrelude(cfg CompilerConfig, singleThreaded, hasStructInvs, needCrypto, needTLS, needSqlite, needGPU, needSimd bool) string {
	var head bytes.Buffer
	if cfg.SimMode {
		head.WriteString("#define AION_SIM_MODE 1\n")
	} else if singleThreaded {
		head.WriteString("#define AION_SINGLE_THREADED 1\n")
	}
	if cfg.RCStats {
		head.WriteString("#define AION_RC_STATS 1\n")
	}
	emitCheckKindMacrosC(&head, hasStructInvs, false)
	head.WriteString(aionCRuntimeHeader)
	head.WriteString(aionCSysRuntime)
	head.WriteString(aionCNetRuntime)
	head.WriteString(aionCThreadsRuntime)
	head.WriteString(aionCCapsRuntime)
	head.WriteString(aionCNetUnixRuntime)
	if hasStructInvs {
		head.WriteString(wideRuntimeC)
	}
	if needCrypto {
		head.WriteString(aionCCryptoRuntime)
	}
	if needTLS {
		head.WriteString(aionCTlsOpenSSLRuntime)
	}
	if needSqlite {
		head.WriteString(aionCSqliteRuntime)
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
	return head.String()
}

func computeRuntimeProfileHash(cc string, flags []string, cfg CompilerConfig, runtimePrelude string) string {
	ccResolved, _ := exec.LookPath(cc)
	if ccResolved == "" {
		ccResolved = cc
	}
	h := sha256.New()
	h.Write([]byte("aion-rt-profile-v1\x00"))
	h.Write([]byte(runtime.GOOS + "/" + runtime.GOARCH + "\x00"))
	h.Write([]byte(ccResolved + "\x00" + ccVersion(ccResolved) + "\x00"))
	h.Write([]byte(hostSDKPath() + "\x00"))
	if st, err := os.Stat(ccResolved); err == nil {
		fmt.Fprintf(h, "%d:%d\x00", st.Size(), st.ModTime().UnixNano())
		if st.Size() > 0 && st.Size() < 65536 {
			if scriptBytes, rerr := os.ReadFile(ccResolved); rerr == nil {
				h.Write(scriptBytes)
				h.Write([]byte{0})
			}
		}
	}
	h.Write([]byte(strings.Join(flags, " ") + "\x00"))
	h.Write([]byte(cfg.CacheSalt() + "\x00"))
	writeToolchainEnvHash(h)
	h.Write([]byte(runtimePrelude))
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// genCTUBody emits a single C11 translation unit body (to be compiled with runtime_api_<profile>.pch)
// defining ONLY functions in emitFns (with external linkage) and declaring extern prototypes for protoFns.
func genCTUBody(
	f *File,
	m *Meaning,
	cfg CompilerConfig,
	useConcurrency bool,
	pureReaders map[string]bool,
	structs []*StructDecl,
	enums []*EnumDecl,
	ifaces []*InterfaceDecl,
	emitFns map[string]bool,
	protoFns map[string]bool,
	emitMain bool,
	useElisions bool,
	useCover bool,
	profileHash string,
) (string, error) {
	var el *ProofElisions
	if useElisions {
		el = f.Elisions
	}
	g := &cgen{
		structs:         make(map[string]*StructDecl, len(structs)),
		enums:           make(map[string]*EnumDecl, len(enums)),
		ifaces:          make(map[string]*InterfaceDecl, len(ifaces)),
		ifaceList:       ifaces,
		funcs:           make(map[string]*FnDecl, len(f.Funcs)),
		elisions:        el,
		meaning:         m,
		mainPath:        f.Path,
		rules:           rulesOf(f),
		sandbox:         nil,
		cfg:             cfg,
		usesConcurrency: useConcurrency,
		pureRefReaders:  pureReaders,
		multiTU:         true,
	}
	if useCover {
		g.cover = newCoverCollector(f)
	}
	for _, sd := range structs {
		g.structs[sd.Name] = sd
	}
	for _, ed := range enums {
		g.enums[ed.Name] = ed
	}
	for _, id := range ifaces {
		g.ifaces[id.Name] = id
	}
	for _, fn := range f.Funcs {
		if len(fn.TypeParams) > 0 {
			continue
		}
		g.funcs[fn.Name] = fn
	}

	// Collect containers and closures needed strictly by this TU's types and functions.
	// Passing a shallow File scoped to (structs, enums, ifaces) ensures user structs/enums/maps
	// never leak into std/*.o container scans or bust std/*.o cache keys.
	tuFile := *f
	tuFile.Structs = structs
	tuFile.Enums = enums
	tuFile.Interfaces = ifaces
	customMaps, customChans, customMutexes, customSlices, customArrays, fnSigs, closures, fnWraps := g.collectMapsAndClosures(&tuFile, protoFns)

	// Collect the exact set of closures lexically contained in emitFns (including nested closures),
	// and assign deterministic TU-local closure IDs so std/* TU output never shifts on user edits.
	ownedClosures := map[*FnLitExpr]bool{}
	for _, fn := range f.Funcs {
		if fn.Ghost || len(fn.TypeParams) > 0 || !emitFns[fn.Name] {
			continue
		}
		visitStmts(fn.Body, func(e Expr) {
			if fl, ok := e.(*FnLitExpr); ok {
				ownedClosures[fl] = true
			}
		}, nil)
	}
	var tuClosures []*FnLitExpr
	g.closID = map[*FnLitExpr]int{}
	for _, cl := range closures {
		if ownedClosures[cl] {
			g.closID[cl] = len(tuClosures)
			tuClosures = append(tuClosures, cl)
		}
	}

	// Emit Phase 1..3: forward decls -> struct/enum/container layouts & inline helpers -> extern prototypes.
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
	for _, id := range ifaces {
		g.emitIfaceFwd(&out, id)
	}
	for _, sd := range structs {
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
	for _, ed := range enums {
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
	out.WriteString("\n")

	orderedStructs, orderedEnums, orderedVals := topoSortValueTypes(structs, enums, customArrays, g)
	for _, item := range orderedVals {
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
	for _, id := range ifaces {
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
	for _, id := range ifaces {
		for _, m := range id.Methods {
			if len(m.RetTypes) > 1 {
				fmt.Fprintf(&out, "struct %s {\n", g.ifaceRetC(id.Name, m))
				g.emitRetFields(&out, m.RetTypes)
				fmt.Fprintf(&out, "};\n")
			}
		}
	}

	// Deterministic sorted order of f.Funcs for prototypes and definitions.
	var protoList []*FnDecl
	hasExternC := false
	for _, fn := range f.Funcs {
		if fn.Ghost || len(fn.TypeParams) > 0 {
			continue
		}
		if fn.ExternABI == "C" && (protoFns[fn.Name] || emitMain) {
			hasExternC = true
			protoList = append(protoList, fn)
		} else if protoFns[fn.Name] {
			protoList = append(protoList, fn)
		}
	}
	sort.Slice(protoList, func(i, j int) bool { return protoList[i].Name < protoList[j].Name })

	for _, fn := range protoList {
		if len(fn.RetTypes) > 1 {
			fmt.Fprintf(&out, "typedef struct {\n")
			g.emitRetFields(&out, fn.RetTypes)
			fmt.Fprintf(&out, "} AionRet_%s;\n", mangleIdent(fn.Name))
		}
	}
	if hasExternC {
		out.WriteString("#define AION_STR_(x) #x\n#define AION_STR(x) AION_STR_(x)\n")
	}
	for _, fn := range protoList {
		if fn.ExternABI == "C" {
			cn := fn.Name[strings.LastIndexByte(fn.Name, '.')+1:]
			fmt.Fprintf(&out, "extern %s __asm__(AION_STR(__USER_LABEL_PREFIX__) %q);\n", g.sig(fn, cFuncName(fn.Name)), cn)
		} else {
			fmt.Fprintf(&out, "extern %s;\n", g.sig(fn, cFuncName(fn.Name)))
		}
	}
	out.WriteString("\n")
	g.emitRuleFns(&out, orderedStructs, orderedEnums, customArrays, true)
	g.emitEnumValidFns(&out, orderedStructs, orderedEnums, customArrays, true)
	for _, id := range ifaces {
		for _, sd := range structs {
			if g.willEmitIfaceImpl(id, sd, protoFns) {
				fmt.Fprintf(&out, "static const AionVTable_%s aion_vt_%s_%s;\n", id.Name, id.Name, sd.Name)
			}
		}
	}
	for _, id := range ifaces {
		for _, sd := range structs {
			g.emitIfaceImpl(&out, id, sd, protoFns)
		}
	}
	for _, wn := range fnWraps {
		if protoFns[wn] || (g.funcs[wn] != nil && g.funcs[wn].ExternABI == "C" && emitMain) {
			g.emitFnWrap(&out, wn)
		}
	}
	for cid := len(tuClosures) - 1; cid >= 0; cid-- {
		g.emitClosure(&out, tuClosures[cid], cid)
	}
	g.emitRuleFns(&out, orderedStructs, orderedEnums, customArrays, false)
	g.emitEnumValidFns(&out, orderedStructs, orderedEnums, customArrays, false)

	// Emit function bodies ONLY for functions owned by this TU.
	for _, fn := range protoList {
		if fn.ExternABI != "" || fn.Ghost || !emitFns[fn.Name] {
			continue
		}
		g.emitFn(&out, fn)
	}
	if g.err != nil {
		return "", g.err
	}

	if emitMain {
		if g.funcs["main"] == nil {
			return "", fmt.Errorf("missing entry point: func main is not defined")
		}
		mainCall := "aion_main()"
		if mainFn := g.funcs["main"]; mainFn != nil && len(mainFn.Params) == 1 && mainFn.Params[0].Type.Name == "OS" {
			mainCall = "aion_main((AionCapOS){1})"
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
%s    int64_t code = %s;
    aion_timer_shutdown();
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
`, coverInitCall, mainCall, coverFlushCall, coverFlushCall)
	}

	// CP0 Link-Time Profile Lock: every TU references aion_profile_<hash> defined only in runtime_<profile>.o.
	fmt.Fprintf(&out, "\nstatic const int* const aion_profile_stamp_%s __attribute__((used)) = &aion_profile_%s;\n", profileHash, profileHash)

	tailBytes := slices.Insert(out.Bytes(), eqAt, g.eqFns.Bytes()...)
	return string(tailBytes), nil
}

func compileObjectAtomic(ctx context.Context, cc string, flags []string, pchPath, hdrPath, srcPath, finalObj string) error {
	dir := filepath.Dir(finalObj)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tf, err := os.CreateTemp(dir, ".aion_obj_*.o")
	if err != nil {
		return err
	}
	tmpO := tf.Name()
	_ = tf.Close()
	defer os.Remove(tmpO)

	args := append([]string{}, flags...)
	args = append(args, "-Wno-unused-function")
	if pchPath != "" {
		args = append(args, "-include-pch", pchPath)
	} else if hdrPath != "" {
		args = append(args, "-include", hdrPath)
	}
	args = append(args, "-c", srcPath, "-o", tmpO)
	if out, err := exec.CommandContext(ctx, cc, args...).CombinedOutput(); err != nil {
		return fmt.Errorf("%s -c %s failed: %v\n%s", filepath.Base(cc), filepath.Base(srcPath), err, string(out))
	}
	if err := os.Rename(tmpO, finalObj); err != nil {
		if _, serr := os.Stat(finalObj); serr == nil {
			return nil
		}
		return err
	}
	return nil
}

func ensureRuntimeObject(ctx context.Context, cc string, flags []string, runtimePrelude, profileHash, objDir string) (string, bool, error) {
	finalObj := filepath.Join(objDir, "runtime_"+profileHash+".o")
	if _, err := os.Stat(finalObj); err == nil {
		return finalObj, true, nil
	}
	mu := getPCHLock("rt-obj:" + profileHash)
	mu.Lock()
	defer mu.Unlock()
	if _, err := os.Stat(finalObj); err == nil {
		return finalObj, true, nil
	}
	if err := os.MkdirAll(objDir, 0o755); err != nil {
		return "", false, err
	}
	cf, err := os.CreateTemp(objDir, "runtime_"+profileHash+"_*.c")
	if err != nil {
		return "", false, err
	}
	tmpC := cf.Name()
	defer os.Remove(tmpC)
	rtSrc := fmt.Sprintf("#define AION_RUNTIME_IMPL 1\n%s\nconst int aion_profile_%s = 1;\n", runtimePrelude, profileHash)
	if _, werr := cf.WriteString(rtSrc); werr != nil {
		_ = cf.Close()
		return "", false, werr
	}
	if cerr := cf.Close(); cerr != nil {
		return "", false, cerr
	}
	if err := compileObjectAtomic(ctx, cc, flags, "", "", tmpC, finalObj); err != nil {
		return "", false, err
	}
	return finalObj, false, nil
}

func ensureRuntimeAPIHeaderAndPCH(ctx context.Context, cc string, flags []string, runtimePrelude, profileHash, storeRoot, objDir string) (pchPath string, hdrPath string, err error) {
	apiHdrText := fmt.Sprintf("#define AION_RUNTIME_DECL_ONLY 1\n%s\nextern const int aion_profile_%s;\n", runtimePrelude, profileHash)
	if strings.Contains(filepath.Base(cc), "clang") {
		if p, perr := ensureRuntimePCH(ctx, cc, flags, apiHdrText, storeRoot); perr == nil && p != "" {
			return p, "", nil
		}
	}
	hdrPath = filepath.Join(objDir, "runtime_api_"+profileHash+".h")
	if _, serr := os.Stat(hdrPath); serr != nil {
		if err := os.MkdirAll(objDir, 0o755); err != nil {
			return "", "", err
		}
		if err := writeFileAtomic(hdrPath, []byte(apiHdrText), 0o644); err != nil {
			return "", "", err
		}
	}
	return "", hdrPath, nil
}

// buildNativeSeparate compiles a dev build into runtime_<profile>.o + cached per-std .o + user.o
// and links them into outBin. Returns (usedSeparate, stats, err). If the unit has no eligible std/*
// packages, returns (false, nil, nil) so caller falls back cleanly to single-file compilation.
func buildNativeSeparate(ctx context.Context, f *File, outBin string, cSources []string, cc string, flags, linkFlags []string, storeRoot string) (bool, *SeparateBuildStats, error) {
	m, err := requireMeaning(f, "buildNativeSeparate")
	if err != nil {
		return false, nil, err
	}
	cfg := f.cfg()
	if cfg.TSan {
		cfg.ForceAtomicRC = true
	}

	// Build a planning cgen to determine whole-program reachability and runtime feature flags.
	planG := &cgen{
		structs:         make(map[string]*StructDecl),
		enums:           make(map[string]*EnumDecl),
		ifaces:          make(map[string]*InterfaceDecl),
		ifaceList:       f.Interfaces,
		funcs:           make(map[string]*FnDecl),
		meaning:         m,
		mainPath:        f.Path,
		rules:           rulesOf(f),
		cfg:             cfg,
		usesConcurrency: unitUsesConcurrency(f),
		pureRefReaders:  computePureRefReaders(f),
	}
	var allStructs []*StructDecl
	for _, sd := range f.Structs {
		if len(sd.TypeParams) == 0 {
			allStructs = append(allStructs, sd)
			planG.structs[sd.Name] = sd
		}
	}
	var allEnums []*EnumDecl
	for _, ed := range f.Enums {
		if len(ed.TypeParams) == 0 {
			allEnums = append(allEnums, ed)
			planG.enums[ed.Name] = ed
		}
	}
	for _, id := range f.Interfaces {
		planG.ifaces[id.Name] = id
	}
	for _, fn := range f.Funcs {
		if len(fn.TypeParams) == 0 {
			planG.funcs[fn.Name] = fn
		}
	}
	reach := planG.reachable()
	_, customChans, customMutexes, _, _, _, _, _ := planG.collectMapsAndClosures(f, reach)

	// Partition reachable functions into per-std packages vs user TU.
	stdPkgFns := map[string][]string{}
	for fname := range reach {
		fn := planG.funcs[fname]
		if fn == nil || !fn.Imported || fn.Template != nil || len(fn.TypeParams) > 0 || fn.ExternABI != "" || fn.Ghost {
			continue
		}
		if fn.Name == "main" || fn.Name == ownMainName {
			continue
		}
		if pk := stdPkgKey(fn.File); pk != "" {
			stdPkgFns[pk] = append(stdPkgFns[pk], fname)
		}
	}
	if len(stdPkgFns) == 0 {
		return false, nil, nil
	}

	stdSMap, stdEMap, stdIMap, typeIsStd := computeStdOnlyTypes(f)
	stdAllowed := func(fn *FnDecl) bool {
		if fn == nil {
			return false
		}
		if stdPkgKey(fn.File) == "" && fn.Pkg != preludeOriginPkg && fn.ExternABI == "" {
			return false
		}
		return fnUsesOnlyStdTypes(fn, typeIsStd)
	}
	var stdStructs []*StructDecl
	for _, sd := range allStructs {
		if stdSMap[sd.Name] {
			stdStructs = append(stdStructs, sd)
		}
	}
	var stdEnums []*EnumDecl
	for _, ed := range allEnums {
		if stdEMap[ed.Name] {
			stdEnums = append(stdEnums, ed)
		}
	}
	var stdIfaces []*InterfaceDecl
	var userIfaces []*InterfaceDecl
	for _, id := range f.Interfaces {
		if stdIMap[id.Name] {
			stdIfaces = append(stdIfaces, id)
		} else {
			userIfaces = append(userIfaces, id)
		}
	}
	// CP6 Guard #4: If any std interface structurally upcasts to a user interface, its
	// AionVTable_<StdIface> layout in user.o has extra `as_<UserIface>` slots absent from std/*.o.
	// Fall back cleanly to single-file compilation in that case so vtable layouts never diverge.
	for _, sid := range stdIfaces {
		for _, uid := range userIfaces {
			if planG.ifaceUpcastsTo(sid, uid) {
				return false, nil, nil
			}
		}
	}

	// Build a std-only cgen for computing per-std-package transitive reachability strictly inside stdlib.
	stdPlanG := &cgen{
		structs:         make(map[string]*StructDecl, len(stdStructs)),
		enums:           make(map[string]*EnumDecl, len(stdEnums)),
		ifaces:          make(map[string]*InterfaceDecl, len(stdIfaces)),
		ifaceList:       stdIfaces,
		funcs:           planG.funcs,
		meaning:         m,
		mainPath:        f.Path,
		rules:           rulesOf(f),
		cfg:             cfg,
		usesConcurrency: planG.usesConcurrency,
		pureRefReaders:  planG.pureRefReaders,
	}
	for _, sd := range stdStructs {
		stdPlanG.structs[sd.Name] = sd
	}
	for _, ed := range stdEnums {
		stdPlanG.enums[ed.Name] = ed
	}
	for _, id := range stdIfaces {
		stdPlanG.ifaces[id.Name] = id
	}

	// Sort std packages deterministically and filter out any std pkg whose transitive closure
	// touches a non-std function (e.g. white-box test injecting functions into stdlib).
	pkgKeys := make([]string, 0, len(stdPkgFns))
	for pk := range stdPkgFns {
		pkgKeys = append(pkgKeys, pk)
	}
	sort.Strings(pkgKeys)

	stdOwned := map[string]bool{}
	type stdUnitPlan struct {
		key      string
		emitFns  map[string]bool
		protoFns map[string]bool
	}
	var stdPlans []stdUnitPlan
	for _, pk := range pkgKeys {
		fns := stdPkgFns[pk]
		sort.Strings(fns)
		tuReach := stdPlanG.reachableFrom(fns, true, stdAllowed)
		safe := true
		for rname := range tuReach {
			rfn := planG.funcs[rname]
			if !stdAllowed(rfn) {
				safe = false
				break
			}
			// If a std fn calls a monomorphized generic using user types, keep this pkg in user.o.
			if rfn.Template != nil && stdPkgKey(rfn.File) == "" {
				safe = false
				break
			}
		}
		if !safe {
			continue
		}
		emitSet := map[string]bool{}
		for _, fnName := range fns {
			emitSet[fnName] = true
			stdOwned[fnName] = true
		}
		stdPlans = append(stdPlans, stdUnitPlan{key: pk, emitFns: emitSet, protoFns: tuReach})
	}
	if len(stdPlans) == 0 {
		return false, nil, nil
	}

	userEmitFns := map[string]bool{}
	for fname := range reach {
		if !stdOwned[fname] {
			userEmitFns[fname] = true
		}
	}

	singleThreaded := !cfg.ForceAtomicRC && !usesConcurrency(f, reach) && len(customChans) == 0 && len(customMutexes) == 0
	hasStructInvs := false
	for _, sd := range allStructs {
		if len(sd.Invariants) > 0 {
			hasStructInvs = true
			break
		}
	}

	// Emit placeholder TU bodies first (using a temporary profile stamp) to detect optional runtime modules
	// (crypto, gpu, simd) accurately across ALL TUs.
	const tempStamp = "__AION_PROFILE_STAMP__"
	stdBodies := make([]string, len(stdPlans))
	for i, sp := range stdPlans {
		body, gerr := genCTUBody(f, m, cfg, planG.usesConcurrency, planG.pureRefReaders,
			stdStructs, stdEnums, stdIfaces, sp.emitFns, sp.protoFns, false, false, false, tempStamp)
		if gerr != nil {
			return false, nil, gerr
		}
		stdBodies[i] = body
	}
	userBody, err := genCTUBody(f, m, cfg, planG.usesConcurrency, planG.pureRefReaders,
		allStructs, allEnums, f.Interfaces, userEmitFns, reach, true, !cfg.NoProofOpt, cfg.Cover, tempStamp)
	if err != nil {
		return false, nil, err
	}

	needCrypto, needTLS, needSqlite, needGPU, needSimd := false, false, fileUsesSqlite(f), false, false
	checkRuntimeNeeds := func(s string) {
		if strings.Contains(s, "aion_ed25519_") || strings.Contains(s, "aion_csprng_bytes") {
			needCrypto = true
		}
		if strings.Contains(s, "aion_tls_sys_") {
			needTLS = true
		}
		if strings.Contains(s, "aion_cap_gpu_") || strings.Contains(s, "aion_cap_os_gpu(") {
			needGPU = true
		}
		if strings.Contains(s, "aion_simd_") || strings.Contains(s, "AionU8x") || strings.Contains(s, "AionF32x4") || strings.Contains(s, "AionI32x4") {
			needSimd = true
		}
	}
	for _, b := range stdBodies {
		checkRuntimeNeeds(b)
	}
	checkRuntimeNeeds(userBody)
	if needSqlite && cfg.SimMode {
		return false, nil, fmt.Errorf("std/sqlite is not supported in --sim mode")
	}
	if needSqlite {
		if !slices.Contains(linkFlags, "-lsqlite3") {
			linkFlags = append(append([]string{}, linkFlags...), "-lsqlite3")
		}
	}

	if needTLS {
		if cfg.SimMode {
			return false, nil, fmt.Errorf("std/tls/sys (OpenSSL) is not supported in deterministic --sim mode")
		}
		sslCfg, sslErr := resolveOpenSSLConfig()
		if sslErr != nil {
			return false, nil, sslErr
		}
		flags = append(append([]string{}, flags...), sslCfg.CFlags...)
		linkFlags = append(append([]string{}, linkFlags...), sslCfg.LDFlags...)
	}

	// Adjust Darwin Accelerate framework flags if GPU is used.
	if runtime.GOOS == "darwin" && needGPU {
		if !slices.Contains(flags, "-DAION_USE_ACCELERATE=1") {
			flags = append(append([]string{}, flags...), "-DAION_USE_ACCELERATE=1")
		}
		if !slices.Contains(linkFlags, "Accelerate") {
			linkFlags = append(append([]string{}, linkFlags...), "-framework", "Accelerate")
		}
	}

	runtimePrelude := emitRuntimePrelude(cfg, singleThreaded, hasStructInvs, needCrypto, needTLS, needSqlite, needGPU, needSimd)
	profileHash := computeRuntimeProfileHash(cc, flags, cfg, runtimePrelude)

	// Substitute actual profile hash stamp into every TU body.
	for i := range stdBodies {
		stdBodies[i] = strings.ReplaceAll(stdBodies[i], tempStamp, profileHash)
	}
	userBody = strings.ReplaceAll(userBody, tempStamp, profileHash)

	objDir := filepath.Join(storeRoot, "obj")
	if err := os.MkdirAll(objDir, 0o755); err != nil {
		return false, nil, err
	}

	// Build/fetch runtime_<profile>.o and runtime_api_<profile>.pch (or .h).
	rtObj, rtHit, err := ensureRuntimeObject(ctx, cc, flags, runtimePrelude, profileHash, objDir)
	if err != nil {
		return false, nil, err
	}
	pchPath, hdrPath, err := ensureRuntimeAPIHeaderAndPCH(ctx, cc, flags, runtimePrelude, profileHash, storeRoot, objDir)
	if err != nil {
		return false, nil, err
	}

	stats := &SeparateBuildStats{
		ProfileHash:     profileHash,
		RuntimeObj:      rtObj,
		RuntimeCacheHit: rtHit,
	}

	// Build/fetch each std_<pkg>_<hash>.o (in parallel when multiple std packages miss cache).
	stdObjPaths := make([]string, len(stdPlans))
	stdHits := make([]bool, len(stdPlans))
	stdErrs := make([]error, len(stdPlans))

	var wg sync.WaitGroup
	sem := make(chan struct{}, min(4, runtime.NumCPU()))
	for i, sp := range stdPlans {
		h := sha256.New()
		h.Write([]byte("aion-std-obj-v1\x00"))
		h.Write([]byte(profileHash + "\x00"))
		h.Write([]byte(stdBodies[i]))
		objKey := hex.EncodeToString(h.Sum(nil))[:20]
		finalObj := filepath.Join(objDir, sp.key+"_"+objKey+".o")
		stdObjPaths[i] = finalObj

		if _, serr := os.Stat(finalObj); serr == nil {
			stdHits[i] = true
			continue
		}
		wg.Add(1)
		go func(idx int, key, body, target string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			mu := getPCHLock("std-obj:" + target)
			mu.Lock()
			defer mu.Unlock()
			if _, serr := os.Stat(target); serr == nil {
				stdHits[idx] = true
				return
			}
			cf, cerr := os.CreateTemp(objDir, key+"_*.c")
			if cerr != nil {
				stdErrs[idx] = cerr
				return
			}
			tmpC := cf.Name()
			defer os.Remove(tmpC)
			if _, werr := cf.WriteString(body); werr != nil {
				_ = cf.Close()
				stdErrs[idx] = werr
				return
			}
			if cerr := cf.Close(); cerr != nil {
				stdErrs[idx] = cerr
				return
			}
			stdErrs[idx] = compileObjectAtomic(ctx, cc, flags, pchPath, hdrPath, tmpC, target)
		}(i, sp.key, stdBodies[i], finalObj)
	}
	wg.Wait()
	for i, serr := range stdErrs {
		if serr != nil {
			return false, nil, fmt.Errorf("compile %s: %w", stdPlans[i].key, serr)
		}
		if stdHits[i] {
			stats.StdCacheHits++
		} else {
			stats.StdCacheMisses++
		}
	}
	stats.StdObjs = stdObjPaths

	// Compile user TU to user.o inside a temporary directory and link all .o files together.
	ccTmpDir, err := os.MkdirTemp("", "aion_sep_*")
	if err != nil {
		return false, nil, err
	}
	defer os.RemoveAll(ccTmpDir)

	userC := filepath.Join(ccTmpDir, "user.c")
	userO := filepath.Join(ccTmpDir, "user.o")
	if err := os.WriteFile(userC, []byte(userBody), 0o600); err != nil {
		return false, nil, err
	}
	if err := compileObjectAtomic(ctx, cc, flags, pchPath, hdrPath, userC, userO); err != nil {
		return false, nil, err
	}
	if os.Getenv("AION_KEEP_USER_OBJ") == "1" {
		if raw, rerr := os.ReadFile(userO); rerr == nil {
			kept := outBin + ".user.o"
			if writeFileAtomic(kept, raw, 0o644) == nil {
				stats.UserObj = kept
			}
		}
	} else {
		stats.UserObj = userO
	}

	// Compile any extra C sources (e.g. aion_test_report.c or user --c-src) cleanly with flags (without PCH).
	var extraObjs []string
	for idx, cs := range cSources {
		co := filepath.Join(ccTmpDir, fmt.Sprintf("extra_%d.o", idx))
		if err := compileObjectAtomic(ctx, cc, flags, "", "", cs, co); err != nil {
			return false, nil, err
		}
		extraObjs = append(extraObjs, co)
	}

	linkArgs := append([]string{}, flags...)
	linkArgs = append(linkArgs, rtObj)
	linkArgs = append(linkArgs, stdObjPaths...)
	linkArgs = append(linkArgs, userO)
	linkArgs = append(linkArgs, extraObjs...)
	linkArgs = append(linkArgs, linkFlags...)
	linkArgs = append(linkArgs, "-o", outBin)

	if out, lerr := exec.CommandContext(ctx, cc, linkArgs...).CombinedOutput(); lerr != nil {
		return false, nil, fmt.Errorf("%s link failed: %v\n%s", filepath.Base(cc), lerr, string(out))
	}
	if (cfg.ASan || cfg.TSan) && runtime.GOOS == "darwin" {
		if dsym, derr := exec.LookPath("dsymutil"); derr == nil {
			_ = exec.CommandContext(ctx, dsym, outBin).Run()
		}
	}
	return true, stats, nil
}
