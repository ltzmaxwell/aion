package syntax

import (
	"reflect"
	"strings"

	"aionc/internal/ast"
	"aionc/internal/diag"
	"aionc/internal/names"
)

// Unexported package-internal aliases keep syntax files concise while all
// exported signatures in package syntax use qualified ast/diag types directly.
type (
	Span       = diag.Span
	Diagnostic = diag.Diagnostic

	File             = ast.File
	Import           = ast.Import
	ConstDecl        = ast.ConstDecl
	TypeRef          = ast.TypeRef
	StructInvariant  = ast.StructInvariant
	StructDecl       = ast.StructDecl
	StructField      = ast.StructField
	EnumDecl         = ast.EnumDecl
	EnumVariant      = ast.EnumVariant
	InterfaceDecl    = ast.InterfaceDecl
	IfaceMethod      = ast.IfaceMethod
	PassMode         = ast.PassMode
	TypeParamBound   = ast.TypeParamBound
	Param            = ast.Param
	Contract         = ast.Contract
	FnDecl           = ast.FnDecl
	Stmt             = ast.Stmt
	VarDeclStmt      = ast.VarDeclStmt
	ConstDeclStmt    = ast.ConstDeclStmt
	MultiVarDeclStmt = ast.MultiVarDeclStmt
	AssignStmt       = ast.AssignStmt
	MultiAssignStmt  = ast.MultiAssignStmt
	IndexAssignStmt  = ast.IndexAssignStmt
	FieldAssignStmt  = ast.FieldAssignStmt
	ReturnStmt       = ast.ReturnStmt
	ExprStmt         = ast.ExprStmt
	IfStmt           = ast.IfStmt
	WhileStmt        = ast.WhileStmt
	RegionStmt       = ast.RegionStmt
	GhostBlockStmt   = ast.GhostBlockStmt
	WithStmt         = ast.WithStmt
	BreakStmt        = ast.BreakStmt
	ContinueStmt     = ast.ContinueStmt
	MatchStmt        = ast.MatchStmt
	MatchArm         = ast.MatchArm
	SwitchStmt       = ast.SwitchStmt
	SwitchCase       = ast.SwitchCase
	DeferStmt        = ast.DeferStmt
	Expr             = ast.Expr
	IntLitExpr       = ast.IntLitExpr
	FloatLitExpr     = ast.FloatLitExpr
	StrLitExpr       = ast.StrLitExpr
	BoolLitExpr      = ast.BoolLitExpr
	NilLitExpr       = ast.NilLitExpr
	IdentExpr        = ast.IdentExpr
	BinaryExpr       = ast.BinaryExpr
	UnaryExpr        = ast.UnaryExpr
	CallArg          = ast.CallArg
	CallExpr         = ast.CallExpr
	IndexExpr        = ast.IndexExpr
	SliceExpr        = ast.SliceExpr
	FieldExpr        = ast.FieldExpr
	StructLitField   = ast.StructLitField
	StructLitExpr    = ast.StructLitExpr
	FnLitExpr        = ast.FnLitExpr
	QuantExpr        = ast.QuantExpr
	TryExpr          = ast.TryExpr
	CoalesceExpr     = ast.CoalesceExpr
)

const (
	ModeValue        = ast.ModeValue
	ModeBorrow       = ast.ModeBorrow
	ModeMut          = ast.ModeMut
	ModeSink         = ast.ModeSink
	shadowMark       = names.ShadowMark
	sliceLit         = ast.SliceLit
	arrayLit         = ast.ArrayLit
	preludeOriginPkg = ast.PreludeOriginPkg
)

var (
	internalNames = &names.InternalNames
	copyTexts     = &names.CopyTexts
)

func head(nm string) string                          { return names.Head(nm) }
func sourceNames(s string) string                    { return names.SourceNames(s) }
func claimOf(e Expr) string                          { return names.SourceNames(ast.FormatExprShort(e)) }
func formatExprShort(e Expr) string                  { return ast.FormatExprShort(e) }
func formatTypeRef(t TypeRef) string                 { return ast.FormatTypeRef(t) }
func exprBaseName(e Expr) string                     { return ast.ExprBaseName(e) }
func rootIdent(e Expr) *IdentExpr                    { return ast.RootIdent(e) }
func copyExpr(e Expr) Expr                           { return ast.CopyExpr(e) }
func opLevel(op string) int                          { return ast.OpLevel(op) }
func goBitArithPrec(op string) int                   { return ast.GoBitArithPrec(op) }
func precConflict(parent, child string, r bool) bool { return ast.PrecConflict(parent, child, r) }
func isIntType(name string) bool                     { return ast.IsIntType(name) }
func isNumType(name string) bool                     { return ast.IsNumType(name) }
func isVoid(t TypeRef) bool                          { return ast.IsVoid(t) }
func isBuiltinType(name string) bool                 { return IsBuiltinType(name) }

// IsBuiltinType reports whether name is a built-in, numeric, capability, or synthetic Results type.
func IsBuiltinType(name string) bool {
	switch name {
	case "bool", "str", "IdMap", "Slice", "Ref", "Chan", "Mutex", "Map", "Func",
		"u8x16", "u8x32", "f32x4", "i32x4",
		"Unit", "Option", "Result", "Weak":
		return true
	}
	return ast.IsNumType(name) || ast.IsCapType(name) || strings.HasPrefix(name, ResultsName)
}
func containerElemKey(t TypeRef) string                 { return ast.ContainerElemKey(t) }
func innerKey(t TypeRef) string                         { return ast.InnerKey(t) }
func isPureLiteral(e Expr) bool                         { return ast.IsPureLiteral(e) }
func declaredBy(st Stmt, m map[string]bool)             { ast.DeclaredBy(st, m) }
func placePath(e Expr) ([]string, bool)                 { return ast.PlacePath(e) }
func cloneTypeRef(tr TypeRef) TypeRef                   { return ast.CloneTypeRef(tr) }
func replaceExprs(v reflect.Value, f func(Expr) Expr)   { ast.ReplaceExprs(v, f) }
func visitExpr(e Expr, f func(Expr), fs func(Stmt))     { ast.VisitExpr(e, f, fs) }
func visitStmts(ss []Stmt, f func(Expr), fs func(Stmt)) { ast.VisitStmts(ss, f, fs) }

// IsMutatingBuiltin reports whether callee is a built-in function that mutates
// its first argument in place (kept in sync with codegen_order.go builtinMutates).
func IsMutatingBuiltin(callee string) bool {
	switch callee {
	case "push", "map_set", "map_del", "idmap_put",
		"simd_store_u8x16", "simd_store_u8x32", "simd_store_f32x4", "simd_store_i32x4":
		return true
	}
	return false
}
