package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
)

// Symbol kinds inside the LSP semantic index.
type SymKind int

const (
	SymFunc SymKind = iota + 1
	SymMethod
	SymStruct
	SymField
	SymEnum
	SymVariant
	SymInterface
	SymIfaceMethod
	SymConst
	SymLocal
	SymImport
	SymBuiltin
	SymCapType
	SymCapMethod
)

// SymDef describes the canonical definition of a symbol.
type SymDef struct {
	ID         string
	Kind       SymKind
	Name       string
	Detail     string // short signature or type
	Container  string // struct/enum/iface/package name
	PkgDir     string
	PkgName    string
	File       string
	Span       Span // full declaration start
	NameSpan   Span // exact symbol name span (SelectionRange)
	EndSpan    Span // declaration end span (for TargetRange)
	Doc        string
	Type       TypeRef
	Mutable    bool
	PassMode   PassMode
	FnDecl     *FnDecl
	StructDecl *StructDecl
	EnumDecl   *EnumDecl
	IfaceDecl  *InterfaceDecl
	IfaceMeth  *IfaceMethod
	ConstDecl  *ConstDecl
	ImportDir  string
	Derived    bool // true for synthetic @derive(Json, Debug) methods/functions
}

// SymOcc is a single reference or declaration site of a symbol in a file.
type SymOcc struct {
	Span     Span
	SymID    string
	Name     string // source identifier text at this span
	IsDecl   bool
	IsWrite  bool
	IsCall   bool
	InFnID   string // enclosing function/method SymID (for call hierarchy)
	Type     TypeRef
	Resolved bool
}

// InlayHintInfo records an inferred type hint for `x := expr` bindings.
type InlayHintInfo struct {
	Span Span
	Type TypeRef
}

// LocalScopeSpan records the line range of a function/block for completion lookups.
type LocalVarRecord struct {
	SymID    string
	Name     string
	Type     TypeRef
	Mutable  bool
	PassMode PassMode
	From, To srcPos // where the name is visible
}

// FileAnalysis holds all semantic info computed for one `.ao` file.
type FileAnalysis struct {
	File      string
	PkgKey    string
	Occs      []SymOcc
	LocalDefs map[string]*SymDef
	Inlays    []InlayHintInfo
	Locals    []LocalVarRecord
}

// LSPFnProofSummary holds a read-only Tier-1 proof & check-elision snapshot for one function.
type LSPFnProofSummary struct {
	FnName         string
	ProvenObs      int
	UnknownObs     int
	ElidedBounds   int
	ElidedOverflow int
	ElidedDivMod   int
	ElidedInv      int
	ElidedSimd     int
	ElidedRules    int
	ElidedPost     int
	TotalElided    int
	TotalKept      int
	Nopanic        bool
	AlwaysEnds     bool
	HasLoopOrRec   bool
}

// LSPDoc represents a single `.ao` source file (either open in editor or loaded from disk).
type LSPDoc struct {
	Path         string
	URI          string
	Text         string
	Lines        []string
	Open         bool
	Version      int
	ModTime      int64
	AST          *File
	LastGood     *File
	ParseDiag    *Diagnostic
	GoodText     string                       // text LastGood was parsed from
	DocMap       map[int]string               // 1-based decl line -> doc comment above it
	Toks         docTokens                    // tokens of Text
	Analysis     *FileAnalysis
	ProofHints   map[string]LSPFnProofSummary // fn.Name -> read-only Tier-1 proof & elision summary
	ProofVersion int
}

// LSPPackage groups all `.ao` files belonging to one Aion package (or standalone main file).
type LSPPackage struct {
	Key           string // dir path for multi-file packages, or file path for standalone main files
	Dir           string
	Name          string
	Files         map[string]*LSPDoc
	Imports       []Import
	ImportsByName map[string]*LSPPackage
	ImportDirs    map[string]string
	Defs          map[string]*SymDef // SymID -> SymDef
	Funcs         map[string]*SymDef // fn.Name -> SymDef (includes methods as "Type.m" / "Ref_Type.m")
	Structs       map[string]*SymDef // struct name -> SymDef
	Fields        map[string]*SymDef // "Struct.field" -> SymDef
	Enums         map[string]*SymDef // enum name -> SymDef
	Variants      map[string]*SymDef // "Enum.Variant" -> SymDef
	Interfaces    map[string]*SymDef // iface name -> SymDef
	IfaceMethods  map[string]*SymDef // "Iface.Method" -> SymDef
	Consts        map[string]*SymDef // const name -> SymDef
	MethodsByType map[string][]*SymDef
	Generation    int64
}

// LSPWorkspace is the semantic index across the whole workspace + stdlib.
type LSPWorkspace struct {
	mu       sync.RWMutex
	rootDir  string
	docs     map[string]*LSPDoc     // clean abs path -> LSPDoc
	pkgs     map[string]*LSPPackage // pkgKey -> LSPPackage
	filePkg  map[string]string      // clean abs path -> pkgKey
	gen      int64
	builtins map[string]*SymDef
	capTypes map[string]*SymDef
	capMeths map[string]*SymDef
}

func newLSPWorkspace(rootDir string) *LSPWorkspace {
	if rootDir != "" {
		if abs, err := filepath.Abs(rootDir); err == nil {
			rootDir = abs
		}
	}
	ws := &LSPWorkspace{
		rootDir:  rootDir,
		docs:     make(map[string]*LSPDoc),
		pkgs:     make(map[string]*LSPPackage),
		filePkg:  make(map[string]string),
		builtins: make(map[string]*SymDef),
		capTypes: make(map[string]*SymDef),
		capMeths: make(map[string]*SymDef),
	}
	ws.initBuiltins()
	return ws
}

func (ws *LSPWorkspace) initBuiltins() {
	addBuiltin := func(name, sig, doc string, ret TypeRef) {
		id := "builtin:" + name
		ws.builtins[name] = &SymDef{
			ID:     id,
			Kind:   SymBuiltin,
			Name:   name,
			Detail: sig,
			Doc:    doc,
			Type:   ret,
		}
	}
	addBuiltin("len", "func len(x []T | str | Map[K, V]) i64", "Returns the length of a slice, string, or map.", TypeRef{Name: "i64"})
	addBuiltin("cap", "func cap(x []T) i64", "Returns the capacity of a slice.", TypeRef{Name: "i64"})
	addBuiltin("make", "func make([]T, n i64) []T | func make(Map[K, V]) Map[K, V]", "Allocates a new slice or sorted map.", TypeRef{Name: "Slice"})
	addBuiltin("new", "func new(v T) Ref[T]", "Allocates a reference-counted heap `Ref[T]` initialized with value `v`.", TypeRef{Name: "Ref"})
	addBuiltin("is_nil", "func is_nil(r Ref[T]) bool", "Returns `true` if the `Ref[T]` is `nil`.", TypeRef{Name: "bool"})
	addBuiltin("Weak", "func Weak(r Ref[T]) Weak[T]", weakDoc, TypeRef{Name: "Weak"})
	addBuiltin("append", "func append(s []T, elem T) []T", "Returns a slice with `elem` appended (Copy-on-Write if aliased).", TypeRef{Name: "Slice"})
	addBuiltin("push", "func push(mut s []T, elem T) i64", "Appends `elem` in-place to a mutable slice.", TypeRef{Name: "i64"})
	addBuiltin("map_get", "func map_get(m Map[K, V], key K) V", "Returns the value associated with `key` in sorted map `m` (zero value if absent, or traps if `V` has no zero value).", TypeRef{Name: "i64"})
	addBuiltin("map_set", "func map_set(mut m Map[K, V], key K, val V) i64", "Sets `m[key] = val` on a mutable map.", TypeRef{Name: "i64"})
	addBuiltin("map_has", "func map_has(m Map[K, V], key K) bool", "Reports whether `key` is present in map `m`.", TypeRef{Name: "bool"})
	addBuiltin("map_del", "func map_del(mut m Map[K, V], key K) i64", "Deletes `key` from mutable map `m`.", TypeRef{Name: "i64"})
	addBuiltin("map_keys", "func map_keys(m Map[K, V]) []K", "Returns the keys of `m` in deterministic sorted order.", TypeRef{Name: "Slice", DType: "str"})
	addBuiltin("idmap_new", "func idmap_new() IdMap", "Returns an empty identity map (heap object -> i64).", TypeRef{Name: "IdMap"})
	addBuiltin("idmap_put", "func idmap_put(mut m IdMap, r Ref[T], v i64) i64", "Maps object `r` (by identity) to `v`; the map holds a reference to `r`.", TypeRef{Name: "i64"})
	addBuiltin("idmap_get", "func idmap_get(m IdMap, r Ref[T]) (i64, bool)", "Returns the value for object `r` and whether it is present.", TypeRef{Name: "i64"})
	addBuiltin("idmap_len", "func idmap_len(m IdMap) i64", "Returns the number of entries in `m`.", TypeRef{Name: "i64"})
	addBuiltin("str_concat", "func str_concat(a str, b str) str", "Concatenates two strings.", TypeRef{Name: "str"})
	addBuiltin("str_slice", "func str_slice(s str, lo i64, hi i64) str", "Returns the substring `s[lo:hi]`.", TypeRef{Name: "str"})
	addBuiltin("str_cmp", "func str_cmp(a str, b str) i64", "Lexicographically compares strings `a` and `b` (`-1`, `0`, `1`).", TypeRef{Name: "i64"})
	addBuiltin("str_to_bytes", "func str_to_bytes(s str) []u8", "Converts string `s` to a byte slice `[]u8`.", TypeRef{Name: "Slice", DType: "u8"})
	addBuiltin("bytes_to_str", "func bytes_to_str(b []u8) str", "Converts a byte slice `[]u8` to a `str`.", TypeRef{Name: "str"})
	addBuiltin("i64_to_str", "func i64_to_str(n i64) str", "Formats an `i64` as a base-10 string.", TypeRef{Name: "str"})
	addBuiltin("f64_to_str", "func f64_to_str(x f64) str", "Formats an `f64` as a string.", TypeRef{Name: "str"})
	addBuiltin("str_to_f64", "func str_to_f64(s str) f64", "Parses a string as an `f64`.", TypeRef{Name: "f64"})
	addBuiltin("f64_from_bits", "func f64_from_bits(bits i64) f64", "Reinterprets IEEE-754 64-bit integer bits as `f64`.", TypeRef{Name: "f64"})
	addBuiltin("f64_to_bits", "func f64_to_bits(x f64) i64", "Returns IEEE-754 64-bit integer bits of `f64`.", TypeRef{Name: "i64"})
	addBuiltin("f64_is_nan", "func f64_is_nan(x f64) bool", "Returns `true` if `x` is IEEE-754 NaN.", TypeRef{Name: "bool"})
	addBuiltin("f64_is_inf", "func f64_is_inf(x f64) bool", "Returns `true` if `x` is +/-Inf.", TypeRef{Name: "bool"})
	addBuiltin("f64_nan", "func f64_nan() f64", "Returns IEEE-754 quiet NaN.", TypeRef{Name: "f64"})
	addBuiltin("f64_inf", "func f64_inf(sign i64) f64", "Returns positive or negative IEEE-754 infinity.", TypeRef{Name: "f64"})
	addBuiltin("sha256_hex", "func sha256_hex(s str) str", "Computes lowercase hex SHA-256 digest of `s`.", TypeRef{Name: "str"})
	addBuiltin("ed25519_pubkey", "func ed25519_pubkey(seed_hex str) str", "Derives Ed25519 public key hex from a 32-byte seed hex.", TypeRef{Name: "str"})
	addBuiltin("ed25519_sign", "func ed25519_sign(seed_hex str, msg str) str", "Signs `msg` with Ed25519 seed hex.", TypeRef{Name: "str"})
	addBuiltin("ed25519_verify", "func ed25519_verify(pub_hex str, msg str, sig_hex str) bool", "Reports whether an Ed25519 signature is valid.", TypeRef{Name: "bool"})
	addBuiltin("proof_assert", "func proof_assert(cond bool) i64", "Verification assertion checked by the compiler prover (and at runtime if unproved).", TypeRef{Name: "i64"})
	addBuiltin("wrap_add", "func wrap_add(a i64, b i64) i64", "Two's-complement wrapping 64-bit addition (does not trap on overflow).", TypeRef{Name: "i64"})
	addBuiltin("wrap_sub", "func wrap_sub(a i64, b i64) i64", "Two's-complement wrapping 64-bit subtraction.", TypeRef{Name: "i64"})
	addBuiltin("wrap_mul", "func wrap_mul(a i64, b i64) i64", "Two's-complement wrapping 64-bit multiplication.", TypeRef{Name: "i64"})
	addBuiltin("sqrt", "func sqrt(x f32 | f64) f32 | f64", "Square root.", TypeRef{Name: "f32"})
	addBuiltin("rsqrt", "func rsqrt(x f32 | f64) f32 | f64", "Reciprocal square root.", TypeRef{Name: "f32"})
	addBuiltin("exp", "func exp(x f32 | f64) f32 | f64", "Exponential function e^x.", TypeRef{Name: "f32"})
	addBuiltin("log", "func log(x f32 | f64) f32 | f64", "Natural logarithm.", TypeRef{Name: "f32"})
	addBuiltin("sin", "func sin(x f32 | f64) f32 | f64", "Sine.", TypeRef{Name: "f32"})
	addBuiltin("cos", "func cos(x f32 | f64) f32 | f64", "Cosine.", TypeRef{Name: "f32"})
	addBuiltin("pow", "func pow(x f32 | f64, y f32 | f64) f32 | f64", "Raises `x` to power `y`.", TypeRef{Name: "f32"})
	addBuiltin("print_i64", "func print_i64(n i64) i64", "Prints an `i64` to stdout (ambient IO).", TypeRef{Name: "i64"})
	addBuiltin("print_f64", "func print_f64(x f64) i64", "Prints an `f64` to stdout (ambient IO).", TypeRef{Name: "i64"})
	addBuiltin("print_str", "func print_str(s str) i64", "Prints a string to stdout (ambient IO).", TypeRef{Name: "i64"})
	addBuiltin("println", "func println(s str) i64", "Prints a string followed by a newline.", TypeRef{Name: "i64"})
	addBuiltin("args_len", "func args_len() i64", "Returns number of CLI arguments.", TypeRef{Name: "i64"})
	addBuiltin("args_get", "func args_get(i i64) str", "Returns CLI argument at index `i`.", TypeRef{Name: "str"})
	for _, numTy := range []string{"i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64", "f32", "f64", "bool", "str"} {
		addBuiltin(numTy, fmt.Sprintf("type %s (builtin primitive / conversion)", numTy), fmt.Sprintf("Built-in primitive type `%s`.", numTy), TypeRef{Name: numTy})
	}

	capDocs := map[string]string{
		"OS":    "Root capability ticket passed to `func main(os OS)`. Attenuates into `Dir`, `Net`, `Clock`, `Rand`, `Spawn`, and `IO`.",
		"Dir":   "Kernel-enforced sandboxed directory capability (`openat` with `O_NOFOLLOW`, path-traversal resistant).",
		"Net":   "Network capability ticket for TCP listen/connect/read/write.",
		"Clock": "Clock capability ticket for wall-clock/monotonic time and sleeping.",
		"Rand":  "Randomness capability ticket (`os.rand()` or deterministic `os.rand_seeded(seed)`).",
		"Spawn": "Concurrency capability ticket for spawning non-scoped tasks.",
		"IO":    "Standard I/O capability ticket (`println`, `print`, `args_len`, `args_get`, `exit`).",
	}
	for name, doc := range capDocs {
		ws.capTypes[name] = &SymDef{
			ID:     "cap:" + name,
			Kind:   SymCapType,
			Name:   name,
			Detail: "capability " + name,
			Doc:    doc,
			Type:   TypeRef{Name: name},
		}
	}
	type capM struct {
		capName, meth, sig, doc string
		ret                     TypeRef
	}
	capMethods := []capM{
		{"OS", "dir", "func (OS) dir(path str) Dir", "Opens a sandboxed `Dir` capability rooted at `path`.", TypeRef{Name: "Dir"}},
		{"OS", "net", "func (OS) net() Net", "Derives a `Net` networking capability.", TypeRef{Name: "Net"}},
		{"OS", "clock", "func (OS) clock() Clock", "Derives a `Clock` capability.", TypeRef{Name: "Clock"}},
		{"OS", "rand", "func (OS) rand() Rand", "Derives a `Rand` capability.", TypeRef{Name: "Rand"}},
		{"OS", "rand_seeded", "func (OS) rand_seeded(seed i64) Rand", "Derives a deterministic seeded `Rand` capability.", TypeRef{Name: "Rand"}},
		{"OS", "spawn", "func (OS) spawn() Spawn", "Derives a `Spawn` concurrency capability.", TypeRef{Name: "Spawn"}},
		{"OS", "io", "func (OS) io() IO", "Derives an `IO` capability for stdout/args.", TypeRef{Name: "IO"}},
		{"Dir", "read_str", "func (Dir) read_str(rel_path str) str", "Reads a file relative to the sandboxed directory.", TypeRef{Name: "str"}},
		{"Dir", "write_str", "func (Dir) write_str(rel_path str, content str) i64", "Writes a file relative to the sandboxed directory.", TypeRef{Name: "i64"}},
		{"Dir", "exists", "func (Dir) exists(rel_path str) i64", "Returns `1` if `rel_path` exists in the sandboxed directory.", TypeRef{Name: "i64"}},
		{"Dir", "sub", "func (Dir) sub(rel_dir str) Dir", "Attenuates into a subdirectory capability.", TypeRef{Name: "Dir"}},
		{"Dir", "list", "func (Dir) list() []str", "Lists entries in the sandboxed directory.", TypeRef{Name: "Slice", DType: "str"}},
		{"Dir", "list_dir", "func (Dir) list_dir(rel_dir str) []str", "Lists entries in a subdirectory.", TypeRef{Name: "Slice", DType: "str"}},
		{"Net", "listen", "func (Net) listen(port i64) i64", "Binds a TCP listener on `port` and returns a handle.", TypeRef{Name: "i64"}},
		{"Net", "listen_shared", "func (Net) listen_shared(port i64) i64", "Binds a TCP listener on a `port` that other programs of the same user may share.", TypeRef{Name: "i64"}},
		{"Net", "connect", "func (Net) connect(host str, port i64) i64", "Connects to a TCP endpoint.", TypeRef{Name: "i64"}},
		{"Net", "accept_timeout", "func (Net) accept_timeout(fd i64, ms i64) i64", "Accepts a TCP connection with timeout.", TypeRef{Name: "i64"}},
		{"Net", "read", "func (Net) read(fd i64, max_bytes i64) str", "Reads bytes from a TCP socket.", TypeRef{Name: "str"}},
		{"Net", "write", "func (Net) write(fd i64, data str) i64", "Writes bytes to a TCP socket.", TypeRef{Name: "i64"}},
		{"Net", "close", "func (Net) close(fd i64) i64", "Closes a TCP socket.", TypeRef{Name: "i64"}},
		{"Net", "port", "func (Net) port(fd i64) i64", "Returns bound port of listener `fd`.", TypeRef{Name: "i64"}},
		{"Clock", "now_ms", "func (Clock) now_ms() i64", "Returns milliseconds since a fixed moment, for measuring how long something took; the date is `wall_ms`.", TypeRef{Name: "i64"}},
		{"Clock", "wall_ms", "func (Clock) wall_ms() i64", "Returns the date and time: milliseconds since 1970 (UTC).", TypeRef{Name: "i64"}},
		{"Clock", "sleep_ms", "func (Clock) sleep_ms(ms i64) i64", "Sleeps for `ms` milliseconds.", TypeRef{Name: "i64"}},
		{"Rand", "next_i64", "func (Rand) next_i64() i64", "Returns next pseudo-random `i64`.", TypeRef{Name: "i64"}},
		{"Rand", "range", "func (Rand) range(lo i64, hi i64) i64", "Returns a random integer from `lo` up to, not including, `hi`.", TypeRef{Name: "i64"}},
		{"Spawn", "run", "func (Spawn) run(fn func() i64) i64", "Spawns a thread executing `fn`.", TypeRef{Name: "i64"}},
		{"Spawn", "join", "func (Spawn) join(tid i64) i64", "Joins a spawned thread and returns its result.", TypeRef{Name: "i64"}},
		{"IO", "println", "func (IO) println(s str) i64", "Writes `s` + newline to stdout.", TypeRef{Name: "i64"}},
		{"IO", "print", "func (IO) print(s str) i64", "Writes `s` to stdout.", TypeRef{Name: "i64"}},
		{"IO", "args_len", "func (IO) args_len() i64", "Returns CLI argument count.", TypeRef{Name: "i64"}},
		{"IO", "args_get", "func (IO) args_get(i i64) str", "Returns CLI argument `i`.", TypeRef{Name: "str"}},
	}
	for _, cm := range capMethods {
		key := cm.capName + "." + cm.meth
		ws.capMeths[key] = &SymDef{
			ID:        "capmethod:" + key,
			Kind:      SymCapMethod,
			Name:      cm.meth,
			Container: cm.capName,
			Detail:    cm.sig,
			Doc:       cm.doc,
			Type:      cm.ret,
		}
	}
}

// resolveImportDirWS resolves an import path using both the compiler's logic and the workspace root.
func (ws *LSPWorkspace) resolveImportDirWS(baseDir, impPath string) string {
	if strings.HasPrefix(impPath, "std/") {
		rel := strings.TrimPrefix(impPath, "std/")
		if ws.rootDir != "" {
			cand := filepath.Join(ws.rootDir, "src", "stdlib", rel)
			if st, err := os.Stat(cand); err == nil && st.IsDir() {
				return cand
			}
		}
	}
	dir := resolveImportDir(baseDir, impPath)
	if abs, err := filepath.Abs(dir); err == nil {
		return abs
	}
	return filepath.Clean(dir)
}

// IndexWorkspace walks the workspace root and indexes all `.ao` files (excluding vendor/upstream/git).
func (ws *LSPWorkspace) IndexWorkspace() {
	if ws.rootDir == "" {
		return
	}
	aoFiles := aoFilesUnder(ws.rootDir)
	ws.mu.Lock()
	defer ws.mu.Unlock()
	for _, f := range aoFiles {
		ws.loadDocFromDiskLocked(f)
	}
	ws.rebuildAllPackagesLocked()
}

func aoFilesUnder(root string) []string {
	if root == "" {
		return nil
	}
	var aoFiles []string
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if name == ".git" || name == "node_modules" || name == "bin" ||
				strings.HasPrefix(name, ".upstream_") || strings.HasPrefix(name, ".autoresearch") ||
				name == ".aion" || name == "review" || name == "tests" {
				// Skip vendored GnoVM test corpora & build outputs; keep packages/apps/stdlib/examples.
				if name == "tests" && strings.Contains(filepath.ToSlash(p), "packages/gnovm/tests") {
					return filepath.SkipDir
				}
				if name != "tests" {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if strings.HasSuffix(name, ".ao") {
			if abs, err := filepath.Abs(p); err == nil {
				aoFiles = append(aoFiles, abs)
			}
		}
		return nil
	})
	return aoFiles
}

func extractDocComments(lines []string) map[int]string {
	docs := make(map[int]string)
	var buf []string
	for idx, raw := range lines {
		trim := strings.TrimSpace(raw)
		if strings.HasPrefix(trim, "//") {
			comment := strings.TrimPrefix(trim, "//")
			comment = strings.TrimPrefix(comment, " ")
			buf = append(buf, comment)
			continue
		}
		if trim == "" {
			buf = nil
			continue
		}
		if len(buf) > 0 {
			docs[idx+1] = strings.Join(buf, "\n")
			buf = nil
		}
	}
	return docs
}

func (ws *LSPWorkspace) parseAndUpdateDocLocked(doc *LSPDoc, text string) {
	doc.Text = text
	doc.Lines = strings.Split(text, "\n")
	doc.DocMap = extractDocComments(doc.Lines)
	doc.Toks = newDocTokens(text)
	f, d := parseFile(doc.Path, text)
	doc.ParseDiag = d
	if d == nil && f != nil {
		doc.AST = f
		doc.LastGood = f
		doc.GoodText = text
	} else {
		doc.AST = nil
		if doc.LastGood != nil {
			doc.LastGood = moveToText(doc.Path, doc.GoodText, text)
		}
	}
}

func (ws *LSPWorkspace) loadDocFromDiskLocked(absPath string) *LSPDoc {
	absPath = filepath.Clean(absPath)
	st, err := os.Stat(absPath)
	if err != nil || st.IsDir() {
		return nil
	}
	mtime := st.ModTime().UnixNano()
	if existing, ok := ws.docs[absPath]; ok {
		if existing.Open || existing.ModTime == mtime {
			return existing
		}
	}
	raw, err := os.ReadFile(absPath)
	if err != nil {
		return nil
	}
	doc := &LSPDoc{
		Path:    absPath,
		URI:     pathToURI(absPath),
		ModTime: mtime,
	}
	ws.parseAndUpdateDocLocked(doc, string(raw))
	ws.docs[absPath] = doc
	return doc
}

func (ws *LSPWorkspace) OpenOrUpdateDoc(path, text string, version int, open bool) *LSPDoc {
	absPath, err := filepath.Abs(path)
	if err != nil {
		absPath = filepath.Clean(path)
	}
	ws.mu.Lock()
	defer ws.mu.Unlock()
	doc, ok := ws.docs[absPath]
	if !ok {
		doc = &LSPDoc{
			Path: absPath,
			URI:  pathToURI(absPath),
		}
		ws.docs[absPath] = doc
	}
	doc.Open = open
	doc.Version = version
	doc.ProofHints = nil // hide stale proof hints immediately on edit
	ws.parseAndUpdateDocLocked(doc, text)
	// Ensure sibling files in the same directory are loaded too
	ws.loadDirSiblingsLocked(filepath.Dir(absPath))
	ws.rebuildPackageForFileLocked(absPath)
	return doc
}

func (ws *LSPWorkspace) CloseDoc(path string) {
	absPath, err := filepath.Abs(path)
	if err != nil {
		absPath = filepath.Clean(path)
	}
	ws.mu.Lock()
	defer ws.mu.Unlock()
	if doc, ok := ws.docs[absPath]; ok {
		doc.Open = false
		doc.ModTime = 0 // reload from disk next time
		ws.loadDocFromDiskLocked(absPath)
		ws.rebuildPackageForFileLocked(absPath)
	}
}

func (ws *LSPWorkspace) loadDirSiblingsLocked(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".ao") {
			ws.loadDocFromDiskLocked(filepath.Join(dir, e.Name()))
		}
	}
}

// pkgKeyForDoc decides whether a `.ao` file is a standalone `package main` file
// or part of a multi-file directory package.
func pkgKeyForDoc(doc *LSPDoc) (key, pkgName string) {
	dir := filepath.Dir(doc.Path)
	ast := doc.effectiveAST()
	if ast != nil && ast.Package != "" {
		pkgName = ast.Package
	} else if t := doc.Toks.list; len(t) > 1 && t[0].Text == "package" && t[1].Kind == TokIdent {
		pkgName = t[1].Text // a file that has never parsed
	} else {
		pkgName = filepath.Base(dir)
	}
	if pkgName == "main" && filepath.Base(dir) != "main" {
		return doc.Path, "main"
	}
	if strings.HasSuffix(filepath.Base(doc.Path), "_test.ao") {
		return doc.Path, pkgName
	}
	return dir, pkgName
}

// testsPackage tells whether doc is a test file of the package kept in directory dir.
func (ws *LSPWorkspace) testsPackage(doc *LSPDoc, dir string) bool {
	if !strings.HasSuffix(filepath.Base(doc.Path), "_test.ao") || filepath.Dir(doc.Path) != dir {
		return false
	}
	_, own := pkgKeyForDoc(doc)
	for _, o := range ws.docs {
		if filepath.Dir(o.Path) == dir && !strings.HasSuffix(filepath.Base(o.Path), "_test.ao") {
			_, name := pkgKeyForDoc(o)
			return name == own
		}
	}
	return false
}

func (d *LSPDoc) effectiveAST() *File {
	if d == nil {
		return nil
	}
	if d.AST != nil {
		return d.AST
	}
	return d.LastGood
}

func (ws *LSPWorkspace) rebuildAllPackagesLocked() {
	ws.gen++
	ws.pkgs = make(map[string]*LSPPackage)
	ws.filePkg = make(map[string]string)

	dirs := ws.docsByDirLocked()
	for _, doc := range ws.docs {
		key, _ := pkgKeyForDoc(doc)
		if ws.pkgs[key] == nil {
			ws.buildPackageStructLocked(key, packageDocs(doc, dirs[filepath.Dir(doc.Path)]))
		}
	}
	// Resolve imports for every package
	for _, pkg := range ws.pkgs {
		ws.linkPackageImportsLocked(pkg)
	}
	// Analyze every file
	for _, pkg := range ws.pkgs {
		ws.analyzePackageLocked(pkg)
	}
}

// analyzePackageLocked analyzes the files pkg owns. A test package also holds
// the files under test, which belong to the package they declare.
func (ws *LSPWorkspace) analyzePackageLocked(pkg *LSPPackage) {
	for _, d := range pkg.Files {
		if key, _ := pkgKeyForDoc(d); key == pkg.Key {
			d.Analysis = ws.analyzeDocLocked(d, pkg)
		}
	}
}

func (ws *LSPWorkspace) docsByDirLocked() map[string][]*LSPDoc {
	dirs := make(map[string][]*LSPDoc)
	for _, d := range ws.docs {
		dir := filepath.Dir(d.Path)
		dirs[dir] = append(dirs[dir], d)
	}
	return dirs
}

func isTestFile(path string) bool { return strings.HasSuffix(filepath.Base(path), "_test.ao") }

// packageDocs picks, from the files in doc's directory, those that are
// compiled together with doc: for a test file, the whole package and its tests.
func packageDocs(doc *LSPDoc, inDir []*LSPDoc) []*LSPDoc {
	key, name := pkgKeyForDoc(doc)
	docs := []*LSPDoc{}
	for _, d := range inDir {
		k, n := pkgKeyForDoc(d)
		if k == key || (isTestFile(doc.Path) && n == name && name != "main") {
			docs = append(docs, d)
		}
	}
	return docs
}

func (ws *LSPWorkspace) rebuildPackageForFileLocked(absPath string) {
	ws.gen++
	doc := ws.docs[absPath]
	if doc == nil {
		return
	}
	key, _ := pkgKeyForDoc(doc)
	dir := filepath.Dir(absPath)
	inDir := ws.docsByDirLocked()[dir]

	pkg := ws.buildPackageStructLocked(key, packageDocs(doc, inDir))
	ws.linkPackageImportsLocked(pkg)
	ws.analyzePackageLocked(pkg)
	// The test files next to this one see its declarations, and it must be
	// indexed itself when a test file was opened first.
	for _, d := range inDir {
		k, _ := pkgKeyForDoc(d)
		if k == key || !isTestFile(d.Path) && (!isTestFile(absPath) || ws.pkgs[k] != nil) {
			continue
		}
		other := ws.buildPackageStructLocked(k, packageDocs(d, inDir))
		ws.linkPackageImportsLocked(other)
		ws.analyzePackageLocked(other)
	}
	if key != dir {
		return // a main or test file: nothing can import it
	}
	for _, otherPkg := range ws.pkgs {
		if otherPkg == pkg {
			continue
		}
		for impName, impDir := range otherPkg.ImportDirs {
			if impDir == pkg.Dir {
				otherPkg.ImportsByName[impName] = pkg.fromOutside()
				ws.analyzePackageLocked(otherPkg)
				break
			}
		}
	}
}

func (ws *LSPWorkspace) buildPackageStructLocked(key string, docs []*LSPDoc) *LSPPackage {
	sort.Slice(docs, func(i, j int) bool { return docs[i].Path < docs[j].Path })
	dir := key
	if len(docs) > 0 {
		dir = filepath.Dir(docs[0].Path)
	}
	pkgName := filepath.Base(dir)
	if len(docs) > 0 {
		if ast := docs[0].effectiveAST(); ast != nil && ast.Package != "" {
			pkgName = ast.Package
		}
	}
	pkg := &LSPPackage{
		Key:           key,
		Dir:           dir,
		Name:          pkgName,
		Files:         make(map[string]*LSPDoc, len(docs)),
		ImportsByName: make(map[string]*LSPPackage),
		ImportDirs:    make(map[string]string),
		Defs:          make(map[string]*SymDef),
		Funcs:         make(map[string]*SymDef),
		Structs:       make(map[string]*SymDef),
		Fields:        make(map[string]*SymDef),
		Enums:         make(map[string]*SymDef),
		Variants:      make(map[string]*SymDef),
		Interfaces:    make(map[string]*SymDef),
		IfaceMethods:  make(map[string]*SymDef),
		Consts:        make(map[string]*SymDef),
		MethodsByType: make(map[string][]*SymDef),
		Generation:    ws.gen,
	}

	seenImp := map[string]bool{}
	constEnv := make(map[string]constVal)
	for _, doc := range docs {
		pkg.Files[doc.Path] = doc
		own, _ := pkgKeyForDoc(doc)
		if own == key {
			ws.filePkg[doc.Path] = key
		}
		ast := doc.effectiveAST()
		if ast == nil {
			continue
		}
		for _, imp := range ast.Imports {
			if !seenImp[imp.Path] {
				seenImp[imp.Path] = true
				pkg.Imports = append(pkg.Imports, imp)
			}
		}
		// Index top-level declarations
		for _, cd := range ast.Consts {
			id := fmt.Sprintf("pkg:%s#const:%s", own, cd.Name)
			sig := formatConstSig(cd)
			ty := TypeRef{Name: "i64"}
			if cd.Type != nil {
				ty = *cd.Type
			}
			if cv, ok, _ := evalConstExpr(cd.Init, constEnv, cd.Iota, true); ok {
				constEnv[cd.Name] = cv
				sig = formatConstValSig(cd, cv)
				if cd.Type == nil {
					switch cv.kind {
					case ckInt:
						ty = TypeRef{Name: "i64"}
					case ckFloat:
						ty = TypeRef{Name: "f64"}
					case ckStr:
						ty = TypeRef{Name: "str"}
					case ckBool:
						ty = TypeRef{Name: "bool"}
					}
				}
			}
			def := &SymDef{
				ID:        id,
				Kind:      SymConst,
				Name:      cd.Name,
				Detail:    sig,
				Container: pkg.Name,
				PkgDir:    pkg.Dir,
				PkgName:   pkg.Name,
				File:      doc.Path,
				Span:      cd.Span,
				NameSpan:  cd.Span,
				EndSpan:   cd.Span,
				Doc:       doc.DocMap[cd.Span.Line],
				Type:      ty,
				ConstDecl: cd,
			}
			pkg.Defs[id] = def
			pkg.Consts[cd.Name] = def
		}
		for _, sd := range ast.Structs {
			id := fmt.Sprintf("pkg:%s#struct:%s", own, sd.Name)
			nameSp := sd.NameSpan
			if nameSp.Line == 0 {
				nameSp = sd.Span
			}
			def := &SymDef{
				ID:         id,
				Kind:       SymStruct,
				Name:       sd.Name,
				Detail:     formatStructHeader(sd),
				Container:  pkg.Name,
				PkgDir:     pkg.Dir,
				PkgName:    pkg.Name,
				File:       doc.Path,
				Span:       sd.Span,
				NameSpan:   nameSp,
				EndSpan:    sd.EndSpan,
				Doc:        doc.DocMap[sd.Span.Line],
				Type:       TypeRef{Name: sd.Name},
				StructDecl: sd,
			}
			pkg.Defs[id] = def
			pkg.Structs[sd.Name] = def
			for _, fld := range sd.Fields {
				fid := fmt.Sprintf("pkg:%s#field:%s.%s", own, sd.Name, fld.Name)
				fdef := &SymDef{
					ID:        fid,
					Kind:      SymField,
					Name:      fld.Name,
					Detail:    fmt.Sprintf("field %s.%s %s", sd.Name, fld.Name, formatTypeRef(fld.Type)),
					Container: sd.Name,
					PkgDir:    pkg.Dir,
					PkgName:   pkg.Name,
					File:      doc.Path,
					Span:      fld.Span,
					NameSpan:  fld.Span,
					EndSpan:   fld.Span,
					Doc:       doc.DocMap[fld.Span.Line],
					Type:      fld.Type,
				}
				pkg.Defs[fid] = fdef
				pkg.Fields[sd.Name+"."+fld.Name] = fdef
			}
		}
		for _, ed := range ast.Enums {
			id := fmt.Sprintf("pkg:%s#enum:%s", own, ed.Name)
			nameSp := ed.NameSpan
			if nameSp.Line == 0 {
				nameSp = ed.Span
			}
			def := &SymDef{
				ID:        id,
				Kind:      SymEnum,
				Name:      ed.Name,
				Detail:    formatEnumHeader(ed),
				Container: pkg.Name,
				PkgDir:    pkg.Dir,
				PkgName:   pkg.Name,
				File:      doc.Path,
				Span:      ed.Span,
				NameSpan:  nameSp,
				EndSpan:   ed.EndSpan,
				Doc:       doc.DocMap[ed.Span.Line],
				Type:      TypeRef{Name: ed.Name},
				EnumDecl:  ed,
			}
			pkg.Defs[id] = def
			pkg.Enums[ed.Name] = def
			for _, v := range ed.Variants {
				vid := fmt.Sprintf("pkg:%s#variant:%s.%s", own, ed.Name, v.Name)
				vdetail := fmt.Sprintf("%s.%s", ed.Name, v.Name)
				if v.HasType {
					vdetail = fmt.Sprintf("%s.%s(%s)", ed.Name, v.Name, formatTypeRef(v.Type))
				}
				vdef := &SymDef{
					ID:        vid,
					Kind:      SymVariant,
					Name:      v.Name,
					Detail:    vdetail,
					Container: ed.Name,
					PkgDir:    pkg.Dir,
					PkgName:   pkg.Name,
					File:      doc.Path,
					Span:      v.Span,
					NameSpan:  v.Span,
					EndSpan:   v.Span,
					Doc:       doc.DocMap[v.Span.Line],
					Type:      TypeRef{Name: ed.Name},
				}
				pkg.Defs[vid] = vdef
				pkg.Variants[ed.Name+"."+v.Name] = vdef
			}
		}
		for _, iface := range ast.Interfaces {
			id := fmt.Sprintf("pkg:%s#iface:%s", own, iface.Name)
			nameSp := iface.NameSpan
			if nameSp.Line == 0 {
				nameSp = iface.Span
			}
			def := &SymDef{
				ID:        id,
				Kind:      SymInterface,
				Name:      iface.Name,
				Detail:    formatInterfaceHeader(iface),
				Container: pkg.Name,
				PkgDir:    pkg.Dir,
				PkgName:   pkg.Name,
				File:      doc.Path,
				Span:      iface.Span,
				NameSpan:  nameSp,
				EndSpan:   iface.EndSpan,
				Doc:       doc.DocMap[iface.Span.Line],
				Type:      TypeRef{Name: iface.Name},
				IfaceDecl: iface,
			}
			pkg.Defs[id] = def
			pkg.Interfaces[iface.Name] = def
			for idx := range iface.Methods {
				m := &iface.Methods[idx]
				mid := fmt.Sprintf("pkg:%s#imethod:%s.%s", own, iface.Name, m.Name)
				mdef := &SymDef{
					ID:        mid,
					Kind:      SymIfaceMethod,
					Name:      m.Name,
					Detail:    formatIfaceMethodSig(iface.Name, m),
					Container: iface.Name,
					PkgDir:    pkg.Dir,
					PkgName:   pkg.Name,
					File:      doc.Path,
					Span:      m.Span,
					NameSpan:  m.Span,
					EndSpan:   m.Span,
					Doc:       doc.DocMap[m.Span.Line],
					Type:      m.RetType,
					IfaceDecl: iface,
					IfaceMeth: m,
				}
				pkg.Defs[mid] = mdef
				pkg.IfaceMethods[iface.Name+"."+m.Name] = mdef
			}
		}
		for _, fn := range ast.Funcs {
			kind := SymFunc
			displayName := fn.Name
			container := pkg.Name
			recvBase := ""
			if fn.Recv != nil {
				kind = SymMethod
				if dot := strings.LastIndexByte(fn.Name, '.'); dot >= 0 {
					displayName = fn.Name[dot+1:]
				}
				recvBase = unwrapRefTypeName(fn.Recv.Type)
				container = recvBase
			}
			id := fmt.Sprintf("pkg:%s#func:%s", own, fn.Name)
			nameSp := fn.NameSpan
			if nameSp.Line == 0 {
				nameSp = fn.Span
			}
			def := &SymDef{
				ID:        id,
				Kind:      kind,
				Name:      displayName,
				Detail:    formatFnSig(fn),
				Container: container,
				PkgDir:    pkg.Dir,
				PkgName:   pkg.Name,
				File:      doc.Path,
				Span:      fn.Span,
				NameSpan:  nameSp,
				EndSpan:   fn.EndSpan,
				Doc:       doc.DocMap[fn.Span.Line],
				Type:      fn.RetType,
				FnDecl:    fn,
			}
			pkg.Defs[id] = def
			pkg.Funcs[fn.Name] = def
			if recvBase != "" {
				pkg.MethodsByType[recvBase] = append(pkg.MethodsByType[recvBase], def)
			}
		}
		// Index synthetic @derive(Json, Debug) methods & constructors so completion,
		// hover, go-to-definition (to @derive), and signature help work out of the box.
		// User-written methods take precedence.
		addDerived := func(typeName string, typeParams []string, derives []string, deriveSp, nameSp Span) {
			if len(derives) == 0 {
				return
			}
			self, params := TypeRef{Name: typeName}, ""
			for _, tp := range typeParams {
				self.TypeArgs = append(self.TypeArgs, TypeRef{Name: tp})
			}
			if len(typeParams) > 0 {
				params = "[" + strings.Join(typeParams, ", ") + "]"
			}
			targetSp := deriveSp
			if targetSp.Line == 0 {
				targetSp = nameSp
			}
			for _, dname := range derives {
				switch dname {
				case "Json":
					mKey := typeName + ".to_json"
					if pkg.Funcs[mKey] == nil {
						mid := fmt.Sprintf("pkg:%s#func:%s", own, mKey)
						fn := &FnDecl{
							Name:    mKey,
							Recv:    &Param{Name: "s", Type: self},
							Params:  []Param{{Name: "s", Type: self}},
							RetType: TypeRef{Name: "str"},
							Span:    targetSp,
							NameSpan: targetSp,
							EndSpan: targetSp,
							Derived: true,
							TypeParams: typeParams,
						}
						mdef := &SymDef{
							ID:        mid,
							Kind:      SymMethod,
							Name:      "to_json",
							Detail:    fmt.Sprintf("func (s %s) to_json() str", typeName+params),
							Container: typeName,
							PkgDir:    pkg.Dir,
							PkgName:   pkg.Name,
							File:      doc.Path,
							Span:      targetSp,
							NameSpan:  targetSp,
							EndSpan:   targetSp,
							Doc:       "Generated by `@derive(Json)`. Serializes `" + typeName + "` to RFC 8259 JSON.",
							Type:      TypeRef{Name: "str"},
							FnDecl:    fn,
							Derived:   true,
						}
						pkg.Defs[mid] = mdef
						pkg.Funcs[mKey] = mdef
						pkg.MethodsByType[typeName] = append(pkg.MethodsByType[typeName], mdef)
					}
					fjName := typeName + "_from_json"
					if pkg.Funcs[fjName] == nil {
						fid := fmt.Sprintf("pkg:%s#func:%s", own, fjName)
						retTy := TypeRef{Name: "Result", TypeArgs: []TypeRef{self, {Name: "str"}}}
						fn := &FnDecl{
							Name:    fjName,
							Params:  []Param{{Name: "raw", Type: TypeRef{Name: "str"}}},
							RetType: retTy,
							Span:    targetSp,
							NameSpan: targetSp,
							EndSpan: targetSp,
							Derived: true,
							TypeParams: typeParams,
						}
						fdef := &SymDef{
							ID:        fid,
							Kind:      SymFunc,
							Name:      fjName,
							Detail:    fmt.Sprintf("func %s(raw str) Result[%s, str]", fjName+params, typeName+params),
							Container: pkg.Name,
							PkgDir:    pkg.Dir,
							PkgName:   pkg.Name,
							File:      doc.Path,
							Span:      targetSp,
							NameSpan:  targetSp,
							EndSpan:   targetSp,
							Doc:       "Generated by `@derive(Json)`. Parses strict RFC 8259 JSON into `Result[" + typeName + params + ", str]`.",
							Type:      retTy,
							FnDecl:    fn,
							Derived:   true,
						}
						pkg.Defs[fid] = fdef
						pkg.Funcs[fjName] = fdef
					}
				case "Debug":
					mKey := typeName + ".debug"
					if pkg.Funcs[mKey] == nil {
						mid := fmt.Sprintf("pkg:%s#func:%s", own, mKey)
						fn := &FnDecl{
							Name:    mKey,
							Recv:    &Param{Name: "s", Type: self},
							Params:  []Param{{Name: "s", Type: self}},
							RetType: TypeRef{Name: "str"},
							Span:    targetSp,
							NameSpan: targetSp,
							EndSpan: targetSp,
							Derived: true,
							TypeParams: typeParams,
						}
						mdef := &SymDef{
							ID:        mid,
							Kind:      SymMethod,
							Name:      "debug",
							Detail:    fmt.Sprintf("func (s %s) debug() str", typeName+params),
							Container: typeName,
							PkgDir:    pkg.Dir,
							PkgName:   pkg.Name,
							File:      doc.Path,
							Span:      targetSp,
							NameSpan:  targetSp,
							EndSpan:   targetSp,
							Doc:       "Generated by `@derive(Debug)`. Formats a human-readable debug string for `" + typeName + "`.",
							Type:      TypeRef{Name: "str"},
							FnDecl:    fn,
							Derived:   true,
						}
						pkg.Defs[mid] = mdef
						pkg.Funcs[mKey] = mdef
						pkg.MethodsByType[typeName] = append(pkg.MethodsByType[typeName], mdef)
					}
				}
			}
		}
		for _, sd := range ast.Structs {
			nsp := sd.NameSpan
			if nsp.Line == 0 {
				nsp = sd.Span
			}
			addDerived(sd.Name, sd.TypeParams, sd.Derives, sd.DeriveSpan, nsp)
		}
		for _, ed := range ast.Enums {
			nsp := ed.NameSpan
			if nsp.Line == 0 {
				nsp = ed.Span
			}
			addDerived(ed.Name, ed.TypeParams, ed.Derives, ed.DeriveSpan, nsp)
		}
	}

	ws.pkgs[key] = pkg
	return pkg
}

func (ws *LSPWorkspace) linkPackageImportsLocked(pkg *LSPPackage) {
	for _, imp := range pkg.Imports {
		depDir := ws.resolveImportDirWS(pkg.Dir, imp.Path)
		pkg.ImportDirs[imp.Name] = depDir
		depPkg, ok := ws.pkgs[depDir]
		if !ok {
			// Lazily load imported package from disk (e.g. stdlib outside workspace root)
			ws.loadDirSiblingsLocked(depDir)
			var depDocs []*LSPDoc
			for _, d := range ws.docs {
				if okKey, _ := pkgKeyForDoc(d); okKey == depDir {
					depDocs = append(depDocs, d)
				}
			}
			if len(depDocs) > 0 {
				depPkg = ws.buildPackageStructLocked(depDir, depDocs)
				ws.linkPackageImportsLocked(depPkg)
				ws.analyzePackageLocked(depPkg)
			}
		}
		if depPkg != nil {
			pkg.ImportsByName[imp.Name] = depPkg.fromOutside()
		}
	}
}

// Package lookup helpers (current package + direct & transitive imports)

// lookup finds a name of the type `T` of pkg or `dep.T` of a package it is built with.
func (pkg *LSPPackage) lookup(typeName string, get func(p *LSPPackage, base string) *SymDef) *SymDef {
	dep, base, qualified := strings.Cut(typeName, ".")
	if !qualified {
		return get(pkg, typeName)
	}
	if p := pkg.ImportsByName[dep]; p != nil {
		return get(p, base)
	}
	visited := map[string]bool{pkg.Key: true}
	var walk func(p *LSPPackage) *SymDef
	walk = func(p *LSPPackage) *SymDef {
		for name, d := range p.ImportsByName {
			if visited[d.Key] {
				continue
			}
			visited[d.Key] = true
			if name == dep {
				return get(d, base)
			}
			if def := walk(d); def != nil {
				return def
			}
		}
		return nil
	}
	return walk(pkg)
}

func (pkg *LSPPackage) lookupStruct(name string) *SymDef {
	return pkg.lookup(name, func(p *LSPPackage, t string) *SymDef { return p.Structs[t] })
}

func (pkg *LSPPackage) lookupField(structName, fieldName string) *SymDef {
	return pkg.lookup(structName, func(p *LSPPackage, t string) *SymDef { return p.Fields[t+"."+fieldName] })
}

func (pkg *LSPPackage) lookupEnum(name string) *SymDef {
	return pkg.lookup(name, func(p *LSPPackage, t string) *SymDef { return p.Enums[t] })
}

func (pkg *LSPPackage) lookupVariant(enumName, varName string) *SymDef {
	return pkg.lookup(enumName, func(p *LSPPackage, t string) *SymDef { return p.Variants[t+"."+varName] })
}

func (pkg *LSPPackage) lookupInterface(name string) *SymDef {
	return pkg.lookup(name, func(p *LSPPackage, t string) *SymDef { return p.Interfaces[t] })
}

func (pkg *LSPPackage) lookupIfaceMethod(ifaceName, methName string) *SymDef {
	return pkg.lookup(ifaceName, func(p *LSPPackage, t string) *SymDef { return p.IfaceMethods[t+"."+methName] })
}

func (pkg *LSPPackage) lookupMethod(typeName, methName string) *SymDef {
	if typeName == "Weak" && methName == "Value" && pkg.lookupType(typeName) == nil {
		return weakValueSym
	}
	return pkg.lookup(typeName, func(p *LSPPackage, t string) *SymDef {
		if fn, ok := p.Funcs[t+"."+methName]; ok {
			return fn
		}
		return p.Funcs["Ref_"+t+"."+methName]
	})
}

func (pkg *LSPPackage) lookupType(name string) *SymDef {
	if sd := pkg.lookupStruct(name); sd != nil {
		return sd
	}
	if ed := pkg.lookupEnum(name); ed != nil {
		return ed
	}
	return pkg.lookupInterface(name)
}

func (pkg *LSPPackage) methodsForType(typeName string) (out []*SymDef) {
	pkg.lookup(typeName, func(p *LSPPackage, t string) *SymDef {
		out = p.MethodsByType[t]
		return nil
	})
	return out
}

// fromOutside is pkg as its importers see it: its own types are called `pkg.T`.
func (pkg *LSPPackage) fromOutside() *LSPPackage {
	out := *pkg
	made := map[*SymDef]*SymDef{}
	seen := func(d *SymDef) *SymDef {
		if made[d] == nil {
			made[d] = pkg.outsideDef(d)
		}
		return made[d]
	}
	for _, m := range []*map[string]*SymDef{&out.Funcs, &out.Structs, &out.Fields, &out.Enums, &out.Variants, &out.Interfaces, &out.IfaceMethods, &out.Consts} {
		in := *m
		*m = make(map[string]*SymDef, len(in))
		for name, d := range in {
			(*m)[name] = seen(d)
		}
	}
	out.MethodsByType = make(map[string][]*SymDef, len(pkg.MethodsByType))
	for t, ds := range pkg.MethodsByType {
		for _, d := range ds {
			out.MethodsByType[t] = append(out.MethodsByType[t], seen(d))
		}
	}
	return &out
}

func (pkg *LSPPackage) outsideDef(d *SymDef) *SymDef {
	c := *d
	var params []string
	ty := func(t TypeRef) TypeRef { return pkg.outsideType(t, params) }
	types := func(in []TypeRef) (out []TypeRef) {
		for _, t := range in {
			out = append(out, ty(t))
		}
		return out
	}
	ps := func(in []Param) (out []Param) {
		for _, p := range in {
			p.Type = ty(p.Type)
			out = append(out, p)
		}
		return out
	}
	method := func(m IfaceMethod) IfaceMethod {
		m.Params, m.RetType, m.RetTypes = ps(m.Params), ty(m.RetType), types(m.RetTypes)
		return m
	}
	switch {
	case d.FnDecl != nil:
		fn := *d.FnDecl
		params = fn.TypeParams
		fn.Params, fn.RetType, fn.RetTypes = ps(fn.Params), ty(fn.RetType), types(fn.RetTypes)
		c.FnDecl = &fn
	case d.StructDecl != nil:
		sd := *d.StructDecl
		params = sd.TypeParams
		sd.Fields = slices.Clone(sd.Fields)
		for i := range sd.Fields {
			sd.Fields[i].Type = ty(sd.Fields[i].Type)
		}
		c.StructDecl = &sd
	case d.EnumDecl != nil:
		ed := *d.EnumDecl
		params = ed.TypeParams
		ed.Variants = slices.Clone(ed.Variants)
		for i := range ed.Variants {
			ed.Variants[i].Type = ty(ed.Variants[i].Type)
		}
		c.EnumDecl = &ed
	case d.IfaceMeth != nil:
		m := method(*d.IfaceMeth)
		c.IfaceMeth = &m
	case d.IfaceDecl != nil:
		id := *d.IfaceDecl
		id.Methods = slices.Clone(id.Methods)
		for i := range id.Methods {
			id.Methods[i] = method(id.Methods[i])
		}
		c.IfaceDecl = &id
	case d.Kind == SymField && pkg.Structs[d.Container] != nil:
		params = pkg.Structs[d.Container].StructDecl.TypeParams
	}
	c.Type = ty(d.Type)
	return &c
}

func (pkg *LSPPackage) outsideType(t TypeRef, params []string) TypeRef {
	some := func(in []*TypeRef) (out []*TypeRef) {
		for _, p := range in {
			q := pkg.outsideType(*p, params)
			out = append(out, &q)
		}
		return out
	}
	list := func(in []TypeRef) (out []TypeRef) {
		for _, p := range in {
			out = append(out, pkg.outsideType(p, params))
		}
		return out
	}
	if !slices.Contains(params, t.Name) && !strings.Contains(t.Name, ".") && pkg.lookupType(t.Name) != nil {
		t.Name = pkg.Name + "." + t.Name
	}
	t.Inner, t.TypeArgs, t.FnParams = some(t.Inner), list(t.TypeArgs), list(t.FnParams)
	if t.FnRet != nil {
		ret := pkg.outsideType(*t.FnRet, params)
		t.FnRet = &ret
	}
	t.DType = innerKey(t)
	return t
}

// Per-file AST semantic analyzer

type localBinding struct {
	def *SymDef
}

type fileAnalyzer struct {
	ws      *LSPWorkspace
	doc     *LSPDoc
	pkg     *LSPPackage
	res     *FileAnalysis
	scopes  []map[string]*localBinding
	tparams map[string]bool // type parameters of the declaration being walked
	occAt   map[int]int     // token index -> index in res.Occs
	curFnID string
	curFn   *FnDecl
}

func (ws *LSPWorkspace) analyzeDocLocked(doc *LSPDoc, pkg *LSPPackage) *FileAnalysis {
	ast := doc.effectiveAST()
	res := &FileAnalysis{
		File:      doc.Path,
		PkgKey:    pkg.Key,
		LocalDefs: make(map[string]*SymDef),
	}
	if ast == nil {
		return res
	}
	a := &fileAnalyzer{
		ws:  ws,
		doc: doc,
		pkg: pkg,
		res: res,

		occAt: make(map[int]int),
	}

	// Imports
	for _, imp := range ast.Imports {
		depDir := ws.resolveImportDirWS(pkg.Dir, imp.Path)
		impID := "import:" + depDir
		sp := imp.PathSpan
		if sp.Line == 0 {
			sp = imp.Span
		}
		a.addOcc(SymOcc{
			Span:     sp,
			SymID:    impID,
			Name:     imp.Name,
			Resolved: true,
		})
	}

	// Consts
	for _, cd := range ast.Consts {
		id := fmt.Sprintf("pkg:%s#const:%s", pkg.Key, cd.Name)
		a.addOcc(SymOcc{Span: cd.Span, SymID: id, Name: cd.Name, IsDecl: true, IsWrite: true, Resolved: true})
		if cd.Type != nil {
			a.walkTypeRef(*cd.Type)
		}
		if cd.Init != nil {
			ty := a.walkExpr(cd.Init)
			if cd.Type == nil && ty.Name != "" {
				if def, ok := pkg.Consts[cd.Name]; ok && def.Type.Name == "" {
					def.Type = ty
				}
			}
		}
	}

	// Structs
	for _, sd := range ast.Structs {
		id := fmt.Sprintf("pkg:%s#struct:%s", pkg.Key, sd.Name)
		sp := sd.NameSpan
		if sp.Line == 0 {
			sp = sd.Span
		}
		a.addOcc(SymOcc{Span: sp, SymID: id, Name: sd.Name, IsDecl: true, IsWrite: true, Type: TypeRef{Name: sd.Name}, Resolved: true})
		for _, fld := range sd.Fields {
			fid := fmt.Sprintf("pkg:%s#field:%s.%s", pkg.Key, sd.Name, fld.Name)
			a.addOcc(SymOcc{Span: fld.Span, SymID: fid, Name: fld.Name, IsDecl: true, IsWrite: true, Type: fld.Type, Resolved: true})
			a.withTypeParams(sd.TypeParams, func() { a.walkTypeRef(fld.Type) })
		}
		self := TypeRef{Name: sd.Name}
		for _, inv := range sd.Invariants {
			a.pushScope()
			a.defineLocal(inv.Binder, a.doc.Toks.after(inv.Span, 2), self, false, ModeValue)
			a.walkExpr(inv.Expr)
			a.popScope()
		}
	}

	// Enums
	for _, ed := range ast.Enums {
		id := fmt.Sprintf("pkg:%s#enum:%s", pkg.Key, ed.Name)
		sp := ed.NameSpan
		if sp.Line == 0 {
			sp = ed.Span
		}
		a.addOcc(SymOcc{Span: sp, SymID: id, Name: ed.Name, IsDecl: true, IsWrite: true, Type: TypeRef{Name: ed.Name}, Resolved: true})
		for _, v := range ed.Variants {
			vid := fmt.Sprintf("pkg:%s#variant:%s.%s", pkg.Key, ed.Name, v.Name)
			a.addOcc(SymOcc{Span: v.Span, SymID: vid, Name: v.Name, IsDecl: true, IsWrite: true, Type: TypeRef{Name: ed.Name}, Resolved: true})
			if v.HasType {
				a.withTypeParams(ed.TypeParams, func() { a.walkTypeRef(v.Type) })
			}
		}
	}

	// Interfaces
	for _, iface := range ast.Interfaces {
		id := fmt.Sprintf("pkg:%s#iface:%s", pkg.Key, iface.Name)
		sp := iface.NameSpan
		if sp.Line == 0 {
			sp = iface.Span
		}
		a.addOcc(SymOcc{Span: sp, SymID: id, Name: iface.Name, IsDecl: true, IsWrite: true, Type: TypeRef{Name: iface.Name}, Resolved: true})
		for _, m := range iface.Methods {
			mid := fmt.Sprintf("pkg:%s#imethod:%s.%s", pkg.Key, iface.Name, m.Name)
			a.addOcc(SymOcc{Span: m.Span, SymID: mid, Name: m.Name, IsDecl: true, IsWrite: true, Type: m.RetType, Resolved: true})
			for _, p := range m.Params {
				a.walkTypeRef(p.Type)
			}
			if m.RetType.Name != "" {
				a.walkTypeRef(m.RetType)
			}
			for _, rt := range m.RetTypes {
				a.walkTypeRef(rt)
			}
			a.pushScope()
			for _, p := range m.Params {
				a.defineLocal(p.Name, p.NameSpan, p.Type, p.Mode == ModeMut, p.Mode)
			}
			a.walkContracts(m.Contracts, m.Name, m.RetType)
			a.popScope()
		}
	}

	// Functions & methods
	for _, fn := range ast.Funcs {
		a.analyzeFn(fn)
	}

	return res
}

// addOcc records what one token refers to. It drops spans that do not hold the
// name (compiler-made nodes) and merges the read and write of `x += 1`.
func (a *fileAnalyzer) addOcc(occ SymOcc) {
	i, ok := a.doc.Toks.at(occ.Span)
	if !ok || occ.SymID == "" {
		return
	}
	if t := a.doc.Toks.list[i]; t.Kind == TokIdent && t.Text != occ.Name {
		if t.Text != sourceNames(occ.Name) {
			return
		}
		occ.Name = t.Text
	}
	if j, dup := a.occAt[i]; dup {
		old := &a.res.Occs[j]
		if old.SymID == occ.SymID {
			old.IsWrite = old.IsWrite || occ.IsWrite
			old.IsCall = old.IsCall || occ.IsCall
		}
		return
	}
	if occ.InFnID == "" {
		occ.InFnID = a.curFnID
	}
	a.occAt[i] = len(a.res.Occs)
	a.res.Occs = append(a.res.Occs, occ)
}

func (a *fileAnalyzer) withTypeParams(names []string, f func()) {
	saved := a.tparams
	a.tparams = make(map[string]bool, len(names)+len(saved))
	for nm := range saved {
		a.tparams[nm] = true
	}
	for _, nm := range names {
		a.tparams[nm] = true
	}
	f()
	a.tparams = saved
}

// walkContracts walks promises; `result` names the returned value in ensures.
func (a *fileAnalyzer) walkContracts(cs []Contract, fnName string, ret TypeRef) {
	for _, ct := range cs {
		if ct.Kind != "ensures" {
			a.walkExpr(ct.Expr)
			continue
		}
		def := &SymDef{
			ID:     fmt.Sprintf("local:%s#%s#result", a.doc.Path, fnName),
			Kind:   SymLocal,
			Name:   "result",
			Detail: fmt.Sprintf("(return value) result %s", formatTypeRef(ret)),
			File:   a.doc.Path,
			Span:   ct.Span,
			Type:   ret,
		}
		a.res.LocalDefs[def.ID] = def
		a.pushScope()
		a.scopes[len(a.scopes)-1]["result"] = &localBinding{def: def}
		a.walkExpr(ct.Expr)
		a.popScope()
	}
}

func (a *fileAnalyzer) pushScope() {
	a.scopes = append(a.scopes, make(map[string]*localBinding))
}

func (a *fileAnalyzer) popScope() {
	if len(a.scopes) > 0 {
		a.scopes = a.scopes[:len(a.scopes)-1]
	}
}

func (a *fileAnalyzer) defineLocal(name string, sp Span, ty TypeRef, mutable bool, mode PassMode) *SymDef {
	if name == "" || name == "_" {
		return nil
	}
	ti, ok := a.doc.Toks.at(sp)
	if !ok || a.doc.Toks.list[ti].Text != name {
		// The name has no place in the text, but it still hides outer ones.
		if len(a.scopes) > 0 {
			a.scopes[len(a.scopes)-1][name] = &localBinding{def: &SymDef{Kind: SymLocal, Name: name, Type: ty}}
		}
		return nil
	}
	fnName := ""
	if a.curFn != nil {
		fnName = a.curFn.Name
	}
	id := fmt.Sprintf("local:%s#%s#%d:%d:%s", a.doc.Path, fnName, sp.Line, sp.Col, name)
	kindLabel := "var"
	if !mutable {
		kindLabel = "val"
	}
	if mode != "" && mode != ModeValue {
		kindLabel = string(mode) + " param"
	}
	tyStr := formatTypeRef(ty)
	if tyStr == "" {
		tyStr = "inferred"
	}
	def := &SymDef{
		ID:        id,
		Kind:      SymLocal,
		Name:      name,
		Detail:    fmt.Sprintf("(%s) %s %s", kindLabel, name, tyStr),
		Container: fnName,
		PkgDir:    a.pkg.Dir,
		PkgName:   a.pkg.Name,
		File:      a.doc.Path,
		Span:      sp,
		NameSpan:  sp,
		EndSpan:   sp,
		Type:      ty,
		Mutable:   mutable,
		PassMode:  mode,
	}
	a.res.LocalDefs[id] = def
	if len(a.scopes) > 0 {
		a.scopes[len(a.scopes)-1][name] = &localBinding{def: def}
	}
	a.res.Locals = append(a.res.Locals, LocalVarRecord{
		SymID:    id,
		Name:     name,
		Type:     ty,
		Mutable:  mutable,
		PassMode: mode,
		From:     srcPos{sp.Line, sp.Col},
		To:       a.doc.Toks.scopeEnd(ti),
	})
	a.addOcc(SymOcc{
		Span:     sp,
		SymID:    id,
		Name:     name,
		IsDecl:   true,
		IsWrite:  true,
		Type:     ty,
		Resolved: true,
	})
	return def
}

func (a *fileAnalyzer) lookupLocal(name string) *SymDef {
	for i := len(a.scopes) - 1; i >= 0; i-- {
		if b, ok := a.scopes[i][name]; ok {
			return b.def
		}
	}
	return nil
}

func (a *fileAnalyzer) analyzeFn(fn *FnDecl) {
	fnID := fmt.Sprintf("pkg:%s#func:%s", a.pkg.Key, fn.Name)
	a.curFnID = fnID
	a.curFn = fn
	defer func() {
		a.curFnID = ""
		a.curFn = nil
	}()

	nameSp := fn.NameSpan
	if nameSp.Line == 0 {
		nameSp = fn.Span
	}
	dispName := fn.Name
	if fn.Recv != nil {
		if dot := strings.LastIndexByte(fn.Name, '.'); dot >= 0 {
			dispName = fn.Name[dot+1:]
		}
	}
	a.addOcc(SymOcc{
		Span:     nameSp,
		SymID:    fnID,
		Name:     dispName,
		IsDecl:   true,
		IsWrite:  true,
		Type:     fn.RetType,
		Resolved: true,
	})

	a.pushScope()
	defer a.popScope()
	defer func(saved map[string]bool) { a.tparams = saved }(a.tparams)
	a.tparams = map[string]bool{}
	for _, tp := range fn.TypeParams {
		a.tparams[tp] = true
	}

	for _, p := range fn.Params {
		a.walkTypeRef(p.Type)
		psp := p.NameSpan
		if psp.Line == 0 {
			psp = p.Span
		}
		a.defineLocal(p.Name, psp, p.Type, p.Mode == ModeMut, p.Mode)
	}
	if fn.RetType.Name != "" {
		a.walkTypeRef(fn.RetType)
	}
	for _, rt := range fn.RetTypes {
		a.walkTypeRef(rt)
	}

	a.walkContracts(fn.Contracts, fn.Name, fn.RetType)

	a.walkStmts(fn.Body)
}

func (a *fileAnalyzer) walkTypeRef(tr TypeRef) {
	if tr.Name == "" {
		return
	}
	if len(tr.Inner) > 0 {
		for _, sub := range tr.Inner {
			if sub != nil {
				a.walkTypeRef(*sub)
			}
		}
	}
	for _, ta := range tr.TypeArgs {
		a.walkTypeRef(ta)
	}
	if inv := tr.ResourceInv; inv != nil {
		a.pushScope()
		a.defineLocal(inv.Binder, a.doc.Toks.after(inv.Span, 2), elemTypeOfIndexable(TypeRef{Name: "Slice", DType: tr.DType, Inner: tr.Inner}), false, ModeValue)
		a.walkExpr(inv.Expr)
		a.popScope()
	}
	if tr.Name == "Func" {
		for _, pt := range tr.FnParams {
			a.walkTypeRef(pt)
		}
		var ret TypeRef
		if tr.FnRet != nil {
			ret = *tr.FnRet
			a.walkTypeRef(ret)
		}
		if len(tr.FnContracts) > 0 {
			a.pushScope()
			for i, nm := range tr.FnParamNames {
				a.defineLocal(nm, Span{}, tr.FnParams[i], false, ModeValue)
			}
			a.walkContracts(tr.FnContracts, "", ret)
			a.popScope()
		}
		return
	}
	if tr.Span.Line <= 0 || tr.Name == "Slice" || tr.Name == "Map" || tr.Name == "Ref" || a.tparams[tr.Name] {
		return
	}
	if isCapType(tr.Name) {
		a.addOcc(SymOcc{Span: tr.Span, SymID: "cap:" + tr.Name, Name: tr.Name, Type: tr, Resolved: true})
		return
	}
	if def := a.pkg.lookupType(tr.Name); def != nil {
		a.typeOcc(def, tr.Name, tr.Span, tr.MemberSpan)
		return
	}
	if pdef := preludeEnumSym(tr.Name); pdef != nil {
		a.addOcc(SymOcc{Span: tr.Span, SymID: pdef.ID, Name: tr.Name, Type: tr, Resolved: true})
		return
	}
	if pdef := preludeStructSym(tr.Name); pdef != nil {
		a.addOcc(SymOcc{Span: tr.Span, SymID: pdef.ID, Name: tr.Name, Type: tr, Resolved: true})
		return
	}
	if b, ok := a.ws.builtins[tr.Name]; ok {
		a.addOcc(SymOcc{Span: tr.Span, SymID: b.ID, Name: tr.Name, Type: tr, Resolved: true})
	}
}

// typeOcc records the name of the type def, written `T` or `pkg.T`.
func (a *fileAnalyzer) typeOcc(def *SymDef, name string, sp, member Span) {
	if pkg, base, ok := strings.Cut(name, "."); ok {
		if dep := a.pkg.ImportsByName[pkg]; dep != nil {
			a.addOcc(SymOcc{Span: sp, SymID: "import:" + dep.Dir, Name: pkg, Resolved: true})
		}
		name, sp = base, member
	}
	if sp.Line > 0 {
		a.addOcc(SymOcc{Span: sp, SymID: def.ID, Name: name, Type: def.Type, Resolved: true})
	}
}

func (a *fileAnalyzer) walkStmts(stmts []Stmt) {
	for _, st := range stmts {
		a.walkStmt(st)
	}
}

func (a *fileAnalyzer) walkStmt(st Stmt) {
	if st == nil {
		return
	}
	switch s := st.(type) {
	case *VarDeclStmt:
		var ty TypeRef
		if s.Type != nil {
			a.walkTypeRef(*s.Type)
			ty = *s.Type
		}
		initTy := a.walkExpr(s.Init)
		if ty.Name == "" {
			ty = initTy
		}
		nsp := s.NameSpan
		if nsp.Line == 0 {
			nsp = s.Span
		}
		a.defineLocal(s.Name, nsp, ty, s.Mutable, ModeValue)
		if s.Type == nil && ty.Name != "" && ty.Name != "nil" && s.Name != "_" {
			a.res.Inlays = append(a.res.Inlays, InlayHintInfo{Span: nsp, Type: ty})
		}

	case *MultiVarDeclStmt:
		retTypes := a.inferMultiReturn(s.Init)
		_ = a.walkExpr(s.Init)
		for i, nm := range s.Names {
			var sp Span
			if i < len(s.NameSpans) {
				sp = s.NameSpans[i]
			}
			var ty TypeRef
			if i < len(retTypes) {
				ty = retTypes[i]
			}
			a.defineLocal(nm, sp, ty, s.Mutable, ModeValue)
			if ty.Name != "" && ty.Name != "nil" && nm != "_" && sp.Line > 0 {
				a.res.Inlays = append(a.res.Inlays, InlayHintInfo{Span: sp, Type: ty})
			}
		}

	case *MultiAssignStmt:
		_ = a.walkExpr(s.Init)
		for i, nm := range s.Names {
			if nm == "_" || i >= len(s.NameSpans) {
				continue
			}
			if def := a.lookupLocal(nm); def != nil {
				a.addOcc(SymOcc{Span: s.NameSpans[i], SymID: def.ID, Name: nm, IsWrite: true, Type: def.Type, Resolved: true})
			}
		}

	case *ConstDeclStmt:
		for _, cd := range s.Decls {
			var ty TypeRef
			if cd.Type != nil {
				a.walkTypeRef(*cd.Type)
				ty = *cd.Type
			}
			initTy := a.walkExpr(cd.Init)
			if ty.Name == "" {
				ty = initTy
			}
			a.defineLocal(cd.Name, cd.Span, ty, false, ModeValue)
		}

	case *AssignStmt:
		_ = a.walkExpr(s.Value)
		if def := a.lookupLocal(s.Name); def != nil {
			a.addOcc(SymOcc{Span: s.Span, SymID: def.ID, Name: s.Name, IsWrite: true, Type: def.Type, Resolved: true})
		}

	case *FieldAssignStmt:
		_ = a.walkExpr(s.Value)
		if def := a.lookupLocal(s.Base); def != nil {
			a.addOcc(SymOcc{Span: s.Span, SymID: def.ID, Name: s.Base, Type: def.Type, Resolved: true})
			sn := unwrapRefTypeName(def.Type)
			if fd := a.pkg.lookupField(sn, s.Field); fd != nil && s.FieldSpan.Line > 0 {
				a.addOcc(SymOcc{Span: s.FieldSpan, SymID: fd.ID, Name: s.Field, IsWrite: true, Type: fd.Type, Resolved: true})
			}
		}

	case *IndexAssignStmt:
		if def := a.lookupLocal(s.Base); def != nil {
			a.addOcc(SymOcc{Span: s.Span, SymID: def.ID, Name: s.Base, IsWrite: true, Type: def.Type, Resolved: true})
		}
		a.walkExpr(s.Index)
		for _, r := range s.Rest {
			a.walkExpr(r)
		}
		a.walkExpr(s.Value)

	case *ReturnStmt:
		if s.Value != nil {
			a.walkExpr(s.Value)
		}
		for _, v := range s.Values {
			a.walkExpr(v)
		}

	case *IfStmt:
		a.walkExpr(s.Cond)
		a.pushScope()
		a.walkStmts(s.Then)
		a.popScope()
		if len(s.Else) > 0 {
			a.pushScope()
			a.walkStmts(s.Else)
			a.popScope()
		}

	case *WhileStmt:
		a.walkExpr(s.Cond)
		contracts := func() {
			for _, cs := range [][]Contract{s.Invariants, s.Decreases} {
				for _, ct := range cs {
					a.walkExpr(ct.Expr)
				}
			}
		}
		index, counter := rangeIndex(s)
		if index == "" {
			contracts()
		}
		a.pushScope()
		a.walkStmts(s.Body)
		if index != "" { // the parser wrote the counter where the contracts say the index
			scope := a.scopes[len(a.scopes)-1]
			scope[counter] = scope[index]
			contracts()
		}
		a.popScope()

	case *SwitchStmt:
		if s.Expr != nil {
			a.walkExpr(s.Expr)
		}
		for _, c := range s.Cases {
			for _, v := range c.Values {
				a.walkExpr(v)
			}
			a.pushScope()
			a.walkStmts(c.Body)
			a.popScope()
		}

	case *MatchStmt:
		scrutTy := a.walkExpr(s.Expr)
		ed := a.pkg.lookupEnum(scrutTy.Name)
		for _, arm := range s.Arms {
			for _, ta := range arm.EnumTypeArgs {
				a.walkTypeRef(ta)
			}
			armEd := ed
			if arm.EnumName != "" {
				if e2 := a.pkg.lookupEnum(arm.EnumName); e2 != nil {
					armEd = e2
					a.typeOcc(e2, arm.EnumName, arm.EnumSpan, arm.EnumMemberSpan)
				}
			}
			var payloadTy TypeRef
			if armEd != nil && !arm.Wildcard && arm.Variant != "" {
				if vd := a.pkg.lookupVariant(armEd.Type.Name, arm.Variant); vd != nil && arm.VariantSpan.Line > 0 {
					a.addOcc(SymOcc{Span: arm.VariantSpan, SymID: vd.ID, Name: arm.Variant, Type: armEd.Type, Resolved: true})
				}
				if armEd.EnumDecl != nil {
					for _, v := range armEd.EnumDecl.Variants {
						if v.Name == arm.Variant && v.HasType {
							payloadTy = substTypeParams(v.Type, armEd.EnumDecl.TypeParams, scrutTy.TypeArgs)
							break
						}
					}
				}
			}
			a.pushScope()
			if arm.Binding != "" && arm.BindingSpan.Line > 0 {
				a.defineLocal(arm.Binding, arm.BindingSpan, payloadTy, false, ModeValue)
			}
			a.walkStmts(arm.Body)
			a.popScope()
		}

	case *WithStmt:
		targetTy := a.walkExpr(s.Target)
		a.pushScope()
		nsp := s.NameSpan
		if nsp.Line == 0 {
			nsp = s.Span
		}
		a.defineLocal(s.Name, nsp, targetTy, s.IsMut, ModeValue)
		a.walkStmts(s.Body)
		a.popScope()

	case *GhostBlockStmt:
		a.pushScope()
		a.walkStmts(s.Body)
		a.popScope()

	case *RegionStmt:
		a.pushScope()
		a.walkStmts(s.Body)
		a.popScope()

	case *DeferStmt:
		a.walkStmt(s.Stmt)

	case *ExprStmt:
		a.walkExpr(s.Expr)
	}
}

func (a *fileAnalyzer) inferMultiReturn(e Expr) []TypeRef {
	ce, ok := e.(*CallExpr)
	if !ok {
		return nil
	}
	fnDef, im := a.resolveCalleeTarget(ce)
	if fnDef != nil && fnDef.FnDecl != nil {
		if len(fnDef.FnDecl.RetTypes) > 0 {
			return fnDef.FnDecl.RetTypes
		}
		if fnDef.FnDecl.RetType.Name != "" {
			return []TypeRef{fnDef.FnDecl.RetType}
		}
	}
	if im != nil {
		if len(im.RetTypes) > 0 {
			return im.RetTypes
		}
		if im.RetType.Name != "" {
			return []TypeRef{im.RetType}
		}
	}
	return nil
}

func (a *fileAnalyzer) resolveCalleeTarget(ce *CallExpr) (*SymDef, *IfaceMethod) {
	if dot := strings.IndexByte(ce.Callee, '.'); dot > 0 {
		lhs := ce.Callee[:dot]
		rhs := ce.Callee[dot+1:]
		if dep, ok := a.pkg.ImportsByName[lhs]; ok {
			if fn, ok2 := dep.Funcs[rhs]; ok2 {
				return fn, nil
			}
		}
		if vi := a.lookupLocal(lhs); vi != nil {
			if iface := a.pkg.lookupInterface(vi.Type.Name); iface != nil && iface.IfaceDecl != nil {
				for idx := range iface.IfaceDecl.Methods {
					if iface.IfaceDecl.Methods[idx].Name == rhs {
						return nil, &iface.IfaceDecl.Methods[idx]
					}
				}
			}
			sn := unwrapRefTypeName(vi.Type)
			if mfn := a.pkg.lookupMethod(sn, rhs); mfn != nil {
				return mfn, nil
			}
		}
	}
	if fn, ok := a.pkg.Funcs[ce.Callee]; ok {
		return fn, nil
	}
	return nil, nil
}

func (a *fileAnalyzer) walkExpr(e Expr) TypeRef {
	if e == nil {
		return TypeRef{}
	}
	switch ex := e.(type) {
	case *IntLitExpr:
		return TypeRef{Name: "i64", Span: ex.Span}
	case *FloatLitExpr:
		return TypeRef{Name: "f32", Span: ex.Span}
	case *StrLitExpr:
		return TypeRef{Name: "str", Span: ex.Span}
	case *BoolLitExpr:
		return TypeRef{Name: "bool", Span: ex.Span}
	case *NilLitExpr:
		return TypeRef{Name: "nil", Span: ex.Span}

	case *UnaryExpr:
		ty := a.walkExpr(ex.X)
		if ex.Op == "!" {
			return TypeRef{Name: "bool", Span: ex.Span}
		}
		return ty
	case *TryExpr:
		return unwrapTryType(a.walkExpr(ex.X), true)
	case *CoalesceExpr:
		lt := a.walkExpr(ex.Left)
		rt := a.walkExpr(ex.Right)
		if inner := unwrapTryType(lt, false); inner.Name != "" {
			return inner
		}
		if lt.Name == "" {
			return TypeRef{}
		}
		return rt

	case *BinaryExpr:
		lt := a.walkExpr(ex.Left)
		rt := a.walkExpr(ex.Right)
		switch ex.Op {
		case "==", "!=", "<", "<=", ">", ">=", "&&", "||":
			return TypeRef{Name: "bool", Span: ex.Span}
		case "+", "-", "*", "/", "%":
			if isNumType(lt.Name) && isNumType(rt.Name) {
				return TypeRef{Name: arithType(ex.Left, ex.Right, lt.Name, rt.Name), Span: ex.Span}
			}
		case "&", "|", "^", "<<", ">>":
			if isNumType(lt.Name) && isNumType(rt.Name) {
				return TypeRef{Name: bitType(ex.Op, ex.Left, ex.Right, lt.Name, rt.Name), Span: ex.Span}
			}
		}
		return lt

	case *IdentExpr:
		for _, ta := range ex.TypeArgs {
			a.walkTypeRef(ta)
		}
		if dot := strings.IndexByte(ex.Name, '.'); dot > 0 {
			lhs := ex.Name[:dot]
			rhs := ex.Name[dot+1:]
			if a.lookupLocal(lhs) != nil {
				return TypeRef{} // the package or the local: not for the editor to guess
			}
			if dep, ok := a.pkg.ImportsByName[lhs]; ok {
				a.addOcc(SymOcc{Span: ex.Span, SymID: "import:" + dep.Dir, Name: lhs, Resolved: true})
				msp := ex.MemberSpan
				if msp.Line == 0 {
					msp = ex.Span
				}
				if cd, ok2 := dep.Consts[rhs]; ok2 {
					a.addOcc(SymOcc{Span: msp, SymID: cd.ID, Name: rhs, Type: cd.Type, Resolved: true})
					return cd.Type
				}
				if fn, ok2 := dep.Funcs[rhs]; ok2 {
					a.addOcc(SymOcc{Span: msp, SymID: fn.ID, Name: rhs, Type: fn.Type, Resolved: true})
					return fn.Type
				}
				if sd, ok2 := dep.Structs[rhs]; ok2 {
					a.addOcc(SymOcc{Span: msp, SymID: sd.ID, Name: rhs, Type: sd.Type, Resolved: true})
					return sd.Type
				}
				if ed, ok2 := dep.Enums[rhs]; ok2 {
					a.addOcc(SymOcc{Span: msp, SymID: ed.ID, Name: rhs, Type: ed.Type, Resolved: true})
					return ed.Type
				}
				return TypeRef{}
			}
		}
		if def := a.lookupLocal(ex.Name); def != nil {
			a.addOcc(SymOcc{Span: ex.Span, SymID: def.ID, Name: ex.Name, Type: def.Type, Resolved: true})
			return def.Type
		}
		if cd, ok := a.pkg.Consts[ex.Name]; ok {
			a.addOcc(SymOcc{Span: ex.Span, SymID: cd.ID, Name: ex.Name, Type: cd.Type, Resolved: true})
			return cd.Type
		}
		if fn, ok := a.pkg.Funcs[ex.Name]; ok {
			var ptypes []TypeRef
			if fn.FnDecl != nil {
				for _, p := range fn.FnDecl.Params {
					ptypes = append(ptypes, p.Type)
				}
			}
			rt := fn.Type
			fty := TypeRef{Name: "Func", FnParams: ptypes, FnRet: &rt, Span: ex.Span}
			a.addOcc(SymOcc{Span: ex.Span, SymID: fn.ID, Name: ex.Name, Type: fty, Resolved: true})
			return fty
		}
		if ed := a.pkg.lookupEnum(ex.Name); ed != nil {
			a.addOcc(SymOcc{Span: ex.Span, SymID: ed.ID, Name: ex.Name, Type: ed.Type, Resolved: true})
			return ed.Type
		}
		if sd := a.pkg.lookupStruct(ex.Name); sd != nil {
			a.addOcc(SymOcc{Span: ex.Span, SymID: sd.ID, Name: ex.Name, Type: sd.Type, Resolved: true})
			return sd.Type
		}
		if dep, ok := a.pkg.ImportsByName[ex.Name]; ok {
			a.addOcc(SymOcc{Span: ex.Span, SymID: "import:" + dep.Dir, Name: ex.Name, Resolved: true})
			return TypeRef{}
		}
		return TypeRef{}

	case *FieldExpr:
		// Check if X is an imported package (multi-file package where another file holds the import)
		if id, ok := ex.X.(*IdentExpr); ok && a.lookupLocal(id.Name) == nil {
			for _, ta := range id.TypeArgs {
				a.walkTypeRef(ta)
			}
			if dep, ok2 := a.pkg.ImportsByName[id.Name]; ok2 {
				a.addOcc(SymOcc{Span: id.Span, SymID: "import:" + dep.Dir, Name: id.Name, Resolved: true})
				if cd, ok3 := dep.Consts[ex.Field]; ok3 {
					a.addOcc(SymOcc{Span: ex.FieldSpan, SymID: cd.ID, Name: ex.Field, Type: cd.Type, Resolved: true})
					return cd.Type
				}
				if fn, ok3 := dep.Funcs[ex.Field]; ok3 {
					a.addOcc(SymOcc{Span: ex.FieldSpan, SymID: fn.ID, Name: ex.Field, Type: fn.Type, Resolved: true})
					return fn.Type
				}
				if sd, ok3 := dep.Structs[ex.Field]; ok3 {
					a.addOcc(SymOcc{Span: ex.FieldSpan, SymID: sd.ID, Name: ex.Field, Type: sd.Type, Resolved: true})
					return sd.Type
				}
				if ed, ok3 := dep.Enums[ex.Field]; ok3 {
					a.addOcc(SymOcc{Span: ex.FieldSpan, SymID: ed.ID, Name: ex.Field, Type: ed.Type, Resolved: true})
					return ed.Type
				}
				return TypeRef{}
			}
			// Check if X is an Enum (`MyEnum.Variant`)
			if ed := a.pkg.lookupEnum(id.Name); ed != nil {
				a.typeOcc(ed, id.Name, id.Span, id.MemberSpan)
				if vd := a.pkg.lookupVariant(ed.Type.Name, ex.Field); vd != nil {
					a.addOcc(SymOcc{Span: ex.FieldSpan, SymID: vd.ID, Name: ex.Field, Type: ed.Type, Resolved: true})
				}
				return ed.Type
			}
		}
		xt := a.walkExpr(ex.X)
		sn := unwrapRefTypeName(xt)
		if vd := a.pkg.lookupVariant(sn, ex.Field); vd != nil { // `pkg.E.v`
			a.addOcc(SymOcc{Span: ex.FieldSpan, SymID: vd.ID, Name: ex.Field, Type: vd.Type, Resolved: true})
			return vd.Type
		}
		if sn != "" {
			if fd := a.pkg.lookupField(sn, ex.Field); fd != nil {
				ty := fd.Type
				if sd := a.pkg.lookupStruct(sn); sd != nil && sd.StructDecl != nil {
					ty = substTypeParams(ty, sd.StructDecl.TypeParams, typeArgsOf(xt))
				}
				a.addOcc(SymOcc{Span: ex.FieldSpan, SymID: fd.ID, Name: ex.Field, Type: ty, Resolved: true})
				return ty
			}
		}
		return TypeRef{}

	case *StructLitExpr:
		for _, ta := range ex.TypeArgs {
			a.walkTypeRef(ta)
		}
		var sd *SymDef
		if dot := strings.IndexByte(ex.TypeName, '.'); dot > 0 {
			lhs, rhs := ex.TypeName[:dot], ex.TypeName[dot+1:]
			if dep, ok := a.pkg.ImportsByName[lhs]; ok {
				a.addOcc(SymOcc{Span: ex.Span, SymID: "import:" + dep.Dir, Name: lhs, Resolved: true})
				sd = dep.Structs[rhs]
				if sd != nil {
					msp := ex.MemberSpan
					if msp.Line == 0 {
						msp = ex.Span
					}
					a.addOcc(SymOcc{Span: msp, SymID: sd.ID, Name: rhs, Type: sd.Type, Resolved: true})
				}
			}
		} else {
			sd = a.pkg.lookupStruct(ex.TypeName)
			if sd != nil {
				a.addOcc(SymOcc{Span: ex.Span, SymID: sd.ID, Name: ex.TypeName, Type: sd.Type, Resolved: true})
			}
		}
		for _, fld := range ex.Fields {
			if sd != nil && fld.Name != "" && fld.NameSpan.Line > 0 {
				if fd := a.pkg.lookupField(sd.Type.Name, fld.Name); fd != nil {
					a.addOcc(SymOcc{Span: fld.NameSpan, SymID: fd.ID, Name: fld.Name, IsWrite: true, Type: fd.Type, Resolved: true})
				}
			}
			a.walkExpr(fld.Value)
		}
		if sd != nil {
			return TypeRef{Name: sd.Type.Name, TypeArgs: ex.TypeArgs, Span: ex.Span}
		}
		return TypeRef{Name: ex.TypeName, Span: ex.Span}

	case *QuantExpr:
		elem := TypeRef{Name: "i64"}
		if ex.Collection != nil {
			if ct := a.walkExpr(ex.Collection); ct.Name == "Slice" {
				elem = elemTypeOfIndexable(ct)
			}
		} else if ex.VarType != nil {
			a.walkTypeRef(*ex.VarType)
			elem = *ex.VarType
		}
		a.pushScope()
		key := a.doc.Toks.after(ex.Span, 1)
		if ex.ValVar != "" {
			a.defineLocal(ex.KeyVar, key, TypeRef{Name: "i64"}, false, ModeValue)
			a.defineLocal(ex.ValVar, a.doc.Toks.after(ex.Span, 3), elem, false, ModeValue)
		} else {
			a.defineLocal(ex.KeyVar, key, elem, false, ModeValue)
		}
		a.walkExpr(ex.Where)
		a.walkExpr(ex.Body)
		a.popScope()
		return TypeRef{Name: "bool", Span: ex.Span}

	case *IndexExpr:
		var bt TypeRef
		if ex.BaseExpr != nil {
			bt = a.walkExpr(ex.BaseExpr)
		} else if ex.Base != "" {
			if def := a.lookupLocal(ex.Base); def != nil {
				a.addOcc(SymOcc{Span: ex.Span, SymID: def.ID, Name: ex.Base, Type: def.Type, Resolved: true})
				bt = def.Type
			}
		}
		a.walkExpr(ex.Index)
		for _, r := range ex.Rest {
			a.walkExpr(r)
		}
		return elemTypeOfIndexable(bt)

	case *SliceExpr:
		var bt TypeRef
		if def := a.lookupLocal(ex.Base); def != nil {
			a.addOcc(SymOcc{Span: ex.Span, SymID: def.ID, Name: ex.Base, Type: def.Type, Resolved: true})
			bt = def.Type
		}
		if ex.Lo != nil {
			a.walkExpr(ex.Lo)
		}
		if ex.Hi != nil {
			a.walkExpr(ex.Hi)
		}
		return bt

	case *FnLitExpr:
		a.pushScope()
		var ptypes []TypeRef
		for _, p := range ex.Params {
			a.walkTypeRef(p.Type)
			psp := p.Span // the parser keeps no name span here
			if p.Mode != ModeValue {
				psp = a.doc.Toks.after(p.Span, 1)
			}
			a.defineLocal(p.Name, psp, p.Type, p.Mode == ModeMut, p.Mode)
			ptypes = append(ptypes, p.Type)
		}
		if ex.RetType.Name != "" {
			a.walkTypeRef(ex.RetType)
		}
		a.walkContracts(ex.Contracts, "", ex.RetType)
		a.walkStmts(ex.Body)
		a.popScope()
		rt := ex.RetType
		return TypeRef{Name: "Func", Scoped: ex.Scoped, FnParams: ptypes, FnRet: &rt, Span: ex.Span}

	case *CallExpr:
		if ex.MakeType != nil {
			a.walkTypeRef(*ex.MakeType)
		}
		for _, ta := range ex.TypeArgs {
			a.walkTypeRef(ta)
		}
		var argTypes []TypeRef
		for _, arg := range ex.Args {
			argTypes = append(argTypes, a.walkExpr(arg.Expr))
		}
		if ex.Callee == sliceLit || ex.Callee == arrayLit || ex.Callee == zeroBuiltin {
			return *ex.MakeType
		}
		if ex.Callee == "zero" && len(ex.TypeArgs) == 1 {
			return ex.TypeArgs[0]
		}
		if strings.HasPrefix(ex.Callee, "make_slice_") {
			a.addOcc(SymOcc{Span: ex.Span, SymID: "builtin:make", Name: "make", Resolved: true})
			return TypeRef{Name: "Slice", DType: strings.TrimPrefix(ex.Callee, "make_slice_"), Span: ex.Span}
		}
		if strings.HasPrefix(ex.Callee, "make_map:") {
			a.addOcc(SymOcc{Span: ex.Span, SymID: "builtin:make", Name: "make", Resolved: true})
			return TypeRef{Name: "Map", DType: strings.TrimPrefix(ex.Callee, "make_map:"), Span: ex.Span}
		}
		if ex.Callee == "make_map_str_i64" {
			a.addOcc(SymOcc{Span: ex.Span, SymID: "builtin:make", Name: "make", Resolved: true})
			return TypeRef{Name: "Map", DType: "str:i64", Span: ex.Span}
		}
		if ex.Callee == "make_map_str_str" {
			a.addOcc(SymOcc{Span: ex.Span, SymID: "builtin:make", Name: "make", Resolved: true})
			return TypeRef{Name: "Map", DType: "str:str", Span: ex.Span}
		}

		if dot := strings.IndexByte(ex.Callee, '.'); dot > 0 {
			lhs := ex.Callee[:dot]
			rhs := ex.Callee[dot+1:]
			msp := ex.MemberSpan
			if msp.Line == 0 {
				msp = ex.Span
			}
			local := a.lookupLocal(lhs)
			if local != nil && (a.pkg.ImportsByName[lhs] != nil || a.pkg.lookupEnum(lhs) != nil) {
				return TypeRef{} // the package or the local: not for the editor to guess
			}
			// 1. Imported package call: `avl.Set(...)`
			if dep, ok := a.pkg.ImportsByName[lhs]; ok {
				a.addOcc(SymOcc{Span: ex.Span, SymID: "import:" + dep.Dir, Name: lhs, Resolved: true})
				if fn, ok2 := dep.Funcs[rhs]; ok2 {
					ret := callResultType(fn, TypeRef{}, ex.TypeArgs)
					a.addOcc(SymOcc{Span: msp, SymID: fn.ID, Name: rhs, IsCall: true, Type: ret, Resolved: true})
					return ret
				}
				if e, v, ok := strings.Cut(rhs, "."); ok { // `pkg.E.v(…)`
					if vd := dep.Variants[e+"."+v]; vd != nil {
						a.typeOcc(dep.Enums[e], lhs+"."+e, ex.Span, a.doc.Toks.after(ex.Span, 2))
						a.addOcc(SymOcc{Span: msp, SymID: vd.ID, Name: v, Type: vd.Type, Resolved: true})
						return TypeRef{Name: vd.Type.Name, TypeArgs: ex.TypeArgs, Span: ex.Span}
					}
				}
				return TypeRef{}
			}
			// 2. Enum variant constructor: `Result.Ok(val)`
			if ed := a.pkg.lookupEnum(lhs); ed != nil {
				a.addOcc(SymOcc{Span: ex.Span, SymID: ed.ID, Name: lhs, Type: ed.Type, Resolved: true})
				if vd := a.pkg.lookupVariant(ed.Type.Name, rhs); vd != nil {
					a.addOcc(SymOcc{Span: msp, SymID: vd.ID, Name: rhs, Type: ed.Type, Resolved: true})
				}
				return TypeRef{Name: ed.Type.Name, TypeArgs: ex.TypeArgs, Span: ex.Span}
			}
			// 3. Method call on variable: `v.deposit(10)` / `os.dir(".")`
			if def := local; def != nil {
				a.addOcc(SymOcc{Span: ex.Span, SymID: def.ID, Name: lhs, Type: def.Type, Resolved: true})
				return a.methodCall(ex, def.Type, rhs, msp)
			}
			return TypeRef{}
		}

		if name, ok := strings.CutPrefix(ex.Callee, "."); ok && len(argTypes) > 0 { // `a.b.m()`
			return a.methodCall(ex, argTypes[0], name, ex.MemberSpan)
		}

		// Unqualified call: a local wins over a package func, which wins over a builtin
		if def := a.lookupLocal(ex.Callee); def != nil {
			if def.Type.Name != "Func" && a.ws.builtins[ex.Callee] != nil {
				return TypeRef{}
			}
			var rt TypeRef
			if def.Type.FnRet != nil {
				rt = *def.Type.FnRet
			}
			a.addOcc(SymOcc{Span: ex.Span, SymID: def.ID, Name: ex.Callee, IsCall: true, Type: rt, Resolved: true})
			return rt
		}
		if fn, ok := a.pkg.Funcs[ex.Callee]; ok {
			ret := callResultType(fn, TypeRef{}, ex.TypeArgs)
			a.addOcc(SymOcc{Span: ex.Span, SymID: fn.ID, Name: ex.Callee, IsCall: true, Type: ret, Resolved: true})
			return ret
		}
		if b, ok := a.ws.builtins[ex.Callee]; ok {
			ret := b.Type
			if ex.Callee == "Weak" && len(argTypes) == 1 && argTypes[0].Name == "Ref" && argTypes[0].DType != "" {
				ret = TypeRef{Name: "Weak", TypeArgs: []TypeRef{{Name: argTypes[0].DType}}, Span: ex.Span}
			}
			switch ex.Callee {
			case "new":
				if len(argTypes) >= 1 && argTypes[0].Name != "" {
					ret = TypeRef{Name: "Ref", DType: argTypes[0].Name, Span: ex.Span}
				}
			case "append":
				if len(argTypes) >= 1 && argTypes[0].Name != "" {
					ret = argTypes[0]
				}
			case "map_get":
				if len(argTypes) >= 1 && argTypes[0].Name == "Map" {
					ret = mapValTypeFromDType(argTypes[0].DType)
				}
			case "map_keys":
				if len(argTypes) >= 1 && argTypes[0].Name == "Map" && argTypes[0].DType != "" {
					key, _, _ := strings.Cut(argTypes[0].DType, ":")
					ret = TypeRef{Name: "Slice", DType: key, Span: ex.Span}
				}
			case "sqrt", "rsqrt", "exp", "log", "sin", "cos", "pow":
				names := make([]string, len(argTypes))
				for i, t := range argTypes {
					names[i] = t.Name
				}
				rt, _ := mathBuiltinResultType(ex.Callee, names...)
				ret = TypeRef{Name: rt, Span: ex.Span}
			}
			a.addOcc(SymOcc{Span: ex.Span, SymID: b.ID, Name: ex.Callee, IsCall: true, Type: ret, Resolved: true})
			return ret
		}
		return TypeRef{}
	}
	return TypeRef{}
}

// methodCall records the call of the method (or function field) name on a value of type recv.
func (a *fileAnalyzer) methodCall(ex *CallExpr, recv TypeRef, name string, sp Span) TypeRef {
	call := func(def *SymDef, ty TypeRef) TypeRef {
		a.addOcc(SymOcc{Span: sp, SymID: def.ID, Name: name, IsCall: true, Type: ty, Resolved: true})
		return ty
	}
	if isCapType(recv.Name) {
		if cm, ok := a.ws.capMeths[recv.Name+"."+name]; ok {
			return call(cm, cm.Type)
		}
		if spec, ok := capMethodLookup(recv.Name, name, ex.Span); ok {
			return spec.ret
		}
		return TypeRef{}
	}
	if im := a.pkg.lookupIfaceMethod(recv.Name, name); im != nil {
		return call(im, im.Type)
	}
	sn := unwrapRefTypeName(recv)
	if mfn := a.pkg.lookupMethod(sn, name); mfn == weakValueSym {
		if args := typeArgsOf(recv); len(args) == 1 {
			return call(mfn, TypeRef{Name: "Ref", DType: args[0].Name, Inner: []*TypeRef{&args[0]}, Span: ex.Span})
		}
		return call(mfn, mfn.Type)
	} else if mfn != nil {
		return call(mfn, callResultType(mfn, recv, ex.TypeArgs))
	}
	if fd := a.pkg.lookupField(sn, name); fd != nil {
		call(fd, fd.Type)
		if fd.Type.FnRet != nil {
			return *fd.Type.FnRet
		}
	}
	return TypeRef{}
}

// Type formatting & helper utilities

func unwrapRefTypeName(ty TypeRef) string {
	if ty.Name == "Ref" && ty.DType != "" {
		return ty.DType
	}
	return ty.Name
}

// typeArgsOf returns the generic arguments of ty, looking through Ref[...].
func typeArgsOf(ty TypeRef) []TypeRef {
	if ty.Name == "Ref" && len(ty.Inner) == 1 && ty.Inner[0] != nil {
		return ty.Inner[0].TypeArgs
	}
	return ty.TypeArgs
}

// substTypeParams replaces type parameters in ty. Without arguments the result
// is unknown rather than the bare parameter, which could name a real type.
func substTypeParams(ty TypeRef, params []string, args []TypeRef) TypeRef {
	for i, p := range params {
		if ty.Name == p {
			if i < len(args) {
				return args[i]
			}
			return TypeRef{}
		}
	}
	if len(params) == 0 {
		return ty
	}
	if len(ty.TypeArgs) > 0 {
		targs := make([]TypeRef, len(ty.TypeArgs))
		for i, ta := range ty.TypeArgs {
			targs[i] = substTypeParams(ta, params, args)
		}
		ty.TypeArgs = targs
	}
	if len(ty.Inner) == 0 {
		return ty
	}
	inner := make([]*TypeRef, len(ty.Inner))
	for i, in := range ty.Inner {
		if in != nil {
			t := substTypeParams(*in, params, args)
			inner[i] = &t
		}
	}
	ty.Inner = inner
	return ty
}

// callResultType is the result type of calling fn, on recv for a method.
func callResultType(fn *SymDef, recv TypeRef, args []TypeRef) TypeRef {
	if fn.FnDecl == nil || len(fn.FnDecl.TypeParams) == 0 {
		return fn.Type
	}
	if fn.Kind == SymMethod {
		args = append(append([]TypeRef{}, typeArgsOf(recv)...), args...)
	}
	return substTypeParams(fn.Type, fn.FnDecl.TypeParams, args)
}

func elemTypeOfIndexable(bt TypeRef) TypeRef {
	if bt.Name == "str" {
		return TypeRef{Name: "i64"}
	}
	if bt.Name == "Array" {
		if len(bt.Inner) == 1 && bt.Inner[0] != nil {
			return *bt.Inner[0]
		}
		if _, ek, ok := arrayDTypeParts(bt.DType); ok {
			return parseContainerElemKey(ek, bt.Span)
		}
	}
	if bt.Name == "Slice" && len(bt.Inner) == 1 && bt.Inner[0] != nil && bt.DType != "u8" && bt.DType != "i32" {
		return *bt.Inner[0]
	}
	if bt.Name == "Slice" {
		if strings.HasPrefix(bt.DType, "Ref:") {
			return TypeRef{Name: "Ref", DType: strings.TrimPrefix(bt.DType, "Ref:")}
		}
		if bt.DType == "u8" || bt.DType == "i32" {
			return TypeRef{Name: "i64"}
		}
		return TypeRef{Name: bt.DType}
	}
	return TypeRef{}
}

func mapValTypeFromDType(mapDType string) TypeRef {
	idx := strings.IndexByte(mapDType, ':')
	if idx < 0 {
		return TypeRef{Name: "i64"}
	}
	valSpec := mapDType[idx+1:]
	if strings.HasPrefix(valSpec, "Ref:") {
		return TypeRef{Name: "Ref", DType: strings.TrimPrefix(valSpec, "Ref:")}
	}
	if strings.HasPrefix(valSpec, "Slice:") {
		return TypeRef{Name: "Slice", DType: strings.TrimPrefix(valSpec, "Slice:")}
	}
	return TypeRef{Name: valSpec}
}

func formatTypeRef(ty TypeRef) string {
	if ty.Name == "" {
		return ""
	}
	switch ty.Name {
	case "Array":
		return formatArrayTypeRef(ty, formatTypeRef)
	case "Slice":
		if strings.HasPrefix(ty.DType, "Ref:") {
			return "[]Ref[" + strings.TrimPrefix(ty.DType, "Ref:") + "]"
		}
		return "[]" + ty.DType
	case "Ref":
		return "Ref[" + ty.DType + "]"
	case "Map":
		if idx := strings.IndexByte(ty.DType, ':'); idx >= 0 {
			kt := ty.DType[:idx]
			vt := formatTypeRef(mapValTypeFromDType(ty.DType))
			return fmt.Sprintf("Map[%s, %s]", kt, vt)
		}
		return "Map[" + ty.DType + "]"
	case "Func":
		var ps []string
		for _, p := range ty.FnParams {
			ps = append(ps, formatTypeRef(p))
		}
		prefix := "func"
		if ty.Scoped {
			prefix = "scoped func"
		}
		ret := ""
		if ty.FnRet != nil && ty.FnRet.Name != "" {
			ret = " " + formatTypeRef(*ty.FnRet)
		}
		return fmt.Sprintf("%s(%s)%s", prefix, strings.Join(ps, ", "), ret)
	default:
		if len(ty.TypeArgs) > 0 {
			args := make([]string, len(ty.TypeArgs))
			for i, a := range ty.TypeArgs {
				args[i] = formatTypeRef(a)
			}
			return fmt.Sprintf("%s[%s]", ty.Name, strings.Join(args, ", "))
		}
		return ty.Name
	}
}

func formatParam(p Param) string {
	var parts []string
	if p.Mode != "" && p.Mode != ModeValue {
		if p.Mode == ModeSink {
			parts = append(parts, "move")
		} else {
			parts = append(parts, string(p.Mode))
		}
	}
	if p.Name != "" {
		parts = append(parts, p.Name)
	}
	parts = append(parts, formatTypeRef(p.Type))
	return strings.Join(parts, " ")
}

func formatTypeParamsList(params []string, bounds []TypeParamBound) string {
	if len(params) == 0 {
		return ""
	}
	bmap := make(map[string][]TypeRef, len(bounds))
	for _, tb := range bounds {
		bmap[tb.Param] = tb.Bounds
	}
	parts := make([]string, len(params))
	for i, tp := range params {
		if bs := bmap[tp]; len(bs) > 0 {
			bn := make([]string, len(bs))
			for j, b := range bs {
				bn[j] = formatTypeRef(b)
			}
			parts[i] = tp + ": " + strings.Join(bn, " + ")
		} else {
			parts[i] = tp
		}
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

func formatFnSig(fn *FnDecl) string {
	var sb strings.Builder
	if fn.Attr != "" {
		sb.WriteString("@" + fn.Attr + " ")
	}
	if fn.ExternABI != "" {
		fmt.Fprintf(&sb, "extern %q ", fn.ExternABI)
	}
	sb.WriteString("func ")
	startIdx := 0
	name := fn.Name
	if fn.Recv != nil {
		fmt.Fprintf(&sb, "(%s) ", formatParam(*fn.Recv))
		startIdx = 1
		if dot := strings.LastIndexByte(name, '.'); dot >= 0 {
			name = name[dot+1:]
		}
	}
	sb.WriteString(name)
	if fn.Recv == nil && len(fn.TypeParams) > 0 {
		sb.WriteString(formatTypeParamsList(fn.TypeParams, fn.TypeParamBounds))
	}
	sb.WriteByte('(')
	for i := startIdx; i < len(fn.Params); i++ {
		if i > startIdx {
			sb.WriteString(", ")
		}
		sb.WriteString(formatParam(fn.Params[i]))
	}
	sb.WriteByte(')')
	if len(fn.RetTypes) > 0 {
		var rs []string
		for i, r := range fn.RetTypes {
			rs = append(rs, fn.secretMark(i)+formatTypeRef(r))
		}
		fmt.Fprintf(&sb, " (%s)", strings.Join(rs, ", "))
	} else if fn.RetType.Name != "" {
		sb.WriteByte(' ')
		sb.WriteString(fn.secretMark(0) + formatTypeRef(fn.RetType))
	}
	return sb.String()
}

func formatIfaceMethodSig(ifaceName string, m *IfaceMethod) string {
	var ps []string
	for _, p := range m.Params {
		ps = append(ps, formatParam(p))
	}
	ret := ""
	if len(m.RetTypes) > 0 {
		var rs []string
		for _, r := range m.RetTypes {
			rs = append(rs, formatTypeRef(r))
		}
		ret = fmt.Sprintf(" (%s)", strings.Join(rs, ", "))
	} else if m.RetType.Name != "" {
		ret = " " + formatTypeRef(m.RetType)
	}
	return fmt.Sprintf("func (%s) %s(%s)%s", ifaceName, m.Name, strings.Join(ps, ", "), ret)
}

func formatStructHeader(sd *StructDecl) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "type %s%s struct {", sd.Name, formatTypeParamsList(sd.TypeParams, sd.TypeParamBounds))
	maxFields := len(sd.Fields)
	if maxFields > 20 {
		maxFields = 20
	}
	if maxFields > 0 {
		sb.WriteByte('\n')
		for i := 0; i < maxFields; i++ {
			f := sd.Fields[i]
			fmt.Fprintf(&sb, "    %s %s\n", f.Name, formatTypeRef(f.Type))
		}
		if len(sd.Fields) > maxFields {
			fmt.Fprintf(&sb, "    // ... +%d more fields\n", len(sd.Fields)-maxFields)
		}
	}
	sb.WriteByte('}')
	return sb.String()
}

func formatEnumHeader(ed *EnumDecl) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "type %s%s enum {\n", ed.Name, formatTypeParamsList(ed.TypeParams, ed.TypeParamBounds))
	for _, v := range ed.Variants {
		if v.HasType {
			fmt.Fprintf(&sb, "    %s(%s)\n", v.Name, formatTypeRef(v.Type))
		} else {
			fmt.Fprintf(&sb, "    %s\n", v.Name)
		}
	}
	sb.WriteByte('}')
	return sb.String()
}

func formatInterfaceHeader(iface *InterfaceDecl) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "type %s interface {\n", iface.Name)
	if iface.IsSend {
		sb.WriteString("\tSend\n")
	}
	for idx := range iface.Methods {
		m := &iface.Methods[idx]
		var ps []string
		for _, p := range m.Params {
			ps = append(ps, formatParam(p))
		}
		ret := ""
		if len(m.RetTypes) > 0 {
			var rs []string
			for _, r := range m.RetTypes {
				rs = append(rs, formatTypeRef(r))
			}
			ret = fmt.Sprintf(" (%s)", strings.Join(rs, ", "))
		} else if m.RetType.Name != "" {
			ret = " " + formatTypeRef(m.RetType)
		}
		fmt.Fprintf(&sb, "    %s(%s)%s\n", m.Name, strings.Join(ps, ", "), ret)
	}
	sb.WriteByte('}')
	return sb.String()
}

func formatConstValSig(cd *ConstDecl, cv constVal) string {
	ty := ""
	if cd.Type != nil {
		ty = " " + formatTypeRef(*cd.Type)
	}
	var val string
	switch cv.kind {
	case ckInt:
		val = fmt.Sprintf(" = %d", cv.ival)
	case ckFloat:
		if cv.ftext != "" {
			val = " = " + cv.ftext
		} else {
			val = fmt.Sprintf(" = %g", cv.fval)
		}
	case ckStr:
		val = fmt.Sprintf(" = %q", cv.sval)
	case ckBool:
		val = fmt.Sprintf(" = %v", cv.bval)
	}
	return fmt.Sprintf("const %s%s%s", cd.Name, ty, val)
}

func formatConstSig(cd *ConstDecl) string {
	ty := ""
	if cd.Type != nil {
		ty = " " + formatTypeRef(*cd.Type)
	}
	val := ""
	switch ex := cd.Init.(type) {
	case *IntLitExpr:
		val = fmt.Sprintf(" = %d", ex.Val)
	case *StrLitExpr:
		val = fmt.Sprintf(" = %q", ex.Val)
	case *BoolLitExpr:
		val = fmt.Sprintf(" = %v", ex.Val)
	case *FloatLitExpr:
		val = " = " + ex.Text
	}
	return fmt.Sprintf("const %s%s%s", cd.Name, ty, val)
}

// opLevel orders the binary operators as the parser does: a higher level binds tighter.
func opLevel(op string) int {
	for i, ops := range []string{"==>", "||", "&&", "== != < <= > >=", "|", "^", "&", "<< >>", "+ -", "* / %"} {
		if slices.Contains(strings.Fields(ops), op) {
			return i + 1
		}
	}
	return 0
}

// formatExprShort writes e on one line, with the parentheses needed to read it back as e.
func formatExprShort(e Expr) string {
	if e == nil {
		return ""
	}
	in := func(x Expr, level int, parentOp string, isRight bool) string { // an operand that must bind at least as tightly as level
		s := formatExprShort(x)
		_, quant := x.(*QuantExpr)
		if b, ok := x.(*BinaryExpr); ok && (opLevel(b.Op) < level || precConflict(parentOp, b.Op, isRight)) || quant {
			return "(" + s + ")"
		}
		return s
	}
	const tight = 11
	switch x := e.(type) {
	case *IntLitExpr:
		if x.Unsigned {
			return fmt.Sprintf("%d", x.UVal)
		}
		if x.Typed {
			return fmt.Sprintf("i64(%d)", x.Val)
		}
		return fmt.Sprintf("%d", x.Val)
	case *FloatLitExpr:
		return x.Text
	case *StrLitExpr:
		return fmt.Sprintf("%q", x.Val)
	case *BoolLitExpr:
		return fmt.Sprintf("%v", x.Val)
	case *NilLitExpr:
		return "nil"
	case *IdentExpr:
		return x.Name
	case *UnaryExpr:
		if s := in(x.X, tight, "", false); x.Op != "-" || !strings.HasPrefix(s, "-") {
			return x.Op + s
		}
		return "-(" + formatExprShort(x.X) + ")"
	case *BinaryExpr:
		l, r := opLevel(x.Op), opLevel(x.Op)+1
		if x.Op == "==>" { // groups to the right
			l, r = r, l
		}
		return fmt.Sprintf("%s %s %s", in(x.Left, l, x.Op, false), x.Op, in(x.Right, r, x.Op, true))
	case *FieldExpr:
		return in(x.X, tight, "", false) + "." + x.Field
	case *CallExpr:
		var args []string
		for _, a := range x.Args {
			args = append(args, formatExprShort(a.Expr))
		}
		return fmt.Sprintf("%s(%s)", x.Callee, strings.Join(args, ", "))
	case *IndexExpr:
		base := x.Base
		if x.BaseExpr != nil {
			base = in(x.BaseExpr, tight, "", false)
		}
		at := []string{formatExprShort(x.Index)}
		for _, i := range x.Rest {
			at = append(at, formatExprShort(i))
		}
		return fmt.Sprintf("%s[%s]", base, strings.Join(at, ", "))
	case *SliceExpr:
		return fmt.Sprintf("%s[%s:%s]", x.Base, formatExprShort(x.Lo), formatExprShort(x.Hi))
	case *QuantExpr:
		s := x.Kind + " " + x.KeyVar
		if x.ValVar != "" {
			s += ", " + x.ValVar
		}
		if x.Collection != nil {
			s += " in " + formatExprShort(x.Collection)
		} else if x.VarType != nil {
			s += ": " + formatTypeRef(*x.VarType)
		}
		if x.Where != nil {
			s += " where " + formatExprShort(x.Where)
		}
		return s + ": " + formatExprShort(x.Body)
	default:
		return "..."
	}
}

// unwrapTryType unwraps the success/value payload type `T` from prelude or `std/result`
// `Result[T, E]` (when allowResult is true) or `Option[T]`. Returns an empty TypeRef
// when the operand type is unknown or does not carry a generic payload argument.
func unwrapTryType(ty TypeRef, allowResult bool) TypeRef {
	if ty.Name == "" {
		return TypeRef{}
	}
	// Only unwrap prelude `Result`/`Option` or `std/result` qualified `result.Result`/`result.Option`.
	switch ty.Name {
	case "Result", "result.Result":
		if !allowResult {
			return TypeRef{}
		}
		if len(ty.TypeArgs) >= 1 {
			return ty.TypeArgs[0]
		}
		return TypeRef{}
	case "Option", "result.Option":
		if len(ty.TypeArgs) >= 1 {
			return ty.TypeArgs[0]
		}
		if ty.DType != "" {
			return TypeRef{Name: ty.DType}
		}
		return TypeRef{}
	}
	return TypeRef{}
}

// preludeEnumSym returns a synthetic prelude Enum SymDef for `Result` or `Option`
// when the current package has not shadowed the name with its own enum.
func preludeEnumSym(name string) *SymDef {
	switch name {
	case "Result":
		ed := &EnumDecl{
			Name:       "Result",
			TypeParams: []string{"T", "E"},
			Variants: []EnumVariant{
				{Name: "Ok", HasType: true, Type: TypeRef{Name: "T"}},
				{Name: "Err", HasType: true, Type: TypeRef{Name: "E"}},
			},
		}
		return &SymDef{
			ID:       "prelude:Result",
			Kind:     SymEnum,
			Name:     "Result",
			Detail:   "enum Result[T, E] { Ok(T), Err(E) }",
			Doc:      "Built-in prelude result enum for fallible operations (`?` propagation).",
			Type:     TypeRef{Name: "Result"},
			EnumDecl: ed,
		}
	case "Option":
		ed := &EnumDecl{
			Name:       "Option",
			TypeParams: []string{"T"},
			Variants: []EnumVariant{
				{Name: "Some", HasType: true, Type: TypeRef{Name: "T"}},
				{Name: "None", HasType: false},
			},
		}
		return &SymDef{
			ID:       "prelude:Option",
			Kind:     SymEnum,
			Name:     "Option",
			Detail:   "enum Option[T] { Some(T), None }",
			Doc:      "Built-in prelude optional value enum (`?` and lazy `??` fallback).",
			Type:     TypeRef{Name: "Option"},
			EnumDecl: ed,
		}
	}
	return nil
}

const weakDoc = "Points to an object without keeping it alive. `Value()` gives the object, or `nil` once it is gone."

var weakValueSym = &SymDef{
	ID:        "prelude:Weak.Value",
	Kind:      SymMethod,
	Name:      "Value",
	Detail:    "func (w Weak[T]) Value() Ref[T]",
	Container: "Weak",
	Doc:       "Returns the object, or `nil` once nothing else keeps it alive.",
	Type:      TypeRef{Name: "Ref"},
}

func preludeStructSym(name string) *SymDef {
	if name == "Weak" {
		return &SymDef{
			ID:         "prelude:Weak",
			Kind:       SymStruct,
			Name:       "Weak",
			Detail:     "type Weak[T] struct",
			Doc:        weakDoc,
			Type:       TypeRef{Name: "Weak"},
			StructDecl: &StructDecl{Name: "Weak", TypeParams: []string{"T"}},
		}
	}
	if name == "Unit" {
		sd := &StructDecl{Name: "Unit"}
		return &SymDef{
			ID:         "prelude:Unit",
			Kind:       SymStruct,
			Name:       "Unit",
			Detail:     "type Unit struct {}",
			Doc:        "Built-in zero-payload unit value (used in `Result[Unit, E]`).",
			Type:       TypeRef{Name: "Unit"},
			StructDecl: sd,
		}
	}
	return nil
}
