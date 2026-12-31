package incstore

import (
	"bytes"
	"os"
	"sync"

	"aionc/internal/ast"
	"aionc/internal/cert"
	"aionc/internal/ir"
	"aionc/internal/toolutil"
)

type (
	File             = ir.File
	endGap           = ir.EndGap
	Obligation       = cert.Obligation
	HiddenPromise    = cert.HiddenPromise
	Span             = ast.Span
	TypeRef          = ast.TypeRef
	TypeParamBound   = ast.TypeParamBound
	Param            = ast.Param
	Contract         = ast.Contract
	ConstDecl        = ast.ConstDecl
	StructDecl       = ast.StructDecl
	EnumDecl         = ast.EnumDecl
	InterfaceDecl    = ast.InterfaceDecl
	FnDecl           = ast.FnDecl
	Stmt             = ast.Stmt
	Expr             = ast.Expr
	IdentExpr        = ast.IdentExpr
	IntLitExpr       = ast.IntLitExpr
	FloatLitExpr     = ast.FloatLitExpr
	StrLitExpr       = ast.StrLitExpr
	BoolLitExpr      = ast.BoolLitExpr
	NilLitExpr       = ast.NilLitExpr
	BinaryExpr       = ast.BinaryExpr
	UnaryExpr        = ast.UnaryExpr
	TryExpr          = ast.TryExpr
	CoalesceExpr     = ast.CoalesceExpr
	IndexExpr        = ast.IndexExpr
	FieldExpr        = ast.FieldExpr
	SliceExpr        = ast.SliceExpr
	StructLitExpr    = ast.StructLitExpr
	FnLitExpr        = ast.FnLitExpr
	QuantExpr        = ast.QuantExpr
	CallExpr         = ast.CallExpr
	VarDeclStmt      = ast.VarDeclStmt
	MultiVarDeclStmt = ast.MultiVarDeclStmt
	ConstDeclStmt    = ast.ConstDeclStmt
	AssignStmt       = ast.AssignStmt
	MultiAssignStmt  = ast.MultiAssignStmt
	FieldAssignStmt  = ast.FieldAssignStmt
	IndexAssignStmt  = ast.IndexAssignStmt
	IfStmt           = ast.IfStmt
	WhileStmt        = ast.WhileStmt
	SwitchStmt       = ast.SwitchStmt
	MatchStmt        = ast.MatchStmt
	WithStmt         = ast.WithStmt
	RegionStmt       = ast.RegionStmt
	DeferStmt        = ast.DeferStmt
	GhostBlockStmt   = ast.GhostBlockStmt
	ReturnStmt       = ast.ReturnStmt
	BreakStmt        = ast.BreakStmt
	ContinueStmt     = ast.ContinueStmt
	ExprStmt         = ast.ExprStmt
)

const (
	ModeMut  = ast.ModeMut
	proverID = cert.ProverID
)

func writeFileAtomic(dst string, data []byte, perm os.FileMode) error {
	return toolutil.WriteFileAtomic(dst, data, perm)
}

func pathInside(dir, project string) bool { return toolutil.PathInside(dir, project) }
func findZ3Binary() string                { return toolutil.FindZ3Binary() }

func NextIncSuffix() string                      { return nextIncSuffix() }
func FileFingerprint(path string) string         { return fileFingerprint(path) }
func CompilerFingerprint() string                { return aionCompilerFingerprint() }
func BuildDefGraph(f *File) *DefGraph            { return buildDefGraph(f) }
func HashConstDecl(cd *ConstDecl) string         { return hashConstDecl(cd) }
func HashStructDecl(sd *StructDecl) string       { return hashStructDecl(sd) }
func HashEnumDecl(ed *EnumDecl) string           { return hashEnumDecl(ed) }
func HashInterfaceDecl(id *InterfaceDecl) string { return hashInterfaceDecl(id) }
func HashFnSig(fn *FnDecl) string                { return hashFnSig(fn) }
func HashFnBody(fn *FnDecl) string               { return hashFnBody(fn) }
func HashBytes(b []byte) string                  { return hashBytes(b) }
func CCVersion(cc string) string                 { return ccVersion(cc) }
func GetPCHLock(key string) *sync.Mutex {
	return getPCHLock(key)
}
func WriteCanonExprParams(buf *bytes.Buffer, e Expr, params map[string]string) {
	writeCanonExprParams(buf, e, params)
}
func WriteCanonExpr(buf *bytes.Buffer, e Expr)    { writeCanonExpr(buf, e) }
func WriteCanonStmts(buf *bytes.Buffer, s []Stmt) { writeCanonStmts(buf, s) }
func WriteCanonType(buf *bytes.Buffer, t TypeRef) { writeCanonType(buf, t) }
func DeleteCCVersion(cc string)                   { ccVersions.Delete(cc) }
