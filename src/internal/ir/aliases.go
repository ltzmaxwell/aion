package ir

import (
	"aionc/internal/ast"
	"aionc/internal/cert"
	"aionc/internal/diag"
	"aionc/internal/names"
	"aionc/internal/sandbox"
	"aionc/internal/syntax"
	"aionc/internal/toolutil"
	"math/big"
	"reflect"
)

// Package-local leaf aliases so moved IR/metadata files retain concise spelling
// while depending strictly on leaf internal packages.

type (
	Span             = diag.Span
	Diagnostic       = diag.Diagnostic
	Obligation       = cert.Obligation
	UnprovenCall     = cert.UnprovenCall
	HiddenPromise    = cert.HiddenPromise
	SandboxPolicy    = sandbox.Policy
	CompilerConfig   = toolutil.CompilerConfig
	Import           = ast.Import
	ConstDecl        = ast.ConstDecl
	StructDecl       = ast.StructDecl
	EnumDecl         = ast.EnumDecl
	EnumVariant      = ast.EnumVariant
	InterfaceDecl    = ast.InterfaceDecl
	IfaceMethod      = ast.IfaceMethod
	FnDecl           = ast.FnDecl
	Param            = ast.Param
	PassMode         = ast.PassMode
	TypeParamBound   = ast.TypeParamBound
	TypeRef          = ast.TypeRef
	Contract         = ast.Contract
	Stmt             = ast.Stmt
	Expr             = ast.Expr
	VarDeclStmt      = ast.VarDeclStmt
	MultiVarDeclStmt = ast.MultiVarDeclStmt
	ConstDeclStmt    = ast.ConstDeclStmt
	AssignStmt       = ast.AssignStmt
	MultiAssignStmt  = ast.MultiAssignStmt
	FieldAssignStmt  = ast.FieldAssignStmt
	IndexAssignStmt  = ast.IndexAssignStmt
	IfStmt           = ast.IfStmt
	WhileStmt        = ast.WhileStmt
	BreakStmt        = ast.BreakStmt
	ContinueStmt     = ast.ContinueStmt
	RegionStmt       = ast.RegionStmt
	WithStmt         = ast.WithStmt
	DeferStmt        = ast.DeferStmt
	MatchStmt        = ast.MatchStmt
	SwitchStmt       = ast.SwitchStmt
	ReturnStmt       = ast.ReturnStmt
	ExprStmt         = ast.ExprStmt
	GhostBlockStmt   = ast.GhostBlockStmt
	IntLitExpr       = ast.IntLitExpr
	FloatLitExpr     = ast.FloatLitExpr
	StrLitExpr       = ast.StrLitExpr
	BoolLitExpr      = ast.BoolLitExpr
	NilLitExpr       = ast.NilLitExpr
	IdentExpr        = ast.IdentExpr
	BinaryExpr       = ast.BinaryExpr
	UnaryExpr        = ast.UnaryExpr
	TryExpr          = ast.TryExpr
	CoalesceExpr     = ast.CoalesceExpr
	IndexExpr        = ast.IndexExpr
	SliceExpr        = ast.SliceExpr
	FieldExpr        = ast.FieldExpr
	StructLitExpr    = ast.StructLitExpr
	StructLitField   = ast.StructLitField
	CallExpr         = ast.CallExpr
	CallArg          = ast.CallArg
	FnLitExpr        = ast.FnLitExpr
	QuantExpr        = ast.QuantExpr
)

const (
	ModeValue   = ast.ModeValue
	ModeMut     = ast.ModeMut
	ModeSink    = ast.ModeSink
	sliceLit    = ast.SliceLit
	arrayLit    = ast.ArrayLit
	zeroBuiltin = ast.ZeroBuiltin
)

func isVoid(t TypeRef) bool      { return ast.IsVoid(t) }
func isCapType(name string) bool { return ast.IsCapType(name) }
func isIntType(name string) bool { return ast.IsIntType(name) }
func isNumType(name string) bool { return ast.IsNumType(name) }
func isFloatLit(e Expr) bool     { return ast.IsFloatLit(e) }
func isPureLiteral(e Expr) bool  { return ast.IsPureLiteral(e) }
func isSpecOnlyExpr(e Expr) bool { return ast.IsSpecOnlyExpr(e) }
func exprHasGhostRef(e Expr, fns map[string]*FnDecl, g map[string]bool) bool {
	return ast.ExprHasGhostRef(e, fns, g)
}
func visitExpr(e Expr, f func(Expr), fs func(Stmt))        { ast.VisitExpr(e, f, fs) }
func visitStmts(stmts []Stmt, f func(Expr), fs func(Stmt)) { ast.VisitStmts(stmts, f, fs) }
func walkTree(v reflect.Value, f func(reflect.Value))      { ast.WalkTree(v, f) }
func replaceExprs(v reflect.Value, f func(Expr) Expr)      { ast.ReplaceExprs(v, f) }
func rootIdent(e Expr) *IdentExpr                          { return ast.RootIdent(e) }
func placePath(e Expr) ([]string, bool)                    { return ast.PlacePath(e) }
func arrayDTypeParts(dt string) (string, string, bool)     { return ast.ArrayDTypeParts(dt) }
func parseArrayDType(dt string) (int64, string, bool)      { return ast.ParseArrayDType(dt) }
func containerElemKey(t TypeRef) string                    { return ast.ContainerElemKey(t) }
func innerKey(t TypeRef) string                            { return ast.InnerKey(t) }
func sliceOf(base string, x, lo, hi Expr, sp Span) Expr    { return syntax.SliceOf(base, x, lo, hi, sp) }
func parseContainerElemKey(key string, sp Span) TypeRef    { return ast.ParseContainerElemKey(key, sp) }
func formatArrayTypeRef(t TypeRef, fmtElem func(TypeRef) string) string {
	return ast.FormatArrayTypeRef(t, fmtElem)
}
func formatTypeRef(ty TypeRef) string           { return ast.FormatTypeRef(ty) }
func formatExprShort(e Expr) string             { return ast.FormatExprShort(e) }
func intBits(typ string) uint                   { return ast.IntBits(typ) }
func intFits(n *big.Int, typ string) bool       { return ast.IntFits(n, typ) }
func wrapInt(n *big.Int, typ string) *big.Int   { return ast.WrapInt(n, typ) }
func intToFloat(n *big.Int, typ string) float64 { return ast.IntToFloat(n, typ) }
func floatHolds(n *big.Int, typ string) bool    { return ast.FloatHolds(n, typ) }
func sourceNames(s string) string               { return names.SourceNames(s) }
func messageText(s string) string               { return names.MessageText(s) }
func copyExpr(e Expr) Expr                      { return ast.CopyExpr(e) }
