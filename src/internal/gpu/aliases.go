package gpu

import (
	"math/big"

	"aionc/internal/ast"
	"aionc/internal/diag"
	"aionc/internal/names"
)

type (
	Span             = diag.Span
	File             = ast.File
	Import           = ast.Import
	ConstDecl        = ast.ConstDecl
	TypeRef          = ast.TypeRef
	StructDecl       = ast.StructDecl
	EnumDecl         = ast.EnumDecl
	InterfaceDecl    = ast.InterfaceDecl
	PassMode         = ast.PassMode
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
	SwitchStmt       = ast.SwitchStmt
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
	StructLitExpr    = ast.StructLitExpr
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

	// MetalObjCRuntime is the Objective-C/Metal runtime snippet embedded when targeting Metal.
	MetalObjCRuntime = aionMetalObjCRuntime
)

func isIntType(name string) bool              { return ast.IsIntType(name) }
func intBits(typ string) uint                 { return ast.IntBits(typ) }
func wrapInt(v *big.Int, typ string) *big.Int { return ast.WrapInt(v, typ) }
func floatHolds(n *big.Int, typ string) bool  { return ast.FloatHolds(n, typ) }
func unify(a, b string) string                { return ast.Unify(a, b) }
func mathBuiltinResultType(name string, argTypes ...string) (string, bool) {
	return ast.MathBuiltinResultType(name, argTypes...)
}
func bitType(op string, l, r Expr, lt, rt string) string {
	return ast.BitType(op, l, r, lt, rt)
}
func resolveBinArithType(op string, left, right Expr, lt, rt string) string {
	return ast.ResolveBinArithType(op, left, right, lt, rt)
}
func formatExprShort(e Expr) string    { return ast.FormatExprShort(e) }
func wordSet(s string) map[string]bool { return names.WordSet(s) }

// BuildSSAModule lowers an Aion AST file into the typed mid-level SSA IR.
func BuildSSAModule(f *ast.File) *SSAModule { return buildSSAModule(f) }

// EmitMetalFromSSA emits Apple Metal (MSL) kernel source from mod.
func EmitMetalFromSSA(mod *SSAModule) string { return emitMetalFromSSA(mod) }

// EmitCUDAFromSSA emits NVIDIA CUDA C kernel source from mod.
func EmitCUDAFromSSA(mod *SSAModule) string { return emitCUDAFromSSA(mod) }

// EmitMLIRFromSSA emits portable MLIR (func/memref/arith/math/scf) text from mod.
func EmitMLIRFromSSA(mod *SSAModule) string { return emitMLIRFromSSA(mod) }

// NodeName returns the lowercase AST node kind name for diagnostics.
func NodeName(n any) string { return nodeName(n) }
