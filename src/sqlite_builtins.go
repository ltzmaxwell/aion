package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// Track 8b: Internal compiler builtin table for capability-isolated `std/sqlite`.
// Only files inside `stdlib/sqlite` may invoke these low-level `sqlite_*` primitives directly;
// user packages must go through `import "std/sqlite"`.

type sqliteBuiltinSpec struct {
	params     []string // "i64", "f64", "str", "slice:u8", "dir"
	ret        string   // "i64", "f64", "str", "slice:u8"
	cFunc      string   // e.g. "aion_sqlite_open_mem"
	hoistOwned bool     // true when C return is owned AionStr / AionSliceU8
}

var sqliteBuiltins = map[string]sqliteBuiltinSpec{
	"sqlite_open_mem":         {params: nil, ret: "i64", cFunc: "aion_sqlite_open_mem"},
	"sqlite_open_bytes":       {params: []string{"slice:u8"}, ret: "i64", cFunc: "aion_sqlite_open_bytes"},
	"sqlite_open_dir":         {params: []string{"dir", "str"}, ret: "i64", cFunc: "aion_sqlite_open_dir"},
	"sqlite_open_dir_ro":      {params: []string{"dir", "str"}, ret: "i64", cFunc: "aion_sqlite_open_dir_ro"},
	"sqlite_open_dir_opts":    {params: []string{"dir", "str", "i64", "i64"}, ret: "i64", cFunc: "aion_sqlite_open_dir_opts"},
	"sqlite_checkpoint":       {params: []string{"i64", "i64"}, ret: "i64", cFunc: "aion_sqlite_checkpoint"},
	"sqlite_checkpoint_log":   {params: nil, ret: "i64", cFunc: "aion_sqlite_checkpoint_log"},
	"sqlite_checkpoint_done":  {params: nil, ret: "i64", cFunc: "aion_sqlite_checkpoint_done"},
	"sqlite_pragma_summary":   {params: []string{"i64"}, ret: "str", cFunc: "aion_sqlite_pragma_summary", hoistOwned: true},
	"sqlite_is_open_target":   {params: []string{"dir", "str"}, ret: "i64", cFunc: "aion_sqlite_is_open_target"},
	"sqlite_set_busy_timeout": {params: []string{"i64", "i64"}, ret: "i64", cFunc: "aion_sqlite_set_busy_timeout"},
	"sqlite_close":            {params: []string{"i64"}, ret: "i64", cFunc: "aion_sqlite_close"},
	"sqlite_last_err":         {params: []string{"i64"}, ret: "str", cFunc: "aion_sqlite_last_err", hoistOwned: true},
	"sqlite_last_busy":        {params: []string{"i64"}, ret: "i64", cFunc: "aion_sqlite_last_busy"},
	"sqlite_serialize":        {params: []string{"i64"}, ret: "slice:u8", cFunc: "aion_sqlite_serialize", hoistOwned: true},
	"sqlite_changes":          {params: []string{"i64"}, ret: "i64", cFunc: "aion_sqlite_changes"},
	"sqlite_prepare":          {params: []string{"i64", "str"}, ret: "i64", cFunc: "aion_sqlite_prepare"},
	"sqlite_param_count":      {params: []string{"i64"}, ret: "i64", cFunc: "aion_sqlite_param_count"},
	"sqlite_bind_null":        {params: []string{"i64", "i64"}, ret: "i64", cFunc: "aion_sqlite_bind_null"},
	"sqlite_bind_i64":         {params: []string{"i64", "i64", "i64"}, ret: "i64", cFunc: "aion_sqlite_bind_i64"},
	"sqlite_bind_f64":         {params: []string{"i64", "i64", "f64"}, ret: "i64", cFunc: "aion_sqlite_bind_f64"},
	"sqlite_bind_text":        {params: []string{"i64", "i64", "str"}, ret: "i64", cFunc: "aion_sqlite_bind_text"},
	"sqlite_bind_blob":        {params: []string{"i64", "i64", "slice:u8"}, ret: "i64", cFunc: "aion_sqlite_bind_blob"},
	"sqlite_step":             {params: []string{"i64"}, ret: "i64", cFunc: "aion_sqlite_step"},
	"sqlite_col_count":        {params: []string{"i64"}, ret: "i64", cFunc: "aion_sqlite_col_count"},
	"sqlite_col_name":         {params: []string{"i64", "i64"}, ret: "str", cFunc: "aion_sqlite_col_name", hoistOwned: true},
	"sqlite_col_type":         {params: []string{"i64", "i64"}, ret: "i64", cFunc: "aion_sqlite_col_type"},
	"sqlite_col_i64":          {params: []string{"i64", "i64"}, ret: "i64", cFunc: "aion_sqlite_col_i64"},
	"sqlite_col_f64":          {params: []string{"i64", "i64"}, ret: "f64", cFunc: "aion_sqlite_col_f64"},
	"sqlite_col_text":         {params: []string{"i64", "i64"}, ret: "str", cFunc: "aion_sqlite_col_text", hoistOwned: true},
	"sqlite_col_blob":         {params: []string{"i64", "i64"}, ret: "slice:u8", cFunc: "aion_sqlite_col_blob", hoistOwned: true},
	"sqlite_reset":            {params: []string{"i64"}, ret: "i64", cFunc: "aion_sqlite_reset"},
	"sqlite_finalize":         {params: []string{"i64"}, ret: "i64", cFunc: "aion_sqlite_finalize"},
}

func isSqliteBuiltin(name string) bool {
	_, ok := sqliteBuiltins[name]
	return ok
}

func sqliteTypeRef(kind string, sp Span) TypeRef {
	if kind == "slice:u8" {
		return TypeRef{Name: "Slice", DType: "u8", Span: sp}
	}
	return TypeRef{Name: kind, Span: sp}
}

type stdlibRelCacheEntry struct {
	rel string
	ok  bool
}

var (
	stdlibCacheMu   sync.RWMutex
	stdlibRootCache = map[string]string{}
	stdlibRelCache  = map[string]stdlibRelCacheEntry{}
)

func canonicalStdlibRoot() string {
	wd, _ := os.Getwd()
	rootKey := sandboxStdlibRootForTests + "\x00" + wd
	stdlibCacheMu.RLock()
	if cached, ok := stdlibRootCache[rootKey]; ok {
		stdlibCacheMu.RUnlock()
		return cached
	}
	stdlibCacheMu.RUnlock()

	resolved := ""
	if stdRoot, err := resolveFixedStdlibRoot(); err == nil && stdRoot != "" {
		resolved = stdRoot
	} else if errDir, err := resolveImportDirChecked("", "std/errors"); err == nil && errDir != "" {
		// Fallback for `go test` binaries whose executable lives in a temp dir:
		// locate the compiler repo's `stdlib/errors` directory and take its parent.
		parent := filepath.Dir(errDir)
		if abs, err := filepath.Abs(parent); err == nil {
			parent = abs
		}
		if real, err := filepath.EvalSymlinks(parent); err == nil {
			parent = real
		}
		resolved = parent
	}
	stdlibCacheMu.Lock()
	stdlibRootCache[rootKey] = resolved
	stdlibCacheMu.Unlock()
	return resolved
}

// canonicalStdlibRel reports whether filePath lies strictly inside the real
// Aion stdlib root, returning its slash-normalized path relative to stdlib.
func canonicalStdlibRel(filePath string) (string, bool) {
	if filePath == "" {
		return "", false
	}
	stdRoot := canonicalStdlibRoot()
	if stdRoot == "" {
		return "", false
	}
	cacheKey := stdRoot + "\x00" + filePath
	stdlibCacheMu.RLock()
	if ent, ok := stdlibRelCache[cacheKey]; ok {
		stdlibCacheMu.RUnlock()
		return ent.rel, ent.ok
	}
	stdlibCacheMu.RUnlock()

	absFile, err := filepath.Abs(filePath)
	if err != nil {
		return "", false
	}
	if realFile, err := filepath.EvalSymlinks(absFile); err == nil {
		absFile = realFile
	}
	rel, err := filepath.Rel(stdRoot, absFile)
	ent := stdlibRelCacheEntry{}
	if err == nil && rel != "." && !strings.HasPrefix(rel, "..") && !filepath.IsAbs(rel) {
		ent = stdlibRelCacheEntry{rel: filepath.ToSlash(rel), ok: true}
	}
	stdlibCacheMu.Lock()
	stdlibRelCache[cacheKey] = ent
	stdlibCacheMu.Unlock()
	return ent.rel, ent.ok
}

func isStdSqliteFile(filePath string) bool {
	rel, ok := canonicalStdlibRel(filePath)
	return ok && strings.HasPrefix(rel, "sqlite/")
}

func (c *Checker) checkSqliteBuiltinCall(ex *CallExpr, argTypes []TypeRef) (TypeRef, *Diagnostic) {
	spec, ok := sqliteBuiltins[ex.Callee]
	if !ok {
		return TypeRef{}, nil
	}
	if !isStdSqliteFile(c.file) {
		return TypeRef{}, &Diagnostic{
			ErrorCode:     "E200_TYPE_ERROR",
			File:          c.file,
			Span:          ex.Span,
			Message:       fmt.Sprintf("internal builtin %q is restricted to std/sqlite; import \"std/sqlite\" instead", ex.Callee),
			SuggestedEdit: "import \"std/sqlite\"",
		}
	}
	if len(argTypes) != len(spec.params) {
		return TypeRef{}, &Diagnostic{
			ErrorCode: "E200_TYPE_ERROR",
			File:      c.file,
			Span:      ex.Span,
			Message:   fmt.Sprintf("%s expects %d argument(s), got %d", ex.Callee, len(spec.params), len(argTypes)),
		}
	}
	for i, want := range spec.params {
		got := argTypes[i]
		match := false
		switch want {
		case "slice:u8":
			match = got.Name == "Slice" && got.DType == "u8"
		case "i64":
			match = got.Name == "i64" || got.Name == "int"
		case "f64":
			match = got.Name == "f64" || got.Name == "flit"
		case "str":
			match = got.Name == "str"
		case "dir":
			match = got.Name == "Dir"
		}
		if !match {
			return TypeRef{}, &Diagnostic{
				ErrorCode: "E200_TYPE_ERROR",
				File:      c.file,
				Span:      ex.Args[i].Expr.ExprSpan(),
				Message:   fmt.Sprintf("%s argument %d expects %s, got %s", ex.Callee, i+1, want, formatTypeRef(got)),
			}
		}
	}
	return sqliteTypeRef(spec.ret, ex.Span), nil
}

func (g *cgen) emitSqliteBuiltinCall(ex *CallExpr, argv func(int) (string, string)) (string, string, bool) {
	spec, ok := sqliteBuiltins[ex.Callee]
	if !ok {
		return "", "", false
	}
	if len(ex.Args) != len(spec.params) {
		g.fail(ex.Span, "%s expects %d argument(s)", ex.Callee, len(spec.params))
		return "0", spec.ret, true
	}
	var cargs []string
	for i, want := range spec.params {
		ac, at := argv(i)
		switch want {
		case "i64", "f64":
			cargs = append(cargs, g.val(ac, at, want))
		default:
			cargs = append(cargs, ac)
		}
	}
	call := fmt.Sprintf("%s(%s)", spec.cFunc, strings.Join(cargs, ", "))
	if spec.hoistOwned {
		return g.hoistTemp(call, spec.ret), spec.ret, true
	}
	return call, spec.ret, true
}

// fileUsesSqlite reports whether any function in `f` (including imported
// `std/sqlite` functions) invokes a `sqlite_*` runtime builtin.
func fileUsesSqlite(f *File) bool {
	if f == nil {
		return false
	}
	found := false
	var walkExpr func(Expr)
	var walkStmts func([]Stmt)
	walkExpr = func(e Expr) {
		if e == nil || found {
			return
		}
		switch x := e.(type) {
		case *IntLitExpr, *IdentExpr, *FloatLitExpr, *StrLitExpr, *BoolLitExpr, *NilLitExpr:
			// leaf expressions
		case *CallExpr:
			if isSqliteBuiltin(x.Callee) {
				found = true
				return
			}
			for _, a := range x.Args {
				walkExpr(a.Expr)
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
		case *SliceExpr:
			walkExpr(x.Lo)
			walkExpr(x.Hi)
		case *FieldExpr:
			walkExpr(x.X)
		case *StructLitExpr:
			for _, fld := range x.Fields {
				walkExpr(fld.Value)
			}
		case *FnLitExpr:
			walkStmts(x.Body)
		case *QuantExpr:
			walkExpr(x.Collection)
			walkExpr(x.Where)
			walkExpr(x.Body)
		}
	}
	walkStmts = func(ss []Stmt) {
		for _, st := range ss {
			if found {
				return
			}
			switch s := st.(type) {
			case *BreakStmt, *ContinueStmt:
				// leaf statements
			case *VarDeclStmt:
				walkExpr(s.Init)
			case *ConstDeclStmt:
				for _, d := range s.Decls {
					walkExpr(d.Init)
				}
			case *MultiVarDeclStmt:
				walkExpr(s.Init)
			case *AssignStmt:
				walkExpr(s.Value)
			case *MultiAssignStmt:
				walkExpr(s.Init)
			case *IndexAssignStmt:
				walkExpr(s.Index)
				for _, r := range s.Rest {
					walkExpr(r)
				}
				walkExpr(s.Value)
			case *FieldAssignStmt:
				walkExpr(s.Value)
			case *ReturnStmt:
				walkExpr(s.Value)
				for _, v := range s.Values {
					walkExpr(v)
				}
			case *ExprStmt:
				walkExpr(s.Expr)
			case *DeferStmt:
				if s.Stmt != nil {
					walkStmts([]Stmt{s.Stmt})
				}
			case *IfStmt:
				walkExpr(s.Cond)
				walkStmts(s.Then)
				walkStmts(s.Else)
			case *WhileStmt:
				walkExpr(s.Cond)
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
					walkStmts(arm.Body)
				}
			case *SwitchStmt:
				walkExpr(s.Expr)
				for _, c := range s.Cases {
					for _, v := range c.Values {
						walkExpr(v)
					}
					walkStmts(c.Body)
				}
			}
		}
	}
	for _, fn := range f.Funcs {
		if !isStdSqliteFile(fn.File) {
			continue
		}
		walkStmts(fn.Body)
		if found {
			return true
		}
	}
	return false
}
