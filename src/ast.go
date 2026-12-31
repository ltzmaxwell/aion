package main

import (
	"math/big"

	"aionc/internal/ast"
	"aionc/internal/diag"
	"aionc/internal/names"
)

type (
	Span       = diag.Span
	Diagnostic = diag.Diagnostic

	PassMode         = ast.PassMode
	TypeParamBound   = ast.TypeParamBound
	ConstDecl        = ast.ConstDecl
	IfaceMethod      = ast.IfaceMethod
	InterfaceDecl    = ast.InterfaceDecl
	EnumVariant      = ast.EnumVariant
	EnumDecl         = ast.EnumDecl
	StructField      = ast.StructField
	StructInvariant  = ast.StructInvariant
	StructDecl       = ast.StructDecl
	Import           = ast.Import
	TypeRef          = ast.TypeRef
	Param            = ast.Param
	Contract         = ast.Contract
	FnDecl           = ast.FnDecl
	Stmt             = ast.Stmt
	Expr             = ast.Expr
	VarDeclStmt      = ast.VarDeclStmt
	ConstDeclStmt    = ast.ConstDeclStmt
	AssignStmt       = ast.AssignStmt
	ReturnStmt       = ast.ReturnStmt
	IfStmt           = ast.IfStmt
	WhileStmt        = ast.WhileStmt
	RegionStmt       = ast.RegionStmt
	GhostBlockStmt   = ast.GhostBlockStmt
	ExprStmt         = ast.ExprStmt
	IntLitExpr       = ast.IntLitExpr
	IdentExpr        = ast.IdentExpr
	BinaryExpr       = ast.BinaryExpr
	CallArg          = ast.CallArg
	CallExpr         = ast.CallExpr
	FloatLitExpr     = ast.FloatLitExpr
	StrLitExpr       = ast.StrLitExpr
	UnaryExpr        = ast.UnaryExpr
	IndexExpr        = ast.IndexExpr
	IndexAssignStmt  = ast.IndexAssignStmt
	FieldExpr        = ast.FieldExpr
	FieldAssignStmt  = ast.FieldAssignStmt
	StructLitField   = ast.StructLitField
	StructLitExpr    = ast.StructLitExpr
	SliceExpr        = ast.SliceExpr
	MatchArm         = ast.MatchArm
	MatchStmt        = ast.MatchStmt
	BoolLitExpr      = ast.BoolLitExpr
	BreakStmt        = ast.BreakStmt
	ContinueStmt     = ast.ContinueStmt
	DeferStmt        = ast.DeferStmt
	WithStmt         = ast.WithStmt
	MultiVarDeclStmt = ast.MultiVarDeclStmt
	MultiAssignStmt  = ast.MultiAssignStmt
	NilLitExpr       = ast.NilLitExpr
	SwitchCase       = ast.SwitchCase
	SwitchStmt       = ast.SwitchStmt
	CaptureInfo      = ast.CaptureInfo
	FnLitExpr        = ast.FnLitExpr
	QuantExpr        = ast.QuantExpr
	TryExpr          = ast.TryExpr
	CoalesceExpr     = ast.CoalesceExpr
)

const (
	ModeValue  = ast.ModeValue
	ModeBorrow = ast.ModeBorrow
	ModeMut    = ast.ModeMut
	ModeSink   = ast.ModeSink
)

// File is a compiler compilation unit: the parsed syntax tree (`ast.File`) plus
// compiler-analysis, lowering, proving, and sandbox state attached during compilation.
type File struct {
	ast.File
	Elisions       *ProofElisions
	Meaning        *Meaning // lowered shared meaning (check nodes, arith/cast/copy modes), filled by checkAndLower
	ExprTypes      map[Expr]TypeRef
	ResolvedCalls  map[*CallExpr]*FnDecl
	Nopanic        []nopanicResult // verdict on each `nopanic` clause, filled by proveFile
	UnprovenCalls  []UnprovenCall  // calls whose `requires` the built-in prover cannot read
	HiddenPromises []HiddenPromise // those of function values and interfaces that nobody proved
	Ends           []fnEnd         // for each function, what keeps it from being shown to end
	rules          *rulePlan       // built on first use, after the checks
	valueUses      []valueUse      // promises hidden where a function or struct becomes a value
	proved         []Obligation    // what the built-in prover said, before any other prover
	// Sandbox is the policy this unit is checked and built under (nil outside sandbox mode).
	// It travels with the unit so concurrent checks never share a mutable global.
	Sandbox          *SandboxPolicy
	Config           *CompilerConfig      // per-invocation compiler/prover/codegen flags (nil = defaults)
	preludeUses      map[string]bool      // built-in types that imported packages use
	errVars          map[Stmt][]errVar    // variables that hold an error, by their declaration
	copyNames        map[string]TypeRef   // a copy of a generic type -> the type as the source writes it
	readImported     bool                 // emit-gno: also record calls and types in imported bodies
	methodValues     map[Expr]methodValue // `x.m` and names of functions with several results, as values
	packedCalls      map[Expr]int         // calls of a function value with that many results, taken whole
	unused           []*Diagnostic        // variables that nothing reads, see unusedVars
	DeriveDiag       *Diagnostic          // deferred error from @derive expansion during lowerPackage
	monoBounds       []monoBoundCheck     // generic type bound obligations recorded during monomorphization
	boundRefinements []boundRefinement    // Liskov contract refinement obligations for bounded generics / iface upcasts
}

func newFile(path, pkg string) *File {
	return &File{File: ast.File{Path: path, Package: pkg}}
}

type monoBoundCheck struct {
	TemplateName string
	TypeParam    string
	Concrete     TypeRef
	Bounds       []TypeRef
	OwnerFn      string
	Span         Span
	File         string
	Pkg          string
}

type boundRefinement struct {
	Context   string  // e.g. "generic bound Scorer on T" or "interface upcast B -> A"
	Concrete  *FnDecl // concrete (or sub-interface) method signature + contracts
	Iface     *FnDecl // bound (or super-interface) method signature + contracts
	IfaceName string
	MethName  string
	File      string
	Span      Span
}

// Thin delegation helpers preserving package-main internal call sites while
// keeping the authoritative implementations in `aionc/internal/ast`.
func isSpecOnlyExpr(e Expr) bool { return ast.IsSpecOnlyExpr(e) }
func exprHasGhostRef(e Expr, funcs map[string]*FnDecl, ghostVars map[string]bool) bool {
	return ast.ExprHasGhostRef(e, funcs, ghostVars)
}
func exprHasOld(e Expr) bool                                { return ast.ExprHasOld(e) }
func visitExpr(e Expr, f func(Expr), fs func(Stmt))         { ast.VisitExpr(e, f, fs) }
func visitOwnExpr(e Expr, f func(Expr))                     { ast.VisitOwnExpr(e, f) }
func exprParts(e Expr, sub func(Expr))                      { ast.ExprParts(e, sub) }
func visitStmts(stmts []Stmt, f func(Expr), fs func(Stmt))  { ast.VisitStmts(stmts, f, fs) }
func stmtExprs(stmts []Stmt, sub func(Expr), fs func(Stmt)) { ast.StmtExprs(stmts, sub, fs) }
func exprBaseName(e Expr) string                            { return ast.ExprBaseName(e) }
func isIntType(name string) bool                            { return ast.IsIntType(name) }
func isNumType(name string) bool                            { return ast.IsNumType(name) }
func arrayDTypeParts(dt string) (string, string, bool)      { return ast.ArrayDTypeParts(dt) }
func parseArrayDType(dt string) (int64, string, bool)       { return ast.ParseArrayDType(dt) }
func containerElemKey(t TypeRef) string                     { return ast.ContainerElemKey(t) }
func innerKey(t TypeRef) string                             { return ast.InnerKey(t) }
func parseContainerElemKey(key string, sp Span) TypeRef     { return ast.ParseContainerElemKey(key, sp) }
func formatArrayTypeRef(t TypeRef, fmtElem func(TypeRef) string) string {
	return ast.FormatArrayTypeRef(t, fmtElem)
}
func mapValTypeFromDType(mapDType string) TypeRef { return ast.MapValTypeFromDType(mapDType) }
func formatTypeRef(ty TypeRef) string             { return ast.FormatTypeRef(ty) }
func opLevel(op string) int                       { return ast.OpLevel(op) }
func goBitArithPrec(op string) int                { return ast.GoBitArithPrec(op) }
func precConflict(parent, child string, isRight bool) bool {
	return ast.PrecConflict(parent, child, isRight)
}
func formatExprShort(e Expr) string { return ast.FormatExprShort(e) }
func intLitFitsType(val int64, ty string) bool {
	return ast.IntLitFitsType(val, ty)
}
func isNarrowOrUnsignedInt(ty string) bool { return ast.IsNarrowOrUnsignedInt(ty) }
func intBits(typ string) uint              { return ast.IntBits(typ) }
func intFits(v *big.Int, typ string) bool  { return ast.IntFits(v, typ) }
func wrapInt(v *big.Int, typ string) *big.Int {
	return ast.WrapInt(v, typ)
}
func intToFloat(n *big.Int, typ string) float64 { return ast.IntToFloat(n, typ) }
func floatHolds(n *big.Int, typ string) bool    { return ast.FloatHolds(n, typ) }
func mathBuiltinResultType(name string, argTypes ...string) (string, bool) {
	return ast.MathBuiltinResultType(name, argTypes...)
}
func unify(a, b string) string                  { return ast.Unify(a, b) }
func arithType(l, r Expr, lt, rt string) string { return ast.ArithType(l, r, lt, rt) }
func bitType(op string, l, r Expr, lt, rt string) string {
	return ast.BitType(op, l, r, lt, rt)
}
func resolveBinArithType(op string, left, right Expr, lt, rt string) string {
	return ast.ResolveBinArithType(op, left, right, lt, rt)
}
func wordSet(s string) map[string]bool { return names.WordSet(s) }
