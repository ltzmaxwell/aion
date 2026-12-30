package main

import (
	"reflect"

	"aionc/internal/ast"
	"aionc/internal/names"
	"aionc/internal/syntax"
)

// Thin re-exports and delegation wrappers into internal/syntax and internal/ast.
type (
	TokenKind = syntax.TokenKind
	Token     = syntax.Token
	Parser    = syntax.Parser
)

const (
	TokEOF              = syntax.TokEOF
	TokIdent            = syntax.TokIdent
	TokInt              = syntax.TokInt
	TokFloat            = syntax.TokFloat
	TokString           = syntax.TokString
	TokAt               = syntax.TokAt
	TokLParen           = syntax.TokLParen
	TokRParen           = syntax.TokRParen
	TokLBrace           = syntax.TokLBrace
	TokRBrace           = syntax.TokRBrace
	TokLBracket         = syntax.TokLBracket
	TokRBracket         = syntax.TokRBracket
	TokComma            = syntax.TokComma
	TokColon            = syntax.TokColon
	TokColonAssign      = syntax.TokColonAssign
	TokOpAssign         = syntax.TokOpAssign
	TokDot              = syntax.TokDot
	TokSemi             = syntax.TokSemi
	TokArrow            = syntax.TokArrow
	TokFatArrow         = syntax.TokFatArrow
	TokPlus             = syntax.TokPlus
	TokPlusPlus         = syntax.TokPlusPlus
	TokMinus            = syntax.TokMinus
	TokMinusMinus       = syntax.TokMinusMinus
	TokStar             = syntax.TokStar
	TokSlash            = syntax.TokSlash
	TokPercent          = syntax.TokPercent
	TokAssign           = syntax.TokAssign
	TokEq               = syntax.TokEq
	TokNeq              = syntax.TokNeq
	TokLt               = syntax.TokLt
	TokLe               = syntax.TokLe
	TokGt               = syntax.TokGt
	TokGe               = syntax.TokGe
	TokAnd              = syntax.TokAnd
	TokOr               = syntax.TokOr
	TokBang             = syntax.TokBang
	TokBitAnd           = syntax.TokBitAnd
	TokBitOr            = syntax.TokBitOr
	TokBitXor           = syntax.TokBitXor
	TokShl              = syntax.TokShl
	TokShr              = syntax.TokShr
	TokImplies          = syntax.TokImplies
	TokQuestion         = syntax.TokQuestion
	TokQuestionQuestion = syntax.TokQuestionQuestion
	TokBad              = syntax.TokBad

	maxParseDepth    = syntax.MaxParseDepth
	sliceLit         = ast.SliceLit
	arrayLit         = ast.ArrayLit
	preludeOriginPkg = ast.PreludeOriginPkg
	resultsName      = syntax.ResultsName
)

func lex(src string) []Token { return syntax.Lex(src) }

func parseFile(path, src string) (*File, *Diagnostic) {
	af, err := syntax.ParseFile(path, src)
	if err != nil {
		return nil, err
	}
	return &File{File: *af}, nil
}

func formatAionSource(filename, src string) (string, *Diagnostic) {
	return syntax.FormatSource(filename, src)
}

func collectFmtFiles(targets []string) ([]string, error) {
	return syntax.CollectFmtFiles(targets)
}

func methodName(recv TypeRef, name string) string              { return syntax.MethodName(recv, name) }
func sliceOf(base string, x, lo, hi Expr, sp Span) Expr        { return syntax.SliceOf(base, x, lo, hi, sp) }
func makeCallee(t TypeRef) string                              { return syntax.MakeCallee(t) }
func rangeIndex(s *WhileStmt) (string, string)                 { return syntax.RangeIndex(s) }
func resultsType(rets []TypeRef, sp Span) TypeRef              { return syntax.ResultsType(rets, sp) }
func resultField(i int) string                                 { return syntax.ResultField(i) }
func resultsTemplate(name string) *StructDecl                  { return syntax.ResultsTemplate(name) }
func packed(ty TypeRef, vals []Expr, sp Span) Expr             { return syntax.Packed(ty, vals, sp) }
func resultsOf(ss map[string]*StructDecl, t TypeRef) []TypeRef { return syntax.ResultsOf(ss, t) }
func isIdentByte(b byte) bool                                  { return syntax.IsIdentByte(b) }
func isBuiltinType(name string) bool                           { return syntax.IsBuiltinType(name) }
func isCapType(name string) bool                               { return ast.IsCapType(name) }
func isVoid(t TypeRef) bool                                    { return ast.IsVoid(t) }
func isFloatMixIntLit(e Expr) bool                             { return ast.IsFloatMixIntLit(e) }
func isFloatLit(e Expr) bool                                   { return ast.IsFloatLit(e) }
func isPureLiteral(e Expr) bool                                { return ast.IsPureLiteral(e) }
func declaredBy(st Stmt, m map[string]bool)                    { ast.DeclaredBy(st, m) }
func rootIdent(e Expr) *IdentExpr                              { return ast.RootIdent(e) }
func cloneTypeRef(tr TypeRef) TypeRef                          { return ast.CloneTypeRef(tr) }
func placePath(e Expr) ([]string, bool)                        { return ast.PlacePath(e) }
func walkTree(v reflect.Value, f func(reflect.Value))          { ast.WalkTree(v, f) }
func replaceExprs(v reflect.Value, f func(Expr) Expr)          { ast.ReplaceExprs(v, f) }
func replaceStmts(v reflect.Value, f func(Stmt) []Stmt)        { ast.ReplaceStmts(v, f) }
func head(nm string) string                                    { return names.Head(nm) }
