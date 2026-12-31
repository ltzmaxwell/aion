package viperemit

import (
	"math/big"
	"sort"

	"aionc/internal/ast"
	"aionc/internal/cert"
	"aionc/internal/checker"
	"aionc/internal/codegen/gnogen"
	"aionc/internal/diag"
	"aionc/internal/ir"
	"aionc/internal/names"
	"aionc/internal/prover"
	"aionc/internal/syntax"
	"aionc/internal/viperrun"
)

// Internal aliases to leaf/IR/checker/prover/gnogen/viperrun packages so moved viperemit files stay verbatim.

type (
	Span             = diag.Span
	Diagnostic       = diag.Diagnostic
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

	Obligation       = cert.Obligation
	ViperInfo        = cert.ViperInfo
	ViperSourceLoc   = cert.ViperSourceLoc
	ViperMappedDiag  = cert.ViperMappedDiag
	ViperLeanInfo    = cert.ViperLeanInfo
	ViperConfig      = viperrun.Config
	ViperSourceMap   = viperrun.SourceMap
	ViperEmitResult  = viperrun.EmitResult
	ViperSkippedFn   = viperrun.SkippedFn
	rawViperLocEntry = viperrun.RawLocEntry

	File          = ir.File
	Meaning       = ir.Meaning
	FnMeaning     = ir.FnMeaning
	CheckID       = ir.CheckID
	CheckNode     = ir.CheckNode
	CheckKind     = ir.CheckKind
	CheckKindInfo = ir.CheckKindInfo
	ArithMode     = ir.ArithMode
	DivModMode    = ir.DivModMode
	CastMode      = ir.CastMode
	CopyKind      = ir.CopyKind
	ElisionState  = ir.ElisionState
	ProofElisions = ir.ProofElisions
	invKey        = ir.InvKey
	ruleKey       = ir.RuleKey
	varRule       = ir.VarRule
	fnRules       = ir.FnRules
	rulePlan      = ir.RulePlan
	ruleParts     = ir.RuleParts
	rulePart      = ir.RulePart
	constVal      = ir.ConstVal
	builtinKind   = ir.BuiltinKind
)

const (
	ModeValue        = ast.ModeValue
	ModeBorrow       = ast.ModeBorrow
	ModeMut          = ast.ModeMut
	ModeSink         = ast.ModeSink
	sliceLit         = ast.SliceLit
	arrayLit         = ast.ArrayLit
	preludeOriginPkg = ast.PreludeOriginPkg

	ArithNone     = ir.ArithNone
	ArithChecked  = ir.ArithChecked
	ArithWrapping = ir.ArithWrapping
	ArithExact    = ir.ArithExact

	DivModNone     = ir.DivModNone
	DivChecked     = ir.DivChecked
	ModMinNeg1Zero = ir.ModMinNeg1Zero
	DivExact       = ir.DivExact
	ModExact       = ir.ModExact

	CastNone           = ir.CastNone
	CastIntWidening    = ir.CastIntWidening
	CastIntWrapping    = ir.CastIntWrapping
	CastFloatToIntZero = ir.CastFloatToIntZero
	CastIntToFloat     = ir.CastIntToFloat
	CastFloatToFloat   = ir.CastFloatToFloat
	CastExactFit       = ir.CastExactFit

	CheckInvalid           = ir.CheckInvalid
	CheckIntOverflow       = ir.CheckIntOverflow
	CheckDivZero           = ir.CheckDivZero
	CheckStructInvTooLarge = ir.CheckStructInvTooLarge
	CheckStructInvDivZero  = ir.CheckStructInvDivZero
	CheckStructInvNarrow   = ir.CheckStructInvNarrow
	CheckShiftRange        = ir.CheckShiftRange
	CheckSliceBounds       = ir.CheckSliceBounds
	CheckStrBounds         = ir.CheckStrBounds
	CheckMakeSliceLen      = ir.CheckMakeSliceLen
	CheckNilRef            = ir.CheckNilRef
	CheckNilInterface      = ir.CheckNilInterface
	CheckNilFunc           = ir.CheckNilFunc
	CheckNilMutex          = ir.CheckNilMutex
	CheckMapGetMissing     = ir.CheckMapGetMissing
	CheckUninitializedEnum = ir.CheckUninitializedEnum
	CheckInvalidEnumTag    = ir.CheckInvalidEnumTag
	CheckBorrowDouble      = ir.CheckBorrowDouble
	CheckBorrowRead        = ir.CheckBorrowRead
	CheckBorrowMutate      = ir.CheckBorrowMutate
	CheckAliasedRef        = ir.CheckAliasedRef
	CheckAliasedMut        = ir.CheckAliasedMut
	CheckRequires          = ir.CheckRequires
	CheckEnsures           = ir.CheckEnsures
	CheckLoopInvEntry      = ir.CheckLoopInvEntry
	CheckLoopInvBody       = ir.CheckLoopInvBody
	CheckStructRule        = ir.CheckStructRule
	CheckAssert            = ir.CheckAssert
	CheckAssertMsg         = ir.CheckAssertMsg
	CheckFallthroughReturn = ir.CheckFallthroughReturn
	CheckPushNilSlice      = ir.CheckPushNilSlice
	CheckMapSetNilMap      = ir.CheckMapSetNilMap
	CheckIdMapNilMap       = ir.CheckIdMapNilMap
	CheckIdMapNilKey       = ir.CheckIdMapNilKey

	ckInt   = ir.CKInt
	ckFloat = ir.CKFloat
	ckStr   = ir.CKStr
	ckBool  = ir.CKBool

	builtinOpaque  = ir.BuiltinOpaque
	builtinPure    = ir.BuiltinPure
	builtinMutates = ir.BuiltinMutates

	weakCell    = checker.WeakCell
	weakNew     = checker.WeakNew
	weakGet     = checker.WeakGet
	zeroBuiltin = checker.ZeroBuiltin
)

var (
	viperLeavesOut  = ir.CheckKindMsgsFor(func(k CheckKindInfo) bool { return k.ViperLeftOut })
	builtinSigs     = ir.BuiltinSigs
	simdBuiltinSigs = ir.SimdBuiltinSigs()
)

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func findLeanBinary(explicit string) (string, string) { return viperrun.FindLeanBinary(explicit) }
func buildViperSourceMap(preSrc, declSrc, fnSrc string, rawEntries []rawViperLocEntry, vprFnToAion, varToAion map[string]string) *ViperSourceMap {
	return viperrun.BuildSourceMap(preSrc, declSrc, fnSrc, rawEntries, vprFnToAion, varToAion)
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sortedFnNames(m map[string]bool) []string { return gnogen.SortedFnNames(m) }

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
func isCapType(name string) bool                            { return ast.IsCapType(name) }
func isVoid(t TypeRef) bool                                 { return ast.IsVoid(t) }
func formatTypeRef(ty TypeRef) string                       { return ast.FormatTypeRef(ty) }
func formatExprShort(e Expr) string                         { return ast.FormatExprShort(e) }
func intLitFitsType(val int64, ty string) bool              { return ast.IntLitFitsType(val, ty) }
func isNarrowOrUnsignedInt(ty string) bool                  { return ast.IsNarrowOrUnsignedInt(ty) }
func intBits(typ string) uint                               { return ast.IntBits(typ) }
func intFits(v *big.Int, typ string) bool                   { return ast.IntFits(v, typ) }
func wrapInt(v *big.Int, typ string) *big.Int               { return ast.WrapInt(v, typ) }
func unify(a, b string) string                              { return ast.Unify(a, b) }
func arithType(l, r Expr, lt, rt string) string             { return ast.ArithType(l, r, lt, rt) }
func bitType(op string, l, r Expr, lt, rt string) string    { return ast.BitType(op, l, r, lt, rt) }
func resolveBinArithType(op string, left, right Expr, lt, rt string) string {
	return ast.ResolveBinArithType(op, left, right, lt, rt)
}
func arrayDTypeParts(dt string) (string, string, bool)  { return ast.ArrayDTypeParts(dt) }
func parseArrayDType(dt string) (int64, string, bool)   { return ast.ParseArrayDType(dt) }
func mapValTypeFromDType(dt string) TypeRef             { return ast.MapValTypeFromDType(dt) }
func parseContainerElemKey(key string, sp Span) TypeRef { return ast.ParseContainerElemKey(key, sp) }
func containerElemKey(t TypeRef) string                 { return ast.ContainerElemKey(t) }
func mathBuiltinResultType(name string, argTypes ...string) (string, bool) {
	return ast.MathBuiltinResultType(name, argTypes...)
}
func isFloatLit(e Expr) bool                { return ast.IsFloatLit(e) }
func declaredBy(st Stmt, m map[string]bool) { ast.DeclaredBy(st, m) }
func rootIdent(e Expr) *IdentExpr           { return ast.RootIdent(e) }
func cloneTypeRef(tr TypeRef) TypeRef       { return ast.CloneTypeRef(tr) }
func placePath(e Expr) ([]string, bool)     { return ast.PlacePath(e) }
func copyExpr(e Expr) Expr                  { return ast.CopyExpr(e) }
func copyStmt(s Stmt) Stmt                  { return ast.CopyStmt(s) }
func copyStmts(ss []Stmt) []Stmt            { return ast.CopyStmts(ss) }

func rangeIndex(s *WhileStmt) (string, string) { return syntax.RangeIndex(s) }
func head(nm string) string                    { return names.Head(nm) }

func requireMeaning(f *File, tool string) (*Meaning, error) { return ir.RequireMeaning(f, tool) }
func checkKindMsg(k CheckKind) string                       { return ir.CheckKindMsg(k) }
func checkKindMsgsFor(pred func(CheckKindInfo) bool) []string {
	return ir.CheckKindMsgsFor(pred)
}
func capMethodLookup(capName, method string, sp Span) (ir.CapMethodSpec, bool) {
	return ir.CapMethodLookup(capName, method, sp)
}
func simdLoadStoreWidth(callee string) (int64, bool) { return ir.SimdLoadStoreWidth(callee) }
func isSimdStoreBuiltin(callee string) bool          { return ir.IsSimdStoreBuiltin(callee) }
func walkIdentRefs(stmts []Stmt, f func(string))     { ir.WalkIdentRefs(stmts, f) }
func isCastBuiltin(callee string) bool               { return ir.IsCastBuiltin(callee) }
func isSignedIntType(t string) bool                  { return ir.IsSignedIntType(t) }
func rulesOf(f *File) *rulePlan                      { return ir.RulesOf(f) }
func enclosing(e Expr, isRef func(Expr) bool) []Expr { return ir.Enclosing(e, isRef) }
func structRuleMsg(sd *StructDecl, fn string, line int) string {
	return ir.StructRuleMsg(sd, fn, line)
}
func enumHasZero(ed *EnumDecl) bool { return ir.EnumHasZero(ed) }
func typeRefHasZero(structs map[string]*StructDecl, enums map[string]*EnumDecl, ty TypeRef, seen map[string]bool) bool {
	return ir.TypeRefHasZero(structs, enums, ty, seen)
}
func viperFullTypeKey(t TypeRef) string             { return ir.ViperFullTypeKey(t) }
func builtinEffect(callee string) builtinKind       { return ir.BuiltinEffect(callee) }
func isBuiltinName(name string) bool                { return ir.IsBuiltinName(name) }
func isFloatTy(ty string) bool                      { return ir.IsFloatTy(ty) }
func isNumTy(ty string) bool                        { return ir.IsNumTy(ty) }
func flipCmp(op string) string                      { return ir.FlipCmp(op) }
func scalarType(name string) bool                   { return ir.ScalarType(name) }
func isNopanic(ct Contract) bool                    { return ir.IsNopanic(ct) }
func conjuncts(e Expr) []Expr                       { return ir.Conjuncts(e) }
func isProofStmtCall(callee string) bool            { return ir.IsProofStmtCall(callee) }
func walkCalls(stmts []Stmt, f func(*CallExpr))     { ir.WalkCalls(stmts, f) }
func collectFnGhostVars(fn *FnDecl) map[string]bool { return ir.CollectFnGhostVars(fn) }
func splitMapKeyVal(dtype string) (string, string)  { return ir.SplitMapKeyVal(dtype) }
func parseElemKeyToTypeRef(key string) TypeRef      { return ir.ParseElemKeyToTypeRef(key) }
func viperSanitizeRaw(s string) string              { return ir.ViperSanitizeRaw(s) }
func viperStructInvFn(structName string) string     { return ir.ViperStructInvFn(structName) }
func fnFirstDecreases(fn *FnDecl) Expr              { return ir.FnFirstDecreases(fn) }
func asksUncheckedByCode(fn *FnDecl, funcs map[string]*FnDecl) bool {
	return ir.AsksUncheckedByCode(fn, funcs)
}
func evalConstExpr(e Expr, env map[string]constVal, iotaVal int64, allow bool) (constVal, bool, string) {
	return ir.EvalConstExpr(e, env, iotaVal, allow)
}
func isWideningIntCast(srcTy, dstTy string) bool { return ir.IsWideningIntCast(srcTy, dstTy) }
func intTypeBigBounds(ty string) (lo, hi *big.Int, unsigned bool, ok bool) {
	return ir.IntTypeBigBounds(ty)
}

func sourceNames(s string) string         { return checker.SourceNames(s) }
func messageText(s string) string         { return checker.MessageText(s) }
func hasBreak(stmts []Stmt) bool          { return checker.HasBreak(stmts) }
func hasDefer(stmts []Stmt) bool          { return checker.HasDefer(stmts) }
func isPureBuiltin(name string) bool      { return checker.IsPureBuiltin(name) }
func isPublic(name string) bool           { return checker.IsPublic(name) }
func sourceType(name string) string       { return checker.SourceType(name) }
func plainTypeName(name string) string    { return checker.PlainTypeName(name) }
func longTypeName(name string) string     { return checker.LongTypeName(name) }
func isScalarKey(name string) bool        { return checker.IsScalarKey(name) }
func fileUsesArrays(f *File) bool         { return checker.FileUsesArrays(f) }
func builtinType(word string) TypeRef     { return checker.BuiltinType(word) }
func isObjectCapBuiltin(name string) bool { return checker.IsObjectCapBuiltin(name) }
func ghostParam(fn *FnDecl) *Param        { return checker.GhostParam(fn) }

func collectAssigned(stmts []Stmt, out map[string]bool)      { prover.CollectAssigned(stmts, out) }
func collectByRefCaptures(stmts []Stmt, out map[string]bool) { prover.CollectByRefCaptures(stmts, out) }
func isVoidFn(fn *FnDecl) bool                               { return prover.IsVoidFn(fn) }
func isFloatType(name string) bool                           { return prover.IsFloatType(name) }
func nilTest(e Expr) (x Expr, holds, ok bool)                { return prover.NilTest(e) }
func notNilName(e Expr) string                               { return prover.NotNilName(e) }
func nonNegBitMask(e Expr) (int64, bool)                     { return prover.NonNegBitMask(e) }
