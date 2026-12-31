package ir

import "strings"

var CABIReservedNames = map[string]bool{
	// C11 keywords
	"main": true, "auto": true, "break": true, "case": true, "char": true, "const": true,
	"continue": true, "default": true, "do": true, "double": true, "else": true, "enum": true,
	"extern": true, "float": true, "for": true, "goto": true, "if": true, "inline": true,
	"int": true, "long": true, "register": true, "restrict": true, "return": true, "short": true,
	"signed": true, "sizeof": true, "static": true, "struct": true, "switch": true, "typedef": true,
	"union": true, "unsigned": true, "void": true, "volatile": true, "while": true,
	"_Bool": true, "_Complex": true, "_Imaginary": true, "_Static_assert": true,
	// Standard C11 / POSIX libc symbols that must never be shadowed by an exported function
	"malloc": true, "calloc": true, "realloc": true, "free": true, "exit": true, "_Exit": true,
	"abort": true, "atexit": true, "printf": true, "fprintf": true, "sprintf": true, "snprintf": true,
	"puts": true, "fwrite": true, "fread": true, "fopen": true, "fclose": true, "fflush": true,
	"memcpy": true, "memmove": true, "memset": true, "memcmp": true, "strlen": true, "strcmp": true,
	"strncmp": true, "strcpy": true, "strncpy": true, "read": true, "write": true, "open": true,
	"close": true, "mmap": true, "munmap": true, "dlopen": true, "dlclose": true, "dlsym": true,
	"dladdr": true, "pthread_create": true, "pthread_join": true, "pthread_self": true,
	"signal": true, "raise": true, "getenv": true, "system": true, "fork": true, "execve": true,
}

var CABIReservedTypeNames = map[string]bool{
	"Status": true, "Bytes": true, "StrView": true,
}

func IsCABIReservedTypeName(name string) bool {
	return CABIReservedTypeNames[name] || strings.HasPrefix(name, "SliceView_")
}

func IsCABIPrim(name string) bool {
	switch name {
	case "i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64", "f32", "f64", "bool":
		return true
	}
	return false
}

func CExportsInFile(f *File) []*FnDecl {
	var out []*FnDecl
	for _, fn := range f.Funcs {
		if fn.ExportABI == "C" && !fn.Imported {
			out = append(out, fn)
		}
	}
	return out
}

func HasUnconditionalNopanic(fn *FnDecl) bool {
	for _, ct := range fn.Contracts {
		if ct.Kind == "nopanic" {
			return true
		}
	}
	return false
}

func IsProofStmtCall(callee string) bool {
	return callee == "proof_assert" || callee == "unfold" || callee == "fold"
}

func IsMutHandleParam(p Param, ty string) bool {
	if p.Mode != ModeMut {
		return false
	}
	if strings.HasPrefix(ty, "structptr:") || strings.HasPrefix(ty, "ref:") || strings.HasPrefix(ty, "cap:") {
		return false
	}
	return true
}

func IsStructPtr(ty string) bool { return strings.HasPrefix(ty, "structptr:") }

func KeySliceTy(kt string) string { return "slice:" + strings.TrimPrefix(kt, "struct:") }

func IsWideOrInt(t string) bool   { return t == "wide" || isIntType(t) }
func ScalarType(name string) bool { return isIntType(name) || name == "bool" }
func IsNopanic(ct Contract) bool  { return ct.Kind == "nopanic" || ct.Kind == "nopanic_if" }
func Conjuncts(e Expr) []Expr {
	if b, ok := e.(*BinaryExpr); ok && b.Op == "&&" {
		return append(Conjuncts(b.Left), Conjuncts(b.Right)...)
	}
	return []Expr{e}
}

func UsedTemplates(f *File) map[*FnDecl]bool {
	used := map[*FnDecl]bool{}
	for _, fn := range f.Funcs {
		if fn.Template != nil {
			used[fn.Template] = true
		}
	}
	return used
}

func CollectFnGhostVars(fn *FnDecl) map[string]bool {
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

func FnFirstDecreases(fn *FnDecl) Expr {
	if fn == nil {
		return nil
	}
	for _, ct := range fn.Contracts {
		if ct.Kind == "decreases" && ct.Expr != nil {
			return ct.Expr
		}
	}
	return nil
}

func AsksUncheckedByCode(fn *FnDecl, funcs map[string]*FnDecl) bool {
	ghosts := CollectFnGhostVars(fn)
	for _, ct := range fn.Contracts {
		if ct.Kind == "preserves" || (ct.Kind == "requires" && (isSpecOnlyExpr(ct.Expr) || exprHasGhostRef(ct.Expr, funcs, ghosts))) {
			return true
		}
	}
	return false
}

func SplitMapKeyVal(dtype string) (string, string) {
	if dtype == "" {
		return "str", "i64"
	}
	// Handle nested Map/Slice/Ref in value part: key is always a comparable primitive/struct/str.
	idx := strings.IndexByte(dtype, ':')
	if idx < 0 {
		return "str", "i64"
	}
	return dtype[:idx], dtype[idx+1:]
}

func ParseElemKeyToTypeRef(key string) TypeRef {
	key = strings.TrimSpace(key)
	if key == "" {
		return TypeRef{Name: "i64"}
	}
	if strings.HasPrefix(key, "Ref:") {
		inner := ParseElemKeyToTypeRef(strings.TrimPrefix(key, "Ref:"))
		return TypeRef{Name: "Ref", DType: strings.TrimPrefix(key, "Ref:"), Inner: []*TypeRef{&inner}}
	}
	if strings.HasPrefix(key, "Slice:") {
		inner := ParseElemKeyToTypeRef(strings.TrimPrefix(key, "Slice:"))
		return TypeRef{Name: "Slice", DType: strings.TrimPrefix(key, "Slice:"), Inner: []*TypeRef{&inner}}
	}
	if strings.HasPrefix(key, "Map:") {
		rest := strings.TrimPrefix(key, "Map:")
		k, v := SplitMapKeyVal(rest)
		kt := ParseElemKeyToTypeRef(k)
		vt := ParseElemKeyToTypeRef(v)
		return TypeRef{Name: "Map", DType: rest, Inner: []*TypeRef{&kt, &vt}}
	}
	if strings.HasPrefix(key, "Chan:") {
		rest := strings.TrimPrefix(key, "Chan:")
		inner := ParseElemKeyToTypeRef(rest)
		return TypeRef{Name: "Chan", DType: rest, Inner: []*TypeRef{&inner}}
	}
	if strings.HasPrefix(key, "Mutex:") {
		rest := strings.TrimPrefix(key, "Mutex:")
		inner := ParseElemKeyToTypeRef(rest)
		return TypeRef{Name: "Mutex", DType: rest, Inner: []*TypeRef{&inner}}
	}
	return TypeRef{Name: key}
}

func ViperSanitizeRaw(s string) string {
	if s == "" {
		return "anon"
	}
	var b strings.Builder
	b.Grow(len(s) + 4)
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_' {
			b.WriteByte(ch)
		} else {
			b.WriteByte('_')
		}
	}
	out := b.String()
	if out == "" || (out[0] >= '0' && out[0] <= '9') {
		out = "n_" + out
	}
	return out
}

func ViperStructInvFn(structName string) string {
	return "__aion_inv_" + ViperSanitizeRaw(structName)
}

func HasIndex(e Expr) bool {
	switch ex := e.(type) {
	case *IndexExpr:
		return true
	case *FieldExpr:
		return HasIndex(ex.X)
	}
	return false
}

func WalkIdentRefs(stmts []Stmt, f func(string)) {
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
			WalkIdentRefs(ex.Body, f)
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
			WalkIdentRefs(s.Then, f)
			WalkIdentRefs(s.Else, f)
		case *WhileStmt:
			expr(s.Cond)
			WalkIdentRefs(s.Body, f)
		case *SwitchStmt:
			expr(s.Expr)
			for _, sc := range s.Cases {
				for _, v := range sc.Values {
					expr(v)
				}
				WalkIdentRefs(sc.Body, f)
			}
		case *MatchStmt:
			expr(s.Expr)
			for _, arm := range s.Arms {
				WalkIdentRefs(arm.Body, f)
			}
		case *RegionStmt:
			WalkIdentRefs(s.Body, f)
		case *DeferStmt:
			WalkIdentRefs([]Stmt{s.Stmt}, f)
		case *WithStmt:
			expr(s.Target)
			WalkIdentRefs(s.Body, f)
		}
	}
}

func WalkExprCalls(e Expr, f func(*CallExpr)) {
	if e == nil {
		return
	}
	switch ex := e.(type) {
	case *CallExpr:
		f(ex)
		for _, a := range ex.Args {
			WalkExprCalls(a.Expr, f)
		}
	case *BinaryExpr:
		WalkExprCalls(ex.Left, f)
		WalkExprCalls(ex.Right, f)
	case *UnaryExpr:
		WalkExprCalls(ex.X, f)
	case *IndexExpr:
		if ex.BaseExpr != nil {
			WalkExprCalls(ex.BaseExpr, f)
		}
		WalkExprCalls(ex.Index, f)
		for _, r := range ex.Rest {
			WalkExprCalls(r, f)
		}
	case *FieldExpr:
		WalkExprCalls(ex.X, f)
	case *SliceExpr:
		if ex.Lo != nil {
			WalkExprCalls(ex.Lo, f)
		}
		if ex.Hi != nil {
			WalkExprCalls(ex.Hi, f)
		}
	case *StructLitExpr:
		for _, fld := range ex.Fields {
			WalkExprCalls(fld.Value, f)
		}
	case *FnLitExpr:
		WalkCalls(ex.Body, f)
	case *QuantExpr:
		WalkExprCalls(ex.Collection, f)
		WalkExprCalls(ex.Where, f)
		WalkExprCalls(ex.Body, f)
	}
}

func WalkCalls(stmts []Stmt, f func(*CallExpr)) {
	expr := func(e Expr) { WalkExprCalls(e, f) }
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
			WalkCalls(s.Then, f)
			WalkCalls(s.Else, f)
		case *MatchStmt:
			expr(s.Expr)
			for _, arm := range s.Arms {
				WalkCalls(arm.Body, f)
			}
		case *SwitchStmt:
			if s.Expr != nil {
				expr(s.Expr)
			}
			for _, sc := range s.Cases {
				for _, v := range sc.Values {
					expr(v)
				}
				WalkCalls(sc.Body, f)
			}
		case *WhileStmt:
			expr(s.Cond)
			for _, inv := range s.Invariants {
				expr(inv.Expr)
			}
			WalkCalls(s.Body, f)
		case *RegionStmt:
			WalkCalls(s.Body, f)
		case *GhostBlockStmt:
			WalkCalls(s.Body, f)
		case *DeferStmt:
			WalkCalls([]Stmt{s.Stmt}, f)
		case *WithStmt:
			expr(s.Target)
			WalkCalls(s.Body, f)
		}
	}
}

// WalkRuntimeCalls walks only non-erased runtime statements (skipping GhostBlockStmt, ghost vars, and ghost/lemma calls).
func WalkRuntimeCalls(stmts []Stmt, funcs map[string]*FnDecl, f func(*CallExpr)) {
	for _, st := range stmts {
		switch s := st.(type) {
		case *GhostBlockStmt:
			continue
		case *VarDeclStmt:
			if s.Ghost {
				continue
			}
			WalkCalls([]Stmt{s}, f)
		case *ExprStmt:
			if ce, ok := s.Expr.(*CallExpr); ok {
				if fn := funcs[ce.Callee]; (fn != nil && fn.Ghost) || (fn == nil && IsProofStmtCall(ce.Callee)) {
					continue
				}
			}
			WalkCalls([]Stmt{s}, f)
		case *IfStmt:
			WalkCalls([]Stmt{&ExprStmt{Expr: s.Cond}}, f)
			WalkRuntimeCalls(s.Then, funcs, f)
			WalkRuntimeCalls(s.Else, funcs, f)
		case *WhileStmt:
			WalkCalls([]Stmt{&ExprStmt{Expr: s.Cond}}, f)
			WalkRuntimeCalls(s.Body, funcs, f)
		case *RegionStmt:
			WalkRuntimeCalls(s.Body, funcs, f)
		case *WithStmt:
			WalkCalls([]Stmt{&ExprStmt{Expr: s.Target}}, f)
			WalkRuntimeCalls(s.Body, funcs, f)
		case *MatchStmt:
			WalkCalls([]Stmt{&ExprStmt{Expr: s.Expr}}, f)
			for _, arm := range s.Arms {
				WalkRuntimeCalls(arm.Body, funcs, f)
			}
		case *SwitchStmt:
			if s.Expr != nil {
				WalkCalls([]Stmt{&ExprStmt{Expr: s.Expr}}, f)
			}
			for _, sc := range s.Cases {
				for _, v := range sc.Values {
					WalkCalls([]Stmt{&ExprStmt{Expr: v}}, f)
				}
				WalkRuntimeCalls(sc.Body, funcs, f)
			}
		case *DeferStmt:
			WalkRuntimeCalls([]Stmt{s.Stmt}, funcs, f)
		default:
			WalkCalls([]Stmt{st}, f)
		}
	}
}
