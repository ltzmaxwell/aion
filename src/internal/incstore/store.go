package incstore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

var (
	incTmpSeq      uint64
	compilerFPOnce sync.Once
	compilerFPVal  string
)

func nextIncSuffix() string {
	seq := atomic.AddUint64(&incTmpSeq, 1)
	return fmt.Sprintf("%d_%d", os.Getpid(), seq)
}

// fileFingerprint returns a stable path+size+mtime fingerprint for an external tool binary
// (e.g. z3, clang, viperserver.jar) so upgrading a binary in-place invalidates caches.
func fileFingerprint(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return "none"
	}
	if resolved, err := exec.LookPath(path); err == nil && resolved != "" {
		path = resolved
	}
	if real, err := filepath.EvalSymlinks(path); err == nil && real != "" {
		path = real
	}
	if st, err := os.Stat(path); err == nil {
		return fmt.Sprintf("%s:%d:%d", path, st.Size(), st.ModTime().UnixNano())
	}
	return path
}

// aionCompilerFingerprint returns a short SHA-256 fingerprint of the running aionc binary
// plus proverID so any compiler rebuild automatically invalidates cached store entries.
func aionCompilerFingerprint() string {
	compilerFPOnce.Do(func() {
		h := sha256.New()
		h.Write([]byte("aion-inc-v3\x00" + proverID + "\x00"))
		if exe, err := os.Executable(); err == nil {
			if raw, rerr := os.ReadFile(exe); rerr == nil {
				h.Write(raw)
			} else if st, serr := os.Stat(exe); serr == nil {
				fmt.Fprintf(h, "%s:%d:%d", exe, st.Size(), st.ModTime().UnixNano())
			}
		}
		compilerFPVal = hex.EncodeToString(h.Sum(nil))[:16]
	})
	return compilerFPVal
}

// ResolveCacheRoot returns where results are remembered, or "" for nowhere: AION_CACHE_DIR, else
// <UserCacheDir>/aion. Results never live inside the project, because anyone who can supply
// project files could then supply "proven", or a program that is not the one in the source.
func ResolveCacheRoot(hintPath string, findModRoot func(string) (string, bool)) string {
	root := strings.TrimSpace(os.Getenv("AION_CACHE_DIR"))
	if root == "" {
		uc, err := os.UserCacheDir()
		if err != nil || uc == "" {
			return ""
		}
		root = filepath.Join(uc, "aion")
	}
	if !filepath.IsAbs(root) {
		return "" // it would follow the current directory, often the project itself
	}
	if hintPath == "" {
		hintPath = "."
	}
	if findModRoot == nil {
		return "" // fail closed: cannot verify root is outside the project
	}
	if modRoot, ok := findModRoot(hintPath); ok && pathInside(root, modRoot) {
		return ""
	}
	return root
}

// IncStore is Aion's definition-addressed persistent cache for Tier-1 proofs,
// Tier-2 Viper per-function verdicts, affected-only test runs, and runtime PCHs.
type IncStore struct {
	Root string
}

func Open(hintPath string, findModRoot func(string) (string, bool)) *IncStore {
	return OpenWithCache(hintPath, true, findModRoot)
}

func OpenWithCache(hintPath string, enabled bool, findModRoot func(string) (string, bool)) *IncStore {
	if !enabled {
		return nil
	}
	root := ResolveCacheRoot(hintPath, findModRoot)
	if root == "" {
		return nil
	}
	return &IncStore{Root: root}
}

type CachedLin struct {
	C map[string]int64 `json:"c,omitempty"`
	K int64            `json:"k"`
}

type CachedEndCall struct {
	FnName string `json:"fn"`
	Span   Span   `json:"span"`
}

type CachedKeptClause struct {
	Callee string `json:"callee"`
	Claim  string `json:"claim"`
	Line   int    `json:"line"`
	Col    int    `json:"col"`
	Held   bool   `json:"held"`
}

type CachedFnEnd struct {
	Valid     bool               `json:"valid"`
	Recursive bool               `json:"recursive,omitempty"`
	Gaps      []endGap           `json:"gaps,omitempty"`
	Calls     []CachedEndCall    `json:"calls,omitempty"`
	Kept      []CachedKeptClause `json:"kept,omitempty"`
}

// CachedProveEntry holds cached Tier-1 per-function proof obligations, optional
// mut-struct field summary, termination summary, and any hidden promises.
type CachedProveEntry struct {
	Key            string               `json:"key"`
	Fn             string               `json:"fn"`
	FnLine         int                  `json:"fn_line,omitempty"`
	Obligations    []Obligation         `json:"obligations"`
	FieldSummary   map[string]CachedLin `json:"field_summary,omitempty"`
	HiddenPromises []HiddenPromise      `json:"hidden_promises,omitempty"`
	EndSummary     *CachedFnEnd         `json:"end_summary,omitempty"`
}

// CachedViperEntry holds a verified Tier-2 Viper verdict for one function.
type CachedViperEntry struct {
	Key     string `json:"key"`
	Fn      string `json:"fn"`
	Backend string `json:"backend"`
	Verdict string `json:"verdict"` // only "verified" is persisted
}

// CachedTestEntry holds a passing, 0-leak test function execution result keyed by transitive def hash.
type CachedTestEntry struct {
	Key       string `json:"key"`
	Fn        string `json:"fn"`
	Pkg       string `json:"pkg"`
	Status    string `json:"status"` // only "pass" is persisted
	Leaks     int    `json:"leaks"`
	ElapsedMs int64  `json:"elapsed_ms"`
}

// ProveCacheStats tracks definition-level proof cache hits and misses.
type ProveCacheStats struct {
	Hits   int `json:"prove_hits"`
	Misses int `json:"prove_misses"`
}

// IncStoreStats summarizes entries stored on disk.
type IncStoreStats struct {
	Root         string `json:"root"`
	ProveEntries int    `json:"prove_entries"`
	ViperEntries int    `json:"viper_entries"`
	TestEntries  int    `json:"test_entries"`
	PCHEntries   int    `json:"pch_entries"`
	BuildEntries int    `json:"build_entries"`
	CertEntries  int    `json:"cert_entries"`
	TotalBytes   int64  `json:"total_bytes"`
}

func (s *IncStore) ProvePath(key string) string {
	return filepath.Join(s.Root, "store", "prove", key+".json")
}

func (s *IncStore) ViperPath(key string) string {
	return filepath.Join(s.Root, "store", "viper", key+".json")
}

func (s *IncStore) TestPath(key string) string {
	return filepath.Join(s.Root, "store", "test", key+".json")
}

func (s *IncStore) LookupProve(key string) (*CachedProveEntry, bool) {
	if s == nil || key == "" {
		return nil, false
	}
	raw, err := os.ReadFile(s.ProvePath(key))
	if err != nil {
		return nil, false
	}
	var e CachedProveEntry
	if err := json.Unmarshal(raw, &e); err != nil || e.Key != key {
		return nil, false
	}
	return &e, true
}

func (s *IncStore) PutProve(key string, e *CachedProveEntry) {
	if s == nil || key == "" || e == nil {
		return
	}
	e.Key = key
	b, err := json.Marshal(e)
	if err != nil {
		return
	}
	_ = writeFileAtomic(s.ProvePath(key), b, 0o644)
}

func (s *IncStore) LookupViper(key string) (*CachedViperEntry, bool) {
	if s == nil || key == "" {
		return nil, false
	}
	raw, err := os.ReadFile(s.ViperPath(key))
	if err != nil {
		return nil, false
	}
	var e CachedViperEntry
	if err := json.Unmarshal(raw, &e); err != nil || e.Key != key || e.Verdict != "verified" {
		return nil, false
	}
	return &e, true
}

func (s *IncStore) PutViper(key string, e *CachedViperEntry) {
	if s == nil || key == "" || e == nil || e.Verdict != "verified" {
		return
	}
	e.Key = key
	b, err := json.Marshal(e)
	if err != nil {
		return
	}
	_ = writeFileAtomic(s.ViperPath(key), b, 0o600)
}

func (s *IncStore) LookupTest(key string) (*CachedTestEntry, bool) {
	if s == nil || key == "" {
		return nil, false
	}
	raw, err := os.ReadFile(s.TestPath(key))
	if err != nil {
		return nil, false
	}
	var e CachedTestEntry
	if err := json.Unmarshal(raw, &e); err != nil || e.Key != key || e.Status != "pass" || e.Leaks != 0 {
		return nil, false
	}
	return &e, true
}

func (s *IncStore) PutTest(key string, e *CachedTestEntry) {
	if s == nil || key == "" || e == nil || e.Status != "pass" || e.Leaks != 0 {
		return
	}
	e.Key = key
	b, err := json.Marshal(e)
	if err != nil {
		return
	}
	_ = writeFileAtomic(s.TestPath(key), b, 0o644)
}

func (s *IncStore) Stats() IncStoreStats {
	st := IncStoreStats{Root: s.Root}
	countDir := func(sub string, suffix string) int {
		dir := filepath.Join(s.Root, sub)
		entries, err := os.ReadDir(dir)
		if err != nil {
			return 0
		}
		n := 0
		for _, de := range entries {
			if de.IsDir() {
				continue
			}
			if suffix == "" || strings.HasSuffix(de.Name(), suffix) {
				n++
			}
			if info, err := de.Info(); err == nil {
				st.TotalBytes += info.Size()
			}
		}
		return n
	}
	st.ProveEntries = countDir(filepath.Join("store", "prove"), ".json")
	st.ViperEntries = countDir(filepath.Join("store", "viper"), ".json")
	st.TestEntries = countDir(filepath.Join("store", "test"), ".json")
	st.PCHEntries = countDir("pch", ".pch")
	st.BuildEntries = countDir("build", ".bin") + countDir("obj", ".o")
	st.CertEntries = countDir("certs", ".cert.json")
	return st
}

// --- Precompiled Header (PCH) Manager ---

var (
	pchLocksMu sync.Mutex
	pchLocks   = map[string]*sync.Mutex{}
	pchHits    uint64
	pchBuilds  uint64
)

func getPCHLock(key string) *sync.Mutex {
	pchLocksMu.Lock()
	defer pchLocksMu.Unlock()
	m, ok := pchLocks[key]
	if !ok {
		m = &sync.Mutex{}
		pchLocks[key] = m
	}
	return m
}

var ccVersions sync.Map

// ccVersion is what the compiler says about itself: on a Mac /usr/bin/clang stays the
// same file when Xcode, and with it the real compiler, is updated.
func ccVersion(cc string) string {
	if v, ok := ccVersions.Load(cc); ok {
		return v.(string)
	}
	out, _ := exec.Command(cc, "--version").Output()
	ccVersions.Store(cc, string(out))
	return string(out)
}

func EnsureRuntimePCH(ctx context.Context, cc string, flags []string, prelude string, cacheRoot string) (string, error) {
	if cacheRoot == "" || prelude == "" {
		return "", nil
	}
	baseCC := filepath.Base(cc)
	if !strings.Contains(baseCC, "clang") {
		return "", nil
	}
	ccResolved, _ := exec.LookPath(cc)
	if ccResolved == "" {
		ccResolved = cc
	}
	h := sha256.New()
	h.Write([]byte("aion-pch-v4\x00"))
	h.Write([]byte(ccResolved + "\x00" + ccVersion(ccResolved) + "\x00"))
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
	h.Write([]byte(prelude))
	key := hex.EncodeToString(h.Sum(nil))[:24]

	pchDir := filepath.Join(cacheRoot, "pch")
	hdrPath := filepath.Join(pchDir, key+".h")
	pchPath := filepath.Join(pchDir, key+".pch")

	if st, err := os.Stat(pchPath); err == nil && st.Size() > 0 {
		if _, herr := os.Stat(hdrPath); herr == nil {
			atomic.AddUint64(&pchHits, 1)
			return pchPath, nil
		}
	}

	mu := getPCHLock(key)
	mu.Lock()
	defer mu.Unlock()

	if st, err := os.Stat(pchPath); err == nil && st.Size() > 0 {
		if _, herr := os.Stat(hdrPath); herr == nil {
			atomic.AddUint64(&pchHits, 1)
			return pchPath, nil
		}
	}

	if err := os.MkdirAll(pchDir, 0o755); err != nil {
		return "", err
	}
	if _, err := os.Stat(hdrPath); err != nil {
		if err := writeFileAtomic(hdrPath, []byte(prelude), 0o644); err != nil {
			return "", err
		}
	}
	tmpPCH := pchPath + ".tmp." + nextIncSuffix()
	args := make([]string, 0, len(flags)+6)
	args = append(args, "-x", "c-header")
	args = append(args, flags...)
	args = append(args, hdrPath, "-o", tmpPCH)
	out, err := exec.CommandContext(ctx, cc, args...).CombinedOutput()
	if err != nil {
		_ = os.Remove(tmpPCH)
		return "", fmt.Errorf("pch compile failed: %v\n%s", err, string(out))
	}
	if err := os.Rename(tmpPCH, pchPath); err != nil {
		_ = os.Remove(tmpPCH)
		return "", err
	}
	atomic.AddUint64(&pchBuilds, 1)
	return pchPath, nil
}

// --- Definition-Addressed Canonical AST Hasher & Dependency Graph ---

type DefGraph struct {
	ConstHash  map[string]string
	StructHash map[string]string
	EnumHash   map[string]string
	IfaceHash  map[string]string
	FnSigHash  map[string]string
	FnBodyHash map[string]string
	FnIsGhost  map[string]bool

	// Direct references from each function.
	FnCallees         map[string]map[string]bool
	FnContractCallees map[string]map[string]bool // callees referenced in fn's own contracts
	FnMutCallees      map[string]map[string]bool // callees receiving a ModeMut arg (may affect fieldSummary)
	FnTypes           map[string]map[string]bool
	FnConsts          map[string]map[string]bool

	// Transitive dependency edges for types and constants (struct fields/invariants, enum variants, iface methods, const inits).
	TypeDepTypes   map[string]map[string]bool
	TypeDepConsts  map[string]map[string]bool
	TypeDepCallees map[string]map[string]bool
	ConstDepConsts map[string]map[string]bool
	ConstDepTypes  map[string]map[string]bool

	// Interface -> implementing struct methods (for sound dynamic dispatch invalidation).
	IfaceImplMethods map[string][]string
}

func buildDefGraph(f *File) *DefGraph {
	dg := &DefGraph{
		ConstHash:         map[string]string{},
		StructHash:        map[string]string{},
		EnumHash:          map[string]string{},
		IfaceHash:         map[string]string{},
		FnSigHash:         map[string]string{},
		FnBodyHash:        map[string]string{},
		FnIsGhost:         map[string]bool{},
		FnCallees:         map[string]map[string]bool{},
		FnContractCallees: map[string]map[string]bool{},
		FnMutCallees:      map[string]map[string]bool{},
		FnTypes:           map[string]map[string]bool{},
		FnConsts:          map[string]map[string]bool{},
		TypeDepTypes:      map[string]map[string]bool{},
		TypeDepConsts:     map[string]map[string]bool{},
		TypeDepCallees:    map[string]map[string]bool{},
		ConstDepConsts:    map[string]map[string]bool{},
		ConstDepTypes:     map[string]map[string]bool{},
		IfaceImplMethods:  map[string][]string{},
	}

	knownFns := map[string]*FnDecl{}
	knownConsts := map[string]*ConstDecl{}
	knownStructs := map[string]*StructDecl{}
	knownEnums := map[string]*EnumDecl{}
	knownIfaces := map[string]*InterfaceDecl{}

	for _, cd := range f.Consts {
		knownConsts[cd.Name] = cd
		dg.ConstHash[cd.Name] = hashConstDecl(cd)
	}
	for _, sd := range f.Structs {
		if len(sd.TypeParams) > 0 {
			continue
		}
		knownStructs[sd.Name] = sd
		dg.StructHash[sd.Name] = hashStructDecl(sd)
	}
	for _, ed := range f.Enums {
		if len(ed.TypeParams) > 0 {
			continue
		}
		knownEnums[ed.Name] = ed
		dg.EnumHash[ed.Name] = hashEnumDecl(ed)
	}
	for _, id := range f.Interfaces {
		knownIfaces[id.Name] = id
		dg.IfaceHash[id.Name] = hashInterfaceDecl(id)
	}
	for _, fn := range f.Funcs {
		if len(fn.TypeParams) > 0 {
			continue
		}
		knownFns[fn.Name] = fn
		dg.FnSigHash[fn.Name] = hashFnSig(fn)
		dg.FnBodyHash[fn.Name] = hashFnBody(fn)
		dg.FnIsGhost[fn.Name] = fn.Ghost
	}

	// Shared AST reference collectors used for functions, types, invariants, and const initializers.
	collectRefs := func(callees, mutCallees, types, consts map[string]bool) (func(TypeRef), func(Expr), func([]Stmt)) {
		var walkType func(TypeRef)
		var walkExpr func(Expr)
		var walkStmts func([]Stmt)

		walkType = func(tr TypeRef) {
			if tr.Name != "" {
				if _, ok := knownStructs[tr.Name]; ok {
					types[tr.Name] = true
				}
				if _, ok := knownEnums[tr.Name]; ok {
					types[tr.Name] = true
				}
				if _, ok := knownIfaces[tr.Name]; ok {
					types[tr.Name] = true
				}
			}
			if tr.DType != "" {
				if _, ok := knownStructs[tr.DType]; ok {
					types[tr.DType] = true
				}
				if _, ok := knownEnums[tr.DType]; ok {
					types[tr.DType] = true
				}
				if _, ok := knownIfaces[tr.DType]; ok {
					types[tr.DType] = true
				}
			}
			for _, p := range tr.FnParams {
				walkType(p)
			}
			if tr.FnRet != nil {
				walkType(*tr.FnRet)
			}
			for _, ct := range tr.FnContracts {
				walkExpr(ct.Expr)
			}
			if tr.ResourceInv != nil {
				walkExpr(tr.ResourceInv.Expr)
			}
			for _, ta := range tr.TypeArgs {
				walkType(ta)
			}
			for _, in := range tr.Inner {
				if in != nil {
					walkType(*in)
				}
			}
		}

		walkExpr = func(e Expr) {
			if e == nil {
				return
			}
			switch x := e.(type) {
			case *IdentExpr:
				if _, ok := knownConsts[x.Name]; ok {
					consts[x.Name] = true
				}
				if _, ok := knownFns[x.Name]; ok && callees != nil {
					callees[x.Name] = true
				}
				if _, ok := knownStructs[x.Name]; ok {
					types[x.Name] = true
				}
				if _, ok := knownEnums[x.Name]; ok {
					types[x.Name] = true
				}
				for _, ta := range x.TypeArgs {
					walkType(ta)
				}
			case *BinaryExpr:
				walkExpr(x.Left)
				walkExpr(x.Right)
			case *UnaryExpr:
				walkExpr(x.X)
			case *TryExpr:
				walkExpr(x.X)
			case *CoalesceExpr:
				walkExpr(x.Left)
				walkExpr(x.Right)
			case *IndexExpr:
				walkExpr(x.BaseExpr)
				walkExpr(x.Index)
				for _, r := range x.Rest {
					walkExpr(r)
				}
			case *FieldExpr:
				walkExpr(x.X)
			case *SliceExpr:
				walkExpr(x.Lo)
				walkExpr(x.Hi)
			case *StructLitExpr:
				if _, ok := knownStructs[x.TypeName]; ok {
					types[x.TypeName] = true
				}
				for _, ta := range x.TypeArgs {
					walkType(ta)
				}
				for _, fld := range x.Fields {
					walkExpr(fld.Value)
				}
			case *FnLitExpr:
				for _, p := range x.Params {
					walkType(p.Type)
				}
				walkType(x.RetType)
				for _, ct := range x.Contracts {
					walkExpr(ct.Expr)
				}
				walkStmts(x.Body)
			case *QuantExpr:
				if x.VarType != nil {
					walkType(*x.VarType)
				}
				walkExpr(x.Collection)
				walkExpr(x.Where)
				walkExpr(x.Body)
			case *CallExpr:
				if x.MakeType != nil {
					walkType(*x.MakeType)
				}
				for _, ta := range x.TypeArgs {
					walkType(ta)
				}
				if resolved := f.ResolvedCalls[x]; resolved != nil {
					if _, ok := knownFns[resolved.Name]; ok && callees != nil {
						callees[resolved.Name] = true
						if mutCallees != nil {
							for _, a := range x.Args {
								if a.Mode == ModeMut {
									mutCallees[resolved.Name] = true
								}
							}
						}
					}
				}
				if _, ok := knownFns[x.Callee]; ok && callees != nil {
					callees[x.Callee] = true
					if mutCallees != nil {
						for _, a := range x.Args {
							if a.Mode == ModeMut {
								mutCallees[x.Callee] = true
							}
						}
					}
				} else if idx := strings.LastIndex(x.Callee, "."); idx > 0 {
					prefix := x.Callee[:idx]
					if _, ok := knownEnums[prefix]; ok {
						types[prefix] = true
					}
					if _, ok := knownIfaces[prefix]; ok {
						types[prefix] = true
					}
					if _, ok := knownStructs[prefix]; ok {
						types[prefix] = true
					}
					// Imported methods may not be desugared; match suffix conservatively.
					if callees != nil {
						suffix := x.Callee[idx:]
						for fname, cand := range knownFns {
							if cand.Recv != nil && strings.HasSuffix(fname, suffix) {
								callees[fname] = true
								if mutCallees != nil && cand.Recv.Mode == ModeMut {
									mutCallees[fname] = true
								}
							}
						}
					}
				}
				for _, a := range x.Args {
					walkExpr(a.Expr)
				}
			}
		}

		walkStmts = func(stmts []Stmt) {
			for _, st := range stmts {
				switch s := st.(type) {
				case *VarDeclStmt:
					if s.Type != nil {
						walkType(*s.Type)
					}
					walkExpr(s.Init)
				case *ConstDeclStmt:
					for _, cd := range s.Decls {
						if cd.Type != nil {
							walkType(*cd.Type)
						}
						walkExpr(cd.Init)
					}
				case *AssignStmt:
					walkExpr(s.Value)
				case *FieldAssignStmt:
					walkExpr(s.Value)
				case *IndexAssignStmt:
					walkExpr(s.Index)
					for _, r := range s.Rest {
						walkExpr(r)
					}
					walkExpr(s.Value)
				case *ExprStmt:
					walkExpr(s.Expr)
				case *MultiVarDeclStmt:
					walkExpr(s.Init)
				case *MultiAssignStmt:
					walkExpr(s.Init)
				case *ReturnStmt:
					walkExpr(s.Value)
					for _, v := range s.Values {
						walkExpr(v)
					}
				case *IfStmt:
					walkExpr(s.Cond)
					walkStmts(s.Then)
					walkStmts(s.Else)
				case *WhileStmt:
					walkExpr(s.Cond)
					for _, inv := range s.Invariants {
						walkExpr(inv.Expr)
					}
					for _, dec := range s.Decreases {
						walkExpr(dec.Expr)
					}
					walkStmts(s.Body)
				case *RegionStmt:
					walkStmts(s.Body)
				case *GhostBlockStmt:
					walkStmts(s.Body)
				case *WithStmt:
					walkExpr(s.Target)
					walkStmts(s.Body)
				case *MatchStmt:
					walkExpr(s.Expr)
					for _, arm := range s.Arms {
						if arm.EnumName != "" {
							if _, ok := knownEnums[arm.EnumName]; ok {
								types[arm.EnumName] = true
							}
						}
						for _, ta := range arm.EnumTypeArgs {
							walkType(ta)
						}
						walkStmts(arm.Body)
					}
				case *SwitchStmt:
					walkExpr(s.Expr)
					for _, sc := range s.Cases {
						for _, v := range sc.Values {
							walkExpr(v)
						}
						walkStmts(sc.Body)
					}
				case *DeferStmt:
					walkStmts([]Stmt{s.Stmt})
				}
			}
		}

		return walkType, walkExpr, walkStmts
	}

	// Collect transitive dependency edges for constants, structs, enums, and interfaces.
	for _, cd := range f.Consts {
		cTypes := map[string]bool{}
		cConsts := map[string]bool{}
		walkType, walkExpr, _ := collectRefs(nil, nil, cTypes, cConsts)
		if cd.Type != nil {
			walkType(*cd.Type)
		}
		walkExpr(cd.Init)
		delete(cConsts, cd.Name)
		dg.ConstDepConsts[cd.Name] = cConsts
		dg.ConstDepTypes[cd.Name] = cTypes
	}
	for _, sd := range f.Structs {
		if len(sd.TypeParams) > 0 {
			continue
		}
		tTypes := map[string]bool{}
		tConsts := map[string]bool{}
		tCallees := map[string]bool{}
		walkType, walkExpr, _ := collectRefs(tCallees, nil, tTypes, tConsts)
		for _, fld := range sd.Fields {
			walkType(fld.Type)
		}
		for _, inv := range sd.Invariants {
			walkExpr(inv.Expr)
		}
		delete(tTypes, sd.Name)
		dg.TypeDepTypes[sd.Name] = tTypes
		dg.TypeDepConsts[sd.Name] = tConsts
		dg.TypeDepCallees[sd.Name] = tCallees
	}
	for _, ed := range f.Enums {
		if len(ed.TypeParams) > 0 {
			continue
		}
		tTypes := map[string]bool{}
		tConsts := map[string]bool{}
		tCallees := map[string]bool{}
		walkType, _, _ := collectRefs(tCallees, nil, tTypes, tConsts)
		for _, v := range ed.Variants {
			if v.HasType {
				walkType(v.Type)
			}
		}
		delete(tTypes, ed.Name)
		dg.TypeDepTypes[ed.Name] = tTypes
		dg.TypeDepConsts[ed.Name] = tConsts
		dg.TypeDepCallees[ed.Name] = tCallees
	}
	for _, id := range f.Interfaces {
		tTypes := map[string]bool{}
		tConsts := map[string]bool{}
		tCallees := map[string]bool{}
		walkType, walkExpr, _ := collectRefs(tCallees, nil, tTypes, tConsts)
		for _, m := range id.Methods {
			for _, p := range m.Params {
				walkType(p.Type)
			}
			walkType(m.RetType)
			for _, rt := range m.RetTypes {
				walkType(rt)
			}
			for _, ct := range m.Contracts {
				walkExpr(ct.Expr)
			}
		}
		delete(tTypes, id.Name)
		dg.TypeDepTypes[id.Name] = tTypes
		dg.TypeDepConsts[id.Name] = tConsts
		dg.TypeDepCallees[id.Name] = tCallees
	}

	// Map each interface to all concrete struct methods matching its method names
	// so any edit to an interface implementor invalidates tests touching that interface.
	for _, id := range f.Interfaces {
		var methods []string
		for _, sd := range f.Structs {
			if len(sd.TypeParams) > 0 {
				continue
			}
			allMatch := true
			var impls []string
			for _, m := range id.Methods {
				cand := sd.Name + "." + m.Name
				if _, ok := knownFns[cand]; ok {
					impls = append(impls, cand)
				} else {
					allMatch = false
					break
				}
			}
			if allMatch && len(impls) > 0 {
				methods = append(methods, impls...)
			}
		}
		sort.Strings(methods)
		dg.IfaceImplMethods[id.Name] = methods
	}

	for _, fn := range f.Funcs {
		if len(fn.TypeParams) > 0 {
			continue
		}
		callees := map[string]bool{}
		contractCallees := map[string]bool{}
		mutCallees := map[string]bool{}
		types := map[string]bool{}
		consts := map[string]bool{}

		walkType, walkExpr, walkStmts := collectRefs(callees, mutCallees, types, consts)
		_, walkContractExpr, _ := collectRefs(contractCallees, nil, types, consts)

		if fn.Recv != nil {
			walkType(fn.Recv.Type)
		}
		for _, p := range fn.Params {
			walkType(p.Type)
		}
		walkType(fn.RetType)
		for _, rt := range fn.RetTypes {
			walkType(rt)
		}
		for _, ct := range fn.Contracts {
			walkExpr(ct.Expr)
			walkContractExpr(ct.Expr)
		}
		walkStmts(fn.Body)

		dg.FnCallees[fn.Name] = callees
		dg.FnContractCallees[fn.Name] = contractCallees
		dg.FnMutCallees[fn.Name] = mutCallees
		dg.FnTypes[fn.Name] = types
		dg.FnConsts[fn.Name] = consts
	}

	return dg
}

// writeDecls adds every type and constant of the file: one can matter to a function that does not
// name it, through a field, a callee's result or another rule.
func (dg *DefGraph) writeDecls(h io.Writer) {
	for _, m := range []map[string]string{dg.StructHash, dg.EnumHash, dg.IfaceHash, dg.ConstHash} {
		names := make([]string, 0, len(m))
		for name := range m {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			fmt.Fprintf(h, "%s:%s\x00", name, m[name])
		}
		fmt.Fprint(h, "\x00")
	}
}

// expandTypeAndConstDeps closes seed type/const sets over nested struct fields,
// struct invariants, enum variants, interface contracts, and chained constants.
func (dg *DefGraph) expandTypeAndConstDeps(types, consts, extraCallees map[string]bool) {
	typeQ := sortedBoolKeys(types)
	constQ := sortedBoolKeys(consts)
	for len(typeQ) > 0 || len(constQ) > 0 {
		for len(typeQ) > 0 {
			t := typeQ[0]
			typeQ = typeQ[1:]
			for nt := range dg.TypeDepTypes[t] {
				if !types[nt] {
					types[nt] = true
					typeQ = append(typeQ, nt)
				}
			}
			for nc := range dg.TypeDepConsts[t] {
				if !consts[nc] {
					consts[nc] = true
					constQ = append(constQ, nc)
				}
			}
			if extraCallees != nil {
				for nf := range dg.TypeDepCallees[t] {
					extraCallees[nf] = true
				}
			}
		}
		for len(constQ) > 0 {
			c := constQ[0]
			constQ = constQ[1:]
			for nc := range dg.ConstDepConsts[c] {
				if !consts[nc] {
					consts[nc] = true
					constQ = append(constQ, nc)
				}
			}
			for nt := range dg.ConstDepTypes[c] {
				if !types[nt] {
					types[nt] = true
					typeQ = append(typeQ, nt)
				}
			}
		}
	}
}

// ProveKey returns the content-addressed Tier-1 proof key for fnName.
func (dg *DefGraph) ProveKey(fnName string) string {
	h := sha256.New()
	h.Write([]byte("prove-v3\x00" + aionCompilerFingerprint() + "\x00"))
	h.Write([]byte("z3:" + fileFingerprint(findZ3Binary()) + "\x00"))
	h.Write([]byte("fn:" + fnName + ":" + dg.FnBodyHash[fnName] + "\x00"))

	seenTypes := map[string]bool{}
	seenConsts := map[string]bool{}
	for t := range dg.FnTypes[fnName] {
		seenTypes[t] = true
	}
	for c := range dg.FnConsts[fnName] {
		seenConsts[c] = true
	}

	// Transitively follow mut callees because fieldSummaries propagate through nested mut calls.
	seenMut := map[string]bool{}
	mutQ := sortedBoolKeys(dg.FnMutCallees[fnName])
	for _, mc := range mutQ {
		if mc != fnName {
			seenMut[mc] = true
		}
	}
	for len(mutQ) > 0 {
		cur := mutQ[0]
		mutQ = mutQ[1:]
		if cur == fnName {
			continue
		}
		for t := range dg.FnTypes[cur] {
			seenTypes[t] = true
		}
		for c := range dg.FnConsts[cur] {
			seenConsts[c] = true
		}
		for next := range dg.FnMutCallees[cur] {
			if next != fnName && !seenMut[next] {
				seenMut[next] = true
				mutQ = append(mutQ, next)
			}
		}
	}

	sigCallees := map[string]bool{}
	for c := range dg.FnCallees[fnName] {
		if c != fnName && !seenMut[c] {
			sigCallees[c] = true
		}
	}
	for mc := range seenMut {
		for c := range dg.FnCallees[mc] {
			if c != fnName && !seenMut[c] {
				sigCallees[c] = true
			}
		}
	}

	dg.expandTypeAndConstDeps(seenTypes, seenConsts, sigCallees)

	for _, mc := range sortedBoolKeys(seenMut) {
		h.Write([]byte("mutcall:" + mc + ":" + dg.FnBodyHash[mc] + "\x00"))
	}
	for _, c := range sortedBoolKeys(sigCallees) {
		if c == fnName || seenMut[c] {
			continue
		}
		h.Write([]byte("call:" + c + ":" + dg.FnSigHash[c] + "\x00"))
	}
	for _, t := range sortedBoolKeys(seenTypes) {
		if sh, ok := dg.StructHash[t]; ok {
			h.Write([]byte("struct:" + t + ":" + sh + "\x00"))
		}
		if eh, ok := dg.EnumHash[t]; ok {
			h.Write([]byte("enum:" + t + ":" + eh + "\x00"))
		}
		if ih, ok := dg.IfaceHash[t]; ok {
			h.Write([]byte("iface:" + t + ":" + ih + "\x00"))
		}
	}
	for _, c := range sortedBoolKeys(seenConsts) {
		h.Write([]byte("const:" + c + ":" + dg.ConstHash[c] + "\x00"))
	}
	dg.writeDecls(h)
	return hex.EncodeToString(h.Sum(nil))[:32]
}

// ViperKey returns the content-addressed Tier-2 per-function Viper verification key.
// Unlike Tier-1, Viper unfolds ghost/pure helper functions in specs, so transitive
// ghost callees (including ghost helpers referenced by callee contracts or struct invariants)
// contribute their BodyHash while ordinary imperative callees contribute their SigHash.
func (dg *DefGraph) ViperKey(fnName, viperSalt string) string {
	h := sha256.New()
	h.Write([]byte("viper-fn-v2\x00" + aionCompilerFingerprint() + "\x00" + viperSalt + "\x00"))
	h.Write([]byte("fn:" + fnName + ":" + dg.FnBodyHash[fnName] + "\x00"))

	// Walk direct callees; expand transitive closure for ghost functions/lemmas,
	// types/invariants, constants, and ghost functions mentioned inside callee contracts.
	seenGhost := map[string]bool{}
	seenTypes := map[string]bool{}
	seenConsts := map[string]bool{}
	sigCallees := map[string]bool{}
	for t := range dg.FnTypes[fnName] {
		seenTypes[t] = true
	}
	for c := range dg.FnConsts[fnName] {
		seenConsts[c] = true
	}

	var ghostQ []string
	enqueueGhost := func(c string) {
		if dg.FnIsGhost[c] && !seenGhost[c] {
			seenGhost[c] = true
			ghostQ = append(ghostQ, c)
		}
	}

	for _, c := range sortedBoolKeys(dg.FnCallees[fnName]) {
		if c == fnName {
			continue
		}
		if dg.FnIsGhost[c] {
			enqueueGhost(c)
		} else {
			sigCallees[c] = true
			// A non-ghost callee's contract (requires/ensures/preserves) may invoke ghost helpers.
			for gc := range dg.FnContractCallees[c] {
				enqueueGhost(gc)
			}
		}
	}

	// Iteratively close ghost functions, reachable types/invariants, and constants.
	for {
		beforeG, beforeT, beforeC := len(seenGhost), len(seenTypes), len(seenConsts)
		for len(ghostQ) > 0 {
			g := ghostQ[0]
			ghostQ = ghostQ[1:]
			for c := range dg.FnCallees[g] {
				if dg.FnIsGhost[c] {
					enqueueGhost(c)
				} else if c != fnName {
					sigCallees[c] = true
					for gc := range dg.FnContractCallees[c] {
						enqueueGhost(gc)
					}
				}
			}
			for t := range dg.FnTypes[g] {
				seenTypes[t] = true
			}
			for c := range dg.FnConsts[g] {
				seenConsts[c] = true
			}
		}
		typeCallees := map[string]bool{}
		dg.expandTypeAndConstDeps(seenTypes, seenConsts, typeCallees)
		for tc := range typeCallees {
			if dg.FnIsGhost[tc] {
				enqueueGhost(tc)
			} else if tc != fnName {
				sigCallees[tc] = true
			}
		}
		if len(seenGhost) == beforeG && len(seenTypes) == beforeT && len(seenConsts) == beforeC && len(ghostQ) == 0 {
			break
		}
	}

	for _, c := range sortedBoolKeys(sigCallees) {
		if c == fnName || seenGhost[c] {
			continue
		}
		h.Write([]byte("call:" + c + ":" + dg.FnSigHash[c] + "\x00"))
	}
	for _, g := range sortedBoolKeys(seenGhost) {
		h.Write([]byte("ghost:" + g + ":" + dg.FnBodyHash[g] + "\x00"))
	}
	dg.writeDecls(h)
	return hex.EncodeToString(h.Sum(nil))[:32]
}

// TestKey returns the transitive execution key for a test function.
func (dg *DefGraph) TestKey(testFn, cfgSalt string) string {
	visitedFns := map[string]bool{}
	visitedTypes := map[string]bool{}
	visitedConsts := map[string]bool{}

	queue := []string{testFn}
	visitedFns[testFn] = true

	for len(queue) > 0 {
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			for c := range dg.FnCallees[cur] {
				if !visitedFns[c] {
					visitedFns[c] = true
					queue = append(queue, c)
				}
			}
			for t := range dg.FnTypes[cur] {
				visitedTypes[t] = true
			}
			for c := range dg.FnConsts[cur] {
				visitedConsts[c] = true
			}
		}
		extraCallees := map[string]bool{}
		dg.expandTypeAndConstDeps(visitedTypes, visitedConsts, extraCallees)
		for t := range visitedTypes {
			if impls, ok := dg.IfaceImplMethods[t]; ok {
				for _, m := range impls {
					extraCallees[m] = true
				}
			}
		}
		for c := range extraCallees {
			if !visitedFns[c] {
				visitedFns[c] = true
				queue = append(queue, c)
			}
		}
	}

	h := sha256.New()
	h.Write([]byte("test-v3\x00" + aionCompilerFingerprint() + "\x00" + cfgSalt + "\x00"))
	for _, fn := range sortedBoolKeys(visitedFns) {
		h.Write([]byte("fn:" + fn + ":" + dg.FnBodyHash[fn] + "\x00"))
	}
	dg.writeDecls(h)
	return hex.EncodeToString(h.Sum(nil))[:32]
}

func sortedBoolKeys(m map[string]bool) []string {
	if len(m) == 0 {
		return nil
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// --- Canonical AST Serialization (Spans, file paths & comments stripped) ---

func hashBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])[:24]
}

func hashConstDecl(cd *ConstDecl) string {
	var buf bytes.Buffer
	buf.WriteString("const:")
	buf.WriteString(cd.Name)
	buf.WriteByte(':')
	if cd.Type != nil {
		writeCanonType(&buf, *cd.Type)
	}
	buf.WriteByte('=')
	writeCanonExpr(&buf, cd.Init)
	buf.WriteString(":iota=")
	buf.WriteString(strconv.FormatInt(cd.Iota, 10))
	return hashBytes(buf.Bytes())
}

func writeCanonDerives(buf *bytes.Buffer, names []string, expanded bool) {
	fmt.Fprintf(buf, "derive:%q:%v", names, expanded)
}

func writeCanonTypeParamBounds(buf *bytes.Buffer, tbounds []TypeParamBound) {
	if len(tbounds) == 0 {
		return
	}
	buf.WriteString("[bounds:")
	for _, tb := range tbounds {
		buf.WriteString(tb.Param)
		buf.WriteByte(':')
		for i, b := range tb.Bounds {
			if i > 0 {
				buf.WriteByte('+')
			}
			writeCanonType(buf, b)
		}
		buf.WriteByte(',')
	}
	buf.WriteByte(']')
}

func hashStructDecl(sd *StructDecl) string {
	var buf bytes.Buffer
	buf.WriteString("struct:")
	buf.WriteString(sd.Name)
	if sd.FromGeneric {
		buf.WriteString(":from_generic")
	}
	writeCanonTypeParamBounds(&buf, sd.TypeParamBounds)
	writeCanonDerives(&buf, sd.Derives, sd.DeriveExpanded)
	if sd.WeakOf != nil {
		buf.WriteString("weak:")
		writeCanonType(&buf, *sd.WeakOf)
	}
	buf.WriteByte('{')
	for _, f := range sd.Fields {
		if f.Secret {
			buf.WriteString("@secret ")
		}
		buf.WriteString(f.Name)
		buf.WriteByte(':')
		writeCanonType(&buf, f.Type)
		buf.WriteByte(';')
	}
	for _, inv := range sd.Invariants {
		buf.WriteString("inv:")
		buf.WriteString(inv.Binder)
		buf.WriteByte(':')
		writeCanonExpr(&buf, inv.Expr)
		buf.WriteByte(';')
	}
	buf.WriteByte('}')
	return hashBytes(buf.Bytes())
}

func hashEnumDecl(ed *EnumDecl) string {
	var buf bytes.Buffer
	buf.WriteString("enum:")
	buf.WriteString(ed.Name)
	if ed.FromGeneric {
		buf.WriteString(":from_generic")
	}
	writeCanonTypeParamBounds(&buf, ed.TypeParamBounds)
	writeCanonDerives(&buf, ed.Derives, ed.DeriveExpanded)
	fmt.Fprintf(&buf, "from:%q.%q", ed.OriginPkg, ed.OriginName) // `?` and `??` go by it
	for _, a := range ed.OriginArgs {
		writeCanonType(&buf, a)
		buf.WriteByte(',')
	}
	buf.WriteByte('{')
	for _, v := range ed.Variants {
		buf.WriteString(v.Name)
		if v.HasType {
			buf.WriteByte('(')
			writeCanonType(&buf, v.Type)
			buf.WriteByte(')')
		}
		buf.WriteByte(';')
	}
	buf.WriteByte('}')
	return hashBytes(buf.Bytes())
}

func hashInterfaceDecl(id *InterfaceDecl) string {
	var buf bytes.Buffer
	buf.WriteString("iface:")
	buf.WriteString(id.Name)
	if id.IsSend {
		buf.WriteString("[Send]")
	}
	buf.WriteByte('{')
	for _, m := range id.Methods {
		if m.Pure {
			buf.WriteString("@pure ")
		}
		if m.NoPanic {
			buf.WriteString("nopanic ")
		}
		buf.WriteString(m.Name)
		buf.WriteByte('(')
		for _, p := range m.Params {
			writeCanonParam(&buf, p)
			buf.WriteByte(',')
		}
		buf.WriteString(")->")
		writeCanonType(&buf, m.RetType)
		for _, rt := range m.RetTypes {
			buf.WriteByte(',')
			writeCanonType(&buf, rt)
		}
		for _, ct := range m.Contracts {
			buf.WriteString(ct.Kind)
			buf.WriteByte(':')
			writeCanonExpr(&buf, ct.Expr)
			buf.WriteByte(';')
		}
		buf.WriteByte(';')
	}
	buf.WriteByte('}')
	return hashBytes(buf.Bytes())
}

func writeCanonFnSig(buf *bytes.Buffer, fn *FnDecl) {
	buf.WriteString("fn:")
	buf.WriteString(fn.Attr)
	if fn.Ghost {
		buf.WriteString(":ghost")
	}
	if fn.IsLemma {
		buf.WriteString(":lemma")
	}
	if fn.Imported {
		buf.WriteString(":imported")
	}
	if fn.Ends {
		buf.WriteString(":ends")
	}
	buf.WriteByte(':')
	buf.WriteString(fn.ExternABI)
	if fn.ExportABI != "" {
		buf.WriteString(":export:")
		buf.WriteString(fn.ExportABI)
	}
	if fn.ExportMayAbort {
		buf.WriteString(":may_abort")
	}
	buf.WriteByte(':')
	if fn.Recv != nil {
		buf.WriteByte('(')
		writeCanonParam(buf, *fn.Recv)
		buf.WriteByte(')')
	}
	buf.WriteString(fn.Name)
	writeCanonTypeParamBounds(buf, fn.TypeParamBounds)
	buf.WriteByte('(')
	for _, p := range fn.Params {
		writeCanonParam(buf, p)
		buf.WriteByte(',')
	}
	buf.WriteString(")->")
	writeCanonType(buf, fn.RetType)
	for _, rt := range fn.RetTypes {
		buf.WriteByte(',')
		writeCanonType(buf, rt)
	}
	if fn.RetSecret != nil {
		fmt.Fprintf(buf, " @secret%v", fn.RetSecret)
	}
	writeCanonContracts(buf, fn.Contracts)
}

func writeCanonContracts(buf *bytes.Buffer, cts []Contract) {
	buf.WriteByte('[')
	for _, ct := range cts {
		buf.WriteString(ct.Kind)
		buf.WriteByte(':')
		writeCanonExpr(buf, ct.Expr)
		buf.WriteByte(';')
	}
	buf.WriteByte(']')
}

func writeCanonTypeArgs(buf *bytes.Buffer, args []TypeRef) {
	if len(args) == 0 {
		return
	}
	buf.WriteByte('[')
	for _, ta := range args {
		writeCanonType(buf, ta)
		buf.WriteByte(',')
	}
	buf.WriteByte(']')
}

func hashFnSig(fn *FnDecl) string {
	var buf bytes.Buffer
	writeCanonFnSig(&buf, fn)
	return hashBytes(buf.Bytes())
}

func hashFnBody(fn *FnDecl) string {
	var buf bytes.Buffer
	writeCanonFnSig(&buf, fn)
	buf.WriteByte('{')
	writeCanonStmts(&buf, fn.Body)
	buf.WriteByte('}')
	return hashBytes(buf.Bytes())
}

func writeCanonParam(buf *bytes.Buffer, p Param) {
	if p.Ghost {
		buf.WriteString("ghost ")
	}
	if p.Secret {
		buf.WriteString("@secret ")
	}
	buf.WriteString(string(p.Mode))
	buf.WriteByte(':')
	buf.WriteString(p.Name)
	buf.WriteByte(':')
	writeCanonType(buf, p.Type)
}

func writeCanonType(buf *bytes.Buffer, t TypeRef) {
	if t.Scoped {
		buf.WriteString("scoped ")
	}
	if t.NonSend {
		buf.WriteString("nonsend ")
	}
	if t.CapCapture {
		buf.WriteString("capcap ")
	}
	buf.WriteString(t.Name)
	if t.Name == "Array" || t.ArrayLen != 0 {
		fmt.Fprintf(buf, "[%d]", t.ArrayLen)
	}
	if t.ArrayLenName != "" {
		fmt.Fprintf(buf, "[#%s]", t.ArrayLenName)
	}
	if t.DType != "" {
		buf.WriteByte('<')
		buf.WriteString(t.DType)
		buf.WriteByte('>')
	}
	writeCanonTypeArgs(buf, t.TypeArgs)
	for _, in := range t.Inner {
		if in != nil {
			buf.WriteString("of ")
			writeCanonType(buf, *in)
			buf.WriteByte(';')
		}
	}
	if len(t.Inner) > 0 {
		buf.WriteString("in[")
		for i, in := range t.Inner {
			if i > 0 {
				buf.WriteByte(',')
			}
			if in != nil {
				writeCanonType(buf, *in)
			} else {
				buf.WriteString("<nil>")
			}
		}
		buf.WriteByte(']')
	}
	if len(t.FnParams) > 0 || t.FnRet != nil || len(t.FnContracts) > 0 {
		buf.WriteByte('(')
		for i, fp := range t.FnParams {
			if i > 0 {
				buf.WriteByte(',')
			}
			if i < len(t.FnParamNames) && t.FnParamNames[i] != "" {
				buf.WriteString(t.FnParamNames[i])
				buf.WriteByte(':')
			}
			writeCanonType(buf, fp)
		}
		buf.WriteString(")->")
		if t.FnRet != nil {
			writeCanonType(buf, *t.FnRet)
		}
		for _, ct := range t.FnContracts {
			buf.WriteString(ct.Kind)
			buf.WriteByte(':')
			writeCanonExpr(buf, ct.Expr)
			buf.WriteByte(';')
		}
	}
	if t.ResourceInv != nil {
		buf.WriteString(" rinv(")
		buf.WriteString(t.ResourceInv.Binder)
		buf.WriteString("):")
		writeCanonExpr(buf, t.ResourceInv.Expr)
	}
}

func writeCanonStmts(buf *bytes.Buffer, stmts []Stmt) {
	for _, st := range stmts {
		switch s := st.(type) {
		case *VarDeclStmt:
			if s.Ghost {
				buf.WriteString("ghost ")
			}
			if s.Secret {
				buf.WriteString("@secret ")
			}
			if s.RangeOf {
				buf.WriteString("range ")
			}
			if s.Mutable {
				buf.WriteString("var ")
			} else {
				buf.WriteString("let ")
			}
			buf.WriteString(s.Name)
			if s.Type != nil {
				buf.WriteByte(':')
				writeCanonType(buf, *s.Type)
			}
			buf.WriteByte('=')
			writeCanonExpr(buf, s.Init)
			buf.WriteByte(';')
		case *ConstDeclStmt:
			buf.WriteString("consts{")
			for _, cd := range s.Decls {
				buf.WriteString(hashConstDecl(cd))
				buf.WriteByte(';')
			}
			buf.WriteString("};")
		case *AssignStmt:
			buf.WriteString("set ")
			buf.WriteString(s.Name)
			buf.WriteByte('=')
			writeCanonExpr(buf, s.Value)
			buf.WriteByte(';')
		case *FieldAssignStmt:
			buf.WriteString("fset ")
			buf.WriteString(s.Base)
			buf.WriteByte('.')
			buf.WriteString(s.Field)
			buf.WriteByte('=')
			writeCanonExpr(buf, s.Value)
			buf.WriteByte(';')
		case *IndexAssignStmt:
			buf.WriteString("iset ")
			buf.WriteString(s.Base)
			buf.WriteByte('[')
			writeCanonExpr(buf, s.Index)
			for _, r := range s.Rest {
				buf.WriteByte(',')
				writeCanonExpr(buf, r)
			}
			buf.WriteString("]=")
			writeCanonExpr(buf, s.Value)
			buf.WriteByte(';')
		case *MultiVarDeclStmt:
			if s.Mutable {
				buf.WriteString("mvar ")
			} else {
				buf.WriteString("mlet ")
			}
			buf.WriteString(strings.Join(s.Names, ","))
			buf.WriteByte('=')
			writeCanonExpr(buf, s.Init)
			buf.WriteByte(';')
		case *MultiAssignStmt:
			buf.WriteString("mset ")
			buf.WriteString(strings.Join(s.Names, ","))
			buf.WriteByte('=')
			writeCanonExpr(buf, s.Init)
			buf.WriteByte(';')
		case *ReturnStmt:
			buf.WriteString("ret ")
			if len(s.Values) > 0 {
				for i, v := range s.Values {
					if i > 0 {
						buf.WriteByte(',')
					}
					writeCanonExpr(buf, v)
				}
			} else {
				writeCanonExpr(buf, s.Value)
			}
			buf.WriteByte(';')
		case *IfStmt:
			buf.WriteString("if(")
			writeCanonExpr(buf, s.Cond)
			buf.WriteString("){")
			writeCanonStmts(buf, s.Then)
			buf.WriteString("}else{")
			writeCanonStmts(buf, s.Else)
			buf.WriteString("};")
		case *WhileStmt:
			buf.WriteString("while(")
			writeCanonExpr(buf, s.Cond)
			buf.WriteString(")[")
			for _, inv := range s.Invariants {
				buf.WriteString("inv:")
				writeCanonExpr(buf, inv.Expr)
				buf.WriteByte(';')
			}
			for _, dec := range s.Decreases {
				buf.WriteString("dec:")
				writeCanonExpr(buf, dec.Expr)
				buf.WriteByte(';')
			}
			buf.WriteString("]{")
			writeCanonStmts(buf, s.Body)
			buf.WriteString("};")
		case *RegionStmt:
			buf.WriteString("region ")
			buf.WriteString(s.Name)
			buf.WriteByte('{')
			writeCanonStmts(buf, s.Body)
			buf.WriteString("};")
		case *GhostBlockStmt:
			buf.WriteString("ghost{")
			writeCanonStmts(buf, s.Body)
			buf.WriteString("};")
		case *WithStmt:
			buf.WriteString("with ")
			if s.IsMut {
				buf.WriteString("mut ")
			}
			buf.WriteString(s.Name)
			buf.WriteByte('=')
			writeCanonExpr(buf, s.Target)
			buf.WriteByte('{')
			writeCanonStmts(buf, s.Body)
			buf.WriteString("};")
		case *MatchStmt:
			buf.WriteString("match(")
			writeCanonExpr(buf, s.Expr)
			buf.WriteString("){")
			for _, arm := range s.Arms {
				if arm.Wildcard {
					buf.WriteString("_:")
				} else {
					buf.WriteString(arm.EnumName)
					writeCanonTypeArgs(buf, arm.EnumTypeArgs)
					buf.WriteByte('.')
					buf.WriteString(arm.Variant)
					buf.WriteByte('(')
					buf.WriteString(arm.Binding)
					buf.WriteString("):")
				}
				writeCanonStmts(buf, arm.Body)
				buf.WriteByte('|')
			}
			buf.WriteString("};")
		case *SwitchStmt:
			buf.WriteString("switch(")
			writeCanonExpr(buf, s.Expr)
			buf.WriteString("){")
			for _, sc := range s.Cases {
				if sc.Default {
					buf.WriteString("default:")
				} else {
					buf.WriteString("case:")
					for _, v := range sc.Values {
						writeCanonExpr(buf, v)
						buf.WriteByte(',')
					}
				}
				writeCanonStmts(buf, sc.Body)
				buf.WriteByte('|')
			}
			buf.WriteString("};")
		case *BreakStmt:
			buf.WriteString("break;")
		case *ContinueStmt:
			buf.WriteString("continue;")
		case *DeferStmt:
			buf.WriteString("defer{")
			writeCanonStmts(buf, []Stmt{s.Stmt})
			buf.WriteString("};")
		case *ExprStmt:
			buf.WriteString("expr ")
			writeCanonExpr(buf, s.Expr)
			buf.WriteByte(';')
		}
	}
}

func writeCanonExpr(buf *bytes.Buffer, e Expr) {
	writeCanonExprParams(buf, e, nil)
}

func writeCanonExprParams(buf *bytes.Buffer, e Expr, params map[string]string) {
	if e == nil {
		buf.WriteString("<nil>")
		return
	}
	mapName := func(name string) string {
		if len(params) == 0 {
			return name
		}
		if p, ok := params[name]; ok {
			return p
		}
		if dot := strings.IndexByte(name, '.'); dot > 0 {
			if p, ok := params[name[:dot]]; ok {
				return p + name[dot:]
			}
		}
		return name
	}
	switch x := e.(type) {
	case *IntLitExpr:
		if x.Unsigned {
			buf.WriteString("u:")
			buf.WriteString(strconv.FormatUint(x.UVal, 10))
		} else {
			buf.WriteString("i:")
			buf.WriteString(strconv.FormatInt(x.Val, 10))
			if x.Typed {
				buf.WriteString(":t")
			}
		}
	case *FloatLitExpr:
		buf.WriteString("f:")
		buf.WriteString(x.Text)
	case *StrLitExpr:
		buf.WriteString("s:")
		buf.WriteString(strconv.Quote(x.Val))
	case *BoolLitExpr:
		if x.Val {
			buf.WriteString("b:true")
		} else {
			buf.WriteString("b:false")
		}
	case *NilLitExpr:
		buf.WriteString("nil")
	case *IdentExpr:
		buf.WriteString("id:")
		buf.WriteString(mapName(x.Name))
		writeCanonTypeArgs(buf, x.TypeArgs)
	case *BinaryExpr:
		buf.WriteByte('(')
		writeCanonExprParams(buf, x.Left, params)
		buf.WriteString(x.Op)
		if x.RightFirst {
			buf.WriteByte('<')
		}
		writeCanonExprParams(buf, x.Right, params)
		buf.WriteByte(')')
	case *UnaryExpr:
		buf.WriteString("(")
		buf.WriteString(x.Op)
		writeCanonExprParams(buf, x.X, params)
		buf.WriteByte(')')
	case *TryExpr:
		buf.WriteString("try(")
		writeCanonExprParams(buf, x.X, params)
		buf.WriteByte(')')
	case *CoalesceExpr:
		buf.WriteString("coalesce(")
		writeCanonExprParams(buf, x.Left, params)
		buf.WriteByte(',')
		writeCanonExprParams(buf, x.Right, params)
		buf.WriteByte(')')
	case *IndexExpr:
		buf.WriteString("idx(")
		if x.BaseExpr != nil {
			writeCanonExprParams(buf, x.BaseExpr, params)
		} else {
			buf.WriteString(mapName(x.Base))
		}
		buf.WriteByte('[')
		writeCanonExprParams(buf, x.Index, params)
		for _, r := range x.Rest {
			buf.WriteByte(',')
			writeCanonExprParams(buf, r, params)
		}
		buf.WriteString("])")
	case *FieldExpr:
		buf.WriteByte('(')
		writeCanonExprParams(buf, x.X, params)
		buf.WriteByte('.')
		buf.WriteString(x.Field)
		buf.WriteByte(')')
	case *SliceExpr:
		buf.WriteString("slice(")
		buf.WriteString(mapName(x.Base))
		buf.WriteByte('[')
		writeCanonExprParams(buf, x.Lo, params)
		buf.WriteByte(':')
		writeCanonExprParams(buf, x.Hi, params)
		buf.WriteString("])")
	case *StructLitExpr:
		buf.WriteString("slit:")
		buf.WriteString(x.TypeName)
		writeCanonTypeArgs(buf, x.TypeArgs)
		buf.WriteByte('{')
		for _, f := range x.Fields {
			buf.WriteString(f.Name)
			buf.WriteByte(':')
			writeCanonExprParams(buf, f.Value, params)
			buf.WriteByte(',')
		}
		buf.WriteByte('}')
	case *CallExpr:
		buf.WriteString("call:")
		buf.WriteString(mapName(x.Callee))
		writeCanonTypeArgs(buf, x.TypeArgs)
		if x.MakeType != nil {
			buf.WriteString("<make:")
			writeCanonType(buf, *x.MakeType)
			buf.WriteByte('>')
		}
		buf.WriteByte('(')
		for _, a := range x.Args {
			buf.WriteString(string(a.Mode))
			buf.WriteByte(':')
			writeCanonExprParams(buf, a.Expr, params)
			buf.WriteByte(',')
		}
		buf.WriteByte(')')
	case *FnLitExpr:
		buf.WriteString("fnlit(")
		if x.Scoped {
			buf.WriteString("scoped ")
		}
		for _, p := range x.Params {
			writeCanonParam(buf, p)
			buf.WriteByte(',')
		}
		buf.WriteString(")->")
		writeCanonType(buf, x.RetType)
		writeCanonContracts(buf, x.Contracts)
		buf.WriteByte('{')
		writeCanonStmts(buf, x.Body)
		buf.WriteByte('}')
	case *QuantExpr:
		buf.WriteString(x.Kind)
		buf.WriteByte('(')
		buf.WriteString(x.KeyVar)
		buf.WriteByte(',')
		buf.WriteString(x.ValVar)
		if x.VarType != nil {
			buf.WriteByte(':')
			writeCanonType(buf, *x.VarType)
		}
		buf.WriteString(" in ")
		writeCanonExprParams(buf, x.Collection, params)
		inner := params
		if len(params) > 0 && (params[x.KeyVar] != "" || params[x.ValVar] != "") {
			inner = make(map[string]string, len(params))
			for k, v := range params {
				if k != x.KeyVar && k != x.ValVar {
					inner[k] = v
				}
			}
		}
		buf.WriteString(" where ")
		writeCanonExprParams(buf, x.Where, inner)
		buf.WriteString(": ")
		writeCanonExprParams(buf, x.Body, inner)
		buf.WriteByte(')')
	}
}
