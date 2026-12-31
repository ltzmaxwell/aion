package lsp

import (
	"aionc/internal/ast"
	"aionc/internal/diag"
	"aionc/internal/names"
	"aionc/internal/syntax"
)

// Leaf-package type & helper aliases kept internal to package lsp so moved LSP
// files preserve concise AST/syntax/diagnostic spelling without depending on root main.

type (
	Span             = diag.Span
	Diagnostic       = diag.Diagnostic
	File             = ast.File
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
	CallExpr         = ast.CallExpr
	FnLitExpr        = ast.FnLitExpr
	QuantExpr        = ast.QuantExpr
	Token            = syntax.Token
)

const (
	ModeValue = ast.ModeValue
	ModeMut   = ast.ModeMut
	ModeSink  = ast.ModeSink

	sliceLit    = ast.SliceLit
	arrayLit    = ast.ArrayLit
	zeroBuiltin = ast.ZeroBuiltin

	TokEOF    = syntax.TokEOF
	TokIdent  = syntax.TokIdent
	TokLBrace = syntax.TokLBrace
	TokRBrace = syntax.TokRBrace
	TokLParen = syntax.TokLParen
	TokRParen = syntax.TokRParen
	TokString = syntax.TokString
)

func lex(src string) []Token                             { return syntax.Lex(src) }
func parseFile(path, src string) (*File, *Diagnostic)    { return syntax.ParseFile(path, src) }
func isIdentByte(b byte) bool                            { return syntax.IsIdentByte(b) }
func rangeIndex(s *WhileStmt) (string, string)           { return syntax.RangeIndex(s) }
func isCapType(name string) bool                         { return ast.IsCapType(name) }
func isNumType(name string) bool                         { return ast.IsNumType(name) }
func arithType(l, r Expr, lt, rt string) string          { return ast.ArithType(l, r, lt, rt) }
func bitType(op string, l, r Expr, lt, rt string) string { return ast.BitType(op, l, r, lt, rt) }
func mathBuiltinResultType(name string, argTypes ...string) (string, bool) {
	return ast.MathBuiltinResultType(name, argTypes...)
}
func formatTypeRef(t TypeRef) string                   { return ast.FormatTypeRef(t) }
func formatExprShort(e Expr) string                    { return ast.FormatExprShort(e) }
func arrayDTypeParts(dt string) (string, string, bool) { return ast.ArrayDTypeParts(dt) }
func innerKey(t TypeRef) string                        { return ast.InnerKey(t) }
func mapValTypeFromDType(dt string) TypeRef            { return ast.MapValTypeFromDType(dt) }
func parseContainerElemKey(key string, sp Span) TypeRef {
	return ast.ParseContainerElemKey(key, sp)
}
func secretMark(fn *FnDecl, i int) string    { return ast.SecretMark(fn, i) }
func collectFnLoops(fn *FnDecl) []*WhileStmt { return ast.CollectFnLoops(fn) }
func wordSet(s string) map[string]bool       { return names.WordSet(s) }
func sourceNames(s string) string            { return names.SourceNames(s) }
func messageText(s string) string            { return names.MessageText(s) }
func isPublic(name string) bool              { return names.IsPublic(name) }
func isTestName(name string) bool            { return names.IsTestName(name) }
func exampleText(ce map[string]any) string   { return diag.ExampleText(ce) }

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
