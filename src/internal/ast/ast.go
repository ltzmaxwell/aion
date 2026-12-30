package ast

import (
	"strings"

	"aionc/internal/diag"
)

type Span = diag.Span

type PassMode string

const (
	ModeValue  PassMode = "value"
	ModeBorrow PassMode = "borrow"
	ModeMut    PassMode = "mut"
	ModeSink   PassMode = "sink"
)

type File struct {
	Path       string
	Package    string
	Imports    []Import
	Consts     []*ConstDecl
	Structs    []*StructDecl
	Enums      []*EnumDecl
	Interfaces []*InterfaceDecl
	Funcs      []*FnDecl
}

// TypeParamBound holds the bounds declared on a single generic type parameter, e.g. `T: Reader + Send`.
type TypeParamBound struct {
	Param  string
	Bounds []TypeRef
}

type ConstDecl struct {
	Name     string
	Type     *TypeRef // optional explicit type (e.g. `const X u8 = 1`)
	Init     Expr
	Iota     int64
	Span     Span
	File     string
	Pkg      string
	Imported bool
}

type IfaceMethod struct {
	Name      string
	Pure      bool
	NoPanic   bool
	Params    []Param
	RetType   TypeRef
	RetTypes  []TypeRef
	Contracts []Contract
	Span      Span
}

// method finds a method by name; it is nil when there is none, also for no interface at all.
func (id *InterfaceDecl) Method(name string) *IfaceMethod {
	if id != nil {
		for i := range id.Methods {
			if id.Methods[i].Name == name {
				return &id.Methods[i]
			}
		}
	}
	return nil
}

type InterfaceDecl struct {
	Name     string
	IsSend   bool
	Methods  []IfaceMethod
	Span     Span
	NameSpan Span
	EndSpan  Span
	File     string
	Pkg      string
	Imported bool
}

type EnumVariant struct {
	Name    string
	HasType bool
	Type    TypeRef
	Span    Span
}

type EnumDecl struct {
	Name            string
	TypeParams      []string
	FromGeneric     bool // true for monomorphized instantiations of generic enums
	TypeParamBounds []TypeParamBound
	Variants        []EnumVariant
	Derives        []string
	DeriveSpan     Span
	DeriveExpanded bool
	// OriginName/OriginPkg/OriginArgs stamp identity on prelude/std/result generic enum instances (M83).
	OriginName string
	OriginPkg  string
	OriginArgs []TypeRef
	Span       Span
	NameSpan   Span
	EndSpan    Span
	File       string
	Pkg        string
	Imported   bool
}

type StructField struct {
	Name   string
	Type   TypeRef
	Secret bool
	Span   Span
}

type StructInvariant struct {
	Binder string
	Expr   Expr
	Span   Span
}

type StructDecl struct {
	Name            string
	TypeParams      []string
	FromGeneric     bool // true for monomorphized instantiations of generic structs
	TypeParamBounds []TypeParamBound
	Fields          []StructField
	Invariants     []StructInvariant
	Derives        []string
	DeriveSpan     Span
	DeriveExpanded bool
	Span           Span
	NameSpan       Span
	EndSpan        Span
	File           string
	Pkg            string
	Imported       bool
	WeakOf         *TypeRef // T, when this is the built-in Weak[T]
}

// Import is `import "<path>"`; Name is the path's last segment (the call qualifier).
type Import struct {
	Path     string
	Name     string
	Span     Span
	PathSpan Span
}

type TypeRef struct {
	Name         string // e.g. "i64", "f32", "Slice", "Array", "Map", "Ref", "Func"
	DType        string // element/value type for Slice/Map/Ref; "<N>:<elemKey>" for Array
	ArrayLen     int64  // fixed element count N when Name == "Array"
	ArrayLenName string // unresolved const identifier name N when Name == "Array" (e.g. [K]i64)
	Scoped       bool   // true for PR #6580-style non-escaping `scoped func(...)`
	NonSend bool   // true for closures/values capturing non-Send state (e.g. Ref[T])
	// CapCapture marks a function value that may run with a capability it captured.
	CapCapture   bool
	FnParams     []TypeRef        // parameter types when Name == "Func"
	FnParamNames []string         // optional parameter names for contracted Func types
	FnRet        *TypeRef         // return type when Name == "Func"
	FnContracts  []Contract       // optional requires/ensures contracts on Func types
	TypeArgs     []TypeRef        // generic type arguments e.g. Pair[str, i64], Option[i64]
	Inner        []*TypeRef       // child TypeRefs with exact spans (e.g. []T -> [T], Ref[T] -> [T], Map[K,V] -> [K,V])
	ResourceInv  *StructInvariant // optional concurrency invariant on Mutex[T] / Chan[T]: `Mutex[i64] invariant (v) v >= 0`
	Span         Span
	MemberSpan   Span // non-zero for `pkg.T`: Span is `pkg`, MemberSpan is `T`
}

type Param struct {
	Mode     PassMode
	Ghost    bool
	Secret   bool
	Name     string
	Type     TypeRef
	Span     Span
	NameSpan Span
}

type Contract struct {
	Kind string // "requires", "ensures", "preserves", "decreases", "nopanic", "nopanic_if", "invariant"
	Expr Expr
	Span Span
}

type FnDecl struct {
	Attr       string // "", "pure"
	Ghost      bool   // true for `ghost func` and `lemma` (zero-cost proof-only, erased in C)
	IsLemma    bool   // true for `lemma` declarations (verified proof helper method)
	ExternABI      string // e.g. "C" for extern "C" declarations
	ExportABI      string // e.g. "C" for export "C" functions
	ExportMayAbort bool   // true when export "C" explicitly opts into may_abort instead of default nopanic
	Recv       *Param // optional method receiver: func (v mut Vault) deposit(...)
	Name            string
	TypeParams      []string         // generic type parameters e.g. [T, U]
	TypeParamBounds []TypeParamBound // optional bounds e.g. [T: Reader + Send]
	Params          []Param
	RetType    TypeRef
	RetTypes   []TypeRef // non-empty for Go-style multi-return: func f() (T1, T2)
	RetSecret  []bool    // which results are `@secret`; nil when none is marked
	Contracts  []Contract
	Body       []Stmt
	Span       Span
	NameSpan   Span
	EndSpan    Span
	File       string
	Pkg        string  // owning package
	Imported   bool    // from a certified dependency: trusted, not re-checked or re-proved
	Ends       bool    // imported, and its certificate says that it always ends
	Template   *FnDecl // the generic function that this one was made from
	Derived    bool    // written by @derive
}

type Stmt interface{ StmtSpan() Span }
type Expr interface{ ExprSpan() Span }

type VarDeclStmt struct {
	Mutable   bool // true for var, false for let
	Ghost     bool // true for `ghost var`/`ghost let`/`ghost x :=` (erased in C)
	Secret    bool // true for `@secret var`/`@secret let` (static non-interference / taint tracking)
	OrderTemp bool // true for compiler-hoisted evaluation-order temporaries
	OneUse    bool // a helper variable that one later assignment stores; it lets go of its value there
	MoveTemp  bool // true for compiler-generated single-use ownership transfer from an inner-scope temp
	RangeOf   bool // Init is the length of what a `range` loop runs over, which must be a slice
	Name      string
	Type      *TypeRef
	Init      Expr
	Span      Span
	NameSpan  Span
}

func (s *VarDeclStmt) StmtSpan() Span { return s.Span }

type ConstDeclStmt struct {
	Decls []*ConstDecl
	Span  Span
}

func (s *ConstDeclStmt) StmtSpan() Span { return s.Span }

type AssignStmt struct {
	Name     string
	Value    Expr
	MoveTemp bool // true for compiler-generated single-use ownership transfer from an inner-scope temp
	Span     Span
}

func (s *AssignStmt) StmtSpan() Span { return s.Span }

type ReturnStmt struct {
	Value  Expr
	Values []Expr // non-empty for multi-return: return a, b
	Span   Span
}

func (s *ReturnStmt) StmtSpan() Span { return s.Span }

type IfStmt struct {
	Cond Expr
	Then []Stmt
	Else []Stmt
	Span Span
}

func (s *IfStmt) StmtSpan() Span { return s.Span }

type WhileStmt struct {
	Cond       Expr
	Invariants []Contract
	Decreases  []Contract
	Body       []Stmt
	Span       Span
}

func (s *WhileStmt) StmtSpan() Span { return s.Span }

type RegionStmt struct {
	Name string
	Body []Stmt
	Span Span
}

func (s *RegionStmt) StmtSpan() Span { return s.Span }

// GhostBlockStmt represents a proof-only `ghost { ... }` block (zero-cost, erased in C).
type GhostBlockStmt struct {
	Body []Stmt
	Span Span
}

func (s *GhostBlockStmt) StmtSpan() Span { return s.Span }

type ExprStmt struct {
	Expr Expr
	Span Span
}

func (s *ExprStmt) StmtSpan() Span { return s.Span }

type IntLitExpr struct {
	Val      int64
	UVal     uint64
	Unsigned bool // true when literal exceeds MaxInt64 and fits in uint64
	Typed    bool // true when inlined from an explicitly typed i64 constant
	Span     Span
}

func (e *IntLitExpr) ExprSpan() Span { return e.Span }

type IdentExpr struct {
	Name       string
	TypeArgs   []TypeRef // non-empty for generic enum/type ref e.g. Option[i64]
	Span       Span
	MemberSpan Span // non-zero for qualified `pkg.Sym`: Span is `pkg`, MemberSpan is `Sym`
}

func (e *IdentExpr) ExprSpan() Span { return e.Span }

type BinaryExpr struct {
	Op    string
	Left  Expr
	Right Expr
	Span  Span
	// RightFirst is set in `x += v`, where x is read after v is computed (SPEC §3.5).
	RightFirst bool
}

// inOrder gives the two operands in the order in which they are computed.
func (e *BinaryExpr) InOrder() (first, second *Expr) {
	if e.RightFirst {
		return &e.Right, &e.Left
	}
	return &e.Left, &e.Right
}

func (e *BinaryExpr) ExprSpan() Span { return e.Span }

type CallArg struct {
	Mode PassMode
	Expr Expr
	Span Span
}

type CallExpr struct {
	Callee     string
	TypeArgs   []TypeRef // explicit generic type arguments e.g. sort_by[i64](...) or Option[i64].Some(x)
	Args       []CallArg
	Span       Span
	MemberSpan Span // non-zero for `x.m(...)` or `pkg.fn(...)`: Span is `x`/`pkg`, MemberSpan is `m`/`fn`
	EndSpan    Span
	MakeType   *TypeRef // non-nil for `make([]T, n)` / `make(Map[K, V])`
}

func (e *CallExpr) ExprSpan() Span { return e.Span }

type FloatLitExpr struct {
	Val  float64
	Text string // source spelling, reused verbatim by the C backend
	Span Span
}

func (e *FloatLitExpr) ExprSpan() Span { return e.Span }

// StrLitExpr is a "..." literal (file paths for checkpoint IO).
type StrLitExpr struct {
	Val  string
	Span Span
}

func (e *StrLitExpr) ExprSpan() Span { return e.Span }

type UnaryExpr struct {
	Op   string
	X    Expr
	Span Span
}

func (e *UnaryExpr) ExprSpan() Span { return e.Span }

// IndexExpr is t[i] or expr[i] or t[i, j, ...]; Rest holds indices after the first (rank-N, row-major).
type IndexExpr struct {
	Base     string
	BaseExpr Expr
	Index    Expr
	Rest     []Expr
	Span     Span
}

func (e *IndexExpr) ExprSpan() Span { return e.Span }

type IndexAssignStmt struct {
	Base  string
	Index Expr
	Rest  []Expr
	Value Expr
	Span  Span
}

func (s *IndexAssignStmt) StmtSpan() Span { return s.Span }

type FieldExpr struct {
	X         Expr
	Field     string
	Span      Span
	FieldSpan Span
}

func (e *FieldExpr) ExprSpan() Span { return e.Span }

type FieldAssignStmt struct {
	Base      string
	Field     string
	Value     Expr
	Span      Span
	FieldSpan Span
}

func (s *FieldAssignStmt) StmtSpan() Span { return s.Span }

type StructLitField struct {
	Name     string // empty for positional field
	Value    Expr
	Span     Span
	NameSpan Span
}

type StructLitExpr struct {
	TypeName   string
	TypeArgs   []TypeRef // explicit generic type args e.g. Pair[str, i64]{...}
	Fields     []StructLitField
	Span       Span
	MemberSpan Span
}

func (e *StructLitExpr) ExprSpan() Span { return e.Span }

type SliceExpr struct {
	Base string
	Lo   Expr // nil means 0
	Hi   Expr // nil means len(Base)
	Span Span
}

func (e *SliceExpr) ExprSpan() Span { return e.Span }

type MatchArm struct {
	Wildcard       bool
	EnumName       string
	EnumTypeArgs   []TypeRef
	Variant        string
	Binding        string
	Body           []Stmt
	Span           Span
	EnumSpan       Span
	EnumMemberSpan Span // non-zero for `pkg.E.V`: EnumSpan is `pkg`, EnumMemberSpan is `E`
	VariantSpan    Span
	BindingSpan    Span
}

type MatchStmt struct {
	Expr            Expr
	Arms            []MatchArm
	TryContinuation bool // synthetic top-level `?`/`??` lowering: Arms[0] continues enclosing top-level scope, Arms[1] exits
	Span            Span
}

func (s *MatchStmt) StmtSpan() Span { return s.Span }

type BoolLitExpr struct {
	Val  bool
	Span Span
}

func (e *BoolLitExpr) ExprSpan() Span { return e.Span }

type BreakStmt struct {
	Span Span
}

func (s *BreakStmt) StmtSpan() Span { return s.Span }

type ContinueStmt struct {
	Span Span
}

func (s *ContinueStmt) StmtSpan() Span { return s.Span }

type DeferStmt struct {
	Stmt Stmt
	Span Span
}

func (s *DeferStmt) StmtSpan() Span { return s.Span }

type WithStmt struct {
	Name     string
	IsMut    bool
	Assign   bool // made by the parser for one assignment such as `a.b.c = v`
	Target   Expr
	Body     []Stmt
	Span     Span
	NameSpan Span
}

func (s *WithStmt) StmtSpan() Span { return s.Span }

type MultiVarDeclStmt struct {
	Mutable   bool
	Names     []string
	NameSpans []Span
	Init      Expr
	Span      Span
	OneUse    bool // as in VarDeclStmt
}

func (s *MultiVarDeclStmt) StmtSpan() Span { return s.Span }

type MultiAssignStmt struct {
	Names     []string
	NameSpans []Span
	Init      Expr
	Span      Span
}

func (s *MultiAssignStmt) StmtSpan() Span { return s.Span }

type NilLitExpr struct {
	Span Span
}

func (e *NilLitExpr) ExprSpan() Span { return e.Span }

type SwitchCase struct {
	Values  []Expr
	Default bool
	Body    []Stmt
	Span    Span
}

type SwitchStmt struct {
	Expr  Expr // nil for tagless `switch { ... }`
	Cases []SwitchCase
	Span  Span
}

func (s *SwitchStmt) StmtSpan() Span { return s.Span }

type CaptureInfo struct {
	Name   string
	Ty     TypeRef
	ByRef  bool // true for mutating capture in `scoped func` (stack address, zero heap alloc)
	MutRef bool // true when capturing an already-exclusively-borrowed `mut Ref[T]` binding
}

type FnLitExpr struct {
	Params    []Param
	RetType   TypeRef
	Contracts []Contract
	Body      []Stmt
	Scoped    bool          // true if captures any outer var by ref (mutated) or captures a scoped binding
	Captures  []CaptureInfo // populated by checker
	Span      Span
}

func (e *FnLitExpr) ExprSpan() Span { return e.Span }

// QuantExpr represents a specification quantifier:
//   - Collection form: `forall k, x in s [where W]: P` or `forall x in s [where W]: P`
//   - Typed form: `forall k: T [where W]: P` or `exists k: T [where W]: P`
type QuantExpr struct {
	Kind       string   // "forall" or "exists"
	KeyVar     string   // key/index variable (or sole variable when Collection == nil or single-var)
	ValVar     string   // optional element variable for `forall k, x in s`
	VarType    *TypeRef // non-nil for typed form `forall k: T`
	Collection Expr     // non-nil for collection form `in s`
	Where      Expr     // optional `where W` guard
	Body       Expr
	Span       Span
}

func (e *QuantExpr) ExprSpan() Span { return e.Span }

// TryExpr is postfix `X?` propagating `Err(e)` / `None` to the enclosing function or closure.
type TryExpr struct {
	X    Expr
	Span Span
}

func (e *TryExpr) ExprSpan() Span { return e.Span }

// CoalesceExpr is lazy fallback `Left ?? Right` on `Option[T]`.
type CoalesceExpr struct {
	Left  Expr
	Right Expr
	Span  Span
}

func (e *CoalesceExpr) ExprSpan() Span { return e.Span }

// isSpecOnlyExpr reports whether e uses specification-only constructs (quantifiers,
// unchanged, has, ite, owns/reads, or implication over spec terms) that should not
// be emitted as C runtime checks or forced through Tier-1 linear arithmetic.
func IsSpecOnlyExpr(e Expr) bool {
	if e == nil {
		return false
	}
	switch x := e.(type) {
	case *QuantExpr:
		return true
	case *UnaryExpr:
		return IsSpecOnlyExpr(x.X)
	case *TryExpr:
		return IsSpecOnlyExpr(x.X)
	case *CoalesceExpr:
		return IsSpecOnlyExpr(x.Left) || IsSpecOnlyExpr(x.Right)
	case *BinaryExpr:
		return IsSpecOnlyExpr(x.Left) || IsSpecOnlyExpr(x.Right)
	case *FieldExpr:
		return IsSpecOnlyExpr(x.X)
	case *IndexExpr:
		return IsSpecOnlyExpr(x.BaseExpr) || IsSpecOnlyExpr(x.Index)
	case *CallExpr:
		switch x.Callee {
		case "unchanged", "has", "ite", "owns", "reads", "ownsAll", "readsAll", "view", "unfold", "fold":
			return true
		}
		for _, a := range x.Args {
			if IsSpecOnlyExpr(a.Expr) {
				return true
			}
		}
	}
	return false
}

// exprHasGhostRef reports whether e references any ghost variable/parameter or any ghost/lemma function.
func ExprHasGhostRef(e Expr, funcs map[string]*FnDecl, ghostVars map[string]bool) bool {
	if e == nil {
		return false
	}
	switch x := e.(type) {
	case *IdentExpr:
		return ghostVars[x.Name]
	case *UnaryExpr:
		return ExprHasGhostRef(x.X, funcs, ghostVars)
	case *TryExpr:
		return ExprHasGhostRef(x.X, funcs, ghostVars)
	case *CoalesceExpr:
		return ExprHasGhostRef(x.Left, funcs, ghostVars) || ExprHasGhostRef(x.Right, funcs, ghostVars)
	case *BinaryExpr:
		return ExprHasGhostRef(x.Left, funcs, ghostVars) || ExprHasGhostRef(x.Right, funcs, ghostVars)
	case *FieldExpr:
		return ExprHasGhostRef(x.X, funcs, ghostVars)
	case *IndexExpr:
		if ghostVars[x.Base] {
			return true
		}
		if ExprHasGhostRef(x.BaseExpr, funcs, ghostVars) || ExprHasGhostRef(x.Index, funcs, ghostVars) {
			return true
		}
		for _, r := range x.Rest {
			if ExprHasGhostRef(r, funcs, ghostVars) {
				return true
			}
		}
	case *SliceExpr:
		if ghostVars[x.Base] {
			return true
		}
		return ExprHasGhostRef(x.Lo, funcs, ghostVars) || ExprHasGhostRef(x.Hi, funcs, ghostVars)
	case *QuantExpr:
		return ExprHasGhostRef(x.Collection, funcs, ghostVars) || ExprHasGhostRef(x.Where, funcs, ghostVars) || ExprHasGhostRef(x.Body, funcs, ghostVars)
	case *CallExpr:
		if fn, ok := funcs[x.Callee]; ok && fn.Ghost {
			return true
		}
		for _, a := range x.Args {
			if ExprHasGhostRef(a.Expr, funcs, ghostVars) {
				return true
			}
		}
	}
	return false
}

// exprHasOld reports whether e contains an explicit `old(...)` pre-state reference.
func ExprHasOld(e Expr) bool {
	if e == nil {
		return false
	}
	switch x := e.(type) {
	case *UnaryExpr:
		return ExprHasOld(x.X)
	case *TryExpr:
		return ExprHasOld(x.X)
	case *CoalesceExpr:
		return ExprHasOld(x.Left) || ExprHasOld(x.Right)
	case *BinaryExpr:
		return ExprHasOld(x.Left) || ExprHasOld(x.Right)
	case *FieldExpr:
		return ExprHasOld(x.X)
	case *IndexExpr:
		return ExprHasOld(x.BaseExpr) || ExprHasOld(x.Index)
	case *QuantExpr:
		return ExprHasOld(x.Collection) || ExprHasOld(x.Where) || ExprHasOld(x.Body)
	case *CallExpr:
		if x.Callee == "old" {
			return true
		}
		for _, a := range x.Args {
			if ExprHasOld(a.Expr) {
				return true
			}
		}
	}
	return false
}

// visitExpr calls f on e and every expression below it; fs, if set, sees the statements of closures.
func VisitExpr(e Expr, f func(Expr), fs func(Stmt)) {
	if e == nil {
		return
	}
	f(e)
	if fl, ok := e.(*FnLitExpr); ok {
		VisitStmts(fl.Body, f, fs)
		return
	}
	ExprParts(e, func(x Expr) { VisitExpr(x, f, fs) })
}

// visitOwnExpr is visitExpr that stays out of the bodies of closures: a `?` or
// `??` in there belongs to the closure, not to the place where it stands.
func VisitOwnExpr(e Expr, f func(Expr)) {
	if e == nil {
		return
	}
	f(e)
	ExprParts(e, func(x Expr) { VisitOwnExpr(x, f) })
}

// exprParts calls sub on the expressions directly below e; a closure has none.
func ExprParts(e Expr, sub func(Expr)) {
	switch ex := e.(type) {
	case *IntLitExpr, *IdentExpr, *FloatLitExpr, *StrLitExpr, *BoolLitExpr, *NilLitExpr, *FnLitExpr:
		// leaf expressions (closures are handled by visitExpr when desired)
	case *UnaryExpr:
		sub(ex.X)
	case *TryExpr:
		sub(ex.X)
	case *CoalesceExpr:
		sub(ex.Left)
		sub(ex.Right)
	case *BinaryExpr:
		sub(ex.Left)
		sub(ex.Right)
	case *FieldExpr:
		sub(ex.X)
	case *IndexExpr:
		sub(ex.BaseExpr)
		sub(ex.Index)
		for _, r := range ex.Rest {
			sub(r)
		}
	case *SliceExpr:
		sub(ex.Lo)
		sub(ex.Hi)
	case *StructLitExpr:
		for _, fld := range ex.Fields {
			sub(fld.Value)
		}
	case *CallExpr:
		for _, a := range ex.Args {
			sub(a.Expr)
		}
	case *QuantExpr:
		sub(ex.Collection)
		sub(ex.Where)
		sub(ex.Body)
	}
}

// visitStmts walks every statement and expression below stmts in source order.
func VisitStmts(stmts []Stmt, f func(Expr), fs func(Stmt)) {
	StmtExprs(stmts, func(x Expr) { VisitExpr(x, f, fs) }, fs)
}

// stmtExprs calls sub on each expression that stands in stmts, not on the ones below it.
func StmtExprs(stmts []Stmt, sub func(Expr), fs func(Stmt)) {
	for _, st := range stmts {
		if st == nil {
			continue
		}
		if fs != nil {
			fs(st)
		}
		switch s := st.(type) {
		case *BreakStmt, *ContinueStmt:
			// leaf statements
		case *VarDeclStmt:
			sub(s.Init)
		case *ConstDeclStmt:
			for _, d := range s.Decls {
				sub(d.Init)
			}
		case *MultiVarDeclStmt:
			sub(s.Init)
		case *MultiAssignStmt:
			sub(s.Init)
		case *AssignStmt:
			sub(s.Value)
		case *FieldAssignStmt:
			sub(s.Value)
		case *IndexAssignStmt:
			sub(s.Index)
			for _, r := range s.Rest {
				sub(r)
			}
			sub(s.Value)
		case *ReturnStmt:
			sub(s.Value)
			for _, v := range s.Values {
				sub(v)
			}
		case *ExprStmt:
			sub(s.Expr)
		case *IfStmt:
			sub(s.Cond)
			StmtExprs(s.Then, sub, fs)
			StmtExprs(s.Else, sub, fs)
		case *WhileStmt:
			sub(s.Cond)
			for _, c := range s.Invariants {
				sub(c.Expr)
			}
			for _, c := range s.Decreases {
				sub(c.Expr)
			}
			StmtExprs(s.Body, sub, fs)
		case *MatchStmt:
			sub(s.Expr)
			for _, arm := range s.Arms {
				StmtExprs(arm.Body, sub, fs)
			}
		case *SwitchStmt:
			sub(s.Expr)
			for _, sc := range s.Cases {
				for _, v := range sc.Values {
					sub(v)
				}
				StmtExprs(sc.Body, sub, fs)
			}
		case *RegionStmt:
			StmtExprs(s.Body, sub, fs)
		case *GhostBlockStmt:
			StmtExprs(s.Body, sub, fs)
		case *DeferStmt:
			StmtExprs([]Stmt{s.Stmt}, sub, fs)
		case *WithStmt:
			sub(s.Target)
			StmtExprs(s.Body, sub, fs)
		}
	}
}

// exprBaseName is the variable an expression node names directly, "" if it names none.
func ExprBaseName(e Expr) string {
	switch ex := e.(type) {
	case *IdentExpr:
		return ex.Name
	case *IndexExpr:
		return ex.Base
	case *SliceExpr:
		return ex.Base
	case *CallExpr:
		if dot := strings.IndexByte(ex.Callee, '.'); dot > 0 {
			return ex.Callee[:dot]
		}
		return ex.Callee
	}
	return ""
}

